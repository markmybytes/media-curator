package diff

import (
	"os"
	"path/filepath"
	"testing"
)

func makeTree(t *testing.T, root string, files map[string]int) string {
	t.Helper()
	for rel, size := range files {
		target := filepath.Join(root, rel)
		_ = os.MkdirAll(filepath.Dir(target), 0o777)
		_ = os.WriteFile(target, make([]byte, size), 0o666)
	}
	return root
}

func entry(result Result, path string) *DiffEntry {
	for i := range result.Files {
		if result.Files[i].Path == path {
			return &result.Files[i]
		}
	}
	return nil
}

func TestDiffIdenticalTrees(t *testing.T) {
	dir := t.TempDir()
	files := map[string]int{
		"Show S01E01.mkv": 100, "Show S01E01.srt": 10, "Show S01E01.nfo": 5,
		"poster.jpg": 20, "notes.txt": 3,
	}
	a := makeTree(t, filepath.Join(dir, "a"), files)
	b := makeTree(t, filepath.Join(dir, "b"), files)
	result := DiffTrees(a, b)
	if result.Verdict != "duplicate" {
		t.Fatalf("verdict = %s", result.Verdict)
	}
	roles := map[string]string{
		"Show S01E01.mkv": "video", "Show S01E01.srt": "subtitle",
		"Show S01E01.nfo": "nfo", "poster.jpg": "artwork", "notes.txt": "other",
	}
	for path, role := range roles {
		e := entry(result, path)
		if e == nil || e.Role != role {
			t.Fatalf("%s role = %+v", path, e)
		}
	}
	if e := entry(result, "Show S01E01.mkv"); e == nil || e.Status != "same" {
		t.Fatalf("status = %+v", e)
	}
	if result.Summary.Same != 5 || result.Summary.Diff != 0 || result.Summary.OnlyA != 0 || result.Summary.OnlyB != 0 {
		t.Fatalf("summary = %+v", result.Summary)
	}
}

func TestDiffVerdicts(t *testing.T) {
	dir := t.TempDir()
	a := makeTree(t, filepath.Join(dir, "a"), map[string]int{"Show S01E01.mkv": 100})
	b := makeTree(t, filepath.Join(dir, "b"), map[string]int{"Show S01E01.mkv": 200})
	result := DiffTrees(a, b)
	if result.Verdict != "different_release" {
		t.Fatalf("verdict = %s", result.Verdict)
	}
	e := entry(result, "Show S01E01.mkv")
	if e.ASize == nil || *e.ASize != 100 || e.BSize == nil || *e.BSize != 200 || e.Status != "diff" {
		t.Fatalf("entry = %+v", e)
	}

	a2 := makeTree(t, filepath.Join(dir, "a2"), map[string]int{"Show S01E01.mkv": 100, "Show S01E02.mkv": 100})
	b2 := makeTree(t, filepath.Join(dir, "b2"), map[string]int{"Show S01E01.mkv": 100})
	if DiffTrees(a2, b2).Verdict != "superset" || DiffTrees(b2, a2).Verdict != "subset" {
		t.Fatal("superset/subset wrong")
	}

	a3 := makeTree(t, filepath.Join(dir, "a3"), map[string]int{"Show S01E01.mkv": 100})
	b3 := makeTree(t, filepath.Join(dir, "b3"), map[string]int{"Show S02E01.mkv": 100})
	result = DiffTrees(a3, b3)
	if result.Verdict != "incomparable" {
		t.Fatalf("verdict = %s", result.Verdict)
	}
	if e := entry(result, "Show S01E01.mkv"); e.Status != "only_a" || e.BSize != nil {
		t.Fatalf("entry = %+v", e)
	}
	if e := entry(result, "Show S02E01.mkv"); e.Status != "only_b" || e.ASize != nil {
		t.Fatalf("entry = %+v", e)
	}
}

func TestDiffNonVideoExtrasAndNested(t *testing.T) {
	dir := t.TempDir()
	a := makeTree(t, filepath.Join(dir, "a"), map[string]int{"Show S01E01.mkv": 100, "Show S01E01.nfo": 5})
	b := makeTree(t, filepath.Join(dir, "b"), map[string]int{"Show S01E01.mkv": 100})
	result := DiffTrees(a, b)
	if result.Verdict != "duplicate" || entry(result, "Show S01E01.nfo").Status != "only_a" {
		t.Fatalf("result = %+v", result)
	}

	a2 := makeTree(t, filepath.Join(dir, "a2"), map[string]int{"Season 1/Show S01E01.mkv": 10})
	b2 := makeTree(t, filepath.Join(dir, "b2"), map[string]int{"Season 1/Show S01E01.mkv": 10})
	result = DiffTrees(a2, b2)
	if result.Verdict != "duplicate" || entry(result, "Season 1/Show S01E01.mkv").Status != "same" {
		t.Fatalf("nested result = %+v", result)
	}
}
