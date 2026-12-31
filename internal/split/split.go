// Package split ports media_curator/features/split.py.
package split

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/media"
	"github.com/markmybytes/media-curator/internal/output"
)

const ITEMS_DIR = "_items"

// SplitPlanError is raised when a split plan is invalid.
type SplitPlanError struct{ Message string }

func (e *SplitPlanError) Error() string { return e.Message }

func planErr(format string, args ...any) error {
	return &SplitPlanError{Message: fmt.Sprintf(format, args...)}
}

// SplitItem is one planned item and the staged files assigned to it.
type SplitItem struct {
	Name  string   `json:"name"`
	Files []string `json:"files"`
}

// SplitPlan is an agent-written split plan.
type SplitPlan struct {
	Items []SplitItem `json:"items"`
}

// SplitItemResult is the outcome for one item of a split.
type SplitItemResult struct {
	Name         string
	Destination  string
	FilesMoved   []string
	FilesSkipped []string
}

// SplitResult is the outcome of a split.
type SplitResult struct {
	Items   []SplitItemResult
	Errors  []string
	Planned int
}

// SplitItemPayload is the JSON shape of one split item result.
type SplitItemPayload struct {
	Name         string   `json:"name"`
	Destination  string   `json:"destination"`
	FilesMoved   []string `json:"files_moved"`
	FilesSkipped []string `json:"files_skipped"`
}

// SplitPayload is the JSON shape of SplitResult.
type SplitPayload struct {
	Items   []SplitItemPayload `json:"items"`
	Errors  []string           `json:"errors"`
	Planned int                `json:"planned"`
}

// ToDict converts to a JSON-serializable payload.
func (r SplitResult) ToDict() SplitPayload {
	items := make([]SplitItemPayload, 0, len(r.Items))
	for _, item := range r.Items {
		moved := item.FilesMoved
		if moved == nil {
			moved = []string{}
		}
		skipped := item.FilesSkipped
		if skipped == nil {
			skipped = []string{}
		}
		items = append(items, SplitItemPayload{
			Name: item.Name, Destination: item.Destination,
			FilesMoved: moved, FilesSkipped: skipped,
		})
	}
	errs := r.Errors
	if errs == nil {
		errs = []string{}
	}
	return SplitPayload{Items: items, Errors: errs, Planned: r.Planned}
}

func getField(value any, key string) (any, bool) {
	switch v := value.(type) {
	case output.Object:
		return v.Get(key)
	case map[string]any:
		val, ok := v[key]
		return val, ok
	case SplitPlan:
		b, _ := output.Decode([]byte(mustJSONOfPlan(v)))
		obj, _ := b.(output.Object)
		return obj.Get(key)
	}
	return nil, false
}

func mustJSONOfPlan(plan SplitPlan) string {
	// Convert typed plan via output.Marshal to inspect like a dict.
	b, _ := output.Marshal(plan)
	return string(b)
}

func toGenericPlan(plan any) any {
	if sp, ok := plan.(SplitPlan); ok {
		return splitPlanToObject(sp)
	}
	if spp, ok := plan.(*SplitPlan); ok && spp != nil {
		return splitPlanToObject(*spp)
	}
	return plan
}

func splitPlanToObject(plan SplitPlan) output.Object {
	items := make([]any, 0, len(plan.Items))
	for _, item := range plan.Items {
		files := make([]any, 0, len(item.Files))
		for _, f := range item.Files {
			files = append(files, f)
		}
		items = append(items, output.Obj("name", item.Name, "files", files))
	}
	return output.Obj("items", items)
}

func isObject(value any) bool {
	switch value.(type) {
	case output.Object, map[string]any:
		return true
	}
	return false
}

func relativePath(value any, fieldName string) (string, error) {
	s, ok := value.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return "", planErr("%s must be a non-empty string", fieldName)
	}
	abs := strings.HasPrefix(s, "/") || strings.HasPrefix(s, "\\") || filepath.IsAbs(s)
	hasDotDot := false
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			hasDotDot = true
		}
	}
	if abs || hasDotDot || strings.Contains(s, "\\") || strings.ContainsRune(s, '\x00') ||
		(len(s) >= 2 && s[1] == ':') {
		return "", planErr("%s must be a safe relative path", fieldName)
	}
	return s, nil
}

func itemFromDict(value any, index int) (SplitItem, error) {
	if !isObject(value) {
		return SplitItem{}, planErr("items[%d] must be an object", index)
	}
	nameValue, _ := getField(value, "name")
	name, ok := nameValue.(string)
	if !ok || strings.TrimSpace(name) == "" {
		return SplitItem{}, planErr("items[%d].name must be a non-empty string", index)
	}
	if nameError := fileops.FolderNameError(name); nameError != "" {
		return SplitItem{}, planErr("items[%d].name: %s", index, nameError)
	}
	rawFiles, _ := getField(value, "files")
	var list []any
	switch items := rawFiles.(type) {
	case []any:
		list = items
	case []string:
		for _, s := range items {
			list = append(list, s)
		}
	default:
		return SplitItem{}, planErr("items[%d].files must be a non-empty array", index)
	}
	if len(list) == 0 {
		return SplitItem{}, planErr("items[%d].files must be a non-empty array", index)
	}
	files := make([]string, 0, len(list))
	for fileIndex, entry := range list {
		rel, err := relativePath(entry, fmt.Sprintf("items[%d].files[%d]", index, fileIndex))
		if err != nil {
			return SplitItem{}, err
		}
		files = append(files, rel)
	}
	return SplitItem{Name: name, Files: files}, nil
}

func planFromDict(value any) (SplitPlan, error) {
	if !isObject(value) {
		return SplitPlan{}, planErr("split plan must be an object")
	}
	rawItems, _ := getField(value, "items")
	var list []any
	switch items := rawItems.(type) {
	case []any:
		list = items
	case []SplitItem:
		for _, item := range items {
			files := make([]any, 0, len(item.Files))
			for _, f := range item.Files {
				files = append(files, f)
			}
			list = append(list, output.Obj("name", item.Name, "files", files))
		}
	default:
		return SplitPlan{}, planErr("items must be a non-empty array")
	}
	if len(list) == 0 {
		return SplitPlan{}, planErr("items must be a non-empty array")
	}
	items := make([]SplitItem, 0, len(list))
	for index, raw := range list {
		item, err := itemFromDict(raw, index)
		if err != nil {
			return SplitPlan{}, err
		}
		items = append(items, item)
	}
	return SplitPlan{Items: items}, nil
}

// LoadSplitPlan loads and structurally validates a split plan from JSON.
func LoadSplitPlan(path string) (SplitPlan, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return SplitPlan{}, planErr("cannot read split plan %s: %s", path, err.Error())
	}
	decoded, err := output.Decode(data)
	if err != nil {
		return SplitPlan{}, planErr("cannot read split plan %s: %s", path, err.Error())
	}
	return planFromDict(decoded)
}

func itemsEntry(root string) string {
	for _, entry := range fileops.ListDir(root) {
		if fileops.Casefold(filepath.Base(entry)) == fileops.Casefold(ITEMS_DIR) {
			return entry
		}
	}
	return ""
}

// SplitStaging moves planned files into <staging_root>/_items/<name>/.
func SplitStaging(stagingRoot string, plan any, dryRun, copyMode bool) SplitResult {
	result := SplitResult{}
	parsed, err := planFromDict(toGenericPlan(plan))
	if err != nil {
		result.Errors = append(result.Errors, err.Error())
		return result
	}
	items := parsed.Items
	planned := 0
	for _, item := range items {
		planned += len(item.Files)
	}
	result.Planned = planned

	root := stagingRoot
	if !fileops.IsDir(root) {
		result.Errors = append(result.Errors, fmt.Sprintf("Staging root not found: %s", root))
		return result
	}
	root = fileops.Resolve(root)

	var errors []string
	seenNames := map[string]string{}
	for _, item := range items {
		key := fileops.Casefold(item.Name)
		if _, ok := seenNames[key]; ok {
			errors = append(errors, fmt.Sprintf("Duplicate item name: %s", output.Repr(item.Name)))
		} else {
			seenNames[key] = item.Name
		}
	}
	assigned := map[string]string{}
	for _, item := range items {
		for _, rel := range item.Files {
			key := fileops.Casefold(rel)
			if previous, ok := assigned[key]; ok {
				errors = append(errors, fmt.Sprintf("Duplicate file in split plan: %s (%s and %s)", rel, previous, item.Name))
			} else {
				assigned[key] = item.Name
			}
		}
	}

	type entry struct {
		name string
		src  string
		dest string
		rel  string
	}
	var entries []entry
	for _, item := range items {
		name := item.Name
		itemDir := filepath.Join(root, ITEMS_DIR, name)
		hasVideo := false
		for _, rel := range item.Files {
			relPath := filepath.FromSlash(rel)
			if media.IsVideo(relPath) {
				hasVideo = true
			}
			src := filepath.Join(root, relPath)
			resolvedSrc := fileops.Resolve(src)
			if !fileops.IsRelativeTo(root, resolvedSrc) {
				errors = append(errors, fmt.Sprintf("Planned path escapes staging root: %s", rel))
				continue
			}
			if !fileops.Exists(resolvedSrc) {
				errors = append(errors, fmt.Sprintf("Planned file not found: %s", rel))
				continue
			}
			if !fileops.IsFile(resolvedSrc) {
				errors = append(errors, fmt.Sprintf("Planned path is not a file: %s", rel))
				continue
			}
			entries = append(entries, entry{name: name, src: src, dest: filepath.Join(itemDir, relPath), rel: rel})
		}
		if !hasVideo {
			errors = append(errors, fmt.Sprintf("Item has no video file: %s", name))
		}
	}

	seenDestinations := map[string]string{}
	for _, ent := range entries {
		key := fileops.Casefold(filepath.ToSlash(ent.dest))
		if previous, ok := seenDestinations[key]; ok {
			errors = append(errors, fmt.Sprintf("Destination collision: %s and %s", previous, ent.dest))
		} else {
			seenDestinations[key] = ent.dest
		}
	}

	if entryPath := itemsEntry(root); entryPath != "" {
		name := filepath.Base(entryPath)
		if name != ITEMS_DIR || fileops.IsSymlink(entryPath) || !fileops.IsDir(entryPath) {
			errors = append(errors, fmt.Sprintf("Staging namespace collision: %s", entryPath))
		} else {
			recognized := false
			for _, ent := range entries {
				if fileops.Exists(ent.dest) || fileops.IsSymlink(ent.dest) || fileops.ExistingDestination(ent.dest) != "" {
					recognized = true
					break
				}
			}
			if !recognized {
				errors = append(errors, fmt.Sprintf("Staging namespace collision: %s", entryPath))
			}
		}
	}

	type moveEntry struct {
		name string
		src  string
		dest string
	}
	var toMove []moveEntry
	skipped := map[string][]string{}
	for _, item := range items {
		if _, ok := skipped[item.Name]; !ok {
			skipped[item.Name] = []string{}
		}
	}
	for _, ent := range entries {
		existing := fileops.ExistingDestination(ent.dest)
		if existing != "" {
			if fileops.IsDir(existing) {
				errors = append(errors, fmt.Sprintf("Destination is a directory: %s", existing))
			} else {
				srcInfo, srcErr := os.Stat(ent.src)
				dstInfo, dstErr := os.Stat(existing)
				if srcErr == nil && dstErr == nil && srcInfo.Size() == dstInfo.Size() {
					skipped[ent.name] = append(skipped[ent.name], ent.dest)
				} else if srcErr == nil && dstErr == nil {
					errors = append(errors, fmt.Sprintf(
						"Destination exists with different size: %s (source %d, destination %d)",
						existing, srcInfo.Size(), dstInfo.Size()))
				}
			}
			continue
		}
		parent := filepath.Dir(ent.dest)
		for parent != root && !fileops.Exists(parent) {
			parent = filepath.Dir(parent)
		}
		if !fileops.IsDir(parent) {
			errors = append(errors, fmt.Sprintf("Destination parent is not a directory: %s", parent))
			continue
		}
		toMove = append(toMove, moveEntry{name: ent.name, src: ent.src, dest: ent.dest})
	}

	if len(errors) > 0 {
		result.Errors = append(result.Errors, errors...)
		return result
	}

	resultByName := map[string]*SplitItemResult{}
	for _, item := range items {
		itemResult := SplitItemResult{
			Name:         item.Name,
			Destination:  filepath.Join(root, ITEMS_DIR, item.Name),
			FilesMoved:   []string{},
			FilesSkipped: skipped[item.Name],
		}
		result.Items = append(result.Items, itemResult)
	}
	for i := range result.Items {
		resultByName[result.Items[i].Name] = &result.Items[i]
	}

	mode := "move"
	if copyMode {
		mode = "copy"
	}
	fileOps, _ := fileops.NewFileOps(dryRun, mode, func(string) {})
	for _, mv := range toMove {
		if err := fileOps.MoveFile(mv.src, mv.dest); err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("Failed to transfer %s -> %s: %s", mv.src, mv.dest, err.Error()))
			continue
		}
		item := resultByName[mv.name]
		item.FilesMoved = append(item.FilesMoved, mv.dest)
	}
	return result
}
