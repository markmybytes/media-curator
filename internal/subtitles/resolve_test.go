package subtitles

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/markmybytes/media-curator/internal/fileops"
)

func TestResolveHappyRename(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	source := filepath.Join(staging, "Movie.cht.srt")
	_ = os.WriteFile(source, []byte("sub"), 0o666)
	result := ApplySubtitleRenames(staging, []any{
		map[string]any{"file": "Movie.cht.srt", "to": "Movie.zh-hant.srt"},
	}, false)
	if result.Planned != 1 || len(result.Errors) != 0 || len(result.Renamed) != 1 {
		t.Fatalf("result = %+v", result)
	}
	want := RenamedEntry{
		Source:      fileops.Resolve(source),
		Destination: fileops.Resolve(filepath.Join(staging, "Movie.zh-hant.srt")),
	}
	if !reflect.DeepEqual(result.Renamed[0], want) {
		t.Fatalf("renamed = %+v", result.Renamed[0])
	}
	if fileops.Exists(source) || !fileops.IsFile(want.Destination) {
		t.Fatal("rename files wrong")
	}
}

func TestResolveAllOrNothingErrors(t *testing.T) {
	// sibling collision
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	source := filepath.Join(staging, "a.srt")
	other := filepath.Join(staging, "b.srt")
	_ = os.WriteFile(source, []byte("a"), 0o666)
	_ = os.WriteFile(other, []byte("b"), 0o666)
	result := ApplySubtitleRenames(staging, []any{
		map[string]any{"file": "a.srt", "to": "B.SRT"},
	}, false)
	if len(result.Renamed) != 0 || len(result.Errors) == 0 || !fileops.Exists(source) {
		t.Fatalf("result = %+v", result)
	}
	data, _ := os.ReadFile(other)
	if string(data) != "b" {
		t.Fatal("other changed")
	}

	// duplicate batch target
	dir = t.TempDir()
	staging = filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	_ = os.WriteFile(filepath.Join(staging, "a.srt"), []byte("a"), 0o666)
	_ = os.WriteFile(filepath.Join(staging, "b.srt"), []byte("b"), 0o666)
	result = ApplySubtitleRenames(staging, []any{
		map[string]any{"file": "a.srt", "to": "x.srt"},
		map[string]any{"file": "b.srt", "to": "X.SRT"},
	}, false)
	if len(result.Renamed) != 0 || len(result.Errors) == 0 || fileops.Exists(filepath.Join(staging, "x.srt")) {
		t.Fatalf("result = %+v", result)
	}
}

func TestResolveEscapeAndDryRunAndLanguagePosition(t *testing.T) {
	for _, entry := range []map[string]any{
		{"file": "../x.srt", "to": "y.srt"},
		{"file": "a.srt", "to": "sub/y.srt"},
		{"file": "a.srt", "to": "sub\\y.srt"},
	} {
		dir := t.TempDir()
		staging := filepath.Join(dir, "staging")
		_ = os.MkdirAll(staging, 0o777)
		_ = os.WriteFile(filepath.Join(staging, "a.srt"), []byte("a"), 0o666)
		_ = os.WriteFile(filepath.Join(dir, "x.srt"), []byte("outside"), 0o666)
		result := ApplySubtitleRenames(staging, []any{entry}, false)
		if len(result.Renamed) != 0 || len(result.Errors) == 0 || !fileops.IsFile(filepath.Join(staging, "a.srt")) {
			t.Fatalf("entry %v result = %+v", entry, result)
		}
	}

	// dry run
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	source := filepath.Join(staging, "a.srt")
	_ = os.WriteFile(source, []byte("a"), 0o666)
	result := ApplySubtitleRenames(staging, []any{map[string]any{"file": "a.srt", "to": "b.srt"}}, true)
	if result.Planned != 1 || len(result.Errors) != 0 || len(result.Renamed) != 1 || result.Renamed[0].Destination != fileops.Resolve(filepath.Join(staging, "b.srt")) {
		t.Fatalf("dry result = %+v", result)
	}
	if !fileops.Exists(source) || fileops.Exists(filepath.Join(staging, "b.srt")) {
		t.Fatal("dry run wrote")
	}

	// accepts language rightmost before flags
	dir = t.TempDir()
	staging = filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	source = filepath.Join(staging, "Movie.chs.1080p.srt")
	_ = os.WriteFile(source, []byte("sub"), 0o666)
	result = ApplySubtitleRenames(staging, []any{map[string]any{"file": "Movie.chs.1080p.srt", "to": "Movie.1080p.zh-hans.forced.srt"}}, false)
	if len(result.Errors) != 0 || !fileops.IsFile(filepath.Join(staging, "Movie.1080p.zh-hans.forced.srt")) {
		t.Fatalf("result = %+v", result)
	}

	// rejects language not rightmost
	dir = t.TempDir()
	staging = filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	source = filepath.Join(staging, "Movie.chs.1080p.srt")
	_ = os.WriteFile(source, []byte("sub"), 0o666)
	result = ApplySubtitleRenames(staging, []any{map[string]any{"file": "Movie.chs.1080p.srt", "to": "Movie.zh-hans.1080p.srt"}}, false)
	if len(result.Renamed) != 0 || !reflect.DeepEqual(result.Errors, []string{"renames[0].language token must sit rightmost before flags: Movie.zh-hans.1080p.srt"}) {
		t.Fatalf("result = %+v", result)
	}
}

func TestResolveMissingRoot(t *testing.T) {
	dir := t.TempDir()
	absent := filepath.Join(dir, "absent")
	result := ApplySubtitleRenames(absent, []any{map[string]any{"file": "a.srt", "to": "b.srt"}}, false)
	if result.Planned != 1 || len(result.Renamed) != 0 || !reflect.DeepEqual(result.Errors, []string{"Staging root not found: " + absent}) {
		t.Fatalf("result = %+v", result)
	}
}
