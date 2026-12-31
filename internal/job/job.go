// Package job ports media_curator/job.py: the canonical job.json record, its
// validation, atomic saves, stage ladder, history and host guard.
package job

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/markmybytes/media-curator/internal/output"
)

// State is the ordered job record (Python dict insertion order preserved).
type State = output.Object

// Field is one mutation passed to Update; reuse output.Field.
type Field = output.Field

// RequiredKeys and OptionalKeys mirror job.py exactly.
var (
	RequiredKeys = []string{
		"job_id",
		"stage",
		"runtime_root",
		"staging_root",
		"library_root",
		"notion_page_id",
		"qbit_hash",
	}
	OptionalKeys = []string{
		"qbit_name",
		"source_path",
		"tmdb_id",
		"media_type",
		"folder_name",
		"episode_map_path",
		"organize_output_root",
		"candidate_root",
		"destination_root",
		"target_root",
		"verify_status",
		"nfo_status",
		"subtitle_status",
		"blockers",
		"history",
		"last_host",
		"last_op_ts",
	}
	timestampKeys = []string{"created_at", "updated_at"}
	aliases       = [][2]string{{"media_root", "runtime_root"}, {"source", "source_path"}}
)

const (
	HistoryLimit    = 50
	HostFreshWindow = 30 * time.Minute
)

// StageRanks is the monotonic stage ladder.
var StageRanks = map[string]int{
	"download": 0,
	"stage":    1,
	"organize": 2,
	"verify":   3,
	"done":     4,
}

var (
	nowFunc      = func() time.Time { return time.Now().UTC() }
	hostnameFunc = os.Hostname
)

func timestamp() string {
	t := nowFunc().UTC()
	micro := t.Nanosecond() / 1000
	base := t.Format("2006-01-02T15:04:05")
	if micro != 0 {
		base += fmt.Sprintf(".%06d", micro)
	}
	return base + "+00:00"
}

// JobsDir is the directory holding flat <job_id>.json job files.
func JobsDir(runtimeRoot string) string {
	return filepath.Join(runtimeRoot, ".media-curator", "jobs")
}

// JobPath is the flat job file path for jobID under runtimeRoot.
func JobPath(runtimeRoot, jobID string) string {
	return filepath.Join(JobsDir(runtimeRoot), jobID+".json")
}

// StagingDir is the derived default staging folder for jobID.
func StagingDir(runtimeRoot, jobID string) string {
	return filepath.Join(runtimeRoot, ".media-curator", "staging", jobID)
}

func migrate(data State) State {
	for _, pair := range aliases {
		oldKey, newKey := pair[0], pair[1]
		if v, ok := data.Pop(oldKey); ok {
			data.SetDefault(newKey, v)
		}
	}
	return data
}

func isTruthy(v any) bool {
	if v == nil {
		return false
	}
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t != ""
	case int:
		return t != 0
	case int64:
		return t != 0
	case float64:
		return t != 0
	case []any:
		return len(t) > 0
	case []output.Object:
		return len(t) > 0
	case []string:
		return len(t) > 0
	case output.Object:
		return len(t) > 0
	default:
		return true
	}
}

func normalize(data State) (State, error) {
	migrate(data)
	missing := make([]string, 0)
	for _, key := range RequiredKeys {
		v, ok := data.Get(key)
		if !ok || !isTruthy(v) {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		return data, fmt.Errorf("Job missing required keys: %s", strings.Join(missing, ", "))
	}
	allowed := make(map[string]bool, len(RequiredKeys)+len(OptionalKeys)+len(timestampKeys))
	for _, k := range RequiredKeys {
		allowed[k] = true
	}
	for _, k := range OptionalKeys {
		allowed[k] = true
	}
	for _, k := range timestampKeys {
		allowed[k] = true
	}
	var unknown []string
	for _, f := range data {
		if !allowed[f.Key] {
			unknown = append(unknown, f.Key)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return data, fmt.Errorf("Job has unknown keys: %s", strings.Join(unknown, ", "))
	}
	stageValue, _ := data.Get("stage")
	stage, ok := stageValue.(string)
	if !ok {
		return data, fmt.Errorf("Unknown job stage: %s", output.Repr(stageValue))
	}
	if _, ok := StageRanks[stage]; !ok {
		return data, fmt.Errorf("Unknown job stage: %s", output.Repr(stageValue))
	}
	now := timestamp()
	if _, ok := data.Get("created_at"); !ok {
		data.Set("created_at", now)
	}
	if _, ok := data.Get("updated_at"); !ok {
		createdAt, _ := data.Get("created_at")
		data.Set("updated_at", createdAt)
	}
	return data, nil
}

func readRaw(path string) (State, error) {
	bytes, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	value, err := output.Decode(bytes)
	if err != nil {
		return nil, fmt.Errorf("Invalid job JSON in %s: %v", path, err)
	}
	obj, ok := value.(output.Object)
	if !ok {
		return nil, fmt.Errorf("Job file must contain a JSON object: %s", path)
	}
	return obj, nil
}

// Load reads and validates job state from path.
func Load(path string) (State, error) {
	data, err := readRaw(path)
	if err != nil {
		return nil, err
	}
	return normalize(data)
}

// Save writes job state atomically: temp file in the same directory, fsync, rename.
func Save(path string, data State) error {
	target, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return err
	}
	payload, err := normalize(data.Clone())
	if err != nil {
		return err
	}
	encoded, err := output.Marshal(payload)
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(target)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	for attempt := 0; ; attempt++ {
		renameErr := os.Rename(tmpName, target)
		if renameErr == nil {
			cleanup = false
			return nil
		}
		if !errors.Is(renameErr, fs.ErrPermission) || attempt == 4 {
			return renameErr
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Update applies fields to the job at path and returns the merged state.
// Only "stage" and optional mutable keys are accepted; stages never regress.
func Update(path string, fields ...Field) (State, error) {
	var unknown []string
	for _, f := range fields {
		if f.Key == "stage" {
			continue
		}
		if !contains(OptionalKeys, f.Key) {
			unknown = append(unknown, f.Key)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, fmt.Errorf("Cannot update job keys: %s", strings.Join(unknown, ", "))
	}
	data, err := Load(path)
	if err != nil {
		return nil, err
	}
	for _, f := range fields {
		if f.Key == "stage" {
			stage, ok := f.Value.(string)
			if !ok {
				return nil, fmt.Errorf("Unknown job stage: %s", output.Repr(f.Value))
			}
			current, _ := data.Get("stage")
			currentStage, _ := current.(string)
			if err := requireForwardStage(currentStage, stage); err != nil {
				return nil, err
			}
		}
	}
	for _, f := range fields {
		data.Set(f.Key, f.Value)
	}
	data.Set("updated_at", timestamp())
	if err := Save(path, data); err != nil {
		return nil, err
	}
	return data, nil
}

func requireForwardStage(current, target string) error {
	targetRank, ok := StageRanks[target]
	if !ok {
		return fmt.Errorf("Unknown job stage: %s", output.Repr(target))
	}
	if targetRank < StageRanks[current] {
		return fmt.Errorf("Job stage may not regress: %s -> %s", current, target)
	}
	return nil
}

// AppendHistory appends one history entry, keeping the newest HistoryLimit.
func AppendHistory(path, task, detail, outcome string) error {
	data, err := Load(path)
	if err != nil {
		return err
	}
	var history []any
	if raw, ok := data.Get("history"); ok {
		switch t := raw.(type) {
		case []any:
			history = append(history, t...)
		case []output.Object:
			for _, item := range t {
				history = append(history, item)
			}
		}
	}
	history = append(history, output.Obj(
		"task", task,
		"detail", detail,
		"outcome", outcome,
		"ts", timestamp(),
	))
	if len(history) > HistoryLimit {
		history = history[len(history)-HistoryLimit:]
	}
	data.Set("history", history)
	return Save(path, data)
}

// StampHost records the current host and operation timestamp on the job.
func StampHost(path string) (State, error) {
	host, err := hostnameFunc()
	if err != nil {
		return nil, err
	}
	return Update(path, Field{Key: "last_host", Value: host}, Field{Key: "last_op_ts", Value: timestamp()})
}

// GuardHost refuses when another host mutated the job within HostFreshWindow.
func GuardHost(path string) (State, error) {
	data, err := Load(path)
	if err != nil {
		return nil, err
	}
	lastHostValue, _ := data.Get("last_host")
	lastHost, ok := lastHostValue.(string)
	current, _ := hostnameFunc()
	if !ok || lastHost == "" || lastHost == current {
		return data, nil
	}
	lastOpValue, _ := data.Get("last_op_ts")
	lastOpTS, ok := lastOpValue.(string)
	if !ok {
		return data, nil
	}
	parsed, ok := parseISOTime(lastOpTS)
	if !ok {
		return data, nil
	}
	if nowFunc().Sub(parsed) <= HostFreshWindow {
		return nil, fmt.Errorf(
			"Job %s was last mutated by host %s at %s; this host is %s and the mutation is within 30 minutes — refusing to proceed",
			path, lastHost, lastOpTS, current,
		)
	}
	return data, nil
}

func parseISOTime(value string) (time.Time, bool) {
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999Z0700",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999",
	}
	for _, layout := range layouts {
		t, err := time.Parse(layout, value)
		if err == nil {
			if t.Location() == time.Local && !strings.Contains(value, "Z") && !hasOffset(value) {
				t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
			}
			return t, true
		}
	}
	return time.Time{}, false
}

func hasOffset(value string) bool {
	if len(value) < 6 {
		return false
	}
	tail := value[len(value)-6:]
	return (tail[0] == '+' || tail[0] == '-') && tail[3] == ':'
}

// SetStage advances the job to stage; never moves backwards.
func SetStage(path, stage string) (State, error) {
	data, err := Load(path)
	if err != nil {
		return nil, err
	}
	rank, ok := StageRanks[stage]
	if !ok {
		return nil, fmt.Errorf("Unknown job stage: %s", output.Repr(stage))
	}
	current, _ := data.Get("stage")
	currentStage, _ := current.(string)
	if rank <= StageRanks[currentStage] {
		return data, nil
	}
	return Update(path, Field{Key: "stage", Value: stage})
}

// EnsureRoot resolves value and refuses when the job is bound elsewhere.
func EnsureRoot(state State, key, value string) (string, error) {
	supplied, err := resolvedRoot(key, value)
	if err != nil {
		return "", err
	}
	bound, _ := state.Get(key)
	if boundString, ok := bound.(string); !ok || boundString != supplied {
		return "", fmt.Errorf("Job %s %s does not match supplied %s", key, output.Repr(bound), output.Repr(supplied))
	}
	return supplied, nil
}

// DeterministicID is the stable job id derived from a qBittorrent info hash.
func DeterministicID(qbitHash string) string {
	runes := []rune(qbitHash)
	if len(runes) > 12 {
		runes = runes[:12]
	}
	return string(runes)
}

// JobIDFor builds a job id from a hash, plus -suffix when given.
func JobIDFor(qbitHash, suffix string) string {
	base := DeterministicID(qbitHash)
	if suffix != "" {
		return base + "-" + suffix
	}
	return base
}

func resolvedRoot(name, value string) (string, error) {
	raw := strings.TrimSpace(value)
	if raw == "" || raw == "." {
		return "", fmt.Errorf("%s must not be empty", name)
	}
	resolved, err := resolvePath(value)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(resolved) && !strings.HasPrefix(resolved, "/") {
		return "", fmt.Errorf("%s must be an absolute path: %s", name, value)
	}
	return resolved, nil
}

func resolvePath(value string) (string, error) {
	expanded, err := expandUser(value)
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return "", err
	}
	if _, statErr := os.Lstat(abs); statErr == nil {
		if evaluated, evalErr := filepath.EvalSymlinks(abs); evalErr == nil {
			return evaluated, nil
		}
	}
	return abs, nil
}

func expandUser(value string) (string, error) {
	if value == "~" || strings.HasPrefix(value, "~/") || strings.HasPrefix(value, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, value[1:]), nil
	}
	return value, nil
}

func absolutePathString(name, value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("%s must be an absolute path string", name)
	}
	if !isAbsolutePathString(value) {
		return "", fmt.Errorf("%s must be an absolute path string: %s", name, value)
	}
	return value, nil
}

func isAbsolutePathString(value string) bool {
	if filepath.IsAbs(value) || strings.HasPrefix(value, "/") {
		return true
	}
	// Windows drive or UNC on non-Windows hosts.
	if len(value) >= 3 && ((value[0] >= 'A' && value[0] <= 'Z') || (value[0] >= 'a' && value[0] <= 'z')) && value[1] == ':' && (value[2] == '\\' || value[2] == '/') {
		return true
	}
	return strings.HasPrefix(value, `\\`) || strings.HasPrefix(value, "//")
}

// BindOptions mirrors the keyword arguments of job.merge/job.bind.
type BindOptions struct {
	NotionPageID string
	QbitHash     string
	RuntimeRoot  string
	StagingRoot  string
	LibraryRoot  string
	QbitName     *string
	SourcePath   *string
	TmdbID       *int64
	JobID        *string
}

// Merge merges binding fields into the job at path without writing it.
func Merge(path string, opts BindOptions) (State, error) {
	var data State
	if _, err := os.Stat(path); err == nil {
		existing, readErr := readRaw(path)
		if readErr != nil {
			return nil, readErr
		}
		data = migrate(existing)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	} else {
		data = State{}
	}
	type binding struct {
		key   string
		value string
	}
	for _, b := range []binding{{"notion_page_id", opts.NotionPageID}, {"qbit_hash", opts.QbitHash}} {
		existing, ok := data.Get(b.key)
		if ok && isTruthy(existing) {
			existingString, isString := existing.(string)
			if !isString || existingString != b.value {
				return nil, fmt.Errorf("Job %s is already bound to %s %s, not %s",
					path, b.key, output.Repr(existing), output.Repr(b.value))
			}
		}
	}
	runtimeRoot, err := resolvedRoot("runtime_root", opts.RuntimeRoot)
	if err != nil {
		return nil, err
	}
	stagingRoot, err := resolvedRoot("staging_root", opts.StagingRoot)
	if err != nil {
		return nil, err
	}
	libraryRoot, err := resolvedRoot("library_root", opts.LibraryRoot)
	if err != nil {
		return nil, err
	}
	type optionalField struct {
		key   string
		value any
		set   bool
	}
	var optional []optionalField
	if opts.QbitName != nil {
		optional = append(optional, optionalField{"qbit_name", *opts.QbitName, true})
	}
	if opts.TmdbID != nil {
		optional = append(optional, optionalField{"tmdb_id", *opts.TmdbID, true})
	}
	if opts.SourcePath != nil {
		validated, err := absolutePathString("source_path", *opts.SourcePath)
		if err != nil {
			return nil, err
		}
		optional = append(optional, optionalField{"source_path", validated, true})
	}
	existingID, _ := data.Get("job_id")
	var jobID string
	if s, ok := existingID.(string); ok && s != "" {
		jobID = s
	} else if opts.JobID != nil && *opts.JobID != "" {
		jobID = *opts.JobID
	} else {
		jobID = DeterministicID(opts.QbitHash)
	}
	stageValue, _ := data.Get("stage")
	var stage any = "download"
	if isTruthy(stageValue) {
		stage = stageValue
	}
	data.Set("job_id", jobID)
	data.Set("stage", stage)
	data.Set("notion_page_id", opts.NotionPageID)
	data.Set("qbit_hash", opts.QbitHash)
	data.Set("runtime_root", runtimeRoot)
	data.Set("staging_root", stagingRoot)
	data.Set("library_root", libraryRoot)
	for _, f := range optional {
		if f.set {
			data.Set(f.key, f.value)
		}
	}
	now := timestamp()
	data.SetDefault("created_at", now)
	data.Set("updated_at", now)
	return data, nil
}

// Bind binds a job to its sources and roots, saves and returns it.
func Bind(path string, opts BindOptions) (State, error) {
	data, err := Merge(path, opts)
	if err != nil {
		return nil, err
	}
	if err := Save(path, data); err != nil {
		return nil, err
	}
	return data, nil
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
