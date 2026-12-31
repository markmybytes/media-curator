package job

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/markmybytes/media-curator/internal/output"
)

func fixedNow(t *testing.T, when time.Time) {
	t.Helper()
	original := nowFunc
	nowFunc = func() time.Time { return when }
	t.Cleanup(func() { nowFunc = original })
}

func fixedHost(t *testing.T, host string) {
	t.Helper()
	original := hostnameFunc
	hostnameFunc = func() (string, error) { return host, nil }
	t.Cleanup(func() { hostnameFunc = original })
}

func testState(overrides ...output.Field) State {
	state := output.Obj(
		"job_id", "frieren-s01",
		"stage", "download",
		"runtime_root", "/media/anime",
		"staging_root", "/media/staging",
		"library_root", "/media/library",
		"notion_page_id", "page-1",
		"qbit_hash", "abc123",
	)
	for _, f := range overrides {
		state.Set(f.Key, f.Value)
	}
	return state
}

func testBindOptions(t *testing.T, overrides func(*BindOptions)) BindOptions {
	t.Helper()
	tmp := t.TempDir()
	opts := BindOptions{
		NotionPageID: "page-1",
		QbitHash:     "abc123",
		RuntimeRoot:  filepath.Join(tmp, "job"),
		StagingRoot:  filepath.Join(tmp, "staging"),
		LibraryRoot:  filepath.Join(tmp, "library"),
	}
	if overrides != nil {
		overrides(&opts)
	}
	return opts
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	if err := Save(path, testState(output.Field{Key: "qbit_name", Value: "hello zip"})); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if v, _ := loaded.Get("job_id"); v != "frieren-s01" {
		t.Errorf("job_id = %v", v)
	}
	if v, _ := loaded.Get("qbit_name"); v != "hello zip" {
		t.Errorf("qbit_name = %v", v)
	}
}

func TestSaveAddsTimestampsAndKeepsExisting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	fixedNow(t, time.Date(2026, 12, 31, 10, 0, 0, 123456000, time.UTC))
	if err := Save(path, testState()); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	created, _ := loaded.Get("created_at")
	updated, _ := loaded.Get("updated_at")
	if created != "2026-12-31T10:00:00.123456+00:00" {
		t.Errorf("created_at = %v", created)
	}
	if !strings.HasSuffix(created.(string), "+00:00") || updated != created {
		t.Errorf("timestamps not UTC/equal: %v %v", created, updated)
	}

	existingPath := filepath.Join(dir, "existing.json")
	if err := Save(existingPath, testState(output.Field{Key: "created_at", Value: "2020-01-01T00:00:00+00:00"})); err != nil {
		t.Fatal(err)
	}
	existing, err := Load(existingPath)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := existing.Get("created_at"); v != "2020-01-01T00:00:00+00:00" {
		t.Errorf("created_at = %v", v)
	}
	if v, _ := existing.Get("updated_at"); v != "2020-01-01T00:00:00+00:00" {
		t.Errorf("updated_at = %v", v)
	}
}

func TestSaveLeavesNoTempFilesAndValidJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	if err := Save(path, testState()); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "job.json" {
		t.Fatalf("entries = %v", entries)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if !strings.HasSuffix(string(raw), "}\n") {
		t.Errorf("expected trailing newline, got %q", raw)
	}
}

func TestLoadErrors(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(filepath.Join(dir, "absent.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing file err = %v", err)
	}
	invalid := filepath.Join(dir, "invalid.json")
	if err := os.WriteFile(invalid, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(invalid); err == nil || !strings.Contains(err.Error(), "Invalid job JSON") {
		t.Errorf("invalid JSON err = %v", err)
	}
	nonObject := filepath.Join(dir, "array.json")
	if err := os.WriteFile(nonObject, []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(nonObject); err == nil || !strings.Contains(err.Error(), "must contain a JSON object") {
		t.Errorf("non-object err = %v", err)
	}
	for _, key := range RequiredKeys {
		state := testState()
		state.Pop(key)
		if _, err := normalize(state.Clone()); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("missing %s err = %v", key, err)
		}
	}
	for _, key := range []string{"notes", "qbit_host_path", "cli_source_path"} {
		state := testState(output.Field{Key: key, Value: "hello"})
		if _, err := normalize(state); err == nil || !strings.Contains(err.Error(), "unknown keys: "+key) {
			t.Errorf("unknown %s err = %v", key, err)
		}
	}
	if _, err := normalize(testState(output.Field{Key: "stage", Value: "bogus"})); err == nil || !strings.Contains(err.Error(), "Unknown job stage") {
		t.Errorf("unknown stage err = %v", err)
	}
}

func TestLoadMigratesLegacyKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	legacy := output.Obj(
		"job_id", "frieren-s01",
		"stage", "download",
		"staging_root", "/media/staging",
		"library_root", "/media/library",
		"notion_page_id", "page-1",
		"qbit_hash", "abc123",
		"media_root", "/media/legacy",
		"source", "/downloads/release",
	)
	raw, _ := output.Marshal(legacy)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := loaded.Get("runtime_root"); v != "/media/legacy" {
		t.Errorf("runtime_root = %v", v)
	}
	if v, _ := loaded.Get("source_path"); v != "/downloads/release" {
		t.Errorf("source_path = %v", v)
	}
	if _, ok := loaded.Get("media_root"); ok {
		t.Error("media_root still present")
	}
	if _, ok := loaded.Get("source"); ok {
		t.Error("source still present")
	}
}

func TestUpdate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	if err := Save(path, testState(output.Field{Key: "created_at", Value: "2020-01-01T00:00:00+00:00"})); err != nil {
		t.Fatal(err)
	}
	fixedNow(t, time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC))
	updated, err := Update(path, Field{Key: "stage", Value: "stage"}, Field{Key: "candidate_root", Value: "/tmp/candidate"})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if v, _ := updated.Get("stage"); v != "stage" {
		t.Errorf("stage = %v", v)
	}
	if v, _ := updated.Get("candidate_root"); v != "/tmp/candidate" {
		t.Errorf("candidate_root = %v", v)
	}
	if v, _ := updated.Get("created_at"); v != "2020-01-01T00:00:00+00:00" {
		t.Errorf("created_at = %v", v)
	}
	if v, _ := updated.Get("updated_at"); v == "2020-01-01T00:00:00+00:00" {
		t.Errorf("updated_at did not change")
	}
	reloaded, _ := Load(path)
	if v, _ := reloaded.Get("stage"); v != "stage" {
		t.Errorf("reloaded stage = %v", v)
	}

	clearPath := filepath.Join(dir, "clear.json")
	if err := Save(clearPath, testState(output.Field{Key: "verify_status", Value: "passed"})); err != nil {
		t.Fatal(err)
	}
	cleared, err := Update(clearPath, Field{Key: "verify_status", Value: nil})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := cleared.Get("verify_status"); v != nil {
		t.Errorf("verify_status = %v", v)
	}
}

func TestUpdateRejectsBeforeWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	if err := Save(path, testState()); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	for _, root := range []string{"runtime_root", "staging_root", "library_root"} {
		if _, err := Update(path, Field{Key: root, Value: "/elsewhere"}); err == nil || !strings.Contains(err.Error(), root) {
			t.Errorf("root %s err = %v", root, err)
		}
		if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
			t.Errorf("file changed after rejecting %s", root)
		}
	}
	if _, err := Update(path, Field{Key: "notes", Value: "hello"}); err == nil || !strings.Contains(err.Error(), "Cannot update job keys: notes") {
		t.Errorf("unknown key err = %v", err)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Error("file changed after rejecting unknown key")
	}
	regressPath := filepath.Join(dir, "regress.json")
	if err := Save(regressPath, testState(output.Field{Key: "stage", Value: "verify"})); err != nil {
		t.Fatal(err)
	}
	if _, err := Update(regressPath, Field{Key: "stage", Value: "organize"}); err == nil || !strings.Contains(err.Error(), "may not regress") {
		t.Errorf("regression err = %v", err)
	}
	if _, err := Update(path, Field{Key: "stage", Value: "bogus"}); err == nil || !strings.Contains(err.Error(), "Unknown job stage") {
		t.Errorf("unknown stage err = %v", err)
	}
}

func TestSetStage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	if err := Save(path, testState()); err != nil {
		t.Fatal(err)
	}
	state, err := SetStage(path, "stage")
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := state.Get("stage"); v != "stage" {
		t.Errorf("stage = %v", v)
	}
	if v, _ := mustLoad(t, path).Get("stage"); v != "stage" {
		t.Errorf("stored stage = %v", v)
	}

	for _, stage := range []string{"download", "verify"} {
		verifyPath := filepath.Join(dir, "verify-"+stage+".json")
		if err := Save(verifyPath, testState(output.Field{Key: "stage", Value: "verify"})); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(verifyPath)
		state, err := SetStage(verifyPath, stage)
		if err != nil {
			t.Fatal(err)
		}
		if v, _ := state.Get("stage"); v != "verify" {
			t.Errorf("stage moved backwards: %v", v)
		}
		if after, _ := os.ReadFile(verifyPath); !bytes.Equal(before, after) {
			t.Errorf("file changed on no-op set_stage %s", stage)
		}
	}
	if _, err := SetStage(path, "bogus"); err == nil || !strings.Contains(err.Error(), "Unknown job stage") {
		t.Errorf("unknown stage err = %v", err)
	}
}

func mustLoad(t *testing.T, path string) State {
	t.Helper()
	state, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return state
}

func TestEnsureRootAndDeterministicID(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "staging")
	expected, err := filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	state := testState(output.Field{Key: "staging_root", Value: root})
	got, err := EnsureRoot(state, "staging_root", root)
	if err != nil || got != expected {
		t.Fatalf("EnsureRoot = (%q, %v), want %q", got, err, expected)
	}
	other := filepath.Join(dir, "other")
	if _, err := EnsureRoot(testState(output.Field{Key: "staging_root", Value: filepath.Join(dir, "bound")}), "staging_root", other); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Errorf("mismatch err = %v", err)
	}
	if got := DeterministicID("0123456789abcdef"); got != "0123456789ab" {
		t.Errorf("DeterministicID = %q", got)
	}
}

func TestBindCreatesAndPreserves(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	opts := testBindOptions(t, nil)
	state, err := Bind(path, opts)
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	if v, _ := state.Get("job_id"); v != DeterministicID("abc123") {
		t.Errorf("job_id = %v", v)
	}
	if v, _ := state.Get("stage"); v != "download" {
		t.Errorf("stage = %v", v)
	}
	for key, raw := range map[string]string{"runtime_root": opts.RuntimeRoot, "staging_root": opts.StagingRoot, "library_root": opts.LibraryRoot} {
		expected, _ := filepath.Abs(raw)
		if v, _ := state.Get(key); v != expected {
			t.Errorf("%s = %v want %q", key, v, expected)
		}
	}
	loaded := mustLoad(t, path)
	if len(loaded) != len(state) {
		t.Errorf("loaded differs from returned state")
	}
	if err := Save(path, testState(output.Field{Key: "job_id", Value: "keep-me"}, output.Field{Key: "stage", Value: "verify"})); err != nil {
		t.Fatal(err)
	}
	state, err = Bind(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := state.Get("job_id"); v != "keep-me" {
		t.Errorf("job_id overwritten: %v", v)
	}
	if v, _ := state.Get("stage"); v != "verify" {
		t.Errorf("stage overwritten: %v", v)
	}
}

func TestBindSetsDownloadWhenStageMissing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	partial := output.Obj("job_id", "keep-me", "runtime_root", dir)
	raw, _ := output.Marshal(partial)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	state, err := Bind(path, testBindOptions(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := state.Get("job_id"); v != "keep-me" {
		t.Errorf("job_id = %v", v)
	}
	if v, _ := state.Get("stage"); v != "download" {
		t.Errorf("stage = %v", v)
	}
}

func TestBindOptionalAndOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	if err := Save(path, testState(output.Field{Key: "qbit_name", Value: "kept"})); err != nil {
		t.Fatal(err)
	}
	state, err := Bind(path, testBindOptions(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := state.Get("qbit_name"); v != "kept" {
		t.Errorf("qbit_name = %v", v)
	}
	if _, ok := state.Get("tmdb_id"); ok {
		t.Error("tmdb_id written when not given")
	}
	release := "Release"
	tmdb := int64(123)
	source := filepath.Join(dir, "absent", "release")
	state, err = Bind(path, testBindOptions(t, func(o *BindOptions) {
		o.QbitName = &release
		o.TmdbID = &tmdb
		o.SourcePath = &source
	}))
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := state.Get("qbit_name"); v != release {
		t.Errorf("qbit_name = %v", v)
	}
	if v, _ := state.Get("tmdb_id"); v != int64(123) {
		t.Errorf("tmdb_id = %v", v)
	}
	if v, _ := state.Get("source_path"); v != source {
		t.Errorf("source_path = %v", v)
	}
}

func TestBindRejectsRelativeSourceAndInvalidRoots(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	relative := "relative/path"
	if _, err := Bind(path, testBindOptions(t, func(o *BindOptions) { o.SourcePath = &relative })); err == nil || !strings.Contains(err.Error(), "source_path must be an absolute path string") {
		t.Errorf("relative source err = %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Error("job file created on rejected bind")
	}
	for _, root := range []string{"runtime_root", "staging_root", "library_root"} {
		for _, value := range []string{"", "."} {
			opts := testBindOptions(t, nil)
			switch root {
			case "runtime_root":
				opts.RuntimeRoot = value
			case "staging_root":
				opts.StagingRoot = value
			case "library_root":
				opts.LibraryRoot = value
			}
			if _, err := Bind(filepath.Join(dir, root+"-"+value+".json"), opts); err == nil || !strings.Contains(err.Error(), root+" must not be empty") {
				t.Errorf("%s=%q err = %v", root, value, err)
			}
		}
	}
	existing := filepath.Join(dir, "existing.json")
	if err := Save(existing, testState()); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(existing)
	opts := testBindOptions(t, nil)
	opts.LibraryRoot = ""
	if _, err := Bind(existing, opts); err == nil {
		t.Error("expected empty library_root error")
	}
	if after, _ := os.ReadFile(existing); !bytes.Equal(before, after) {
		t.Error("existing job modified on rejected bind")
	}
}

func TestBindJobIDAndRebindRefusal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	fixedID := "fixed-id"
	state, err := Bind(path, testBindOptions(t, func(o *BindOptions) { o.JobID = &fixedID }))
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := state.Get("job_id"); v != "fixed-id" {
		t.Errorf("job_id = %v", v)
	}

	rebind := filepath.Join(dir, "rebind.json")
	if err := Save(rebind, testState(output.Field{Key: "notion_page_id", Value: "page-1"}, output.Field{Key: "qbit_hash", Value: "abc123"})); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(rebind)
	if _, err := Bind(rebind, testBindOptions(t, func(o *BindOptions) { o.NotionPageID = "page-2" })); err == nil || !strings.Contains(err.Error(), "notion_page_id") {
		t.Errorf("notion rebind err = %v", err)
	}
	if _, err := Bind(rebind, testBindOptions(t, func(o *BindOptions) { o.QbitHash = "other" })); err == nil || !strings.Contains(err.Error(), "qbit_hash") {
		t.Errorf("hash rebind err = %v", err)
	}
	if after, _ := os.ReadFile(rebind); !bytes.Equal(before, after) {
		t.Error("job modified on rejected rebind")
	}
	if _, err := Bind(rebind, testBindOptions(t, nil)); err != nil {
		t.Errorf("same-id rebind rejected: %v", err)
	}
}

func TestMergeDoesNotWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	state, err := Merge(path, testBindOptions(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := state.Get("stage"); v != "download" {
		t.Errorf("stage = %v", v)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Error("Merge wrote the job file")
	}
}

func TestAppendHistoryAndStampHost(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	if err := Save(path, testState()); err != nil {
		t.Fatal(err)
	}
	fixedNow(t, time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC))
	if err := AppendHistory(path, "stage", "copied 2 files", "ok"); err != nil {
		t.Fatal(err)
	}
	loaded := mustLoad(t, path)
	historyValue, _ := loaded.Get("history")
	history := historyValue.([]any)
	if len(history) != 1 {
		t.Fatalf("history len = %d", len(history))
	}
	entry := history[0].(output.Object)
	if v, _ := entry.Get("task"); v != "stage" {
		t.Errorf("task = %v", v)
	}
	if v, _ := entry.Get("detail"); v != "copied 2 files" {
		t.Errorf("detail = %v", v)
	}
	if v, _ := entry.Get("outcome"); v != "ok" {
		t.Errorf("outcome = %v", v)
	}
	if v, _ := entry.Get("ts"); !strings.HasSuffix(v.(string), "+00:00") {
		t.Errorf("ts = %v", v)
	}

	capPath := filepath.Join(dir, "cap.json")
	if err := Save(capPath, testState()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 55; i++ {
		if err := AppendHistory(capPath, "t", "d-"+itoa(i), "ok"); err != nil {
			t.Fatal(err)
		}
	}
	capped := mustLoad(t, capPath)
	historyValue, _ = capped.Get("history")
	hist := historyValue.([]any)
	if len(hist) != 50 {
		t.Fatalf("history len = %d", len(hist))
	}
	if first := hist[0].(output.Object); first[1].Value != "d-5" {
		t.Errorf("first detail = %v", first[1].Value)
	}
	if last := hist[49].(output.Object); last[1].Value != "d-54" {
		t.Errorf("last detail = %v", last[1].Value)
	}

	preservePath := filepath.Join(dir, "preserve.json")
	oldHistory := []any{output.Obj("task", "old", "detail", "x", "outcome", "ok", "ts", "t")}
	if err := Save(preservePath, testState(output.Field{Key: "history", Value: oldHistory})); err != nil {
		t.Fatal(err)
	}
	if err := AppendHistory(preservePath, "new", "y", "fail"); err != nil {
		t.Fatal(err)
	}
	tasks := []any{}
	preserveLoaded := mustLoad(t, preservePath)
	preserveHistory, _ := preserveLoaded.Get("history")
	for _, item := range preserveHistory.([]any) {
		tasks = append(tasks, item.(output.Object)[0].Value)
	}
	if len(tasks) != 2 || tasks[0] != "old" || tasks[1] != "new" {
		t.Errorf("tasks = %v", tasks)
	}

	hostPath := filepath.Join(dir, "host.json")
	if err := Save(hostPath, testState()); err != nil {
		t.Fatal(err)
	}
	fixedHost(t, "box-7")
	state, err := StampHost(hostPath)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := state.Get("last_host"); v != "box-7" {
		t.Errorf("last_host = %v", v)
	}
	if v, _ := state.Get("last_op_ts"); !strings.HasSuffix(v.(string), "+00:00") {
		t.Errorf("last_op_ts = %v", v)
	}
	reloaded := mustLoad(t, hostPath)
	if v, _ := reloaded.Get("last_host"); v != "box-7" {
		t.Errorf("stored last_host = %v", v)
	}
}

func itoa(i int) string { return strconv.Itoa(i) }

func TestLoadAcceptsHistoryHostKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	state := testState(
		output.Field{Key: "history", Value: []any{output.Obj("task", "t", "detail", "d", "outcome", "ok", "ts", "2019-01-01T00:00:00+00:00")}},
		output.Field{Key: "last_host", Value: "worker-1"},
		output.Field{Key: "last_op_ts", Value: "2020-01-01T00:00:00+00:00"},
	)
	raw, _ := output.Marshal(state)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	loaded := mustLoad(t, path)
	historyValue, _ := loaded.Get("history")
	hist := historyValue.([]any)
	if hist[0].(output.Object)[0].Value != "t" {
		t.Errorf("history = %v", hist)
	}
	if v, _ := loaded.Get("last_host"); v != "worker-1" {
		t.Errorf("last_host = %v", v)
	}
	if v, _ := loaded.Get("last_op_ts"); v != "2020-01-01T00:00:00+00:00" {
		t.Errorf("last_op_ts = %v", v)
	}
}

func TestFlatJobPathHelpers(t *testing.T) {
	dir := t.TempDir()
	if got, want := JobsDir(dir), filepath.Join(dir, ".media-curator", "jobs"); got != want {
		t.Errorf("JobsDir = %q want %q", got, want)
	}
	if got, want := JobPath(dir, "abc123"), filepath.Join(dir, ".media-curator", "jobs", "abc123.json"); got != want {
		t.Errorf("JobPath = %q want %q", got, want)
	}
	if got, want := StagingDir(dir, "abc123"), filepath.Join(dir, ".media-curator", "staging", "abc123"); got != want {
		t.Errorf("StagingDir = %q want %q", got, want)
	}
}

func TestHostGuard(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	if err := Save(path, testState(
		output.Field{Key: "last_host", Value: "box-a"},
		output.Field{Key: "last_op_ts", Value: "2026-12-30T10:00:00+00:00"},
	)); err != nil {
		t.Fatal(err)
	}
	fixedHost(t, "box-a")
	fixedNow(t, time.Date(2026, 12, 30, 10, 5, 0, 0, time.UTC))
	if state, err := GuardHost(path); err != nil {
		t.Errorf("same host rejected: %v", err)
	} else if v, _ := state.Get("last_host"); v != "box-a" {
		t.Errorf("last_host = %v", v)
	}

	fixedHost(t, "box-b")
	fixedNow(t, time.Date(2026, 12, 30, 10, 10, 0, 0, time.UTC))
	_, err := GuardHost(path)
	if err == nil {
		t.Fatal("other host within window accepted")
	}
	if !strings.Contains(err.Error(), "box-a") || !strings.Contains(err.Error(), "box-b") || !strings.Contains(err.Error(), "2026-12-30T10:00:00+00:00") {
		t.Errorf("guard message = %v", err)
	}

	fixedNow(t, time.Date(2026, 12, 30, 10, 31, 0, 0, time.UTC))
	if state, err := GuardHost(path); err != nil {
		t.Errorf("after window rejected: %v", err)
	} else if v, _ := state.Get("last_host"); v != "box-a" {
		t.Errorf("last_host = %v", v)
	}

	missing := filepath.Join(dir, "missing.json")
	if err := Save(missing, testState()); err != nil {
		t.Fatal(err)
	}
	if state, err := GuardHost(missing); err != nil {
		t.Errorf("missing host fields rejected: %v", err)
	} else if v, _ := state.Get("job_id"); v != "frieren-s01" {
		t.Errorf("job_id = %v", v)
	}
}

func TestBindGoldenContractShape(t *testing.T) {
	goldenPath := filepath.Join("testdata", "task_bind_dry_run.json")
	goldenBytes, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatal(err)
	}
	golden, err := output.Decode(goldenBytes)
	if err != nil {
		t.Fatalf("golden decode: %v", err)
	}
	goldenObj := golden.(output.Object)

	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	library := filepath.Join(dir, "library")
	if err := os.MkdirAll(library, 0o777); err != nil {
		t.Fatal(err)
	}
	qbitName := "Release"
	tmdb := int64(123)
	source := filepath.Join(dir, "downloads", "Release")
	state, err := Merge(path, BindOptions{
		NotionPageID: "page-1",
		QbitHash:     "abc123",
		RuntimeRoot:  filepath.Join(dir, "jobroot"),
		StagingRoot:  filepath.Join(dir, "staging"),
		LibraryRoot:  library,
		QbitName:     &qbitName,
		TmdbID:       &tmdb,
		SourcePath:   &source,
		JobID:        ptr("abc123-s01"),
	})
	if err != nil {
		t.Fatal(err)
	}
	payload := state.Clone()
	payload.Set("job_path", path)
	payload.Set("dry_run", true)
	payload.Set("errors", []any{})
	normalized := normalizeContract(payload, dir)
	if len(normalized) != len(goldenObj) {
		t.Fatalf("key count %d != golden %d", len(normalized), len(goldenObj))
	}
	for i, f := range goldenObj {
		if normalized[i].Key != f.Key {
			t.Errorf("key %d = %q, golden %q", i, normalized[i].Key, f.Key)
		}
		if !valuesEqual(normalized[i].Value, f.Value) {
			t.Errorf("field %s = %#v, golden %#v", f.Key, normalized[i].Value, f.Value)
		}
	}
}

func ptr(s string) *string { return &s }

func valuesEqual(a, b any) bool {
	ab, _ := output.Marshal(a)
	bb, _ := output.Marshal(b)
	return bytes.Equal(ab, bb)
}

func normalizeContract(payload output.Object, tmpRoot string) output.Object {
	out := payload.Clone()
	var walk func(any) any
	walk = func(v any) any {
		switch t := v.(type) {
		case output.Object:
			res := output.Object{}
			for _, f := range t {
				res = append(res, output.Field{Key: f.Key, Value: walk(f.Value)})
			}
			return res
		case []any:
			res := make([]any, len(t))
			for i, item := range t {
				res[i] = walk(item)
			}
			return res
		case string:
			if t == "2026-12-31T10:00:00.123456+00:00" || isTimestamp(t) {
				return "<TS>"
			}
			for _, root := range []string{tmpRoot, evalRoot(tmpRoot)} {
				if root == "" {
					continue
				}
				if rel, err := filepath.Rel(root, t); err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
					return "<PATH>" + filepath.ToSlash("/"+rel)
				}
				if strings.EqualFold(t, root) {
					return "<PATH>"
				}
			}
			return t
		default:
			return v
		}
	}
	for i := range out {
		out[i].Value = walk(out[i].Value)
	}
	// template placeholder paths in the golden use <PATH> with / separators
	for i := range out {
		if s, ok := out[i].Value.(string); ok && strings.Contains(s, "<PATH>") {
			out[i].Value = s
		}
	}
	return out
}

func evalRoot(root string) string {
	if evaluated, err := filepath.EvalSymlinks(root); err == nil {
		return evaluated
	}
	return ""
}

func isTimestamp(value string) bool {
	_, err := time.Parse(time.RFC3339Nano, value)
	return err == nil
}
