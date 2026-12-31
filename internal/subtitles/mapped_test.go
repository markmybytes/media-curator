package subtitles

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/mapping"
)

func episodeMap(t *testing.T, file string, season int) *mapping.EpisodeMap {
	t.Helper()
	value := map[string]any{
		"series": map[string]any{"title": "Show", "year": 2026, "tmdb_id": 123},
		"episodes": []any{
			map[string]any{"file": file, "season": season, "episode": 3, "title": "Episode"},
		},
	}
	episodeMap, err := mapping.FromDict(value)
	if err != nil {
		t.Fatal(err)
	}
	return episodeMap
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
		t.Fatal(err)
	}
}

func TestPlaceEpisodeSubtitles(t *testing.T) {
	dir := t.TempDir()
	sourceVideo := filepath.Join(dir, "downloads", "Show - 01.mkv")
	write(t, sourceVideo, "")
	subtitle := filepath.Join(dir, "downloads", "Show - 01.cht.srt")
	write(t, subtitle, "1\n00:00:00,000 --> 00:00:01,000\nHello\n")
	destinationVideo := filepath.Join(dir, "library", "Show - 01.mkv")
	result := PlaceEpisodeSubtitles(sourceVideo, destinationVideo, PlaceSubtitleOptions{TransferMode: "move"})
	destination := filepath.Join(dir, "library", "Show - 01.zh-hant.srt")
	if len(result.Errors) != 0 || len(result.Placed) != 1 || result.Placed[0].Source != subtitle || result.Placed[0].Destination != destination {
		t.Fatalf("result = %+v", result)
	}
	if fileops.Exists(subtitle) || !fileops.IsFile(destination) {
		t.Fatal("files wrong")
	}
}

func TestPlaceEpisodeSubtitlesUnderscoreDashNoVideo(t *testing.T) {
	dir := t.TempDir()
	sourceRoot := filepath.Join(dir, "staging")
	_ = os.MkdirAll(sourceRoot, 0o777)
	sourceVideo := filepath.Join(sourceRoot, "Show - 01.mkv")
	underscore := filepath.Join(sourceRoot, "Show - 01_chs.ass")
	dash := filepath.Join(sourceRoot, "Show - 01 - signs.ass")
	write(t, underscore, "simp")
	write(t, dash, "signs")
	destinationVideo := filepath.Join(dir, "library", "Show - 01.mkv")
	result := PlaceEpisodeSubtitles(sourceVideo, destinationVideo, PlaceSubtitleOptions{TransferMode: "move"})
	if len(result.Errors) != 0 || len(result.Placed) != 2 {
		t.Fatalf("result = %+v", result)
	}
	want := []fileops.Pair{
		{Source: dash, Destination: filepath.Join(dir, "library", "Show - 01.signs.ass")},
		{Source: underscore, Destination: filepath.Join(dir, "library", "Show - 01.zh-hans.ass")},
	}
	if !reflect.DeepEqual(result.Placed, want) {
		t.Fatalf("placed = %+v", result.Placed)
	}
	if fileops.Exists(underscore) || fileops.Exists(dash) {
		t.Fatal("sources kept")
	}
}

func TestPlaceEpisodeSubtitlesMissingParent(t *testing.T) {
	dir := t.TempDir()
	sourceVideo := filepath.Join(dir, "gone", "Show - 01.mkv")
	destinationVideo := filepath.Join(dir, "library", "Show - 01.mkv")
	result := PlaceEpisodeSubtitles(sourceVideo, destinationVideo, PlaceSubtitleOptions{})
	if len(result.Placed) != 0 || len(result.Errors) != 0 {
		t.Fatalf("result = %+v", result)
	}
}

func TestPlaceEpisodeSubtitlesUnpairedAndVobsub(t *testing.T) {
	dir := t.TempDir()
	sourceVideo := filepath.Join(dir, "Show - 01.mkv")
	write(t, sourceVideo, "")
	other := filepath.Join(dir, "Other - 01.cht.srt")
	write(t, other, "")
	result := PlaceEpisodeSubtitles(sourceVideo, filepath.Join(dir, "library", "Show - 01.mkv"), PlaceSubtitleOptions{})
	if len(result.Placed) != 0 || len(result.Errors) != 0 || len(result.Unpaired) != 0 {
		t.Fatalf("unpaired result = %+v", result)
	}

	dir = t.TempDir()
	sourceVideo = filepath.Join(dir, "Show - 01.mkv")
	write(t, sourceVideo, "")
	idx := filepath.Join(dir, "Show - 01.chs.idx")
	sub := filepath.Join(dir, "Show - 01.chs.sub")
	write(t, idx, "idx")
	write(t, sub, "sub")
	result = PlaceEpisodeSubtitles(sourceVideo, filepath.Join(dir, "library", "Show - 01.mkv"), PlaceSubtitleOptions{})
	if len(result.Errors) != 0 || len(result.Placed) != 2 {
		t.Fatalf("vobsub result = %+v", result)
	}
	want := []fileops.Pair{
		{Source: idx, Destination: filepath.Join(dir, "library", "Show - 01.zh-hans.idx")},
		{Source: sub, Destination: filepath.Join(dir, "library", "Show - 01.zh-hans.sub")},
	}
	if !reflect.DeepEqual(result.Placed, want) {
		t.Fatalf("vobsub placed = %+v", result.Placed)
	}
}

func TestPlaceEpisodeSubtitlesCollision(t *testing.T) {
	dir := t.TempDir()
	sourceVideo := filepath.Join(dir, "Show - 01.mkv")
	write(t, sourceVideo, "")
	winner := filepath.Join(dir, "Show - 01.chs.srt")
	loser := filepath.Join(dir, "Show - 01.sc.srt")
	write(t, winner, "win")
	write(t, loser, "lose")
	destinationVideo := filepath.Join(dir, "library", "Show - 01.mkv")
	result := PlaceEpisodeSubtitles(sourceVideo, destinationVideo, PlaceSubtitleOptions{})
	destination := filepath.Join(dir, "library", "Show - 01.zh-hans.srt")
	if len(result.Errors) != 0 || len(result.Placed) != 1 || result.Placed[0].Source != winner || result.Placed[0].Destination != destination {
		t.Fatalf("result = %+v", result)
	}
	if !reflect.DeepEqual(result.Skipped, []string{loser}) {
		t.Fatalf("skipped = %v", result.Skipped)
	}
	want := []Collision{{Video: destinationVideo, Sources: []string{winner, loser}, Normalized: "Show - 01.zh-hans.srt"}}
	if !reflect.DeepEqual(result.SubtitleCollisions, want) {
		t.Fatalf("collisions = %+v", result.SubtitleCollisions)
	}
	if !fileops.Exists(loser) {
		t.Fatal("loser removed")
	}
}

func TestLoneVobsubUnpaired(t *testing.T) {
	dir := t.TempDir()
	sourceVideo := filepath.Join(dir, "Show - 01.mkv")
	write(t, sourceVideo, "")
	lone := filepath.Join(dir, "Show - 01.chs.idx")
	write(t, lone, "idx")
	result := PlaceEpisodeSubtitles(sourceVideo, filepath.Join(dir, "library", "Show - 01.mkv"), PlaceSubtitleOptions{})
	if len(result.Placed) != 0 || len(result.Errors) != 0 || !reflect.DeepEqual(result.Unpaired, []string{lone}) {
		t.Fatalf("result = %+v", result)
	}
}

func TestPlaceStagedSubtitles(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	subs := filepath.Join(staging, "subs")
	_ = os.MkdirAll(subs, 0o777)
	candidate := filepath.Join(dir, "candidate")
	names := []string{"Show - 01.cht.srt", "Show - 01_chs.ass", "Show - 01 - signs.ass"}
	var subtitles []string
	for _, name := range names {
		p := filepath.Join(subs, name)
		write(t, p, "subtitle")
		subtitles = append(subtitles, p)
	}
	result := PlaceStagedSubtitles(staging, candidate, episodeMap(t, "Show - 01.mkv", 2), false)
	season := filepath.Join(candidate, "Show (2026) [tmdbid-123]", "Season 02")
	expected := map[string]string{
		"Show - 01.cht.srt":     "Show - 01.zh-hant.srt",
		"Show - 01_chs.ass":     "Show - 01.zh-hans.ass",
		"Show - 01 - signs.ass": "Show - 01.signs.ass",
	}
	if len(result.Errors) != 0 || len(result.Unpaired) != 0 || len(result.Placed) != len(names) {
		t.Fatalf("result = %+v", result)
	}
	// Python sorted(subtitles)
	sortedSubs := append([]string{}, subtitles...)
	for i := 0; i < len(sortedSubs); i++ {
		for j := i + 1; j < len(sortedSubs); j++ {
			if sortedSubs[j] < sortedSubs[i] {
				sortedSubs[i], sortedSubs[j] = sortedSubs[j], sortedSubs[i]
			}
		}
	}
	for i, sub := range sortedSubs {
		wantDest := filepath.Join(season, expected[filepath.Base(sub)])
		if result.Placed[i].Source != sub || result.Placed[i].Destination != wantDest {
			t.Fatalf("placed[%d] = %+v want %s", i, result.Placed[i], wantDest)
		}
		if fileops.Exists(sub) {
			t.Fatal("source kept")
		}
	}
}

func TestPlaceStagedSubtitlesNestedAndUnpaired(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(filepath.Join(staging, "subs"), 0o777)
	_ = os.MkdirAll(filepath.Join(staging, "Show"), 0o777)
	write(t, filepath.Join(staging, "Show", "Show - 01.mkv"), "media")
	subtitle := filepath.Join(staging, "subs", "Show - 01.cht.srt")
	write(t, subtitle, "subtitle")
	result := PlaceStagedSubtitles(staging, filepath.Join(dir, "candidate"), episodeMap(t, "Show/Show - 01.mkv", 2), false)
	destination := filepath.Join(dir, "candidate", "Show (2026) [tmdbid-123]", "Season 02", "Show - 01.zh-hant.srt")
	if len(result.Errors) != 0 || len(result.Placed) != 1 || result.Placed[0].Destination != destination {
		t.Fatalf("result = %+v", result)
	}
	data, _ := os.ReadFile(destination)
	if string(data) != "subtitle" {
		t.Fatal("content")
	}

	// unpaired
	dir = t.TempDir()
	staging = filepath.Join(dir, "staging")
	_ = os.MkdirAll(filepath.Join(staging, "subs"), 0o777)
	write(t, filepath.Join(staging, "Show - 01.mkv"), "media")
	paired := filepath.Join(staging, "subs", "Show - 01.cht.srt")
	unpaired := filepath.Join(staging, "subs", "Other.cht.srt")
	write(t, paired, "subtitle")
	write(t, unpaired, "subtitle")
	result = PlaceStagedSubtitles(staging, filepath.Join(dir, "candidate"), episodeMap(t, "Show - 01.mkv", 2), false)
	if len(result.Errors) != 0 || !reflect.DeepEqual(result.Unpaired, []string{unpaired}) || fileops.Exists(paired) || !fileops.Exists(unpaired) {
		t.Fatalf("unpaired result = %+v", result)
	}
}

func TestPlaceStagedSubtitlesConflictAndDryRun(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(filepath.Join(staging, "subs"), 0o777)
	subtitle := filepath.Join(staging, "subs", "Show - 01.cht.srt")
	write(t, subtitle, "new")
	destination := filepath.Join(dir, "candidate", "Show (2026) [tmdbid-123]", "Season 02", "Show - 01.zh-hant.srt")
	write(t, destination, "old")
	result := PlaceStagedSubtitles(staging, filepath.Join(dir, "candidate"), episodeMap(t, "Show - 01.mkv", 2), false)
	if len(result.Placed) != 0 || len(result.Errors) != 1 || result.Errors[0] != "Subtitle destination conflict: "+destination {
		t.Fatalf("result = %+v", result)
	}

	// dry run
	dir = t.TempDir()
	staging = filepath.Join(dir, "staging")
	_ = os.MkdirAll(filepath.Join(staging, "subs"), 0o777)
	subtitle = filepath.Join(staging, "subs", "Show - 01.cht.srt")
	write(t, subtitle, "subtitle")
	candidate := filepath.Join(dir, "candidate")
	result = PlaceStagedSubtitles(staging, candidate, episodeMap(t, "Show - 01.mkv", 2), true)
	expected := filepath.Join(candidate, "Show (2026) [tmdbid-123]", "Season 02", "Show - 01.zh-hant.srt")
	if len(result.Errors) != 0 || len(result.Placed) != 1 || result.Placed[0].Destination != expected {
		t.Fatalf("dry result = %+v", result)
	}
	if fileops.Exists(candidate) || !fileops.Exists(subtitle) {
		t.Fatal("dry run wrote")
	}
}

func TestPlaceStagedSubtitlesExistingHardlinkAndPrefersSubs(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(filepath.Join(staging, "subs"), 0o777)
	subtitle := filepath.Join(staging, "subs", "Show - 01.cht.srt")
	write(t, subtitle, "subtitle")
	destination := filepath.Join(dir, "candidate", "Show (2026) [tmdbid-123]", "Season 02", "Show - 01.zh-hant.srt")
	_ = os.MkdirAll(filepath.Dir(destination), 0o777)
	if err := os.Link(subtitle, destination); err != nil {
		t.Skipf("hardlink unsupported: %v", err)
	}
	result := PlaceStagedSubtitles(staging, filepath.Join(dir, "candidate"), episodeMap(t, "Show - 01.mkv", 2), false)
	if len(result.Errors) != 0 || len(result.Placed) != 0 || !reflect.DeepEqual(result.Skipped, []string{destination}) {
		t.Fatalf("result = %+v", result)
	}

	// subs copy wins over sidecar duplicate
	dir = t.TempDir()
	staging = filepath.Join(dir, "staging")
	_ = os.MkdirAll(filepath.Join(staging, "subs"), 0o777)
	write(t, filepath.Join(staging, "Show - 01.mkv"), "media")
	preferred := filepath.Join(staging, "subs", "Show - 01.chs.srt")
	duplicate := filepath.Join(staging, "Show - 01.chs.srt")
	write(t, preferred, "subs")
	write(t, duplicate, "sidecar")
	result = PlaceStagedSubtitles(staging, filepath.Join(dir, "candidate"), episodeMap(t, "Show - 01.mkv", 2), false)
	dest := filepath.Join(dir, "candidate", "Show (2026) [tmdbid-123]", "Season 02", "Show - 01.zh-hans.srt")
	if len(result.Errors) != 0 || len(result.Placed) != 1 || result.Placed[0].Source != preferred || result.Placed[0].Destination != dest {
		t.Fatalf("result = %+v", result)
	}
	if !reflect.DeepEqual(result.Skipped, []string{duplicate}) || len(result.Unpaired) != 0 {
		t.Fatalf("skipped=%v unpaired=%v", result.Skipped, result.Unpaired)
	}
}

func TestPlaceStagedSubtitlesLocaleNormalizationAndFlags(t *testing.T) {
	cases := map[string]string{
		"Show - 01.cht.srt": "Show - 01.zh-hant.srt",
		"Show - 01.CHT.srt": "Show - 01.zh-hant.srt",
		"Show - 01.chs.srt": "Show - 01.zh-hans.srt",
		"Show - 01.eng.srt": "Show - 01.en.srt",
		"Show - 01.foo.srt": "Show - 01.foo.srt",
	}
	for subtitleName, expectedName := range cases {
		dir := t.TempDir()
		staging := filepath.Join(dir, "staging")
		_ = os.MkdirAll(filepath.Join(staging, "subs"), 0o777)
		subtitle := filepath.Join(staging, "subs", subtitleName)
		write(t, subtitle, "subtitle")
		result := PlaceStagedSubtitles(staging, filepath.Join(dir, "candidate"), episodeMap(t, "Show - 01.mkv", 2), false)
		destination := filepath.Join(dir, "candidate", "Show (2026) [tmdbid-123]", "Season 02", expectedName)
		if len(result.Errors) != 0 || len(result.Placed) != 1 || result.Placed[0].Destination != destination {
			t.Errorf("%s result = %+v", subtitleName, result)
		}
	}
}

func TestPlaceStagedSubtitlesVobsubCollision(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	_ = os.MkdirAll(filepath.Join(staging, "subs"), 0o777)
	idx := filepath.Join(staging, "subs", "Show - 01.chs.idx")
	sub := filepath.Join(staging, "subs", "Show - 01.chs.sub")
	loser := filepath.Join(staging, "subs", "Show - 01.sc.idx")
	loserSub := filepath.Join(staging, "subs", "Show - 01.sc.sub")
	for _, p := range []string{idx, sub} {
		write(t, p, "win")
	}
	for _, p := range []string{loser, loserSub} {
		write(t, p, "lose")
	}
	result := PlaceStagedSubtitles(staging, filepath.Join(dir, "candidate"), episodeMap(t, "Show - 01.mkv", 2), false)
	season := filepath.Join(dir, "candidate", "Show (2026) [tmdbid-123]", "Season 02")
	wantPlaced := []fileops.Pair{
		{Source: idx, Destination: filepath.Join(season, "Show - 01.zh-hans.idx")},
		{Source: sub, Destination: filepath.Join(season, "Show - 01.zh-hans.sub")},
	}
	if len(result.Errors) != 0 || !reflect.DeepEqual(result.Placed, wantPlaced) {
		t.Fatalf("result = %+v", result)
	}
	if !reflect.DeepEqual(result.Skipped, []string{loser, loserSub}) {
		t.Fatalf("skipped = %v", result.Skipped)
	}
	wantCollision := []Collision{{
		Video:      filepath.Join(season, "Show - 01.mkv"),
		Sources:    []string{idx, sub, loser, loserSub},
		Normalized: "Show - 01.zh-hans.idx",
	}}
	if !reflect.DeepEqual(result.SubtitleCollisions, wantCollision) {
		t.Fatalf("collisions = %+v", result.SubtitleCollisions)
	}
}
