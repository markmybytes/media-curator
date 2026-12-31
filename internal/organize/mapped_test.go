package organize

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/mapping"
	"github.com/markmybytes/media-curator/internal/media"
	"github.com/markmybytes/media-curator/internal/subtitles"
)

func mapFor(t *testing.T, season, episode int, file string, seriesExtra map[string]any) *mapping.EpisodeMap {
	t.Helper()
	series := map[string]any{"title": "Show", "year": 2026, "tmdb_id": 123}
	for k, v := range seriesExtra {
		series[k] = v
	}
	value := map[string]any{
		"series": series,
		"episodes": []any{
			map[string]any{"file": file, "season": season, "episode": episode, "title": "Episode"},
		},
	}
	m, err := mapping.FromDict(value)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func mappedArgs(t *testing.T) (string, string) {
	t.Helper()
	dir := fileops.Resolve(t.TempDir())
	sourceRoot := filepath.Join(dir, "downloads")
	libraryRoot := filepath.Join(dir, "library")
	_ = os.MkdirAll(sourceRoot, 0o777)
	return sourceRoot, libraryRoot
}

func seriesSeason(libraryRoot string) string {
	return filepath.Join(libraryRoot, "Show (2026) [tmdbid-123]", "Season 02")
}

func TestMappedMovePlacesVideoAndNFO(t *testing.T) {
	sourceRoot, libraryRoot := mappedArgs(t)
	source := filepath.Join(sourceRoot, "Show - 01.mkv")
	writeFile(t, source, "media")
	opts := NewMappedSeriesOptions()
	opts.TransferMode = "move"
	result := OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), opts)
	destination := filepath.Join(libraryRoot, "Show (2026) [tmdbid-123]", "Season 02", "Show - 01.mkv")
	if len(result.Errors) != 0 || len(result.FilesPlaced) != 1 || !hasPair(result.FilesPlaced, source, destination) {
		t.Fatalf("result = %+v", result)
	}
	if fileops.Exists(source) || !fileops.IsFile(destination) {
		t.Fatal("move wrong")
	}
	if !fileops.Exists(fileops.WithSuffix(destination, ".nfo")) {
		t.Fatal("nfo missing")
	}
}

func TestMappedDryRunCreatesNothing(t *testing.T) {
	sourceRoot, libraryRoot := mappedArgs(t)
	writeFile(t, filepath.Join(sourceRoot, "Show - 01.mkv"), "media")
	opts := NewMappedSeriesOptions()
	opts.DryRun = true
	result := OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), opts)
	if len(result.Errors) != 0 || fileops.Exists(libraryRoot) {
		t.Fatalf("result = %+v exists=%v", result, fileops.Exists(libraryRoot))
	}
}

func TestMappedConflictBlocksAllMoves(t *testing.T) {
	sourceRoot, libraryRoot := mappedArgs(t)
	source := filepath.Join(sourceRoot, "Show - 01.mkv")
	writeFile(t, source, "new")
	destination := filepath.Join(libraryRoot, "Show (2026) [tmdbid-123]", "Season 02", "Show - 01.mkv")
	writeFile(t, destination, "old")
	result := OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), NewMappedSeriesOptions())
	if len(result.FilesPlaced) != 0 || !reflect.DeepEqual(result.Errors, []string{"Destination conflict: " + destination}) {
		t.Fatalf("result = %+v", result)
	}
	if readFile(t, destination) != "old" {
		t.Fatal("destination changed")
	}
}

func TestMappedSpecialSeasonZeroAndCopy(t *testing.T) {
	sourceRoot, libraryRoot := mappedArgs(t)
	writeFile(t, filepath.Join(sourceRoot, "Show - 01.mkv"), "media")
	opts := NewMappedSeriesOptions()
	opts.TransferMode = "copy"
	result := OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 0, 2, "Show - 01.mkv", nil), opts)
	destination := filepath.Join(libraryRoot, "Show (2026) [tmdbid-123]", "Season 00", "Show - 01.mkv")
	if len(result.Errors) != 0 || !fileops.Exists(destination) {
		t.Fatalf("result = %+v", result)
	}
}

func TestMappedSubtitlePlacementAndFlags(t *testing.T) {
	sourceRoot, libraryRoot := mappedArgs(t)
	video := filepath.Join(sourceRoot, "Show - 01.mkv")
	writeFile(t, video, "media")
	subtitle := filepath.Join(sourceRoot, "Show - 01.cht.srt")
	writeFile(t, subtitle, "subtitle")
	opts := NewMappedSeriesOptions()
	opts.TransferMode = "move"
	result := OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), opts)
	destination := filepath.Join(libraryRoot, "Show (2026) [tmdbid-123]", "Season 02")
	if len(result.Errors) != 0 || len(result.Subtitles.Placed) != 1 ||
		!hasPair(result.Subtitles.Placed, subtitle, filepath.Join(destination, "Show - 01.zh-hant.srt")) {
		t.Fatalf("result = %+v", result)
	}
	if fileops.Exists(subtitle) || !fileops.IsFile(filepath.Join(destination, "Show - 01.zh-hant.srt")) {
		t.Fatal("subtitle move wrong")
	}

	// generate_nfo false skips only nfo
	sourceRoot, libraryRoot = mappedArgs(t)
	video = filepath.Join(sourceRoot, "Show - 01.mkv")
	writeFile(t, video, "media")
	subtitle = filepath.Join(sourceRoot, "Show - 01.cht.srt")
	writeFile(t, subtitle, "subtitle")
	opts = NewMappedSeriesOptions()
	opts.GenerateNFO = false
	result = OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), opts)
	destVideo := filepath.Join(seriesSeason(libraryRoot), "Show - 01.mkv")
	if len(result.Errors) != 0 || !hasPair(result.FilesPlaced, video, destVideo) ||
		!hasPair(result.Subtitles.Placed, subtitle, filepath.Join(seriesSeason(libraryRoot), "Show - 01.zh-hant.srt")) ||
		fileops.Exists(fileops.WithSuffix(destVideo, ".nfo")) ||
		len(result.NFOs.Created) != 0 || len(result.NFOs.Updated) != 0 || len(result.NFOs.Skipped) != 0 {
		t.Fatalf("result = %+v", result)
	}
}

func TestMappedPlaceSubtitlesFalse(t *testing.T) {
	sourceRoot, libraryRoot := mappedArgs(t)
	_ = os.MkdirAll(filepath.Join(sourceRoot, "subs"), 0o777)
	_ = os.MkdirAll(filepath.Join(sourceRoot, "release"), 0o777)
	video := filepath.Join(sourceRoot, "Show - 01.mkv")
	writeFile(t, video, "media")
	sidecar := filepath.Join(sourceRoot, "Show - 01.cht.srt")
	writeFile(t, sidecar, "sidecar")
	nested := filepath.Join(sourceRoot, "release", "Show - 01_jpn.ass")
	writeFile(t, nested, "nested")
	unpaired := filepath.Join(sourceRoot, "subs", "Other.srt")
	writeFile(t, unpaired, "other")
	opts := NewMappedSeriesOptions()
	opts.PlaceSubtitles = false
	result := OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), opts)
	destination := filepath.Join(seriesSeason(libraryRoot), "Show - 01.mkv")
	if len(result.Errors) != 0 || !hasPair(result.FilesPlaced, video, destination) {
		t.Fatalf("result = %+v", result)
	}
	if len(result.Subtitles.Placed) != 0 || len(result.Subtitles.Errors) != 0 || len(result.Extras) != 0 ||
		fileops.Exists(filepath.Join(libraryRoot, "Show (2026) [tmdbid-123]", "EXTRA")) {
		t.Fatalf("unexpected: %+v", result)
	}
	for _, p := range []string{sidecar, nested, unpaired} {
		if !fileops.Exists(p) {
			t.Errorf("subtitle removed: %s", p)
		}
	}
}

func TestMappedExtrasArchived(t *testing.T) {
	sourceRoot, libraryRoot := mappedArgs(t)
	_ = os.MkdirAll(filepath.Join(sourceRoot, "Featurettes"), 0o777)
	writeFile(t, filepath.Join(sourceRoot, "Show - 01.mkv"), "media")
	poster := filepath.Join(sourceRoot, "poster.jpg")
	writeFile(t, poster, "poster")
	info := filepath.Join(sourceRoot, "Featurettes", "info.txt")
	writeFile(t, info, "extras")
	opts := NewMappedSeriesOptions()
	result := OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), opts)
	seriesDir := filepath.Join(libraryRoot, "Show (2026) [tmdbid-123]")
	if len(result.Errors) != 0 {
		t.Fatalf("errors = %v", result.Errors)
	}
	if readFile(t, filepath.Join(seriesDir, "poster.jpg")) != "poster" {
		t.Fatal("poster missing")
	}
	if readFile(t, filepath.Join(seriesDir, "EXTRA", "Featurettes", "info.txt")) != "extras" {
		t.Fatal("extra missing")
	}
	if !hasPair(result.Extras, poster, filepath.Join(seriesDir, "poster.jpg")) ||
		!hasPair(result.Extras, info, filepath.Join(seriesDir, "EXTRA", "Featurettes", "info.txt")) {
		t.Fatalf("extras = %+v", result.Extras)
	}

	// dry run leaves extras in place but reports
	sourceRoot2, libraryRoot2 := mappedArgs(t)
	writeFile(t, filepath.Join(sourceRoot2, "Show - 01.mkv"), "media")
	poster2 := filepath.Join(sourceRoot2, "poster.jpg")
	writeFile(t, poster2, "poster")
	info2 := filepath.Join(sourceRoot2, "info.txt")
	writeFile(t, info2, "extras")
	opts2 := NewMappedSeriesOptions()
	opts2.DryRun = true
	result = OrganizeMappedSeries(sourceRoot2, libraryRoot2, mapFor(t, 2, 3, "Show - 01.mkv", nil), opts2)
	seriesDir2 := filepath.Join(libraryRoot2, "Show (2026) [tmdbid-123]")
	if len(result.Errors) != 0 || !hasPair(result.Extras, poster2, filepath.Join(seriesDir2, "poster.jpg")) ||
		!hasPair(result.Extras, info2, filepath.Join(seriesDir2, "EXTRA", "info.txt")) ||
		fileops.Exists(libraryRoot2) || !fileops.Exists(poster2) || !fileops.Exists(info2) {
		t.Fatalf("dry extras result = %+v", result)
	}
}

func TestMappedSubsTreeAndExistingNFO(t *testing.T) {
	sourceRoot, libraryRoot := mappedArgs(t)
	_ = os.MkdirAll(filepath.Join(sourceRoot, "subs"), 0o777)
	writeFile(t, filepath.Join(sourceRoot, "Show - 01.mkv"), "media")
	subtitle := filepath.Join(sourceRoot, "subs", "Show - 01.eng.srt")
	writeFile(t, subtitle, "subtitle")
	result := OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), NewMappedSeriesOptions())
	seriesDir := filepath.Join(libraryRoot, "Show (2026) [tmdbid-123]")
	if len(result.Errors) != 0 || len(result.Subtitles.Placed) != 0 || !fileops.Exists(subtitle) ||
		fileops.Exists(filepath.Join(seriesDir, "EXTRA")) || len(result.Extras) != 0 {
		t.Fatalf("subs tree result = %+v", result)
	}

	// existing episode nfo stays beside video
	sourceRoot, libraryRoot = mappedArgs(t)
	writeFile(t, filepath.Join(sourceRoot, "Show - 01.mkv"), "media")
	nfo := filepath.Join(sourceRoot, "Show - 01.nfo")
	writeFile(t, nfo, "source nfo")
	opts := NewMappedSeriesOptions()
	opts.TransferMode = "move"
	result = OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), opts)
	destination := filepath.Join(seriesSeason(libraryRoot), "Show - 01.mkv")
	destNFO := fileops.WithSuffix(destination, ".nfo")
	if len(result.Errors) != 0 || readFile(t, destNFO) != "source nfo" || fileops.Exists(nfo) {
		t.Fatalf("result = %+v", result)
	}
	if !reflect.DeepEqual(result.NFOs.Skipped, []string{destNFO}) {
		t.Fatalf("skipped nfo = %v", result.NFOs.Skipped)
	}
}

func TestMappedPartFileAndSourceMissing(t *testing.T) {
	sourceRoot, libraryRoot := mappedArgs(t)
	_ = os.MkdirAll(filepath.Join(sourceRoot, "nested"), 0o777)
	video := filepath.Join(sourceRoot, "Show - 01.mkv")
	writeFile(t, video, "media")
	part := filepath.Join(sourceRoot, "nested", "Show - 02.mkv.part")
	writeFile(t, part, "partial")
	result := OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), NewMappedSeriesOptions())
	want := "Partial staging file blocks organize: nested/Show - 02.mkv.part. " +
		"Treated as an interrupted staging transfer; inspect it, then delete it " +
		"or rename it explicitly if it is a legitimately named file."
	if len(result.FilesPlaced) != 0 || !reflect.DeepEqual(result.Errors, []string{want}) || fileops.Exists(libraryRoot) {
		t.Fatalf("result = %+v", result)
	}

	// source missing destination missing
	sourceRoot2, libraryRoot2 := mappedArgs(t)
	result = OrganizeMappedSeries(sourceRoot2, libraryRoot2, mapFor(t, 2, 3, "Show - 01.mkv", nil), NewMappedSeriesOptions())
	if len(result.FilesPlaced) != 0 || len(result.AlreadyPlaced) != 0 || !reflect.DeepEqual(result.Errors, []string{"Mapped video does not exist: Show - 01.mkv"}) {
		t.Fatalf("result = %+v", result)
	}
}

func TestMappedAlreadyPlacedRepairs(t *testing.T) {
	sourceRoot, libraryRoot := mappedArgs(t)
	destination := filepath.Join(seriesSeason(libraryRoot), "Show - 01.mkv")
	writeFile(t, destination, "media")
	sidecar := filepath.Join(sourceRoot, "Show - 01.cht.srt")
	writeFile(t, sidecar, "subtitle")
	result := OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), NewMappedSeriesOptions())
	if len(result.Errors) != 0 || len(result.FilesPlaced) != 0 || len(result.AlreadyPlaced) != 1 ||
		result.AlreadyPlaced[0].Source != filepath.Join(sourceRoot, "Show - 01.mkv") ||
		result.AlreadyPlaced[0].Destination != destination {
		t.Fatalf("result = %+v", result)
	}
	if !fileops.Exists(fileops.WithSuffix(destination, ".nfo")) || len(result.NFOs.Created) != 1 ||
		result.NFOs.Created[0] != fileops.WithSuffix(destination, ".nfo") {
		t.Fatalf("nfo = %+v", result.NFOs)
	}
	normalized := filepath.Join(seriesSeason(libraryRoot), "Show - 01.zh-hant.srt")
	if !hasPair(result.Subtitles.Placed, sidecar, normalized) || fileops.Exists(sidecar) || !fileops.IsFile(normalized) {
		t.Fatalf("subtitles = %+v", result.Subtitles)
	}
	if len(result.Extras) != 0 || fileops.Exists(filepath.Join(seriesSeason(libraryRoot), "..", "EXTRA")) {
		t.Fatalf("extras = %+v", result.Extras)
	}
	if len(result.SubtitleStates) != 1 || result.SubtitleStates[0].Path != destination || result.SubtitleStates[0].Label != "verified" {
		t.Fatalf("states = %+v", result.SubtitleStates)
	}

	// keeps existing nfo
	dir := fileops.Resolve(t.TempDir())
	sourceRoot = filepath.Join(dir, "downloads")
	libraryRoot = filepath.Join(dir, "library")
	_ = os.MkdirAll(sourceRoot, 0o777)
	destination = filepath.Join(seriesSeason(libraryRoot), "Show - 01.mkv")
	writeFile(t, destination, "media")
	nfo := fileops.WithSuffix(destination, ".nfo")
	writeFile(t, nfo, "old")
	result = OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), NewMappedSeriesOptions())
	if len(result.Errors) != 0 || readFile(t, nfo) != "old" || !reflect.DeepEqual(result.NFOs.Skipped, []string{nfo}) {
		t.Fatalf("result = %+v", result)
	}

	// dry run repair reports without writing
	dir = fileops.Resolve(t.TempDir())
	sourceRoot = filepath.Join(dir, "downloads")
	libraryRoot = filepath.Join(dir, "library")
	_ = os.MkdirAll(sourceRoot, 0o777)
	destination = filepath.Join(seriesSeason(libraryRoot), "Show - 01.mkv")
	writeFile(t, destination, "media")
	sidecar = filepath.Join(sourceRoot, "Show - 01.cht.srt")
	writeFile(t, sidecar, "subtitle")
	opts := NewMappedSeriesOptions()
	opts.DryRun = true
	result = OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), opts)
	if len(result.Errors) != 0 || len(result.FilesPlaced) != 0 || len(result.AlreadyPlaced) != 1 ||
		len(result.Subtitles.Placed) != 1 || len(result.NFOs.Created) != 1 || len(result.Extras) != 0 ||
		!fileops.Exists(sidecar) || fileops.Exists(fileops.WithSuffix(destination, ".nfo")) {
		t.Fatalf("dry result = %+v", result)
	}

	// respects generate_nfo false
	dir = fileops.Resolve(t.TempDir())
	sourceRoot = filepath.Join(dir, "downloads")
	libraryRoot = filepath.Join(dir, "library")
	_ = os.MkdirAll(sourceRoot, 0o777)
	destination = filepath.Join(seriesSeason(libraryRoot), "Show - 01.mkv")
	writeFile(t, destination, "media")
	opts = NewMappedSeriesOptions()
	opts.GenerateNFO = false
	result = OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), opts)
	if len(result.Errors) != 0 || len(result.AlreadyPlaced) != 1 || fileops.Exists(fileops.WithSuffix(destination, ".nfo")) {
		t.Fatalf("result = %+v", result)
	}
}

func TestMappedCasefoldConflicts(t *testing.T) {
	dir := fileops.Resolve(t.TempDir())
	sourceRoot := filepath.Join(dir, "downloads")
	libraryRoot := filepath.Join(dir, "library")
	_ = os.MkdirAll(sourceRoot, 0o777)
	video := filepath.Join(sourceRoot, "Show - 01.mkv")
	writeFile(t, video, "new")
	existing := filepath.Join(seriesSeason(libraryRoot), "show - 01.mkv")
	writeFile(t, existing, "old")
	result := OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), NewMappedSeriesOptions())
	if len(result.FilesPlaced) != 0 || len(result.Errors) != 1 ||
		!strings.EqualFold(result.Errors[0], "Destination conflict: "+existing) || !fileops.Exists(video) {
		t.Fatalf("result = %+v", result)
	}

	// casefold already placed finds variant
	dir = fileops.Resolve(t.TempDir())
	sourceRoot = filepath.Join(dir, "downloads")
	libraryRoot = filepath.Join(dir, "library")
	_ = os.MkdirAll(sourceRoot, 0o777)
	existing = filepath.Join(seriesSeason(libraryRoot), "show - 01.mkv")
	writeFile(t, existing, "media")
	result = OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), NewMappedSeriesOptions())
	if len(result.Errors) != 0 || len(result.AlreadyPlaced) != 1 ||
		!strings.EqualFold(filepath.Base(result.AlreadyPlaced[0].Destination), filepath.Base(existing)) ||
		readFile(t, existing) != "media" {
		t.Fatalf("result = %+v", result)
	}

	// intra batch casefold conflict blocks all moves
	dir = fileops.Resolve(t.TempDir())
	sourceRoot = filepath.Join(dir, "downloads")
	libraryRoot = filepath.Join(dir, "library")
	_ = os.MkdirAll(sourceRoot, 0o777)
	writeFile(t, filepath.Join(sourceRoot, "Show - 01.mkv"), "media")
	value := map[string]any{
		"series": map[string]any{"title": "Show", "year": 2026, "tmdb_id": 123},
		"episodes": []any{
			map[string]any{"file": "Show - 01.mkv", "season": 2, "episode": 3, "title": "A"},
			map[string]any{"file": "show - 01.mkv", "season": 2, "episode": 4, "title": "B"},
		},
	}
	m, err := mapping.FromDict(value)
	if err != nil {
		t.Fatal(err)
	}
	result = OrganizeMappedSeries(sourceRoot, libraryRoot, m, NewMappedSeriesOptions())
	first := filepath.Join(seriesSeason(libraryRoot), "Show - 01.mkv")
	if len(result.FilesPlaced) != 0 || !reflect.DeepEqual(result.Errors, []string{"Destination conflict: " + first}) || fileops.Exists(libraryRoot) {
		t.Fatalf("result = %+v", result)
	}
}

func TestMappedUnmappedVideoBlocks(t *testing.T) {
	sourceRoot, libraryRoot := mappedArgs(t)
	_ = os.MkdirAll(filepath.Join(sourceRoot, "EXTRA"), 0o777)
	mappedVideo := filepath.Join(sourceRoot, "Show - 01.mkv")
	writeFile(t, mappedVideo, "media")
	stray := filepath.Join(sourceRoot, "stray.mkv")
	writeFile(t, stray, "stray")
	nested := filepath.Join(sourceRoot, "EXTRA", "junk.mkv")
	writeFile(t, nested, "junk")
	result := OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), NewMappedSeriesOptions())
	if len(result.FilesPlaced) != 0 || len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "Unmapped video blocks organize") ||
		!strings.Contains(result.Errors[0], "stray.mkv") || !strings.Contains(result.Errors[0], "EXTRA/junk.mkv") ||
		fileops.Exists(libraryRoot) || !fileops.Exists(mappedVideo) {
		t.Fatalf("result = %+v", result)
	}
}

func TestMappedSubtitleStatesAndLocalePassing(t *testing.T) {
	orig := SubtitleTrackStateFunc
	defer func() { SubtitleTrackStateFunc = orig }()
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
		sourceRoot, libraryRoot := mappedArgs(t)
		writeFile(t, filepath.Join(sourceRoot, "Show - 01.mkv"), "media")
		track := c.track
		SubtitleTrackStateFunc = func(string) (media.SubtitleState, error) { return track, nil }
		result := OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), NewMappedSeriesOptions())
		destination := filepath.Join(seriesSeason(libraryRoot), "Show - 01.mkv")
		if len(result.Errors) != 0 || len(result.SubtitleStates) != 1 ||
			result.SubtitleStates[0].Path != destination || result.SubtitleStates[0].Label != c.want {
			t.Errorf("state case %s: %+v", c.want, result.SubtitleStates)
		}
	}

	// sidecar forces verified without probe
	sourceRoot, libraryRoot := mappedArgs(t)
	writeFile(t, filepath.Join(sourceRoot, "Show - 01.mkv"), "media")
	writeFile(t, filepath.Join(sourceRoot, "Show - 01.cht.srt"), "subtitle")
	called := false
	SubtitleTrackStateFunc = func(string) (media.SubtitleState, error) {
		called = true
		return media.SubtitleState{State: "uninferable"}, nil
	}
	result := OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), NewMappedSeriesOptions())
	if called || len(result.Errors) != 0 || len(result.SubtitleStates) != 1 || result.SubtitleStates[0].Label != "verified" {
		t.Fatalf("sidecar state = %+v called=%v", result.SubtitleStates, called)
	}

	// original_language propagated
	origPlace := PlaceEpisodeSubtitlesFunc
	defer func() { PlaceEpisodeSubtitlesFunc = origPlace }()
	for _, tc := range []struct {
		extra map[string]any
		want  *string
	}{
		{nil, nil},
		{map[string]any{"original_language": "ja"}, strPtr("ja")},
	} {
		dir := fileops.Resolve(t.TempDir())
		sourceRoot = filepath.Join(dir, "downloads")
		libraryRoot = filepath.Join(dir, "library")
		_ = os.MkdirAll(sourceRoot, 0o777)
		writeFile(t, filepath.Join(sourceRoot, "Show - 01.mkv"), "media")
		var seen []*string
		PlaceEpisodeSubtitlesFunc = func(sourceVideo, destinationVideo string, opts subtitles.PlaceSubtitleOptions) subtitles.MappedSubtitleResult {
			seen = append(seen, opts.OriginalLanguage)
			return subtitles.MappedSubtitleResult{
				SubtitleCollisions: []subtitles.Collision{{Video: "v", Sources: []string{"a", "b"}, Normalized: "n"}},
			}
		}
		result = OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", tc.extra), NewMappedSeriesOptions())
		if len(result.Errors) != 0 || len(seen) != 1 || !equalStrPtr(seen[0], tc.want) || len(result.SubtitleCollisions) != 1 {
			t.Fatalf("extra %v seen=%v result=%+v", tc.extra, seen, result)
		}
	}
	PlaceEpisodeSubtitlesFunc = origPlace
}

func strPtr(s string) *string { return &s }

func equalStrPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func TestMappedZhBilingualAndNotesAndCollisionsAndLoneVobsub(t *testing.T) {
	// zh bilingual resolves to english
	sourceRoot, libraryRoot := mappedArgs(t)
	writeFile(t, filepath.Join(sourceRoot, "Show - 01.mkv"), "media")
	subtitle := filepath.Join(sourceRoot, "Show - 01.cht&eng.srt")
	writeFile(t, subtitle, "sub")
	result := OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", map[string]any{"original_language": "zh"}), NewMappedSeriesOptions())
	destSub := filepath.Join(seriesSeason(libraryRoot), "Show - 01.en.srt")
	if len(result.Errors) != 0 || !hasPair(result.Subtitles.Placed, subtitle, destSub) || !fileops.IsFile(destSub) {
		t.Fatalf("result = %+v", result)
	}

	// ja native note
	dir := fileops.Resolve(t.TempDir())
	sourceRoot = filepath.Join(dir, "downloads")
	libraryRoot = filepath.Join(dir, "library")
	_ = os.MkdirAll(sourceRoot, 0o777)
	writeFile(t, filepath.Join(sourceRoot, "Show - 01.mkv"), "media")
	writeFile(t, filepath.Join(sourceRoot, "Show - 01.jpn.srt"), "sub")
	result = OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", map[string]any{"original_language": "ja"}), NewMappedSeriesOptions())
	destination := filepath.Join(seriesSeason(libraryRoot), "Show - 01.mkv")
	if len(result.Errors) != 0 || len(result.SubtitleLocaleNotes) != 1 ||
		result.SubtitleLocaleNotes[0].Video != destination || result.SubtitleLocaleNotes[0].Note != "native_only_possible_sdh" ||
		!fileops.IsFile(filepath.Join(seriesSeason(libraryRoot), "Show - 01.ja.srt")) {
		t.Fatalf("notes result = %+v", result)
	}

	// subtitle collisions surfaced
	dir = fileops.Resolve(t.TempDir())
	sourceRoot = filepath.Join(dir, "downloads")
	libraryRoot = filepath.Join(dir, "library")
	_ = os.MkdirAll(sourceRoot, 0o777)
	writeFile(t, filepath.Join(sourceRoot, "Show - 01.mkv"), "media")
	traditional := filepath.Join(sourceRoot, "Show - 01.cht.srt")
	canonical := filepath.Join(sourceRoot, "Show - 01.zh-hant.srt")
	writeFile(t, traditional, "trad")
	writeFile(t, canonical, "canonical")
	opts := NewMappedSeriesOptions()
	result = OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), opts)
	if len(result.SubtitleCollisions) != 1 || !strings.HasSuffix(result.SubtitleCollisions[0].Normalized, "Show - 01.zh-hant.srt") {
		t.Fatalf("collisions = %+v", result.SubtitleCollisions)
	}
	nameSet := map[string]bool{}
	for _, s := range result.SubtitleCollisions[0].Sources {
		nameSet[filepath.Base(s)] = true
	}
	if len(nameSet) != 2 || !nameSet["Show - 01.cht.srt"] || !nameSet["Show - 01.zh-hant.srt"] {
		t.Fatalf("sources = %v", result.SubtitleCollisions[0].Sources)
	}

	// lone vobsub unpaired, not swept to EXTRA
	dir = fileops.Resolve(t.TempDir())
	sourceRoot = filepath.Join(dir, "downloads")
	libraryRoot = filepath.Join(dir, "library")
	_ = os.MkdirAll(sourceRoot, 0o777)
	writeFile(t, filepath.Join(sourceRoot, "Show - 01.mkv"), "media")
	lone := filepath.Join(sourceRoot, "Show - 01.chs.idx")
	writeFile(t, lone, "idx")
	result = OrganizeMappedSeries(sourceRoot, libraryRoot, mapFor(t, 2, 3, "Show - 01.mkv", nil), NewMappedSeriesOptions())
	seriesDir := filepath.Join(libraryRoot, "Show (2026) [tmdbid-123]")
	if len(result.Errors) != 0 || len(result.Subtitles.Placed) != 0 || !reflect.DeepEqual(result.Subtitles.Unpaired, []string{lone}) ||
		len(result.Extras) != 0 || !fileops.Exists(lone) || fileops.Exists(filepath.Join(seriesDir, "EXTRA")) {
		t.Fatalf("lone result = %+v", result)
	}

	// all mapped videos organize unchanged
	dir = fileops.Resolve(t.TempDir())
	sourceRoot = filepath.Join(dir, "downloads")
	libraryRoot = filepath.Join(dir, "library")
	_ = os.MkdirAll(sourceRoot, 0o777)
	writeFile(t, filepath.Join(sourceRoot, "Show - 01.mkv"), "one")
	value := map[string]any{
		"series":   map[string]any{"title": "Show", "year": 2026, "tmdb_id": 123},
		"episodes": []any{map[string]any{"file": "Show - 01.mkv", "season": 1, "episode": 1, "title": "One"}},
	}
	m, err := mapping.FromDict(value)
	if err != nil {
		t.Fatal(err)
	}
	opts = NewMappedSeriesOptions()
	result = OrganizeMappedSeries(sourceRoot, libraryRoot, m, opts)
	if len(result.Errors) != 0 || len(result.FilesPlaced) != 1 {
		t.Fatalf("result = %+v", result)
	}
}
