package library_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	lib "github.com/markmybytes/media-curator/internal/library"
	"github.com/markmybytes/media-curator/internal/organize"
)

func episodeMap(episodeEnd *int64) *lib.EpisodeMap {
	episode := map[string]any{
		"file": "Show - 01.mkv", "season": 2, "episode": 3, "title": "Episode", "tmdb_episode_id": 456,
	}
	if episodeEnd != nil {
		episode["episode_end"] = *episodeEnd
	}
	value := map[string]any{
		"series":   map[string]any{"title": "Show", "year": 2026, "tmdb_id": 123},
		"episodes": []any{episode},
	}
	m, err := lib.FromDict(value)
	if err != nil {
		panic(err)
	}
	return m
}

func TestVerifyOrganizedLibrary(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "downloads")
	library := filepath.Join(dir, "library")
	_ = os.MkdirAll(source, 0o777)
	_ = os.WriteFile(filepath.Join(source, "Show - 01.mkv"), []byte("media"), 0o666)
	m := episodeMap(nil)
	organize.OrganizeMappedSeries(source, library, m, organize.NewMappedSeriesOptions())
	seriesName, _ := lib.SeriesDirectoryName(m.Series)
	candidate := filepath.Join(library, seriesName)
	result := lib.VerifyMappedLibrary(candidate, m)
	if len(result.Errors) != 0 || len(result.Checked) != 1 {
		t.Fatalf("result = %+v", result)
	}
}

func TestVerifyDetectsWrittenNFO(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "downloads")
	library := filepath.Join(dir, "library")
	_ = os.MkdirAll(source, 0o777)
	_ = os.WriteFile(filepath.Join(source, "Show - 01.mkv"), []byte("media"), 0o666)
	m := episodeMap(nil)
	organize.OrganizeMappedSeries(source, library, m, organize.NewMappedSeriesOptions())
	nfo := filepath.Join(library, "Show (2026) [tmdbid-123]", "Season 02", "Show - 01.nfo")
	_ = os.WriteFile(nfo, []byte(
		"<episodedetails><title>Episode</title><season>2</season>"+
			`<episode>99</episode><uniqueid type="tmdb">456</uniqueid></episodedetails>`), 0o666)
	seriesName, _ := lib.SeriesDirectoryName(m.Series)
	result := lib.VerifyMappedLibrary(filepath.Join(library, seriesName), m)
	found := false
	for _, err := range result.Errors {
		if strings.Contains(err, "episode='99'") {
			found = true
		}
	}
	if !found {
		t.Fatalf("errors = %v", result.Errors)
	}
}

func writeNFO(t *testing.T, candidate, body string) {
	t.Helper()
	season := filepath.Join(candidate, "Season 02")
	_ = os.MkdirAll(season, 0o777)
	_ = os.WriteFile(filepath.Join(season, "Show - 01.mkv"), []byte("media"), 0o666)
	_ = os.WriteFile(filepath.Join(season, "Show - 01.nfo"), []byte(body), 0o666)
}

func nfoBody(episodeEnd string) string {
	endTag := ""
	if episodeEnd != "" {
		endTag = "<episodenumberend>" + episodeEnd + "</episodenumberend>"
	}
	return "<episodedetails><title>Episode</title><season>2</season>" +
		"<episode>3</episode>" + endTag +
		`<uniqueid type="tmdb">456</uniqueid></episodedetails>`
}

func TestVerifyEpisodeEndCases(t *testing.T) {
	dir := t.TempDir()
	four := int64(4)
	candidate := filepath.Join(dir, "Show (2026) [tmdbid-123]")
	writeNFO(t, candidate, nfoBody("4"))
	if result := lib.VerifyMappedLibrary(candidate, episodeMap(&four)); len(result.Errors) != 0 {
		t.Fatalf("matching errors = %v", result.Errors)
	}
	writeNFO(t, candidate, nfoBody("5"))
	if result := lib.VerifyMappedLibrary(candidate, episodeMap(&four)); !contains(result.Errors, "episodenumberend=5") {
		t.Fatalf("mismatch errors = %v", result.Errors)
	}
	writeNFO(t, candidate, nfoBody(""))
	if result := lib.VerifyMappedLibrary(candidate, episodeMap(&four)); !contains(result.Errors, "episodenumberend missing") {
		t.Fatalf("missing errors = %v", result.Errors)
	}
	writeNFO(t, candidate, nfoBody("four"))
	if result := lib.VerifyMappedLibrary(candidate, episodeMap(&four)); !contains(result.Errors, "expected integer") {
		t.Fatalf("non-int errors = %v", result.Errors)
	}
	writeNFO(t, candidate, nfoBody("4"))
	if result := lib.VerifyMappedLibrary(candidate, episodeMap(nil)); !contains(result.Errors, "expected no tag") {
		t.Fatalf("unexpected errors = %v", result.Errors)
	}
}

func contains(list []string, substring string) bool {
	for _, item := range list {
		if strings.Contains(item, substring) {
			return true
		}
	}
	return false
}
