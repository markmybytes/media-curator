package nfo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/mapping"
)

func TestGenerateNFOContent(t *testing.T) {
	content := GenerateNFOContent("Episode Title", 1, 5, nil, nil)
	for _, want := range []string{
		`<?xml version="1.0"`, "<episodedetails>", "<title>Episode Title</title>",
		"<episode>5</episode>", "<season>1</season>", "</episodedetails>",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("content missing %q: %s", want, content)
		}
	}
	escaped := GenerateNFOContent("Episode & Title", 2, 10, nil, nil)
	if !strings.Contains(escaped, "<title>Episode &amp; Title</title>") {
		t.Errorf("escaped = %s", escaped)
	}
	exact := `<?xml version="1.0" encoding="utf-8" standalone="yes"?><episodedetails><title>T</title><episode>2</episode><season>1</season></episodedetails>`
	if got := GenerateNFOContent("T", 1, 2, nil, nil); got != exact {
		t.Errorf("exact mismatch:\n got %s\nwant %s", got, exact)
	}
	withEnd := GenerateNFOContent("T", 1, 2, nil, int64Ptr(4))
	if !strings.Contains(withEnd, "<episode>2</episode><episodenumberend>4</episodenumberend><season>1</season>") {
		t.Errorf("withEnd = %s", withEnd)
	}
	withID := GenerateNFOContent("T", 1, 2, int64Ptr(456), nil)
	if !strings.Contains(withID, `<uniqueid type="tmdb">456</uniqueid>`) {
		t.Errorf("withID = %s", withID)
	}
}

func int64Ptr(v int64) *int64 { return &v }

func TestGenerateEpisodeNFOS(t *testing.T) {
	dir := t.TempDir()
	videos := []string{
		filepath.Join(dir, "episode1.mkv"),
		filepath.Join(dir, "episode2.mkv"),
		filepath.Join(dir, "episode3.mkv"),
	}
	for _, v := range videos {
		_ = os.WriteFile(v, nil, 0o666)
	}
	config := NewNFOConfig(1)
	result := GenerateEpisodeNFOS(videos, config)
	if len(result.Created) != 3 || len(result.Errors) != 0 {
		t.Fatalf("result = %+v", result)
	}
	for i, video := range videos {
		nfo := fileops.WithSuffix(video, ".nfo")
		data, err := os.ReadFile(nfo)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "<episode>"+string(rune('1'+i))+"</episode>") ||
			!strings.Contains(string(data), "<season>1</season>") {
			t.Errorf("nfo %d = %s", i, data)
		}
	}

	// episode start offset
	dir2 := t.TempDir()
	videos2 := []string{filepath.Join(dir2, "episode1.mkv"), filepath.Join(dir2, "episode2.mkv")}
	for _, v := range videos2 {
		_ = os.WriteFile(v, nil, 0o666)
	}
	config2 := NFOConfig{Season: 2, EpisodeStart: 5}
	GenerateEpisodeNFOS(videos2, config2)
	data1, _ := os.ReadFile(fileops.WithSuffix(videos2[0], ".nfo"))
	data2, _ := os.ReadFile(fileops.WithSuffix(videos2[1], ".nfo"))
	if !strings.Contains(string(data1), "<episode>5</episode>") || !strings.Contains(string(data2), "<episode>6</episode>") {
		t.Fatal("offset failed")
	}

	// overrides
	dir3 := t.TempDir()
	videos3 := []string{filepath.Join(dir3, "e1.mkv"), filepath.Join(dir3, "e2.mkv"), filepath.Join(dir3, "e3.mkv")}
	for _, v := range videos3 {
		_ = os.WriteFile(v, nil, 0o666)
	}
	config3 := NFOConfig{Season: 1, EpisodeStart: 1, EpisodeOverrides: map[int]int{2: 10}}
	GenerateEpisodeNFOS(videos3, config3)
	for i, want := range []string{"1", "10", "3"} {
		data, _ := os.ReadFile(fileops.WithSuffix(videos3[i], ".nfo"))
		if !strings.Contains(string(data), "<episode>"+want+"</episode>") {
			t.Errorf("override %d got %s want %s", i, data, want)
		}
	}

	// dry run
	dir4 := t.TempDir()
	video := filepath.Join(dir4, "episode1.mkv")
	_ = os.WriteFile(video, nil, 0o666)
	GenerateEpisodeNFOS([]string{video}, NFOConfig{Season: 1, EpisodeStart: 1, DryRun: true})
	if fileops.Exists(fileops.WithSuffix(video, ".nfo")) {
		t.Fatal("dry run wrote NFO")
	}

	// skips existing
	dir5 := t.TempDir()
	video5 := filepath.Join(dir5, "episode1.mkv")
	_ = os.WriteFile(video5, nil, 0o666)
	nfo5 := fileops.WithSuffix(video5, ".nfo")
	_ = os.WriteFile(nfo5, []byte("existing content"), 0o666)
	result5 := GenerateEpisodeNFOS([]string{video5}, NFOConfig{Season: 1, EpisodeStart: 1})
	if len(result5.Skipped) != 1 {
		t.Fatalf("skipped = %v", result5.Skipped)
	}
	data, _ := os.ReadFile(nfo5)
	if string(data) != "existing content" {
		t.Fatal("existing NFO overwritten")
	}
}

func mapOf(fileName string, episodeEnd *int64) *mapping.EpisodeMap {
	episode := map[string]any{
		"file": fileName, "season": 0, "episode": 2,
		"title": "A & B <C>", "tmdb_episode_id": 456,
	}
	if episodeEnd != nil {
		episode["episode_end"] = *episodeEnd
	}
	value := map[string]any{
		"series":   map[string]any{"title": "Show"},
		"episodes": []any{episode},
	}
	episodeMap, err := mapping.FromDict(value)
	if err != nil {
		panic(err)
	}
	return episodeMap
}

func TestGenerateMappedEpisodeNFOS(t *testing.T) {
	dir := t.TempDir()
	video := filepath.Join(dir, "Show - 01.mkv")
	_ = os.WriteFile(video, nil, 0o666)
	result := GenerateMappedEpisodeNFOS(dir, mapOf("Show - 01.mkv", nil), false, false)
	nfo := fileops.WithSuffix(video, ".nfo")
	if len(result.Created) != 1 || result.Created[0] != nfo {
		t.Fatalf("created = %v", result.Created)
	}
	data, _ := os.ReadFile(nfo)
	content := string(data)
	for _, want := range []string{
		"<title>A &amp; B &lt;C&gt;</title>", "<season>0</season>", "<episode>2</episode>",
		`<uniqueid type="tmdb">456</uniqueid>`,
	} {
		if !strings.Contains(content, want) {
			t.Errorf("content missing %q: %s", want, content)
		}
	}
	if strings.Contains(content, "episodenumberend") {
		t.Error("unexpected episode_end tag")
	}

	// dry run
	dir2 := t.TempDir()
	video2 := filepath.Join(dir2, "Show - 01.mkv")
	_ = os.WriteFile(video2, nil, 0o666)
	result2 := GenerateMappedEpisodeNFOS(dir2, mapOf("Show - 01.mkv", nil), true, false)
	if len(result2.Created) != 1 || result2.Created[0] != fileops.WithSuffix(video2, ".nfo") || fileops.Exists(result2.Created[0]) {
		t.Fatalf("dry result = %+v", result2)
	}

	// skipped then force updated
	dir3 := t.TempDir()
	video3 := filepath.Join(dir3, "Show - 01.mkv")
	_ = os.WriteFile(video3, nil, 0o666)
	nfo3 := fileops.WithSuffix(video3, ".nfo")
	_ = os.WriteFile(nfo3, []byte("old"), 0o666)
	episodeMap := mapOf("Show - 01.mkv", nil)
	skipped := GenerateMappedEpisodeNFOS(dir3, episodeMap, false, false)
	if len(skipped.Skipped) != 1 || skipped.Skipped[0] != nfo3 {
		t.Fatalf("skipped = %+v", skipped)
	}
	data, _ = os.ReadFile(nfo3)
	if string(data) != "old" {
		t.Fatal("existing NFO changed")
	}
	updated := GenerateMappedEpisodeNFOS(dir3, episodeMap, false, true)
	if len(updated.Updated) != 1 || updated.Updated[0] != nfo3 {
		t.Fatalf("updated = %+v", updated)
	}
	data, _ = os.ReadFile(nfo3)
	if !strings.Contains(string(data), "<episode>2</episode>") {
		t.Fatal("updated content wrong")
	}

	// missing video
	dir4 := t.TempDir()
	result4 := GenerateMappedEpisodeNFOS(dir4, mapOf("Show - 01.mkv", nil), false, false)
	if len(result4.Created) != 0 || len(result4.Errors) != 1 || !strings.HasPrefix(result4.Errors[0], "Show - 01.mkv:") {
		t.Fatalf("missing result = %+v", result4)
	}

	// episode_end written / omitted
	dir5 := t.TempDir()
	video5 := filepath.Join(dir5, "Show - 01.mkv")
	_ = os.WriteFile(video5, nil, 0o666)
	episodeEnd := int64(4)
	GenerateMappedEpisodeNFOS(dir5, mapOf("Show - 01.mkv", &episodeEnd), false, false)
	data, _ = os.ReadFile(fileops.WithSuffix(video5, ".nfo"))
	if !strings.Contains(string(data), "<episodenumberend>4</episodenumberend>") {
		t.Fatalf("episode_end missing: %s", data)
	}

	dir6 := t.TempDir()
	video6 := filepath.Join(dir6, "Show - 01.mkv")
	_ = os.WriteFile(video6, nil, 0o666)
	GenerateMappedEpisodeNFOS(dir6, mapOf("Show - 01.mkv", nil), false, false)
	data, _ = os.ReadFile(fileops.WithSuffix(video6, ".nfo"))
	if strings.Contains(string(data), "episodenumberend") {
		t.Fatalf("episode_end present unexpectedly: %s", data)
	}
}
