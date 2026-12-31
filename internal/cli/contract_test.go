package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/markmybytes/media-curator/internal/classification"
	initpkg "github.com/markmybytes/media-curator/internal/init"
	"github.com/markmybytes/media-curator/internal/inspect"
	"github.com/markmybytes/media-curator/internal/output"
	preflightpkg "github.com/markmybytes/media-curator/internal/preflight"
	"github.com/markmybytes/media-curator/internal/qbittorrent"
)

type contractBuilder func(t *testing.T, tmpDir string) (int, any)

const contractDir = "testdata/contract"

func buildStatus(t *testing.T, tmpDir string) (int, any) {
	runtimeRoot := filepath.Join(tmpDir, "jobs")
	writeJSONFile(t, filepath.Join(runtimeRoot, ".media-curator", "jobs", "job-1.json"), map[string]any{
		"job_id":         "job-1",
		"stage":          "organize",
		"runtime_root":   filepath.Join(tmpDir, "job"),
		"staging_root":   filepath.Join(tmpDir, "staging"),
		"library_root":   filepath.Join(tmpDir, "library"),
		"notion_page_id": "page-1",
		"qbit_hash":      "abc123",
	})
	pages := []any{
		pageFixture("page-1", "Downloading", "Show"),
		pageFixture("page-2", "Done", "Other"),
	}
	torrents := []qbittorrent.TorrentStatus{
		{Hash: "abc123", Name: "Release", State: "uploading", Progress: 1.0, CompletionOn: 1766361600, ContentPath: filepath.Join(tmpDir, "downloads", "Release"), Size: 2048},
		{Hash: "def456", Name: "Spare", State: "downloading", Progress: 0.5, CompletionOn: 0, ContentPath: filepath.Join(tmpDir, "downloads", "Spare"), Size: 1024},
	}
	t.Setenv("MC_NOTION_TOKEN", "token")
	t.Setenv("MC_NOTION_DATA_SOURCE_ID", "data-source-1")
	fn := newFakeNotion(map[string]any{"results": pages, "has_more": false, "next_cursor": nil})
	swapValue(t, &newNotionClient, func() (notionAPI, error) { return fn, nil })
	qb := &fakeQBit{torrents: torrents}
	swapValue(t, &newQBitClient, func() (qbitAPI, error) { return qb, nil })
	code, payload := runCLIPayload(t, []string{"status", "--runtime-root", runtimeRoot})
	return code, payload
}

func buildInventory(t *testing.T, tmpDir string) (int, any) {
	root := filepath.Join(tmpDir, "media")
	writeBytes(t, filepath.Join(root, "subs", "extra.ass"), []byte("ass"))
	writeBytes(t, filepath.Join(root, "subs", "keep"), nil)
	writeBytes(t, filepath.Join(root, "Show - 01.mkv"), []byte("video-data"))
	writeBytes(t, filepath.Join(root, "Show - 01.nfo"), []byte("<episodedetails/>"))
	writeBytes(t, filepath.Join(root, "Show - 01.zh-hant.srt"), []byte("subtitle"))
	writeBytes(t, filepath.Join(root, "poster.jpg"), []byte("image"))
	writeBytes(t, filepath.Join(root, "unknown.bin"), []byte("binary"))
	_ = os.Remove(filepath.Join(root, "subs", "keep"))
	code, payload := runCLIPayload(t, []string{"inventory", root})
	return code, payload
}

func buildQBitList(t *testing.T, tmpDir string) (int, any) {
	torrents := []qbittorrent.TorrentStatus{
		{Hash: "abc123", Name: "Release", State: "uploading", Progress: 1.0, CompletionOn: 1766361600, ContentPath: filepath.Join(tmpDir, "downloads", "Release"), Size: 2048},
		{Hash: "def456", Name: "Spare", State: "downloading", Progress: 0.5, CompletionOn: 0, ContentPath: filepath.Join(tmpDir, "downloads", "Spare"), Size: 1024},
	}
	qb := &fakeQBit{torrents: torrents}
	swapValue(t, &newQBitClient, func() (qbitAPI, error) { return qb, nil })
	code, payload := runCLIPayload(t, []string{"qbittorrent", "list"})
	return code, payload
}

func buildNotionList(t *testing.T, tmpDir string) (int, any) {
	pages := []any{pageFixture("page-1", "Downloading", "Show")}
	t.Setenv("MC_NOTION_TOKEN", "token")
	t.Setenv("MC_NOTION_DATA_SOURCE_ID", "data-source-1")
	fn := newFakeNotion(map[string]any{"results": pages, "has_more": false, "next_cursor": nil})
	swapValue(t, &newNotionClient, func() (notionAPI, error) { return fn, nil })
	code, payload := runCLIPayload(t, []string{"notion", "list", "--limit", "5"})
	return code, payload
}

func buildTaskSyncDryRun(t *testing.T, tmpDir string) (int, any) {
	runtimeRoot := filepath.Join(tmpDir, "jobs")
	writeJSONFile(t, filepath.Join(runtimeRoot, ".media-curator", "jobs", "job-1.json"), map[string]any{
		"job_id":         "job-1",
		"stage":          "organize",
		"runtime_root":   filepath.Join(tmpDir, "job"),
		"staging_root":   filepath.Join(tmpDir, "staging"),
		"library_root":   filepath.Join(tmpDir, "library"),
		"notion_page_id": "page-1",
		"qbit_hash":      "abc123",
	})
	writeJSONFile(t, filepath.Join(runtimeRoot, ".media-curator", "jobs", "job-2.json"), map[string]any{
		"job_id":         "job-2",
		"stage":          "done",
		"verify_status":  "passed",
		"runtime_root":   filepath.Join(tmpDir, "job"),
		"staging_root":   filepath.Join(tmpDir, "staging"),
		"library_root":   filepath.Join(tmpDir, "library"),
		"notion_page_id": "page-2",
		"qbit_hash":      "def456",
	})
	pages := []any{
		pageFixture("page-1", "Downloading", "Show"),
		pageFixture("page-2", "Done", "Other"),
	}
	torrents := []qbittorrent.TorrentStatus{
		{Hash: "abc123", Name: "Release", State: "uploading", Progress: 1.0, CompletionOn: 1766361600, ContentPath: filepath.Join(tmpDir, "downloads", "Release"), Size: 2048},
		{Hash: "def456", Name: "Other", State: "uploading", Progress: 1.0, CompletionOn: 1766361600, ContentPath: filepath.Join(tmpDir, "downloads", "Other"), Size: 1024},
	}
	t.Setenv("MC_NOTION_TOKEN", "token")
	t.Setenv("MC_NOTION_DATA_SOURCE_ID", "data-source-1")
	t.Setenv("MC_QBIT_URL", "http://localhost:8080")
	fn := newFakeNotion(map[string]any{"results": pages, "has_more": false, "next_cursor": nil})
	fn.pages["page-2"] = pageFixture("page-2", "Done", "Other")
	fn.pages["page-2"]["properties"].(map[string]any)["Torrent Name"] = map[string]any{"rich_text": []any{}}
	swapValue(t, &newNotionClient, func() (notionAPI, error) { return fn, nil })
	qb := &fakeQBit{torrents: torrents}
	swapValue(t, &newQBitClient, func() (qbitAPI, error) { return qb, nil })
	code, payload := runCLIPayload(t, []string{"task", "sync", "--runtime-root", runtimeRoot, "--dry-run"})
	return code, payload
}

func buildInit(t *testing.T, tmpDir string) (int, any) {
	runtimeRoot := filepath.Join(tmpDir, "media")
	for _, name := range []string{"alpha", "beta", ".hidden", "movies", "series"} {
		if err := os.MkdirAll(filepath.Join(runtimeRoot, name), 0o777); err != nil {
			t.Fatal(err)
		}
	}
	writeBytes(t, filepath.Join(runtimeRoot, "readme.txt"), []byte("ignored"))
	for name, value := range map[string]string{
		"MC_NOTION_TOKEN":          "token",
		"MC_NOTION_DATA_SOURCE_ID": "data-source-1",
		"MC_QBIT_URL":              "http://localhost:8080",
	} {
		t.Setenv(name, value)
	}
	fn := newFakeNotion()
	swapValue(t, &newNotionClient, func() (notionAPI, error) { return fn, nil })
	qb := &fakeQBit{}
	swapValue(t, &newQBitClient, func() (qbitAPI, error) { return qb, nil })
	swapValue(t, &inspect.LookPath, func(string) (string, error) { return "/usr/bin/ffprobe", nil })
	swapValue(t, &initpkg.ConfigPath, func() (string, bool) {
		return filepath.Join(tmpDir, "home", "media-curator", "config.json"), true
	})
	code, payload := runCLIPayload(t, []string{"init", "--runtime-root", runtimeRoot, "--live"})
	return code, payload
}

func buildPreflight(t *testing.T, tmpDir string) (int, any) {
	root := filepath.Join(tmpDir, "media")
	if err := os.MkdirAll(root, 0o777); err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(tmpDir, "cwd")
	if err := os.MkdirAll(cwd, 0o777); err != nil {
		t.Fatal(err)
	}
	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(cwd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	configPath, ok := configPathForTest()
	if !ok {
		t.Fatal("config path unavailable")
	}
	writeJSONFile(t, configPath, map[string]any{"runtime_root": root})
	swapValue(t, &preflightpkg.LookPath, func(string) (string, error) { return "", errors.New("missing") })
	code, payload := runCLIPayload(t, []string{"preflight"})
	return code, payload
}

func buildTaskBindDryRun(t *testing.T, tmpDir string) (int, any) {
	writeBytes(t, filepath.Join(tmpDir, "library", ".keep"), nil)
	_ = os.Remove(filepath.Join(tmpDir, "library", ".keep"))
	if err := os.MkdirAll(filepath.Join(tmpDir, "library"), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tmpDir, "downloads", "Release"), 0o777); err != nil {
		t.Fatal(err)
	}
	code, payload := runCLIPayload(t, []string{
		"task", "bind",
		"--notion-page", "page-1",
		"--qbit-hash", "abc123",
		"--runtime-root", filepath.Join(tmpDir, "jobroot"),
		"--staging-root", filepath.Join(tmpDir, "staging"),
		"--library-root", filepath.Join(tmpDir, "library"),
		"--qbit-name", "Release",
		"--source-path", filepath.Join(tmpDir, "downloads", "Release"),
		"--tmdb-id", "123",
		"--job-suffix", "s01",
		"--job", filepath.Join(tmpDir, "job.json"),
		"--dry-run",
	})
	return code, payload
}

func buildTaskStageDryRun(t *testing.T, tmpDir string) (int, any) {
	source := filepath.Join(tmpDir, "download")
	writeBytes(t, filepath.Join(source, "episode.mkv"), []byte("video"))
	jobPath := writeJobFile(t, tmpDir, map[string]any{"staging_root": filepath.Join(tmpDir, "staging")}, "download")
	code, payload := runCLIPayload(t, []string{
		"task", "stage",
		"--source-path", source,
		"--staging-root", filepath.Join(tmpDir, "staging"),
		"--job", jobPath,
		"--dry-run",
	})
	return code, payload
}

func buildTaskOrganizeSeriesDryRun(t *testing.T, tmpDir string) (int, any) {
	staging := filepath.Join(tmpDir, "staging")
	writeBytes(t, filepath.Join(staging, "Show - 01.mkv"), []byte("video1"))
	writeBytes(t, filepath.Join(staging, "Show - 01.cht.srt"), []byte("subtitle"))
	writeBytes(t, filepath.Join(staging, "Show - 01.zh-hant.srt"), []byte("subtitle2"))
	writeBytes(t, filepath.Join(staging, "Show - 02.zh-hant.srt"), []byte("subtitle3"))
	writeBytes(t, filepath.Join(staging, "poster.jpg"), []byte("art"))
	library := filepath.Join(tmpDir, "library")
	writeBytes(t, filepath.Join(library, "Show (2026) [tmdbid-123]", "Season 01", "Show - 02.mkv"), []byte("video2"))
	lang := "zh"
	mappingPath := mappingSeries(t, tmpDir, &lang)
	jobPath := writeJobFile(t, tmpDir, nil, "download")
	code, payload := runCLIPayload(t, []string{
		"task", "organize", "series", staging, library,
		"--mapping", mappingPath,
		"--job", jobPath,
		"--dry-run",
	})
	return code, payload
}

func buildTaskOrganizeMovieDryRun(t *testing.T, tmpDir string) (int, any) {
	staging := filepath.Join(tmpDir, "staging")
	writeBytes(t, filepath.Join(staging, "Movie.mkv"), bytes.Repeat([]byte("m"), 1000))
	writeBytes(t, filepath.Join(staging, "trailer.mkv"), bytes.Repeat([]byte("t"), 100))
	writeBytes(t, filepath.Join(staging, "Movie.en.zh.srt"), []byte("subtitle"))
	writeBytes(t, filepath.Join(staging, "Movie.eng.zh.srt"), []byte("subtitle2"))
	writeBytes(t, filepath.Join(staging, "poster.jpg"), []byte("art"))
	library := filepath.Join(tmpDir, "library")
	jobPath := writeJobFile(t, tmpDir, nil, "download")
	code, payload := runCLIPayload(t, []string{
		"task", "organize", "movie", staging, library,
		"--folder-name", "Movie (2026)",
		"--main-video", "Movie.mkv",
		"--job", jobPath,
		"--dry-run",
	})
	return code, payload
}

func buildTaskSubtitlesSeriesDryRun(t *testing.T, tmpDir string) (int, any) {
	staging := filepath.Join(tmpDir, "staging")
	writeBytes(t, filepath.Join(staging, "Show - 01.mkv"), []byte("video"))
	writeBytes(t, filepath.Join(staging, "Show - 01.cht.srt"), []byte("subtitle"))
	writeBytes(t, filepath.Join(staging, "Show - 01.zh-hant.srt"), []byte("subtitle2"))
	lang := "zh"
	mappingPath := mappingSeries(t, tmpDir, &lang)
	jobPath := writeJobFile(t, tmpDir, nil, "download")
	code, payload := runCLIPayload(t, []string{
		"task", "subtitles", "series", staging, filepath.Join(tmpDir, "candidate"),
		"--mapping", mappingPath,
		"--job", jobPath,
		"--dry-run",
	})
	return code, payload
}

func buildTaskSubtitlesMovieDryRun(t *testing.T, tmpDir string) (int, any) {
	staging := filepath.Join(tmpDir, "staging")
	writeBytes(t, filepath.Join(staging, "Movie.en.zh.srt"), []byte("subtitle"))
	writeBytes(t, filepath.Join(staging, "Movie.eng.zh.srt"), []byte("subtitle2"))
	library := filepath.Join(tmpDir, "library")
	writeBytes(t, filepath.Join(library, "Movie (2026)", "Movie.mkv"), []byte("video"))
	jobPath := writeJobFile(t, tmpDir, nil, "download")
	code, payload := runCLIPayload(t, []string{
		"task", "subtitles", "movie", staging, library,
		"--folder-name", "Movie (2026)",
		"--job", jobPath,
		"--dry-run",
	})
	return code, payload
}

func buildTaskVerifySeries(t *testing.T, tmpDir string) (int, any) {
	candidate := filepath.Join(tmpDir, "candidate")
	season := filepath.Join(candidate, "Season 01")
	writeBytes(t, filepath.Join(season, "Show - 01.mkv"), []byte("video"))
	writeBytes(t, filepath.Join(season, "Show - 01.nfo"), []byte("<episodedetails><title>One</title><season>1</season><episode>1</episode></episodedetails>"))
	mappingPath := writeJSONFile(t, filepath.Join(tmpDir, "episode-map.json"), map[string]any{
		"series": map[string]any{"title": "Show", "year": 2026, "tmdb_id": 123},
		"episodes": []any{
			map[string]any{"file": "Show - 01.mkv", "season": 1, "episode": 1, "title": "One"},
		},
	})
	jobPath := writeJobFile(t, tmpDir, nil, "organize")
	code, payload := runCLIPayload(t, []string{
		"task", "verify", "series", candidate,
		"--mapping", mappingPath,
		"--job", jobPath,
	})
	return code, payload
}

func buildTaskDeployNewDryRun(t *testing.T, tmpDir string) (int, any) {
	candidate := filepath.Join(tmpDir, "candidate")
	writeBytes(t, filepath.Join(candidate, "Show - 01.mkv"), []byte("video"))
	destination := filepath.Join(tmpDir, "library", "Show (2026) [tmdbid-123]")
	jobPath := writeJobFile(t, tmpDir, map[string]any{"verify_status": "passed"}, "verify")
	code, payload := runCLIPayload(t, []string{
		"task", "deploy", "new",
		"--candidate-root", candidate,
		"--destination-root", destination,
		"--job", jobPath,
		"--dry-run",
	})
	return code, payload
}

func buildTaskDeployReplaceDryRun(t *testing.T, tmpDir string) (int, any) {
	show := filepath.Join(tmpDir, "library", "Show")
	targetSeason := filepath.Join(show, "Season 02")
	writeBytes(t, filepath.Join(targetSeason, "Show - 02.mkv"), []byte("old"))
	writeBytes(t, filepath.Join(targetSeason, "poster.jpg"), []byte("art"))
	writeBytes(t, filepath.Join(targetSeason, "extra.txt"), []byte("extra"))
	candidate := filepath.Join(tmpDir, "candidate")
	writeBytes(t, filepath.Join(candidate, "Season 02", "Show - 02.mkv"), []byte("new"))
	writeBytes(t, filepath.Join(candidate, "Season 01", "Show - 01.mkv"), []byte("keep"))
	jobPath := writeJobFile(t, tmpDir, map[string]any{"verify_status": "passed"}, "verify")
	code, payload := runCLIPayload(t, []string{
		"task", "deploy", "replace",
		"--candidate-root", candidate,
		"--target-root", show,
		"--scope", "season",
		"--season", "2",
		"--delete",
		"--job", jobPath,
		"--dry-run",
	})
	return code, payload
}

func buildTaskSplitDryRun(t *testing.T, tmpDir string) (int, any) {
	staging := filepath.Join(tmpDir, "staging")
	writeBytes(t, filepath.Join(staging, "a.mkv"), []byte("video"))
	writeBytes(t, filepath.Join(staging, "a.en.srt"), []byte("subtitle"))
	plan := writeJSONFile(t, filepath.Join(tmpDir, "split-plan.json"), map[string]any{
		"items": []any{map[string]any{"name": "Movie A", "files": []any{"a.mkv", "a.en.srt"}}},
	})
	code, payload := runCLIPayload(t, []string{"task", "split", staging, "--plan", plan, "--dry-run"})
	return code, payload
}

func buildTaskSubtitlesResolveDryRun(t *testing.T, tmpDir string) (int, any) {
	staging := filepath.Join(tmpDir, "staging")
	writeBytes(t, filepath.Join(staging, "Show - 01.cht.srt"), []byte("subtitle"))
	plan := writeJSONFile(t, filepath.Join(tmpDir, "rename-plan.json"), map[string]any{
		"renames": []any{map[string]any{"file": "Show - 01.cht.srt", "to": "Show - 01.zh-hant.srt"}},
	})
	code, payload := runCLIPayload(t, []string{"task", "subtitles", "resolve", staging, "--plan", plan, "--dry-run"})
	return code, payload
}

func buildProbeError(t *testing.T, tmpDir string) (int, any) {
	swapValue(t, &probeFunc, func(path string) (inspect.Facts, error) {
		return inspect.Facts{}, &inspect.InspectError{Message: "ffprobe failed for contract fixture"}
	})
	code, payload := runCLIPayload(t, []string{"probe", filepath.Join(tmpDir, "episode.mkv")})
	return code, payload
}

func buildFramesError(t *testing.T, tmpDir string) (int, any) {
	swapValue(t, &probeFunc, func(path string) (inspect.Facts, error) {
		return inspect.Facts{}, &inspect.InspectError{Message: "ffprobe failed for frames contract fixture"}
	})
	swapValue(t, &framesFunc, func(path string, positions []float64, outDir string, runtime *float64) ([]string, error) {
		t.Fatal("frames requested")
		return nil, nil
	})
	code, payload := runCLIPayload(t, []string{"frames", filepath.Join(tmpDir, "episode.mkv")})
	return code, payload
}

func configPathForTest() (string, bool) {
	// config.ConfigPath reads the per-host location under the fake home env.
	path, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	return filepath.Join(path, ".config", "media-curator", "config.json"), true
}

type contractCase struct {
	name    string
	build   contractBuilder
	exit    int
}

var contractCases = []contractCase{
	{"status", buildStatus, 0},
	{"init", buildInit, 0},
	{"preflight", buildPreflight, 1},
	{"inventory", buildInventory, 0},
	{"qbittorrent_list", buildQBitList, 0},
	{"notion_list", buildNotionList, 0},
	{"task_sync_dry_run", buildTaskSyncDryRun, 0},
	{"task_bind_dry_run", buildTaskBindDryRun, 0},
	{"task_stage_dry_run", buildTaskStageDryRun, 0},
	{"task_organize_series_dry_run", buildTaskOrganizeSeriesDryRun, 0},
	{"task_organize_movie_dry_run", buildTaskOrganizeMovieDryRun, 0},
	{"task_subtitles_series_dry_run", buildTaskSubtitlesSeriesDryRun, 0},
	{"task_subtitles_movie_dry_run", buildTaskSubtitlesMovieDryRun, 0},
	{"task_verify_series", buildTaskVerifySeries, 0},
	{"task_deploy_new_dry_run", buildTaskDeployNewDryRun, 0},
	{"task_deploy_replace_dry_run", buildTaskDeployReplaceDryRun, 0},
	{"task_split_dry_run", buildTaskSplitDryRun, 0},
	{"task_subtitles_resolve_dry_run", buildTaskSubtitlesResolveDryRun, 0},
	{"probe_error", buildProbeError, 1},
	{"frames_error", buildFramesError, 1},
}

func TestContractGoldens(t *testing.T) {
	sort.Slice(contractCases, func(i, j int) bool { return contractCases[i].name < contractCases[j].name })
	absContractDir, err := filepath.Abs(contractDir)
	if err != nil {
		t.Fatal(err)
	}
	record := os.Getenv("MC_RECORD_CONTRACTS") == "1"
	for _, tc := range contractCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			isolateMediaEnvIn(t, tmpDir)
			code, payload := tc.build(t, tmpDir)
			if code != tc.exit {
				t.Fatalf("exit code = %d, want %d", code, tc.exit)
			}
			normalized := normalizePayload(payload, tmpDir)
			goldenPath := filepath.Join(absContractDir, tc.name+".json")
			if record {
				raw, err := output.Marshal(normalized)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(goldenPath, append(raw, '\n'), 0o666); err != nil {
					t.Fatal(err)
				}
				return
			}
			expected := decodeGolden(t, goldenPath)
			expectedNorm := normalizePayload(expected, tmpDir)
			if !reflect.DeepEqual(expectedNorm, normalized) {
				expectedJSON, _ := json.MarshalIndent(expectedNorm, "", "  ")
				actualJSON, _ := json.MarshalIndent(normalized, "", "  ")
				t.Fatalf("contract drift for %s:\nexpected:\n%s\nactual:\n%s", tc.name, expectedJSON, actualJSON)
			}
		})
	}
}

var _ = classification.RoleVideo
var _ = initpkg.RequiredEnv
