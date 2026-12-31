package cli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/job"
	"github.com/markmybytes/media-curator/internal/output"
)

const (
	// PURE_ADD_NOTE marks a season-scope replace where only new files were added.
	PURE_ADD_NOTE = "Pure add: no existing target files were replaced"
	// MERGE_NOTE marks a merge that overwrites nothing and deletes nothing.
	MERGE_NOTE = "Merge: no backup; nothing deleted or overwritten"
	// MERGE_COLLISION_PREVIEW limits collision paths printed by merge.
	MERGE_COLLISION_PREVIEW = 5
)

type replaceResult struct {
	Destination  string
	Inherited    []fileops.Pair
	Backup       *string
	MissingFiles []string
	Errors       []string
	Notes        []string
	StaysInPlace []string
}

type mergeResult struct {
	Destination string
	Moves       []fileops.Pair
	Skipped     []string
	Collisions  []string
	Errors      []string
	Notes       []string
}

func sortedRglob(root string) []string {
	paths := make([]string, 0)
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path == root {
			return nil
		}
		paths = append(paths, path)
		return nil
	})
	sort.Slice(paths, func(i, j int) bool { return pythonPathLess(paths[i], paths[j]) })
	return paths
}

func pathParts(value string) []string {
	cleaned := filepath.Clean(value)
	volume := filepath.VolumeName(cleaned)
	rest := cleaned[len(volume):]
	parts := []string{}
	if volume != "" {
		parts = append(parts, volume)
	}
	for _, part := range strings.Split(rest, string(filepath.Separator)) {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

func pythonPathLess(a, b string) bool {
	pa, pb := pathParts(a), pathParts(b)
	n := len(pa)
	if len(pb) < n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		ca, cb := fileops.Casefold(pa[i]), fileops.Casefold(pb[i])
		if ca != cb {
			return ca < cb
		}
	}
	return len(pa) < len(pb)
}

func existingAncestor(path string) string {
	current := path
	for {
		if _, err := os.Stat(current); err == nil {
			return current
		}
		parent := filepath.Dir(current)
		if parent == current {
			return current
		}
		current = parent
	}
}

func isDirPath(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isFilePath(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func ensureSameDevice(candidate, destination string) error {
	candidateDev, err := statDevice(existingAncestor(candidate))
	if err != nil {
		return fmt.Errorf("Unable to stat %s for device check: %s", candidate, err)
	}
	destinationDev, err := statDevice(existingAncestor(destination))
	if err != nil {
		return fmt.Errorf("Unable to stat %s for device check: %s", destination, err)
	}
	if candidateDev == destinationDev {
		return nil
	}
	candidateAnchor, destinationAnchor := pathAnchor(candidate), pathAnchor(destination)
	if candidateAnchor != destinationAnchor {
		return fmt.Errorf(
			"Cross-device deploy refused: candidate %s (%s) and destination %s (%s) are on different roots",
			candidate, candidateAnchor, destination, destinationAnchor)
	}
	return fmt.Errorf(
		"Ambiguous device check refused: candidate %s and destination %s report different devices (%s vs %s) on the same root %s",
		candidate, destination, candidateDev, destinationDev, candidateAnchor)
}

func seasonDir(root string, season int64) string {
	padded := filepath.Join(root, fmt.Sprintf("Season %02d", season))
	if isDirPath(padded) {
		return padded
	}
	return filepath.Join(root, fmt.Sprintf("Season %d", season))
}

func isSeasonNamed(path string) bool {
	name := strings.ToLower(filepath.Base(path))
	if !strings.HasPrefix(name, "season ") {
		return false
	}
	rest := strings.TrimSpace(name[len("season "):])
	if rest == "" {
		return false
	}
	for _, r := range rest {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func isInheritable(relative string) bool {
	base := filepath.Base(relative)
	return fileops.IsArtwork(relative) || strings.HasSuffix(strings.ToLower(base), ".nfo")
}

func backupPath(destination string) string {
	return filepath.Join(filepath.Dir(destination), filepath.Base(destination)+".backup-"+time.Now().Format("20060102-150405"))
}

func backupsFor(destination string) []string {
	parent := filepath.Dir(destination)
	entries, err := os.ReadDir(parent)
	if err != nil {
		return []string{}
	}
	base := filepath.Base(destination)
	prefix := base + ".backup-"
	out := make([]string, 0)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) {
			out = append(out, filepath.Join(parent, entry.Name()))
		}
	}
	sort.Slice(out, func(i, j int) bool { return pythonPathLess(out[i], out[j]) })
	return out
}

func blockingMissing(source, destination string) []string {
	if !isDirPath(destination) {
		return []string{}
	}
	missing := make([]string, 0)
	for _, path := range sortedRglob(destination) {
		if !isFilePath(path) {
			continue
		}
		rel, err := filepath.Rel(destination, path)
		if err != nil {
			continue
		}
		if isInheritable(rel) {
			continue
		}
		if pathExists(filepath.Join(source, rel)) {
			continue
		}
		missing = append(missing, path)
	}
	return missing
}

func inheritMissing(srcRoot, dstRoot string, result *replaceResult, dryRun bool) {
	for _, src := range sortedRglob(srcRoot) {
		rel, err := filepath.Rel(srcRoot, src)
		if err != nil {
			continue
		}
		if !isFilePath(src) || !isInheritable(rel) {
			continue
		}
		dst := filepath.Join(dstRoot, rel)
		if pathExists(dst) {
			continue
		}
		result.Inherited = append(result.Inherited, fileops.Pair{Source: src, Destination: dst})
		if dryRun {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o777); err != nil {
			result.Inherited = result.Inherited[:len(result.Inherited)-1]
			result.Errors = append(result.Errors, fmt.Sprintf("Inherit failed: %s -> %s: %s", src, dst, err))
			continue
		}
		if err := fileops.Copy2(src, dst); err != nil {
			result.Inherited = result.Inherited[:len(result.Inherited)-1]
			result.Errors = append(result.Errors, fmt.Sprintf("Inherit failed: %s -> %s: %s", src, dst, err))
		}
	}
}

func collectStaysInPlace(candidateRoot, source string, result *replaceResult) {
	requested := fileops.Resolve(source)
	children := fileops.ListDir(candidateRoot)
	sort.Slice(children, func(i, j int) bool { return fileops.Casefold(filepath.Base(children[i])) < fileops.Casefold(filepath.Base(children[j])) })
	for _, child := range children {
		if !isDirPath(child) || !isSeasonNamed(child) {
			continue
		}
		if fileops.Resolve(child) == requested {
			continue
		}
		result.StaysInPlace = append(result.StaysInPlace, child)
		result.Notes = append(result.Notes, fmt.Sprintf("%s stays in place (not moved)", child))
	}
}

func previewPaths(items []string, relativeTo string) string {
	limit := MERGE_COLLISION_PREVIEW
	if len(items) < limit {
		limit = len(items)
	}
	names := make([]string, 0, limit)
	for _, item := range items[:limit] {
		rel, err := filepath.Rel(relativeTo, item)
		if err != nil {
			rel = item
		}
		names = append(names, rel)
	}
	joined := strings.Join(names, ", ")
	if len(items) > MERGE_COLLISION_PREVIEW {
		joined += " ..."
	}
	return joined
}

func replaceCandidate(candidateRoot, targetRoot, scope string, season *int64, dryRun, deleteFiles bool) (replaceResult, error) {
	result := replaceResult{
		Inherited:    []fileops.Pair{},
		MissingFiles: []string{},
		Errors:       []string{},
		Notes:        []string{},
		StaysInPlace: []string{},
	}
	if !isDirPath(candidateRoot) {
		return result, fmt.Errorf("Candidate is not a directory: %s", candidateRoot)
	}
	if !isDirPath(targetRoot) {
		return result, fmt.Errorf("Target is not a directory: %s", targetRoot)
	}
	var source, destination string
	pureAdd := false
	switch scope {
	case "series":
		source = candidateRoot
		destination = targetRoot
	case "season":
		if season == nil || *season < 0 {
			return result, fmt.Errorf("Season scope requires season >= 0")
		}
		n := *season
		source = seasonDir(candidateRoot, n)
		if !isDirPath(source) {
			return result, fmt.Errorf("Candidate season directory missing: %s", source)
		}
		existing := seasonDir(targetRoot, n)
		if isDirPath(existing) {
			destination = existing
		} else {
			destination = filepath.Join(targetRoot, fmt.Sprintf("Season %02d", n))
			pureAdd = true
		}
	default:
		return result, fmt.Errorf("Unknown scope: %s", scope)
	}
	if err := ensureSameDevice(source, destination); err != nil {
		return result, err
	}
	result.Destination = destination
	result.MissingFiles = blockingMissing(source, destination)
	if len(result.MissingFiles) > 0 && !deleteFiles {
		names := previewPaths(result.MissingFiles, destination)
		result.Errors = append(result.Errors, fmt.Sprintf(
			"Candidate is missing %d target file(s): %s; pass --delete to replace anyway (--delete deletes nothing; target-unique files are moved into the backup)",
			len(result.MissingFiles), names))
		return result, nil
	}
	if pureAdd {
		result.Notes = append(result.Notes, PURE_ADD_NOTE)
	} else {
		inheritMissing(destination, source, &result, dryRun)
		if len(result.Errors) > 0 {
			return result, nil
		}
	}
	destinationExists := pathExists(destination)
	if dryRun {
		if scope == "season" {
			collectStaysInPlace(candidateRoot, source, &result)
		}
		if pureAdd {
			return result, nil
		}
		backup := backupPath(destination)
		result.Backup = &backup
		return result, nil
	}
	if pureAdd {
		if err := os.Rename(source, destination); err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf(
				"Promote rename failed: %s -> %s: %s", source, destination, err))
		}
		return result, nil
	}
	if !destinationExists {
		if err := os.Rename(source, destination); err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf(
				"Promote rename failed: %s -> %s: %s", source, destination, err))
		}
		return result, nil
	}
	backup := backupPath(destination)
	result.Backup = &backup
	if err := os.Rename(destination, backup); err != nil {
		result.Backup = nil
		result.Errors = append(result.Errors, fmt.Sprintf(
			"Backup rename failed: %s -> %s: %s", destination, backup, err))
		return result, nil
	}
	if err := os.Rename(source, destination); err != nil {
		result.Errors = append(result.Errors, fmt.Sprintf(
			"Promote rename failed: %s -> %s: %s", source, destination, err))
		if rollbackErr := os.Rename(backup, destination); rollbackErr != nil {
			result.Errors = append(result.Errors, fmt.Sprintf(
				"Rollback failed: %s -> %s: %s", backup, destination, rollbackErr))
		} else {
			result.Backup = nil
		}
	}
	return result, nil
}

func promoteCandidate(candidateRoot, destination string, dryRun bool) (replaceResult, error) {
	result := replaceResult{
		Destination:  destination,
		Inherited:    []fileops.Pair{},
		MissingFiles: []string{},
		Errors:       []string{},
		Notes:        []string{},
		StaysInPlace: []string{},
	}
	if !isDirPath(candidateRoot) {
		return result, fmt.Errorf("Candidate is not a directory: %s", candidateRoot)
	}
	if pathExists(destination) {
		return result, fmt.Errorf("Destination already exists: %s", destination)
	}
	if err := ensureSameDevice(candidateRoot, destination); err != nil {
		return result, err
	}
	if dryRun {
		return result, nil
	}
	if destinationExists(destination) {
		return result, nil
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o777); err != nil {
		result.Errors = append(result.Errors, fmt.Sprintf("Promote rename failed: %s -> %s: %s", candidateRoot, destination, err))
		return result, nil
	}
	if err := os.Rename(candidateRoot, destination); err != nil {
		result.Errors = append(result.Errors, fmt.Sprintf("Promote rename failed: %s -> %s: %s", candidateRoot, destination, err))
	}
	return result, nil
}

func destinationExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func mergeCandidate(candidateRoot, targetRoot string, season int64, dryRun bool) (mergeResult, error) {
	result := mergeResult{
		Moves:      []fileops.Pair{},
		Skipped:    []string{},
		Collisions: []string{},
		Errors:     []string{},
		Notes:      []string{MERGE_NOTE},
	}
	if !isDirPath(candidateRoot) {
		return result, fmt.Errorf("Candidate is not a directory: %s", candidateRoot)
	}
	if !isDirPath(targetRoot) {
		return result, fmt.Errorf("Target is not a directory: %s", targetRoot)
	}
	if season < 0 {
		return result, fmt.Errorf("Season must be >= 0")
	}
	source := seasonDir(candidateRoot, season)
	if !isDirPath(source) {
		return result, fmt.Errorf("Candidate season directory missing: %s", source)
	}
	destination := seasonDir(targetRoot, season)
	if !isDirPath(destination) {
		return result, fmt.Errorf("Destination season directory missing: %s; use `deploy replace` for a pure add", destination)
	}
	if err := ensureSameDevice(source, destination); err != nil {
		return result, err
	}
	result.Destination = destination
	for _, src := range sortedRglob(source) {
		if !isFilePath(src) {
			continue
		}
		rel, err := filepath.Rel(source, src)
		if err != nil {
			continue
		}
		dst := filepath.Join(destination, rel)
		if !pathExists(dst) {
			result.Moves = append(result.Moves, fileops.Pair{Source: src, Destination: dst})
			continue
		}
		srcInfo, srcErr := os.Stat(src)
		dstInfo, dstErr := os.Stat(dst)
		if srcErr == nil && dstErr == nil && srcInfo.Size() == dstInfo.Size() {
			result.Skipped = append(result.Skipped, dst)
		} else {
			result.Collisions = append(result.Collisions, dst)
		}
	}
	if len(result.Collisions) > 0 {
		result.Errors = append(result.Errors, fmt.Sprintf(
			"Destination collision with different size (%d): %s; merge aborted before any write",
			len(result.Collisions), previewPaths(result.Collisions, destination)))
		return result, nil
	}
	if dryRun {
		return result, nil
	}
	for _, move := range result.Moves {
		if err := os.MkdirAll(filepath.Dir(move.Destination), 0o777); err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("Merge move failed: %s -> %s: %s", move.Source, move.Destination, err))
			continue
		}
		if err := fileops.MovePath(move.Source, move.Destination); err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("Merge move failed: %s -> %s: %s", move.Source, move.Destination, err))
		}
	}
	return result, nil
}

func historyReferencesTask(jobData output.Object, destination, task string) bool {
	raw, ok := jobData.Get("history")
	if !ok || raw == nil {
		return false
	}
	entries := make([]any, 0)
	switch t := raw.(type) {
	case []any:
		entries = t
	case []output.Object:
		for _, item := range t {
			entries = append(entries, item)
		}
	}
	for _, item := range entries {
		var obj output.Object
		switch t := item.(type) {
		case output.Object:
			obj = t
		case map[string]any:
			obj = output.Object{}
			for key, value := range t {
				obj.Set(key, value)
			}
		default:
			continue
		}
		taskVal, _ := obj.Get("task")
		if s, _ := taskVal.(string); s != task {
			continue
		}
		detailVal, _ := obj.Get("detail")
		detail, _ := detailVal.(string)
		recorded := detail
		if idx := strings.Index(detail, "promoted into "); idx >= 0 {
			recorded = strings.TrimSpace(detail[idx+len("promoted into "):])
		}
		if recorded == "" {
			continue
		}
		if sameOrNestedPath(recorded, destination) {
			return true
		}
	}
	return false
}

func pathKey(value string) string {
	resolved := fileops.Resolve(expandUserHome(value))
	cleaned := filepath.Clean(resolved)
	if runtime.GOOS == "windows" {
		cleaned = strings.ToLower(cleaned)
	}
	cleaned = strings.ReplaceAll(cleaned, `\`, "/")
	cleaned = strings.TrimRight(cleaned, "/")
	if cleaned == "" {
		return "/"
	}
	return cleaned
}

func expandUserHome(value string) string {
	if value == "~" || strings.HasPrefix(value, "~/") || strings.HasPrefix(value, `~\`) {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, value[1:])
		}
	}
	return value
}

func sameOrNestedPath(left, right string) bool {
	lk, rk := pathKey(left), pathKey(right)
	return lk == rk || strings.HasPrefix(lk, rk+"/") || strings.HasPrefix(rk, lk+"/")
}

func stageRank(stage any) int {
	if s, ok := stage.(string); ok {
		if rank, exists := job.StageRanks[s]; exists {
			return rank
		}
	}
	return -1
}

func inspectDeployState(candidateRoot, destinationRoot string, jobData output.Object) output.Object {
	candidateExists := pathExists(candidateRoot)
	destinationExistsValue := pathExists(destinationRoot)
	backups := backupsFor(destinationRoot)
	backupExists := len(backups) > 0
	pureAddHistory := historyReferencesTask(jobData, destinationRoot, "deploy_replace_pure_add")
	deployNewHistory := historyReferencesTask(jobData, destinationRoot, "deploy_new")
	verifyOK := stageRank(mustGet(jobData, "stage")) >= job.StageRanks["verify"] &&
		mustGet(jobData, "verify_status") == "passed"

	var state string
	switch {
	case !candidateExists && destinationExistsValue && backupExists && (pureAddHistory || verifyOK):
		state = "promoted"
	case !candidateExists && destinationExistsValue && !backupExists && pureAddHistory && !deployNewHistory:
		state = "promoted_pure_add"
	case !candidateExists && destinationExistsValue && !backupExists && !pureAddHistory && verifyOK:
		state = "promoted_unrecorded"
	case candidateExists && !destinationExistsValue:
		state = "intact"
	default:
		state = "ambiguous"
	}
	backupValues := make([]any, 0, len(backups))
	for _, backup := range backups {
		backupValues = append(backupValues, backup)
	}
	return output.Obj(
		"state", state,
		"candidate_root", candidateRoot,
		"destination_root", destinationRoot,
		"candidate_exists", candidateExists,
		"destination_exists", destinationExistsValue,
		"backup_exists", backupExists,
		"backups", backupValues,
		"pure_add_history", pureAddHistory,
	)
}

func mustGet(obj output.Object, key string) any {
	v, _ := obj.Get(key)
	return v
}

var _ = strconv.Itoa
