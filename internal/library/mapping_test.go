package library

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/markmybytes/media-curator/internal/output"
)

func validMap() map[string]any {
	return map[string]any{
		"series": map[string]any{"title": "Show", "year": 2026, "tmdb_id": 123},
		"episodes": []any{
			map[string]any{"file": "Show - 01.mkv", "season": 1, "episode": 1, "title": "One"},
			map[string]any{"file": "Show - SP01.mkv", "season": 0, "episode": 2, "title": "Special"},
		},
	}
}

func semanticEqual(t *testing.T, a, b any) bool {
	t.Helper()
	aj, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	bj, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var av, bv any
	if err := json.Unmarshal(aj, &av); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(bj, &bv); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(av, bv)
}

func TestValidMapRoundTrip(t *testing.T) {
	episodeMap, err := FromDict(validMap())
	if err != nil {
		t.Fatal(err)
	}
	if episodeMap.Series.Title != "Show" || episodeMap.Episodes[1].Season != 0 {
		t.Fatalf("bad map: %+v", episodeMap)
	}
	if !semanticEqual(t, ToDict(episodeMap), validMap()) {
		t.Fatalf("round trip mismatch")
	}
}

func TestLoadJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "episode-map.json")
	data, _ := json.Marshal(validMap())
	_ = os.WriteFile(path, data, 0o666)
	episodeMap, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if episodeMap.Series.TmdbID == nil || *episodeMap.Series.TmdbID != 123 {
		t.Fatalf("tmdb %+v", episodeMap.Series.TmdbID)
	}
}

func TestOriginalLanguageRoundTrip(t *testing.T) {
	value := validMap()
	value["series"].(map[string]any)["original_language"] = "ja"
	episodeMap, err := FromDict(value)
	if err != nil {
		t.Fatal(err)
	}
	if episodeMap.Series.OriginalLanguage == nil || *episodeMap.Series.OriginalLanguage != "ja" {
		t.Fatal("language missing")
	}
	dict := ToDict(episodeMap)
	seriesJSON, _ := json.Marshal(dict.Series)
	var series map[string]any
	_ = json.Unmarshal(seriesJSON, &series)
	if !reflect.DeepEqual(series, map[string]any{
		"title": "Show", "year": float64(2026), "tmdb_id": float64(123), "original_language": "ja",
	}) {
		t.Fatalf("series = %v", series)
	}
}

func TestOriginalLanguageAbsent(t *testing.T) {
	episodeMap, err := FromDict(validMap())
	if err != nil {
		t.Fatal(err)
	}
	if episodeMap.Series.OriginalLanguage != nil {
		t.Fatal("expected nil language")
	}
	seriesJSON, _ := json.Marshal(ToDict(episodeMap).Series)
	var series map[string]any
	_ = json.Unmarshal(seriesJSON, &series)
	if _, ok := series["original_language"]; ok {
		t.Fatal("unexpected original_language")
	}
}

func TestInvalidOriginalLanguageRejected(t *testing.T) {
	for _, value := range []any{"JA", "jpn", "j", "", 12} {
		m := validMap()
		m["series"].(map[string]any)["original_language"] = value
		_, err := FromDict(m)
		if err == nil || !strings.Contains(err.Error(), "series.original_language") {
			t.Fatalf("value %v err = %v", value, err)
		}
	}
}

func TestValidationErrors(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(map[string]any)
		message string
	}{
		{"duplicate season episode", func(m map[string]any) {
			m["episodes"].([]any)[1] = map[string]any{"file": "Show - SP01.mkv", "season": 1, "episode": 1, "title": "Duplicate"}
		}, "season/episode pairs must be unique"},
		{"absolute file", func(m map[string]any) {
			m["episodes"].([]any)[0].(map[string]any)["file"] = "/outside/Show.mkv"
		}, "safe relative path"},
		{"duplicate basename", func(m map[string]any) {
			m["episodes"].([]any)[1].(map[string]any)["file"] = "nested/Show - 01.mkv"
		}, "basenames must be unique"},
		{"blank title", func(m map[string]any) {
			m["episodes"].([]any)[0].(map[string]any)["title"] = "   "
		}, "title must be a non-empty string"},
		{"episode end before episode", func(m map[string]any) {
			m["episodes"].([]any)[0].(map[string]any)["episode_end"] = 0
		}, "episode_end must be >= episode"},
		{"negative episode end", func(m map[string]any) {
			m["episodes"].([]any)[0].(map[string]any)["episode_end"] = -1
		}, "non-negative integer"},
	}
	for _, c := range cases {
		m := validMap()
		c.mutate(m)
		_, err := FromDict(m)
		if err == nil || !strings.Contains(err.Error(), c.message) {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
}

func TestEpisodeEndRoundTrip(t *testing.T) {
	value := validMap()
	value["episodes"].([]any)[0].(map[string]any)["episode_end"] = 3
	episodeMap, err := FromDict(value)
	if err != nil {
		t.Fatal(err)
	}
	if episodeMap.Episodes[0].EpisodeEnd == nil || *episodeMap.Episodes[0].EpisodeEnd != 3 {
		t.Fatal("episode_end")
	}
	if episodeMap.Episodes[1].EpisodeEnd != nil {
		t.Fatal("second episode_end should be nil")
	}
	if !semanticEqual(t, ToDict(episodeMap), value) {
		t.Fatal("round trip")
	}
}

func TestOverlappingRanges(t *testing.T) {
	value := map[string]any{
		"series": map[string]any{"title": "Show"},
		"episodes": []any{
			map[string]any{"file": "Show - 01-03.mkv", "season": 1, "episode": 1, "episode_end": 3, "title": "Batch one"},
			map[string]any{"file": "Show - 03-04.mkv", "season": 1, "episode": 3, "episode_end": 4, "title": "Batch two"},
		},
	}
	_, err := FromDict(value)
	if err == nil || !strings.Contains(err.Error(), "episode ranges must not overlap") {
		t.Fatalf("err = %v", err)
	}
	// single inside range
	value = map[string]any{
		"series": map[string]any{"title": "Show"},
		"episodes": []any{
			map[string]any{"file": "Show - 01-02.mkv", "season": 1, "episode": 1, "episode_end": 2, "title": "Batch"},
			map[string]any{"file": "Show - 02.mkv", "season": 1, "episode": 2, "title": "Single"},
		},
	}
	if _, err := FromDict(value); err == nil || !strings.Contains(err.Error(), "episode ranges must not overlap") {
		t.Fatalf("err = %v", err)
	}
	// adjacent + other seasons allowed
	value = map[string]any{
		"series": map[string]any{"title": "Show"},
		"episodes": []any{
			map[string]any{"file": "Show - 01-02.mkv", "season": 1, "episode": 1, "episode_end": 2, "title": "Batch one"},
			map[string]any{"file": "Show - 03-04.mkv", "season": 1, "episode": 3, "episode_end": 4, "title": "Batch two"},
			map[string]any{"file": "Show - S00E01.mkv", "season": 0, "episode": 1, "episode_end": 2, "title": "Special"},
		},
	}
	episodeMap, err := FromDict(value)
	if err != nil {
		t.Fatal(err)
	}
	if len(episodeMap.Episodes) != 3 {
		t.Fatal("expected 3 episodes")
	}
}

func TestLoadFromOutputDecodedJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "map.json")
	_ = os.WriteFile(path, []byte(`{"series":{"title":"S"},"episodes":[{"file":"a.mkv","season":0,"episode":0,"title":"T"}]}`), 0o666)
	decoded, err := output.Decode([]byte(`{"series":{"title":"S"},"episodes":[{"file":"a.mkv","season":0,"episode":0,"title":"T"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := FromDict(decoded); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Fatal(err)
	}
}

func TestMissingFileLoadError(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "absent.json"))
	if err == nil || !strings.Contains(err.Error(), "cannot read episode map") {
		t.Fatalf("err = %v", err)
	}
}
