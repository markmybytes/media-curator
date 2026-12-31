package library

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/media"
	"github.com/markmybytes/media-curator/internal/output"
)

func movieArgs(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	source := filepath.Join(dir, "downloads")
	library := filepath.Join(dir, "library")
	_ = os.MkdirAll(source, 0o777)
	return source, library
}

func TestMovieMovesSingleVideo(t *testing.T) {
	source, library := movieArgs(t)
	video := filepath.Join(source, "release", "Movie.2026.1080p.mkv")
	writeFile(t, video, "media")
	result := OrganizeMovie(source, library, "Movie (2026)", NewMovieOptions())
	destination := filepath.Join(library, "Movie (2026)", "Movie.2026.1080p.mkv")
	if len(result.Errors) != 0 || len(result.FilesPlaced) != 1 || !hasPair(result.FilesPlaced, video, destination) {
		t.Fatalf("result = %+v", result)
	}
	if fileops.Exists(video) || !fileops.Exists(destination) {
		t.Fatal("move wrong")
	}
	if fileops.Exists(fileops.WithSuffix(destination, ".nfo")) {
		t.Fatal("unexpected nfo")
	}
}

func TestMovieInvalidFolderNames(t *testing.T) {
	names := []string{
		"", "   ", ".", "..", "../escape", "/abs/movie", "C:\\abs\\movie",
		"Movie/2026", "Movie\\2026", "Movie\x00", `Movie: "2026"?`, "Movie.",
		"Movie ", "CON", "nul.txt", "com1", "LPT9.mkv",
	}
	for _, folderName := range names {
		source, library := movieArgs(t)
		video := filepath.Join(source, "Movie.mkv")
		writeFile(t, video, "media")
		result := OrganizeMovie(source, library, folderName, NewMovieOptions())
		want := "Invalid movie folder name: " + output.Repr(folderName)
		if !reflect.DeepEqual(result.Errors, []string{want}) || len(result.FilesPlaced) != 0 || len(result.Extras) != 0 {
			t.Errorf("folder %q result = %+v", folderName, result)
		}
		if !fileops.Exists(video) || fileops.Exists(library) {
			t.Errorf("folder %q touched fs", folderName)
		}
	}
}

func TestMovieValidNames(t *testing.T) {
	source, library := movieArgs(t)
	video := filepath.Join(source, "Movie.mkv")
	writeFile(t, video, "media")
	result := OrganizeMovie(source, library, "Constantine (2005)", NewMovieOptions())
	if len(result.Errors) != 0 || !fileops.Exists(filepath.Join(library, "Constantine (2005)", "Movie.mkv")) {
		t.Fatalf("result = %+v", result)
	}

	source, library = movieArgs(t)
	video = filepath.Join(source, "Movie.mkv")
	writeFile(t, video, "media")
	result = OrganizeMovie(source, library, "千と千尋の神隠し (2001)", NewMovieOptions())
	destination := filepath.Join(library, "千と千尋の神隠し (2001)", "Movie.mkv")
	if len(result.Errors) != 0 || !hasPair(result.FilesPlaced, video, destination) {
		t.Fatalf("result = %+v", result)
	}
}

func TestMovieNoVideoAndMultiVideo(t *testing.T) {
	source, library := movieArgs(t)
	writeFile(t, filepath.Join(source, "readme.txt"), "x")
	result := OrganizeMovie(source, library, "Movie (2026)", NewMovieOptions())
	if len(result.FilesPlaced) != 0 || !reflect.DeepEqual(result.Errors, []string{"Expected exactly one video, no main video found"}) {
		t.Fatalf("no video result = %+v", result)
	}

	source, library = movieArgs(t)
	main := filepath.Join(source, "Movie A.mkv")
	other := filepath.Join(source, "Movie B.mkv")
	writeFile(t, main, strings.Repeat("a", 1000))
	writeFile(t, other, strings.Repeat("b", 400))
	result = OrganizeMovie(source, library, "Movie (2026)", NewMovieOptions())
	wantErr := "Multiple videos found and no main video was designated: " +
		"Movie A.mkv (1000 bytes), Movie B.mkv (400 bytes) — decide which is " +
		"the main video (tokens, runtime, user preference) and pass it via " +
		"--main-video; the other videos go to EXTRA"
	if !reflect.DeepEqual(result.Errors, []string{wantErr}) || len(result.ExtraVideos) != 0 || fileops.Exists(library) {
		t.Fatalf("multi result = %+v", result)
	}

	// mismatch main video
	result = OrganizeMovie(source, library, "Movie (2026)", MovieOptions{PlaceSubtitles: true, MainVideo: "Movie C.mkv"})
	wantErr = "--main-video 'Movie C.mkv' does not match exactly one video in the source tree; videos present: Movie A.mkv, Movie B.mkv"
	if !reflect.DeepEqual(result.Errors, []string{wantErr}) || fileops.Exists(library) {
		t.Fatalf("mismatch result = %+v", result)
	}

	// choose main
	opts := NewMovieOptions()
	opts.MainVideo = "Movie A.mkv"
	result = OrganizeMovie(source, library, "Movie (2026)", opts)
	movieDir := filepath.Join(library, "Movie (2026)")
	if len(result.Errors) != 0 || !hasPair(result.FilesPlaced, main, filepath.Join(movieDir, "Movie A.mkv")) {
		t.Fatalf("main result = %+v", result)
	}
	if !reflect.DeepEqual(result.ExtraVideos, []string{"Movie B.mkv"}) {
		t.Fatalf("extra videos = %v", result.ExtraVideos)
	}
	if !hasPair(result.Extras, other, filepath.Join(movieDir, "EXTRA", "Movie B.mkv")) {
		t.Fatalf("extras = %+v", result.Extras)
	}
}

func TestMovieArtworkAndExtras(t *testing.T) {
	source, library := movieArgs(t)
	writeFile(t, filepath.Join(source, "Artwork", "poster.jpg"), "poster")
	writeFile(t, filepath.Join(source, "logo.png"), "logo")
	writeFile(t, filepath.Join(source, "Movie.mkv"), "media")
	writeFile(t, filepath.Join(source, "Featurettes", "info.txt"), "extras")
	writeFile(t, filepath.Join(source, "notes.txt"), "notes")
	result := OrganizeMovie(source, library, "Movie (2026)", NewMovieOptions())
	movieDir := filepath.Join(library, "Movie (2026)")
	if len(result.Errors) != 0 {
		t.Fatalf("errors = %v", result.Errors)
	}
	if readFile(t, filepath.Join(movieDir, "poster.jpg")) != "poster" || readFile(t, filepath.Join(movieDir, "logo.png")) != "logo" {
		t.Fatal("artwork missing")
	}
	extraRoot := filepath.Join(movieDir, "EXTRA")
	if readFile(t, filepath.Join(extraRoot, "Featurettes", "info.txt")) != "extras" {
		t.Fatal("extras missing")
	}
	if !fileops.Exists(filepath.Join(extraRoot, "notes.txt")) {
		t.Fatal("notes missing")
	}
}

func TestMovieSubtitles(t *testing.T) {
	source, library := movieArgs(t)
	_ = os.MkdirAll(filepath.Join(source, "subs"), 0o777)
	writeFile(t, filepath.Join(source, "Movie.mkv"), "media")
	unpaired := filepath.Join(source, "Other.srt")
	writeFile(t, unpaired, "other")
	subsSub := filepath.Join(source, "subs", "Movie.eng.srt")
	writeFile(t, subsSub, "subs")
	result := OrganizeMovie(source, library, "Movie (2026)", NewMovieOptions())
	if len(result.Errors) != 0 || !reflect.DeepEqual(result.SubtitlesUnpaired, []string{unpaired}) {
		t.Fatalf("result = %+v", result)
	}
	if len(result.SubtitlesPlaced) != 0 || !fileops.Exists(unpaired) || !fileops.Exists(subsSub) {
		t.Fatalf("unexpected subtitle changes: %+v", result)
	}
	if !reflect.DeepEqual(result.Skipped, []string{subsSub}) {
		t.Fatalf("skipped = %v", result.Skipped)
	}
	if fileops.Exists(filepath.Join(library, "Movie (2026)", "EXTRA")) {
		t.Fatal("EXTRA created")
	}
}

func TestMoviePairedSubtitlesNormalized(t *testing.T) {
	source, library := movieArgs(t)
	_ = os.MkdirAll(filepath.Join(source, "subs"), 0o777)
	writeFile(t, filepath.Join(source, "Movie.mkv"), "media")
	traditional := filepath.Join(source, "Movie.CHT.srt")
	writeFile(t, traditional, "trad")
	regional := filepath.Join(source, "Movie.zh-tw.srt")
	writeFile(t, regional, "tw")
	simplified := filepath.Join(source, "Movie_chs.forced.srt")
	writeFile(t, simplified, "simp")
	english := filepath.Join(source, "Movie.eng.srt")
	writeFile(t, english, "eng")
	commentary := filepath.Join(source, "Movie - Commentary.srt")
	writeFile(t, commentary, "commentary")
	subsCopy := filepath.Join(source, "subs", "Movie.CHT.srt")
	writeFile(t, subsCopy, "subs")

	result := OrganizeMovie(source, library, "Movie (2026)", NewMovieOptions())
	movieDir := filepath.Join(library, "Movie (2026)")
	placed := map[string]string{}
	for _, pair := range result.SubtitlesPlaced {
		placed[pair.Source] = pair.Destination
	}
	if len(result.Errors) != 0 || len(result.SubtitleErrors) != 0 {
		t.Fatalf("errors = %v %v", result.Errors, result.SubtitleErrors)
	}
	want := map[string]string{
		traditional: filepath.Join(movieDir, "Movie.zh-hant.srt"),
		simplified:  filepath.Join(movieDir, "Movie.zh-hans.forced.srt"),
		english:     filepath.Join(movieDir, "Movie.en.srt"),
		commentary:  filepath.Join(movieDir, "Movie.Commentary.srt"),
		regional:    filepath.Join(movieDir, "Movie.zh-tw.srt"),
	}
	for src, dest := range want {
		if placed[src] != dest {
			t.Errorf("placed %s = %s, want %s", src, placed[src], dest)
		}
		if fileops.Exists(src) {
			t.Errorf("source %s kept", src)
		}
	}
	if !reflect.DeepEqual(result.Skipped, []string{subsCopy}) || !fileops.Exists(subsCopy) {
		t.Fatalf("skipped = %v", result.Skipped)
	}
	if fileops.Exists(filepath.Join(movieDir, "EXTRA")) {
		t.Fatal("EXTRA created")
	}
}

func TestMovieSubtitleConflictAndPlaceFalseAndDryRun(t *testing.T) {
	source, library := movieArgs(t)
	writeFile(t, filepath.Join(source, "Movie.mkv"), "media")
	subtitle := filepath.Join(source, "Movie.eng.srt")
	writeFile(t, subtitle, "new")
	existing := filepath.Join(library, "Movie (2026)", "Movie.en.srt")
	writeFile(t, existing, "old")
	result := OrganizeMovie(source, library, "Movie (2026)", NewMovieOptions())
	if !reflect.DeepEqual(result.SubtitleErrors, []string{"Subtitle destination conflict: " + existing}) || len(result.SubtitlesPlaced) != 0 {
		t.Fatalf("result = %+v", result)
	}
	if readFile(t, existing) != "old" || !fileops.Exists(subtitle) {
		t.Fatal("conflict changed files")
	}

	// place_subtitles false
	dir := t.TempDir()
	source = filepath.Join(dir, "downloads")
	library = filepath.Join(dir, "library")
	_ = os.MkdirAll(source, 0o777)
	_ = os.MkdirAll(filepath.Join(source, "subs"), 0o777)
	_ = os.MkdirAll(filepath.Join(source, "release"), 0o777)
	video := filepath.Join(source, "Movie.mkv")
	writeFile(t, video, "media")
	subscribed := filepath.Join(source, "subs", "Movie.CHT.srt")
	sidecar := filepath.Join(source, "Movie.eng.srt")
	nested := filepath.Join(source, "release", "Movie.chs.srt")
	unpaired := filepath.Join(source, "subs", "Other.srt")
	for _, p := range []string{subscribed, sidecar, nested, unpaired} {
		writeFile(t, p, "sub")
	}
	opts := NewMovieOptions()
	opts.PlaceSubtitles = false
	result = OrganizeMovie(source, library, "Movie (2026)", opts)
	movieDir := filepath.Join(library, "Movie (2026)")
	if len(result.Errors) != 0 || !hasPair(result.FilesPlaced, video, filepath.Join(movieDir, "Movie.mkv")) {
		t.Fatalf("result = %+v", result)
	}
	if len(result.SubtitlesPlaced) != 0 || len(result.SubtitlesUnpaired) != 0 || len(result.SubtitleErrors) != 0 || len(result.Extras) != 0 {
		t.Fatalf("subtitles touched: %+v", result)
	}
	for _, p := range []string{subscribed, sidecar, nested, unpaired} {
		if !fileops.Exists(p) {
			t.Errorf("subtitle %s removed", p)
		}
	}

	// dry run reports subtitles without writing
	dir = t.TempDir()
	source = filepath.Join(dir, "downloads")
	library = filepath.Join(dir, "library")
	_ = os.MkdirAll(source, 0o777)
	writeFile(t, filepath.Join(source, "Movie.mkv"), "media")
	sub := filepath.Join(source, "Movie.CHT.srt")
	writeFile(t, sub, "trad")
	opts = NewMovieOptions()
	opts.DryRun = true
	result = OrganizeMovie(source, library, "Movie (2026)", opts)
	if len(result.SubtitleErrors) != 0 || len(result.SubtitlesPlaced) != 1 ||
		result.SubtitlesPlaced[0].Destination != filepath.Join(library, "Movie (2026)", "Movie.zh-hant.srt") {
		t.Fatalf("dry result = %+v", result)
	}
	if fileops.Exists(library) || !fileops.Exists(sub) {
		t.Fatal("dry run wrote")
	}
}

func TestMovieDefaultSidecarAndSubsExcluded(t *testing.T) {
	source, library := movieArgs(t)
	writeFile(t, filepath.Join(source, "Movie.mkv"), "media")
	subtitle := filepath.Join(source, "Movie.eng.srt")
	writeFile(t, subtitle, "eng")
	result := OrganizeMovie(source, library, "Movie (2026)", NewMovieOptions())
	movieDir := filepath.Join(library, "Movie (2026)")
	if len(result.Errors) != 0 || !hasPair(result.FilesPlaced, filepath.Join(source, "Movie.mkv"), filepath.Join(movieDir, "Movie.mkv")) ||
		!hasPair(result.SubtitlesPlaced, subtitle, filepath.Join(movieDir, "Movie.en.srt")) || len(result.SubtitlesUnpaired) != 0 || len(result.SubtitleErrors) != 0 {
		t.Fatalf("result = %+v", result)
	}

	// subs tree excluded by default
	dir := t.TempDir()
	source = filepath.Join(dir, "downloads")
	library = filepath.Join(dir, "library")
	_ = os.MkdirAll(filepath.Join(source, "subs"), 0o777)
	writeFile(t, filepath.Join(source, "Movie.mkv"), "media")
	subscribed := filepath.Join(source, "subs", "Movie.CHT.srt")
	writeFile(t, subscribed, "trad")
	result = OrganizeMovie(source, library, "Movie (2026)", NewMovieOptions())
	movieDir = filepath.Join(library, "Movie (2026)")
	if len(result.Errors) != 0 || len(result.SubtitlesPlaced) != 0 || !fileops.Exists(subscribed) ||
		!reflect.DeepEqual(result.Skipped, []string{subscribed}) || fileops.Exists(filepath.Join(movieDir, "EXTRA")) {
		t.Fatalf("result = %+v", result)
	}
}

func TestMovieDestinationConflicts(t *testing.T) {
	source, library := movieArgs(t)
	writeFile(t, filepath.Join(source, "Movie.mkv"), "new")
	existing := filepath.Join(library, "Movie (2026)", "Movie.mkv")
	writeFile(t, existing, "old")
	result := OrganizeMovie(source, library, "Movie (2026)", NewMovieOptions())
	if len(result.FilesPlaced) != 0 || !reflect.DeepEqual(result.Errors, []string{"Destination conflict: " + existing}) {
		t.Fatalf("result = %+v", result)
	}
	if readFile(t, existing) != "old" || !fileops.Exists(filepath.Join(source, "Movie.mkv")) {
		t.Fatal("conflict wrong")
	}

	// casefold
	dir := t.TempDir()
	source = filepath.Join(dir, "downloads")
	library = filepath.Join(dir, "library")
	_ = os.MkdirAll(source, 0o777)
	video := filepath.Join(source, "Movie.mkv")
	writeFile(t, video, "new")
	existing = filepath.Join(library, "Movie (2026)", "movie.mkv")
	writeFile(t, existing, "old")
	result = OrganizeMovie(source, library, "Movie (2026)", NewMovieOptions())
	if len(result.FilesPlaced) != 0 || len(result.Errors) != 1 || strings.ToLower(result.Errors[0]) != strings.ToLower("Destination conflict: "+existing) {
		t.Fatalf("casefold result = %+v", result)
	}
	if readFile(t, existing) != "old" || !fileops.Exists(video) {
		t.Fatal("casefold wrong")
	}
}

func TestMoviePartFilesBlock(t *testing.T) {
	source, library := movieArgs(t)
	_ = os.MkdirAll(filepath.Join(source, "nested"), 0o777)
	video := filepath.Join(source, "Movie.mkv")
	writeFile(t, video, "media")
	part := filepath.Join(source, "nested", "Other.mkv.part")
	writeFile(t, part, "partial")
	result := OrganizeMovie(source, library, "Movie (2026)", NewMovieOptions())
	want := "Partial staging file blocks organize: nested/Other.mkv.part. " +
		"Treated as an interrupted staging transfer; inspect it, then delete it " +
		"or rename it explicitly if it is a legitimately named file."
	if !reflect.DeepEqual(result.Errors, []string{want}) || len(result.FilesPlaced) != 0 || fileops.Exists(library) {
		t.Fatalf("result = %+v", result)
	}
	if !fileops.Exists(video) || !fileops.Exists(part) {
		t.Fatal("part preflight changed files")
	}

	// preflight before video gate
	dir := t.TempDir()
	source = filepath.Join(dir, "downloads")
	library = filepath.Join(dir, "library")
	_ = os.MkdirAll(source, 0o777)
	part2 := filepath.Join(source, "Movie.mkv.part")
	writeFile(t, part2, "partial")
	result = OrganizeMovie(source, library, "Movie (2026)", NewMovieOptions())
	want2 := "Partial staging file blocks organize: Movie.mkv.part. Treated as an interrupted " +
		"staging transfer; inspect it, then delete it or rename it explicitly if it is " +
		"a legitimately named file."
	if !reflect.DeepEqual(result.Errors, []string{want2}) || fileops.Exists(library) {
		t.Fatalf("result = %+v", result)
	}
}

func TestMovieSubtitleStateLabels(t *testing.T) {
	orig := subtitleTrackStateFunc
	defer func() { subtitleTrackStateFunc = orig }()
	cases := []struct {
		track media.SubtitleState
		want  string
	}{
		{media.SubtitleState{State: "verified", Reason: "embedded streams: 2"}, "verified"},
		{media.SubtitleState{State: "verified", Reason: "embedded streams: 0"}, "absent"},
		{media.SubtitleState{State: "inferred", Reason: "filename tag: SRTx2"}, "inferred"},
		{media.SubtitleState{State: "uninferable", Reason: "no tag evidence"}, "uninferable"},
	}
	for _, c := range cases {
		source, library := movieArgs(t)
		writeFile(t, filepath.Join(source, "Movie.mkv"), "media")
		track := c.track
		subtitleTrackStateFunc = func(string) (media.SubtitleState, error) { return track, nil }
		result := OrganizeMovie(source, library, "Movie (2026)", NewMovieOptions())
		destination := filepath.Join(library, "Movie (2026)", "Movie.mkv")
		if len(result.Errors) != 0 || len(result.SubtitleStates) != 1 {
			t.Fatalf("result = %+v", result)
		}
		if result.SubtitleStates[0].Path != destination || result.SubtitleStates[0].Label != c.want {
			t.Errorf("state = %+v want %s", result.SubtitleStates[0], c.want)
		}
	}

	// sidecar forces verified without probing
	source, library := movieArgs(t)
	writeFile(t, filepath.Join(source, "Movie.mkv"), "media")
	writeFile(t, filepath.Join(source, "Movie.eng.srt"), "eng")
	called := false
	subtitleTrackStateFunc = func(string) (media.SubtitleState, error) {
		called = true
		return media.SubtitleState{State: "uninferable"}, nil
	}
	result := OrganizeMovie(source, library, "Movie (2026)", NewMovieOptions())
	destination := filepath.Join(library, "Movie (2026)", "Movie.mkv")
	if called || len(result.SubtitleStates) != 1 || result.SubtitleStates[0].Label != "verified" || result.SubtitleStates[0].Path != destination {
		t.Fatalf("sidecar state = %+v called=%v", result.SubtitleStates, called)
	}

	// dry run keeps poster and reports
	source2, library2 := movieArgs(t)
	video := filepath.Join(source2, "Movie.mkv")
	writeFile(t, video, "media")
	poster := filepath.Join(source2, "poster.jpg")
	writeFile(t, poster, "poster")
	opts := NewMovieOptions()
	opts.DryRun = true
	result = OrganizeMovie(source2, library2, "Movie (2026)", opts)
	movieDir := filepath.Join(library2, "Movie (2026)")
	if len(result.Errors) != 0 || !hasPair(result.FilesPlaced, video, filepath.Join(movieDir, "Movie.mkv")) ||
		!hasPair(result.Extras, poster, filepath.Join(movieDir, "poster.jpg")) {
		t.Fatalf("dry result = %+v", result)
	}
	if fileops.Exists(library2) || !fileops.Exists(video) || !fileops.Exists(poster) {
		t.Fatal("dry run wrote")
	}
}

func TestMovieSubtitleCollisionsAndVobsubAndNotes(t *testing.T) {
	// collisions
	source, library := movieArgs(t)
	video := filepath.Join(source, "Movie.mkv")
	writeFile(t, video, "media")
	traditional := filepath.Join(source, "Movie.cht.srt")
	canonical := filepath.Join(source, "Movie.zh-hant.srt")
	writeFile(t, traditional, "trad")
	writeFile(t, canonical, "canonical")
	result := OrganizeMovie(source, library, "Movie (2026)", NewMovieOptions())
	destination := filepath.Join(library, "Movie (2026)", "Movie.mkv")
	wantCollision := []struct {
		video      string
		sources    []string
		normalized string
	}{{destination, []string{traditional, canonical}, "Movie.zh-hant.srt"}}
	if len(result.SubtitleCollisions) != 1 || result.SubtitleCollisions[0].Video != wantCollision[0].video ||
		!reflect.DeepEqual(result.SubtitleCollisions[0].Sources, wantCollision[0].sources) ||
		result.SubtitleCollisions[0].Normalized != wantCollision[0].normalized {
		t.Fatalf("collisions = %+v", result.SubtitleCollisions)
	}
	movieDir := filepath.Join(library, "Movie (2026)")
	if len(result.SubtitleErrors) != 0 || len(result.SubtitlesPlaced) != 1 ||
		!hasPair(result.SubtitlesPlaced, traditional, filepath.Join(movieDir, "Movie.zh-hant.srt")) ||
		!reflect.DeepEqual(result.Skipped, []string{canonical}) || !fileops.Exists(canonical) {
		t.Fatalf("result = %+v", result)
	}

	// vobsub pair beside video
	dir := t.TempDir()
	source = filepath.Join(dir, "downloads")
	library = filepath.Join(dir, "library")
	_ = os.MkdirAll(source, 0o777)
	video = filepath.Join(source, "Movie.mkv")
	writeFile(t, video, "media")
	idx := filepath.Join(source, "Movie.chs.idx")
	sub := filepath.Join(source, "Movie.chs.sub")
	writeFile(t, idx, "idx")
	writeFile(t, sub, "sub")
	result = OrganizeMovie(source, library, "Movie (2026)", NewMovieOptions())
	movieDir = filepath.Join(library, "Movie (2026)")
	if len(result.Errors) != 0 || len(result.SubtitleErrors) != 0 || len(result.SubtitlesPlaced) != 2 ||
		!hasPair(result.SubtitlesPlaced, idx, filepath.Join(movieDir, "Movie.zh-hans.idx")) ||
		!hasPair(result.SubtitlesPlaced, sub, filepath.Join(movieDir, "Movie.zh-hans.sub")) ||
		len(result.SubtitleStates) != 1 || result.SubtitleStates[0].Label != "verified" ||
		fileops.Exists(filepath.Join(movieDir, "EXTRA")) {
		t.Fatalf("vobsub result = %+v", result)
	}

	// locale notes
	dir = t.TempDir()
	source = filepath.Join(dir, "downloads")
	library = filepath.Join(dir, "library")
	_ = os.MkdirAll(source, 0o777)
	writeFile(t, filepath.Join(source, "Movie.mkv"), "media")
	writeFile(t, filepath.Join(source, "Movie.chs&eng.srt"), "sub")
	result = OrganizeMovie(source, library, "Movie (2026)", NewMovieOptions())
	destination = filepath.Join(library, "Movie (2026)", "Movie.mkv")
	if len(result.Errors) != 0 || len(result.SubtitleLocaleNotes) != 1 ||
		result.SubtitleLocaleNotes[0].Video != destination || result.SubtitleLocaleNotes[0].Note != "ambiguous_multi_language" {
		t.Fatalf("notes result = %+v", result)
	}
}
