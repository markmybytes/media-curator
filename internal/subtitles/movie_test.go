package subtitles

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/markmybytes/media-curator/internal/fileops"
)

func makeMovieLibrary(t *testing.T, dir string, videoNames ...string) (string, string) {
	t.Helper()
	libraryRoot := filepath.Join(dir, "library")
	movieDir := filepath.Join(libraryRoot, "Movie (2026)")
	_ = os.MkdirAll(movieDir, 0o777)
	for _, name := range videoNames {
		write(t, filepath.Join(movieDir, name), "media")
	}
	return libraryRoot, movieDir
}

func TestMovieSubtitlesErrors(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	subtitle := filepath.Join(staging, "Movie.eng.srt")
	write(t, subtitle, "sub")
	result := PlaceMovieSubtitles(staging, filepath.Join(dir, "library"), "../escape", false)
	if !reflect.DeepEqual(result.Errors, []string{"Invalid movie folder name: '../escape'"}) || len(result.Placed) != 0 {
		t.Fatalf("result = %+v", result)
	}

	missing := filepath.Join(dir, "library", "Movie (2026)")
	result = PlaceMovieSubtitles(filepath.Join(dir, "staging"), filepath.Join(dir, "library"), "Movie (2026)", false)
	if !reflect.DeepEqual(result.Errors, []string{"Missing movie folder: " + missing}) {
		t.Fatalf("missing result = %+v", result)
	}

	libraryRoot, movieDir := makeMovieLibrary(t, dir, "Movie.mkv", "Sample.mp4")
	result = PlaceMovieSubtitles(filepath.Join(dir, "staging"), libraryRoot, "Movie (2026)", false)
	if !reflect.DeepEqual(result.Errors, []string{"Expected exactly one video, 2 videos found"}) {
		t.Fatalf("multi result = %+v", result)
	}

	dir2 := t.TempDir()
	libraryRoot, movieDir = makeMovieLibrary(t, dir2)
	write(t, filepath.Join(movieDir, "notes.txt"), "x")
	result = PlaceMovieSubtitles(filepath.Join(dir2, "staging"), libraryRoot, "Movie (2026)", false)
	if !reflect.DeepEqual(result.Errors, []string{"Expected exactly one video, no main video found"}) {
		t.Fatalf("missing video result = %+v", result)
	}
}

func TestMovieSubtitlesPairsAndUnpaired(t *testing.T) {
	dir := t.TempDir()
	libraryRoot, movieDir := makeMovieLibrary(t, dir, "Movie.2026.mkv")
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(filepath.Join(staging, "subs"), 0o777)
	_ = os.MkdirAll(filepath.Join(staging, "release"), 0o777)
	traditional := filepath.Join(staging, "subs", "Movie.2026.CHT.srt")
	english := filepath.Join(staging, "release", "Movie.2026.eng.srt")
	write(t, traditional, "trad")
	write(t, english, "eng")
	result := PlaceMovieSubtitles(staging, libraryRoot, "Movie (2026)", false)
	if len(result.Errors) != 0 || len(result.Unpaired) != 0 || len(result.Placed) != 2 {
		t.Fatalf("result = %+v", result)
	}
	want := []fileops.Pair{
		{Source: traditional, Destination: filepath.Join(movieDir, "Movie.2026.zh-hant.srt")},
		{Source: english, Destination: filepath.Join(movieDir, "Movie.2026.en.srt")},
	}
	if !reflect.DeepEqual(result.Placed, want) {
		t.Fatalf("placed = %+v", result.Placed)
	}
	if fileops.Exists(traditional) || fileops.Exists(english) {
		t.Fatal("sources kept")
	}

	// unpaired
	dir = t.TempDir()
	libraryRoot, _ = makeMovieLibrary(t, dir, "Movie.2026.mkv")
	staging = filepath.Join(dir, "staging")
	_ = os.MkdirAll(filepath.Join(staging, "subs"), 0o777)
	unpaired := filepath.Join(staging, "subs", "Other.srt")
	write(t, unpaired, "sub")
	result = PlaceMovieSubtitles(staging, libraryRoot, "Movie (2026)", false)
	if len(result.Errors) != 0 || len(result.Placed) != 0 || !reflect.DeepEqual(result.Unpaired, []string{unpaired}) {
		t.Fatalf("result = %+v", result)
	}
}

func TestMovieSubtitlesConflictAndSkips(t *testing.T) {
	dir := t.TempDir()
	libraryRoot, movieDir := makeMovieLibrary(t, dir, "Movie.mkv")
	existing := filepath.Join(movieDir, "Movie.en.srt")
	write(t, existing, "old")
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	subtitle := filepath.Join(staging, "Movie.eng.srt")
	write(t, subtitle, "new")
	result := PlaceMovieSubtitles(staging, libraryRoot, "Movie (2026)", false)
	if len(result.Placed) != 0 || !reflect.DeepEqual(result.Errors, []string{"Subtitle destination conflict: " + existing}) {
		t.Fatalf("result = %+v", result)
	}

	// subs copy wins
	dir = t.TempDir()
	libraryRoot, movieDir = makeMovieLibrary(t, dir, "Movie.mkv")
	staging = filepath.Join(dir, "staging")
	_ = os.MkdirAll(filepath.Join(staging, "subs"), 0o777)
	preferred := filepath.Join(staging, "subs", "Movie.chs.srt")
	duplicate := filepath.Join(staging, "Movie.chs.srt")
	write(t, preferred, "subs")
	write(t, duplicate, "sidecar")
	result = PlaceMovieSubtitles(staging, libraryRoot, "Movie (2026)", false)
	dest := filepath.Join(movieDir, "Movie.zh-hans.srt")
	if len(result.Errors) != 0 || len(result.Placed) != 1 || result.Placed[0].Source != preferred || result.Placed[0].Destination != dest {
		t.Fatalf("result = %+v", result)
	}
	if !reflect.DeepEqual(result.Skipped, []string{duplicate}) || len(result.Unpaired) != 0 {
		t.Fatalf("skipped = %v", result.Skipped)
	}
}

func TestMovieSubtitlesExistingHardlinkAndDryRunAndVobsub(t *testing.T) {
	dir := t.TempDir()
	libraryRoot, movieDir := makeMovieLibrary(t, dir, "Movie.mkv")
	destination := filepath.Join(movieDir, "Movie.en.srt")
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	subtitle := filepath.Join(staging, "Movie.eng.srt")
	write(t, subtitle, "new")
	if err := os.Link(subtitle, destination); err != nil {
		t.Skipf("hardlink unsupported: %v", err)
	}
	result := PlaceMovieSubtitles(staging, libraryRoot, "Movie (2026)", false)
	if len(result.Errors) != 0 || len(result.Placed) != 0 || !reflect.DeepEqual(result.Skipped, []string{destination}) {
		t.Fatalf("result = %+v", result)
	}

	// dry run
	dir = t.TempDir()
	libraryRoot, movieDir = makeMovieLibrary(t, dir, "Movie.mkv")
	staging = filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	subtitle = filepath.Join(staging, "Movie.eng.srt")
	write(t, subtitle, "sub")
	result = PlaceMovieSubtitles(staging, libraryRoot, "Movie (2026)", true)
	if len(result.Errors) != 0 || len(result.Placed) != 1 || result.Placed[0].Destination != filepath.Join(movieDir, "Movie.en.srt") {
		t.Fatalf("dry result = %+v", result)
	}
	if !fileops.Exists(subtitle) || fileops.Exists(filepath.Join(movieDir, "Movie.en.srt")) {
		t.Fatal("dry run wrote")
	}

	// vobsub pair
	dir = t.TempDir()
	libraryRoot, movieDir = makeMovieLibrary(t, dir, "Movie.mkv")
	staging = filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	idx := filepath.Join(staging, "Movie.chs.idx")
	sub := filepath.Join(staging, "Movie.chs.sub")
	write(t, idx, "idx")
	write(t, sub, "sub")
	result = PlaceMovieSubtitles(staging, libraryRoot, "Movie (2026)", false)
	want := []fileops.Pair{
		{Source: idx, Destination: filepath.Join(movieDir, "Movie.zh-hans.idx")},
		{Source: sub, Destination: filepath.Join(movieDir, "Movie.zh-hans.sub")},
	}
	if len(result.Errors) != 0 || len(result.Unpaired) != 0 || !reflect.DeepEqual(result.Placed, want) {
		t.Fatalf("vobsub result = %+v", result)
	}

	// lone vobsub
	dir = t.TempDir()
	libraryRoot, _ = makeMovieLibrary(t, dir, "Movie.mkv")
	staging = filepath.Join(dir, "staging")
	_ = os.MkdirAll(staging, 0o777)
	lone := filepath.Join(staging, "Movie.chs.sub")
	write(t, lone, "sub")
	result = PlaceMovieSubtitles(staging, libraryRoot, "Movie (2026)", false)
	if len(result.Placed) != 0 || len(result.Errors) != 0 || !reflect.DeepEqual(result.Unpaired, []string{lone}) {
		t.Fatalf("lone result = %+v", result)
	}
}

func TestMovieSubtitlesCollision(t *testing.T) {
	dir := t.TempDir()
	libraryRoot, movieDir := makeMovieLibrary(t, dir, "Movie.mkv")
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(filepath.Join(staging, "subs"), 0o777)
	winner := filepath.Join(staging, "subs", "Movie.chs.srt")
	loser := filepath.Join(staging, "Movie.sc.srt")
	write(t, winner, "win")
	write(t, loser, "lose")
	result := PlaceMovieSubtitles(staging, libraryRoot, "Movie (2026)", false)
	destination := filepath.Join(movieDir, "Movie.zh-hans.srt")
	if len(result.Errors) != 0 || len(result.Placed) != 1 || result.Placed[0].Source != winner || result.Placed[0].Destination != destination {
		t.Fatalf("result = %+v", result)
	}
	if !reflect.DeepEqual(result.Skipped, []string{loser}) {
		t.Fatalf("skipped = %v", result.Skipped)
	}
	want := []Collision{{Video: filepath.Join(movieDir, "Movie.mkv"), Sources: []string{winner, loser}, Normalized: "Movie.zh-hans.srt"}}
	if !reflect.DeepEqual(result.SubtitleCollisions, want) {
		t.Fatalf("collisions = %+v", result.SubtitleCollisions)
	}
}
