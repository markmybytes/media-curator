package library

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/markmybytes/media-curator/internal/fileops"
)

func writePlan(t *testing.T, dir string, value any) string {
	t.Helper()
	path := filepath.Join(dir, "split-plan.json")
	data, _ := json.Marshal(value)
	_ = os.WriteFile(path, data, 0o666)
	return path
}

func genericMapOf(t *testing.T, v any) map[string]any {
	t.Helper()
	data, _ := json.Marshal(v)
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out
}

func TestLoadSplitPlan(t *testing.T) {
	dir := t.TempDir()
	planPath := writePlan(t, dir, map[string]any{
		"items": []any{map[string]any{"name": "Item Folder", "files": []any{"MovieA/MovieA.mkv", "MovieA/Sub.srt"}}},
	})
	plan, err := LoadSplitPlan(planPath)
	if err != nil {
		t.Fatal(err)
	}
	got := genericMapOf(t, plan)
	want := map[string]any{"items": []any{map[string]any{"name": "Item Folder", "files": []any{"MovieA/MovieA.mkv", "MovieA/Sub.srt"}}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("plan = %v", got)
	}

	if _, err := LoadSplitPlan(filepath.Join(dir, "absent.json")); err == nil || !strings.Contains(err.Error(), "cannot read split plan") {
		t.Fatalf("missing err = %v", err)
	}
	bad := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(bad, []byte("{not json"), 0o666)
	if _, err := LoadSplitPlan(bad); err == nil || !strings.Contains(err.Error(), "cannot read split plan") {
		t.Fatalf("bad err = %v", err)
	}
}

func TestLoadSplitPlanInvalidStructure(t *testing.T) {
	values := []any{
		[]any{},
		map[string]any{},
		map[string]any{"items": []any{}},
		map[string]any{"items": "x"},
		map[string]any{"items": []any{"x"}},
		map[string]any{"items": []any{map[string]any{"files": []any{"a.mkv"}}}},
		map[string]any{"items": []any{map[string]any{"name": "", "files": []any{"a.mkv"}}}},
		map[string]any{"items": []any{map[string]any{"name": "   ", "files": []any{"a.mkv"}}}},
		map[string]any{"items": []any{map[string]any{"name": 5, "files": []any{"a.mkv"}}}},
		map[string]any{"items": []any{map[string]any{"name": "Item"}}},
		map[string]any{"items": []any{map[string]any{"name": "Item", "files": []any{}}}},
		map[string]any{"items": []any{map[string]any{"name": "Item", "files": "a.mkv"}}},
		map[string]any{"items": []any{map[string]any{"name": "Item", "files": []any{5}}}},
		map[string]any{"items": []any{map[string]any{"name": "Item", "files": []any{""}}}},
		map[string]any{"items": []any{map[string]any{"name": "..", "files": []any{"a.mkv"}}}},
		map[string]any{"items": []any{map[string]any{"name": ".", "files": []any{"a.mkv"}}}},
		map[string]any{"items": []any{map[string]any{"name": "A/B", "files": []any{"a.mkv"}}}},
		map[string]any{"items": []any{map[string]any{"name": "A\\B", "files": []any{"a.mkv"}}}},
		map[string]any{"items": []any{map[string]any{"name": "CON", "files": []any{"a.mkv"}}}},
		map[string]any{"items": []any{map[string]any{"name": "Item.", "files": []any{"a.mkv"}}}},
		map[string]any{"items": []any{map[string]any{"name": "Item?", "files": []any{"a.mkv"}}}},
	}
	for i, value := range values {
		dir := t.TempDir()
		if _, err := LoadSplitPlan(writePlan(t, dir, value)); err == nil {
			t.Errorf("case %d accepted invalid plan %v", i, value)
		}
	}
}

func TestLoadSplitPlanUnsafePaths(t *testing.T) {
	for _, filePath := range []string{"/abs/a.mkv", "\\abs\\a.mkv", "C:/abs/a.mkv", "../a.mkv", "a/../b.mkv", "a\\b.mkv", "a\x00b.mkv"} {
		dir := t.TempDir()
		plan := map[string]any{"items": []any{map[string]any{"name": "Item", "files": []any{filePath}}}}
		_, err := LoadSplitPlan(writePlan(t, dir, plan))
		if err == nil || !strings.Contains(err.Error(), "safe relative path") {
			t.Errorf("path %q err = %v", filePath, err)
		}
	}
}

func TestSplitStagingMovesFiles(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(filepath.Join(staging, "MovieA", "Subs"), 0o777)
	movieA := filepath.Join(staging, "MovieA", "MovieA.mkv")
	_ = os.WriteFile(movieA, []byte("movie-a"), 0o666)
	subA := filepath.Join(staging, "MovieA", "Subs", "MovieA.srt")
	_ = os.WriteFile(subA, []byte("sub-a"), 0o666)
	_ = os.MkdirAll(filepath.Join(staging, "MovieB"), 0o777)
	movieB := filepath.Join(staging, "MovieB", "MovieB.mkv")
	_ = os.WriteFile(movieB, []byte("movie-b"), 0o666)
	stray := filepath.Join(staging, "readme.txt")
	_ = os.WriteFile(stray, []byte("untouched"), 0o666)
	plan := map[string]any{"items": []any{
		map[string]any{"name": "Movie A (2020)", "files": []any{"MovieA/MovieA.mkv", "MovieA/Subs/MovieA.srt"}},
		map[string]any{"name": "Movie B (2021)", "files": []any{"MovieB/MovieB.mkv"}},
	}}
	result := SplitStaging(staging, plan, false, false)
	if len(result.Errors) != 0 {
		t.Fatalf("errors = %v", result.Errors)
	}
	if result.Planned != 3 || len(result.Items) != 2 {
		t.Fatalf("result = %+v", result)
	}
	aDest := filepath.Join(staging, "_items", "Movie A (2020)")
	bDest := filepath.Join(staging, "_items", "Movie B (2021)")
	if result.Items[0].Destination != aDest {
		t.Fatalf("dest = %s", result.Items[0].Destination)
	}
	wantA := []string{
		filepath.Join(aDest, "MovieA", "MovieA.mkv"),
		filepath.Join(aDest, "MovieA", "Subs", "MovieA.srt"),
	}
	if !reflect.DeepEqual(result.Items[0].FilesMoved, wantA) {
		t.Fatalf("moved A = %v", result.Items[0].FilesMoved)
	}
	if !reflect.DeepEqual(result.Items[1].FilesMoved, []string{filepath.Join(bDest, "MovieB", "MovieB.mkv")}) {
		t.Fatalf("moved B = %v", result.Items[1].FilesMoved)
	}
	for _, gone := range []string{movieA, subA, movieB} {
		if fileops.Exists(gone) {
			t.Fatalf("%s still exists", gone)
		}
	}
	data, _ := os.ReadFile(stray)
	if string(data) != "untouched" {
		t.Fatal("stray changed")
	}
}

func TestSplitStagingErrors(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	video := filepath.Join(staging, "MovieA.mkv")
	_ = os.WriteFile(video, []byte("movie-a"), 0o666)
	plan := map[string]any{"items": []any{
		map[string]any{"name": "Movie A", "files": []any{"MovieA.mkv"}},
		map[string]any{"name": "Movie B", "files": []any{"Missing/MovieB.mkv"}},
	}}
	result := SplitStaging(staging, plan, false, false)
	if len(result.Errors) != 1 || result.Errors[0] != "Planned file not found: Missing/MovieB.mkv" {
		t.Fatalf("errors = %v", result.Errors)
	}
	if len(result.Items) != 0 || result.Planned != 2 || !fileops.Exists(video) || fileops.Exists(filepath.Join(staging, "_items")) {
		t.Fatalf("result = %+v", result)
	}

	// duplicate file
	dir = t.TempDir()
	staging = filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	_ = os.WriteFile(filepath.Join(staging, "Movie.mkv"), []byte("movie"), 0o666)
	result = SplitStaging(staging, map[string]any{"items": []any{
		map[string]any{"name": "One", "files": []any{"Movie.mkv"}},
		map[string]any{"name": "Two", "files": []any{"Movie.mkv"}},
	}}, false, false)
	if !strings.Contains(strings.Join(result.Errors, "\n"), "Duplicate file in split plan") || fileops.Exists(filepath.Join(staging, "_items")) {
		t.Fatalf("dup file result = %+v", result)
	}

	// duplicate item name
	dir = t.TempDir()
	staging = filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	_ = os.WriteFile(filepath.Join(staging, "A.mkv"), []byte("a"), 0o666)
	_ = os.WriteFile(filepath.Join(staging, "B.mkv"), []byte("b"), 0o666)
	result = SplitStaging(staging, map[string]any{"items": []any{
		map[string]any{"name": "Same", "files": []any{"A.mkv"}},
		map[string]any{"name": "same", "files": []any{"B.mkv"}},
	}}, false, false)
	if !strings.Contains(strings.Join(result.Errors, "\n"), "Duplicate item name") {
		t.Fatalf("dup name result = %+v", result)
	}

	// item without video
	dir = t.TempDir()
	staging = filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	_ = os.WriteFile(filepath.Join(staging, "Only.srt"), []byte("sub"), 0o666)
	result = SplitStaging(staging, map[string]any{"items": []any{
		map[string]any{"name": "Subs Only", "files": []any{"Only.srt"}},
	}}, false, false)
	if len(result.Errors) != 1 || result.Errors[0] != "Item has no video file: Subs Only" {
		t.Fatalf("no video result = %+v", result)
	}

	// escape path outside
	dir = t.TempDir()
	staging = filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	outside := filepath.Join(dir, "outside.mkv")
	_ = os.WriteFile(outside, []byte("outside"), 0o666)
	result = SplitStaging(staging, map[string]any{"items": []any{
		map[string]any{"name": "Escape", "files": []any{"../outside.mkv"}},
	}}, false, false)
	if len(result.Errors) == 0 || !fileops.Exists(outside) {
		t.Fatalf("escape result = %+v", result)
	}
}

func TestSplitStagingNamespaceCollisions(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	video := filepath.Join(staging, "Movie.mkv")
	_ = os.WriteFile(video, []byte("movie"), 0o666)
	_ = os.WriteFile(filepath.Join(staging, "_items"), []byte("blocker"), 0o666)
	result := SplitStaging(staging, map[string]any{"items": []any{
		map[string]any{"name": "Movie", "files": []any{"Movie.mkv"}},
	}}, false, false)
	if !strings.Contains(strings.Join(result.Errors, "\n"), "Staging namespace collision") || !fileops.Exists(video) {
		t.Fatalf("result = %+v", result)
	}

	dir = t.TempDir()
	staging = filepath.Join(dir, "staging")
	_ = os.MkdirAll(filepath.Join(staging, "_items"), 0o777)
	_ = os.WriteFile(filepath.Join(staging, "Movie.mkv"), []byte("movie"), 0o666)
	_ = os.WriteFile(filepath.Join(staging, "_items", "other.txt"), []byte("other"), 0o666)
	result = SplitStaging(staging, map[string]any{"items": []any{
		map[string]any{"name": "Movie", "files": []any{"Movie.mkv"}},
	}}, false, false)
	if !strings.Contains(strings.Join(result.Errors, "\n"), "Staging namespace collision") {
		t.Fatalf("result = %+v", result)
	}
}

func TestSplitStagingExistingDestinations(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	video := filepath.Join(staging, "Movie.mkv")
	_ = os.WriteFile(video, []byte("movie"), 0o666)
	existing := filepath.Join(staging, "_items", "Movie", "Movie.mkv")
	_ = os.MkdirAll(filepath.Dir(existing), 0o777)
	_ = os.WriteFile(existing, []byte("MOVIE"), 0o666)
	result := SplitStaging(staging, map[string]any{"items": []any{
		map[string]any{"name": "Movie", "files": []any{"Movie.mkv"}},
	}}, false, false)
	if len(result.Errors) != 0 || len(result.Items) != 1 || len(result.Items[0].FilesMoved) != 0 {
		t.Fatalf("result = %+v", result)
	}
	if !reflect.DeepEqual(result.Items[0].FilesSkipped, []string{existing}) {
		t.Fatalf("skipped = %v", result.Items[0].FilesSkipped)
	}

	// different size aborts all
	dir = t.TempDir()
	staging = filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	_ = os.WriteFile(filepath.Join(staging, "A.mkv"), []byte("a"), 0o666)
	_ = os.WriteFile(filepath.Join(staging, "B.mkv"), []byte("b"), 0o666)
	existingA := filepath.Join(staging, "_items", "A", "A.mkv")
	_ = os.MkdirAll(filepath.Dir(existingA), 0o777)
	_ = os.WriteFile(existingA, []byte("diff-size"), 0o666)
	result = SplitStaging(staging, map[string]any{"items": []any{
		map[string]any{"name": "A", "files": []any{"A.mkv"}},
		map[string]any{"name": "B", "files": []any{"B.mkv"}},
	}}, false, false)
	if !strings.Contains(strings.Join(result.Errors, "\n"), "Destination exists with different size") || len(result.Items) != 0 {
		t.Fatalf("result = %+v", result)
	}
	if fileops.Exists(filepath.Join(staging, "_items", "B")) {
		t.Fatal("B moved on abort")
	}
}

func TestSplitStagingDryRunAndCopy(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	video := filepath.Join(staging, "Movie.mkv")
	_ = os.WriteFile(video, []byte("movie"), 0o666)
	plan := map[string]any{"items": []any{map[string]any{"name": "Movie", "files": []any{"Movie.mkv"}}}}
	result := SplitStaging(staging, plan, true, false)
	dest := filepath.Join(staging, "_items", "Movie", "Movie.mkv")
	if len(result.Errors) != 0 || len(result.Items) != 1 || !reflect.DeepEqual(result.Items[0].FilesMoved, []string{dest}) {
		t.Fatalf("dry result = %+v", result)
	}
	if fileops.Exists(filepath.Join(staging, "_items")) {
		t.Fatal("dry run moved")
	}
	result = SplitStaging(staging, plan, false, true)
	if len(result.Errors) != 0 || !fileops.Exists(dest) || !fileops.Exists(video) {
		t.Fatalf("copy result = %+v", result)
	}
}

func TestSplitStagingInvalidAndMissing(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	result := SplitStaging(staging, map[string]any{"items": []any{}}, false, false)
	if len(result.Errors) != 1 || result.Errors[0] != "items must be a non-empty array" || result.Planned != 0 {
		t.Fatalf("result = %+v", result)
	}
	plan := map[string]any{"items": []any{map[string]any{"name": "Movie", "files": []any{"Movie.mkv"}}}}
	absent := filepath.Join(dir, "absent")
	result = SplitStaging(absent, plan, false, false)
	if len(result.Errors) != 1 || result.Errors[0] != "Staging root not found: "+absent || result.Planned != 1 {
		t.Fatalf("result = %+v", result)
	}
}

func TestSplitToDict(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	_ = os.WriteFile(filepath.Join(staging, "Movie.mkv"), []byte("movie"), 0o666)
	plan := map[string]any{"items": []any{map[string]any{"name": "Movie", "files": []any{"Movie.mkv"}}}}
	result := SplitStaging(staging, plan, true, false)
	payload := genericMapOf(t, result.ToDict())
	root := fileops.Resolve(staging)
	want := map[string]any{
		"planned": float64(1),
		"errors":  []any{},
		"items": []any{map[string]any{
			"name":          "Movie",
			"destination":   filepath.Join(root, "_items", "Movie"),
			"files_moved":   []any{filepath.Join(root, "_items", "Movie", "Movie.mkv")},
			"files_skipped": []any{},
		}},
	}
	if !reflect.DeepEqual(payload, want) {
		t.Fatalf("payload = %v", payload)
	}
}
