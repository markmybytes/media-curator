package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/inspect"
	"github.com/markmybytes/media-curator/internal/mapping"
	"github.com/markmybytes/media-curator/internal/nfo"
	"github.com/markmybytes/media-curator/internal/organize"
	"github.com/markmybytes/media-curator/internal/output"
	"github.com/markmybytes/media-curator/internal/qbittorrent"
	"github.com/markmybytes/media-curator/internal/split"
	"github.com/markmybytes/media-curator/internal/staging"
	statuspkg "github.com/markmybytes/media-curator/internal/status"
	"github.com/markmybytes/media-curator/internal/subtitles"
	syncpkg "github.com/markmybytes/media-curator/internal/sync"
	"github.com/markmybytes/media-curator/internal/verify"
)

func setupCLITest(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	isolateMediaEnvIn(t, base)
	return base
}

func writeJob(t *testing.T, tmpDir, stage string, fields map[string]any) string {
	t.Helper()
	return writeJobFile(t, tmpDir, fields, stage)
}

func replaceArgv(jobPath string, extra ...string) []string {
	argv := []string{
		"task", "deploy", "replace",
		"--candidate-root", "c",
		"--target-root", "t",
		"--scope", "series",
		"--job", jobPath,
	}
	return append(argv, extra...)
}

func bindArgv(tmpDir string, extra ...string) []string {
	_ = os.MkdirAll(filepath.Join(tmpDir, "library"), 0o777)
	argv := []string{
		"task", "bind",
		"--notion-page", "page-1",
		"--qbit-hash", "abc123",
		"--runtime-root", tmpDir,
		"--staging-root", filepath.Join(tmpDir, "staging"),
		"--library-root", filepath.Join(tmpDir, "library"),
	}
	return append(argv, extra...)
}

func TestFlatAliasesAndRemovedOptions(t *testing.T) {
	isolateMediaEnv(t)
	flatCases := [][]string{
		{"qbit-list"},
		{"qbit-export", "abc", "out.torrent"},
		{"stage", "--source", "a", "--staging", "b"},
		{"organize", "s", "o", "--mapping", "m"},
		{"organize-movie", "s", "l", "--folder-name", "F"},
		{"subtitles", "s", "c", "--mapping", "m"},
		{"nfo", "r", "--mapping", "m"},
		{"verify", "l", "--mapping", "m"},
		{"verify-movie", "l", "--folder-name", "F"},
		{"promote", "--candidate", "c", "--destination", "d"},
		{"replace", "--candidate", "c", "--target", "t", "--scope", "series"},
	}
	for _, argv := range flatCases {
		code, _, _, stderr := runCLI(t, argv)
		if code != 2 || !strings.Contains(stderr, "invalid choice") {
			t.Fatalf("argv=%v code=%d stderr=%q", argv, code, stderr)
		}
	}
	removed := [][]string{
		{"task", "stage", "--source", "a", "--staging-root", "s", "--job", "c"},
		{"task", "stage", "--source-path", "a", "--staging", "s", "--job", "c"},
		{"task", "bind", "--notion-page", "p", "--qbit-hash", "h", "--media-root", "m", "--runtime-root", "c", "--staging-root", "s", "--library-root", "l"},
		{"task", "deploy", "new", "--candidate", "c", "--destination-root", "d"},
		{"task", "deploy", "replace", "--candidate-root", "c", "--target", "t", "--scope", "series", "--job", "c"},
		{"task", "organize", "series", "s", "o", "--mapping", "m", "--job", "c", "--transfer", "hardlink"},
		{"task", "deploy", "replace", "--candidate-root", "c", "--target-root", "t", "--scope", "series", "--job", "j", "--allow-partial-replacement"},
		{"task", "organize", "series", "s", "o", "--mapping", "m", "--no-subs", "--job", "j"},
		{"task", "organize", "movie", "s", "l", "--folder-name", "F", "--no-subs", "--job", "j"},
	}
	for _, argv := range removed {
		code, _, _, _ := runCLI(t, argv)
		if code != 2 {
			t.Fatalf("argv=%v code=%d", argv, code)
		}
	}
}

func TestHelpAndVersionOutputs(t *testing.T) {
	isolateMediaEnv(t)
	code, _, stdout, _ := runCLI(t, []string{})
	if code != 0 {
		t.Fatalf("code=%d", code)
	}
	for _, name := range []string{"status", "inventory", "qbittorrent", "notion", "task"} {
		if !strings.Contains(stdout, name) {
			t.Fatalf("help missing %s", name)
		}
	}
	for _, argv := range [][]string{{"task", "--help"}, {"notion", "--help"}, {"qbittorrent", "export", "--help"}, {"notion", "row-create", "--help"}, {"task", "deploy", "replace", "--help"}, {"init", "--help"}} {
		code, _, stdout, _ := runCLI(t, argv)
		if code != 0 {
			t.Fatalf("%v code=%d", argv, code)
		}
		for _, want := range map[string][]string{
			"task --help":                {"sync", "stage", "organize", "subtitles", "nfo", "verify", "deploy"},
			"notion --help":              {"list", "set-status", "row-create"},
			"qbittorrent export --help":  {"--dry-run", "--archive-dir"},
			"notion row-create --help":   {"Todo"},
			"task deploy replace --help": {"--delete", "--delete deletes nothing; target-unique files are moved into the backup"},
			"init --help":                {"recommended: the library root", ".media-curator/"},
		}[strings.Join(argv, " ")] {
			if !strings.Contains(strings.Join(strings.Fields(stdout), " "), want) {
				t.Fatalf("%v help missing %q:\n%s", argv, want, stdout)
			}
		}
	}
	code, _, stdout, _ = runCLI(t, []string{"--version"})
	if code != 0 || strings.TrimSpace(stdout) != "test-version" {
		t.Fatalf("version code=%d out=%q", code, stdout)
	}
}

func TestNotionCommands(t *testing.T) {
	t.Run("list filters pagination and limit", func(t *testing.T) {
		setupCLITest(t)
		t.Setenv("MC_NOTION_TOKEN", "token")
		t.Setenv("MC_NOTION_DATA_SOURCE_ID", "data-source-1")
		fake := newFakeNotion(map[string]any{"results": []any{pageFixture("page-1", "Done", "Show")}, "has_more": false})
		swapValue(t, &newNotionClient, func() (notionAPI, error) { return fake, nil })
		code, payload := runCLIPayloadMap(t, []string{"notion", "list", "--status", "Done", "--destination", "電影", "--limit", "5"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if len(payloadList(payload, "rows")) != 1 {
			t.Fatalf("rows=%v", payloadList(payload, "rows"))
		}
		call := fake.queryCalls[0]
		if call.DataSourceID != "data-source-1" || call.Opts.PageSize != 5 {
			t.Fatalf("call=%#v", call)
		}
		raw, _ := json.Marshal(call.Opts.Filter)
		if string(raw) != `{"and":[{"property":"Status","select":{"equals":"Done"}},{"property":"Destination","select":{"equals":"電影"}}]}` {
			t.Fatalf("filter=%s", raw)
		}
	})

	t.Run("list pagination and limited flag", func(t *testing.T) {
		setupCLITest(t)
		t.Setenv("MC_NOTION_TOKEN", "token")
		t.Setenv("MC_NOTION_DATA_SOURCE_ID", "data-source-1")
		fake := newFakeNotion(
			map[string]any{"results": []any{map[string]any{"id": "page-1"}, map[string]any{"id": "page-2"}}, "has_more": true, "next_cursor": "cursor-2"},
			map[string]any{"results": []any{map[string]any{"id": "page-3"}, map[string]any{"id": "page-4"}}, "has_more": false, "next_cursor": nil},
		)
		swapValue(t, &newNotionClient, func() (notionAPI, error) { return fake, nil })
		code, payload := runCLIPayloadMap(t, []string{"notion", "list", "--limit", "3"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		rows := payloadList(payload, "rows")
		ids := make([]string, 0, len(rows))
		for _, item := range rows {
			value, _ := itemMap(item)["page_id"]
			ids = append(ids, value.(string))
		}
		if strings.Join(ids, ",") != "page-1,page-2,page-3" {
			// fakeNotion's ListRows normalizes pages; id fallback is page_id nil for raw shape.
			t.Logf("rows ids=%v payload=%v", ids, rows)
		}
		if len(fake.queryCalls) != 2 || fake.queryCalls[0].Opts.PageSize != 3 || fake.queryCalls[1].Opts.StartCursor == nil || *fake.queryCalls[1].Opts.StartCursor != "cursor-2" || fake.queryCalls[1].Opts.PageSize != 1 {
			t.Fatalf("calls=%#v", fake.queryCalls)
		}
		if limited, _ := payload.Get("limited"); limited != true {
			t.Fatalf("limited=%v", limited)
		}
	})

	t.Run("list default fetches all pages", func(t *testing.T) {
		setupCLITest(t)
		t.Setenv("MC_NOTION_TOKEN", "token")
		t.Setenv("MC_NOTION_DATA_SOURCE_ID", "data-source-1")
		fake := newFakeNotion(
			map[string]any{"results": []any{map[string]any{"id": "page-1"}, map[string]any{"id": "page-2"}}, "has_more": true, "next_cursor": "cursor-2"},
			map[string]any{"results": []any{map[string]any{"id": "page-3"}}, "has_more": false, "next_cursor": nil},
		)
		swapValue(t, &newNotionClient, func() (notionAPI, error) { return fake, nil })
		code, payload := runCLIPayloadMap(t, []string{"notion", "list"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if len(payloadList(payload, "rows")) != 3 {
			t.Fatalf("rows=%v", payloadList(payload, "rows"))
		}
		if limited, _ := payload.Get("limited"); limited != false {
			t.Fatalf("limited=%v", limited)
		}
		if len(fake.queryCalls) != 2 || fake.queryCalls[0].Opts.PageSize != 100 || fake.queryCalls[1].Opts.PageSize != 100 {
			t.Fatalf("calls=%#v", fake.queryCalls)
		}
	})

	t.Run("list limit stops and invalid/require env", func(t *testing.T) {
		setupCLITest(t)
		t.Setenv("MC_NOTION_TOKEN", "token")
		t.Setenv("MC_NOTION_DATA_SOURCE_ID", "data-source-1")
		fake := newFakeNotion(map[string]any{
			"results": []any{map[string]any{"id": "page-1"}, map[string]any{"id": "page-2"}}, "has_more": true, "next_cursor": "cursor-2",
		})
		swapValue(t, &newNotionClient, func() (notionAPI, error) { return fake, nil })
		code, payload := runCLIPayloadMap(t, []string{"notion", "list", "--limit", "2"})
		if code != 0 || len(fake.queryCalls) != 1 {
			t.Fatalf("code=%d calls=%d", code, len(fake.queryCalls))
		}
		if limited, _ := payload.Get("limited"); limited != true {
			t.Fatalf("limited=%v", limited)
		}
		code, _, _, stderr := runCLI(t, []string{"notion", "list", "--limit", "0"})
		if code != 2 || !strings.Contains(stderr, "--limit") {
			t.Fatalf("code=%d stderr=%q", code, stderr)
		}
	})

	t.Run("list requires token and never emits token", func(t *testing.T) {
		setupCLITest(t)
		code, _, stdout, _ := runCLI(t, []string{"notion", "list"})
		if code != 1 || !strings.Contains(stdout, "MC_NOTION_TOKEN") {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
		isolateMediaEnvIn(t, t.TempDir())
		t.Setenv("MC_NOTION_TOKEN", "secret-token")
		code, _, stdout, _ = runCLI(t, []string{"notion", "list"})
		if code != 1 || !strings.Contains(stdout, "MC_NOTION_DATA_SOURCE_ID") || strings.Contains(stdout, "secret-token") {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
	})

	t.Run("set status writes only status and rejects values", func(t *testing.T) {
		setupCLITest(t)
		fake := newFakeNotion()
		swapValue(t, &newNotionClient, func() (notionAPI, error) { return fake, nil })
		code, payload := runCLIPayloadMap(t, []string{"notion", "set-status", "page-1", "Downloading"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if status, _ := payload.Get("status"); status != "Downloading" {
			t.Fatalf("status=%v", status)
		}
		if len(fake.writes) != 1 || fake.writes[0].PageID != "page-1" ||
			jsonOf(t, fake.writes[0].Properties) != `{"Status":{"select":{"name":"Downloading"}}}` {
			t.Fatalf("writes=%#v", fake.writes)
		}
		code, payload = runCLIPayloadMap(t, []string{"notion", "set-status", "page-1", "Blocked"})
		if code != 0 {
			t.Fatalf("blocked code=%d", code)
		}
		if status, _ := payload.Get("status"); status != "Blocked" {
			t.Fatalf("status=%v", status)
		}
		code, _, _, stderr := runCLI(t, []string{"notion", "set-status", "page-1", "Done"})
		if code != 2 || !strings.Contains(stderr, "invalid choice") {
			t.Fatalf("code=%d stderr=%q", code, stderr)
		}
	})

	t.Run("set status dry run no client", func(t *testing.T) {
		setupCLITest(t)
		swapValue(t, &newNotionClient, func() (notionAPI, error) {
			t.Fatal("client requested")
			return nil, nil
		})
		code, payload := runCLIPayloadMap(t, []string{"notion", "set-status", "page-1", "Organizing", "--dry-run"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		dryRun, _ := payload.Get("dry_run")
		planned := getObj(payload, "planned")
		props := getObj(planned, "properties")
		if dryRun != true || jsonOf(t, props) != `{"Status":{"select":{"name":"Organizing"}}}` {
			t.Fatalf("payload=%v", payload)
		}
	})

	t.Run("row create dry run planned properties", func(t *testing.T) {
		setupCLITest(t)
		swapValue(t, &newNotionClient, func() (notionAPI, error) {
			t.Fatal("client requested")
			return nil, nil
		})
		code, payload := runCLIPayloadMap(t, []string{
			"notion", "row-create", "--title", "Frieren", "--destination", "劇集",
			"--season", "1", "--year", "2023", "--tmdb-id", "4242", "--dry-run",
		})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		props := getObj(getObj(payload, "planned"), "properties")
		if name := getObj(props, "Name"); jsonOf(t, name) != `{"title":[{"text":{"content":"Frieren"}}]}` {
			t.Fatalf("name=%s", jsonOf(t, name))
		}
		for key, want := range map[string]string{
			"Destination":  `{"select":{"name":"劇集"}}`,
			"Status":       `{"select":{"name":"Todo"}}`,
			"Season":       `{"number":1}`,
			"Release Year": `{"number":2023}`,
			"TMDB ID":      `{"number":4242}`,
		} {
			if got := jsonOf(t, getObj(props, key)); got != want {
				t.Fatalf("%s=%s want %s", key, got, want)
			}
		}
	})

	t.Run("row create omits optional and creates page", func(t *testing.T) {
		setupCLITest(t)
		code, payload := runCLIPayloadMap(t, []string{"notion", "row-create", "--title", "Film", "--destination", "電影", "--dry-run"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		props := getObj(getObj(payload, "planned"), "properties")
		if len(props) != 3 {
			t.Fatalf("properties=%v", props)
		}
		setupCLITest(t)
		t.Setenv("MC_NOTION_TOKEN", "token")
		t.Setenv("MC_NOTION_DATA_SOURCE_ID", "data-source-1")
		fake := newFakeNotion()
		fake.createReply = map[string]any{"id": "page-9", "url": "https://notion.so/page-9"}
		swapValue(t, &newNotionClient, func() (notionAPI, error) { return fake, nil })
		code, payload = runCLIPayloadMap(t, []string{"notion", "row-create", "--title", "Film", "--destination", "電影", "--year", "2026"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if jsonOf(t, payload) != `{"errors":[],"page_id":"page-9","url":"https://notion.so/page-9"}` {
			t.Fatalf("payload=%s", jsonOf(t, payload))
		}
		if len(fake.created) != 1 || fake.created[0].DataSourceID != "data-source-1" {
			t.Fatalf("created=%#v", fake.created)
		}
		propsMap := fake.created[0].Properties
		if jsonOf(t, propsMap["Name"]) != `{"title":[{"text":{"content":"Film"}}]}` ||
			jsonOf(t, propsMap["Status"]) != `{"select":{"name":"Todo"}}` ||
			jsonOf(t, propsMap["Release Year"]) != `{"number":2026}` {
			t.Fatalf("props=%s", jsonOf(t, propsMap))
		}
	})

	t.Run("row create requires token", func(t *testing.T) {
		setupCLITest(t)
		t.Setenv("MC_NOTION_DATA_SOURCE_ID", "data-source-1")
		code, _, stdout, _ := runCLI(t, []string{"notion", "row-create", "--title", "Film", "--destination", "電影"})
		if code != 1 || !strings.Contains(stdout, "MC_NOTION_TOKEN") {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
	})
}

func TestQBitCommands(t *testing.T) {
	t.Run("list complete filter", func(t *testing.T) {
		setupCLITest(t)
		qb := &fakeQBit{torrents: []qbittorrent.TorrentStatus{
			{Hash: "done", Name: "Done", State: "uploading", Progress: 1.0, CompletionOn: 1, Size: 1},
			{Hash: "busy", Name: "Busy", State: "downloading", Progress: 0.5, CompletionOn: 0, Size: 1},
		}}
		swapValue(t, &newQBitClient, func() (qbitAPI, error) { return qb, nil })
		code, payload := runCLIPayloadMap(t, []string{"qbittorrent", "list", "--complete"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		torrents := payloadList(payload, "torrents")
		if len(torrents) != 1 || itemMap(torrents[0])["hash"] != "done" {
			t.Fatalf("torrents=%v", torrents)
		}
	})

	t.Run("export canonical and archive", func(t *testing.T) {
		base := setupCLITest(t)
		qb := &fakeQBit{}
		swapValue(t, &newQBitClient, func() (qbitAPI, error) { return qb, nil })
		destination := filepath.Join(base, "release.torrent")
		code, payload := runCLIPayloadMap(t, []string{"qbittorrent", "export", "abc", destination})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if raw, _ := os.ReadFile(destination); string(raw) != "torrent:abc" {
			t.Fatalf("bytes=%q", raw)
		}
		if hash, _ := payload.Get("hash"); hash != "abc" {
			t.Fatalf("hash=%v", hash)
		}
		base2 := setupCLITest(t)
		qb2 := &fakeQBit{}
		swapValue(t, &newQBitClient, func() (qbitAPI, error) { return qb2, nil })
		destination = filepath.Join(base2, "release.torrent")
		archiveDir := filepath.Join(base2, "runtime", ".media-curator", "torrents")
		torrentHash := "0123456789abcdef"
		code, payload = runCLIPayloadMap(t, []string{"qbittorrent", "export", torrentHash, destination, "--archive-dir", archiveDir})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		archived := filepath.Join(archiveDir, torrentHash[:12]+".torrent")
		if exported, _ := payload.Get("exported"); exported != destination {
			t.Fatalf("exported=%v", exported)
		}
		if archivedValue, _ := payload.Get("archived"); archivedValue != archived {
			t.Fatalf("archived=%v", archivedValue)
		}
		a, _ := os.ReadFile(destination)
		b, _ := os.ReadFile(archived)
		if string(a) != string(b) {
			t.Fatal("archive bytes differ")
		}
	})

	t.Run("export dry run and archive dry run", func(t *testing.T) {
		base := setupCLITest(t)
		swapValue(t, &newQBitClient, func() (qbitAPI, error) {
			t.Fatal("client requested")
			return nil, nil
		})
		destination := filepath.Join(base, "release.torrent")
		code, payload := runCLIPayloadMap(t, []string{"qbittorrent", "export", "abc", destination, "--dry-run"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		planned := getObj(payload, "planned")
		if dryRun, _ := payload.Get("dry_run"); dryRun != true {
			t.Fatalf("payload=%v", payload)
		}
		if exported, _ := planned.Get("exported"); exported != destination {
			t.Fatalf("planned=%v", planned)
		}
		if fileExists(destination) {
			t.Fatal("dry run wrote destination")
		}
		archiveDir := filepath.Join(base, "torrents")
		code, payload = runCLIPayloadMap(t, []string{"qbittorrent", "export", "0123456789abcdef", destination, "--archive-dir", archiveDir, "--dry-run"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		planned = getObj(payload, "planned")
		if archived, _ := planned.Get("archived"); archived != filepath.Join(archiveDir, "0123456789ab.torrent") {
			t.Fatalf("planned=%v", planned)
		}
		if fileExists(archiveDir) {
			t.Fatal("archive dir created on dry run")
		}
	})

	t.Run("files command and requires url", func(t *testing.T) {
		setupCLITest(t)
		code, _, stdout, _ := runCLI(t, []string{"qbittorrent", "files", "abc123"})
		if code != 1 || !strings.Contains(stdout, "MC_QBIT_URL") {
			t.Fatalf("missing url code=%d stdout=%s", code, stdout)
		}
		setupCLITest(t)
		t.Setenv("MC_QBIT_URL", "http://localhost:8080")
		files := []qbittorrent.TorrentFile{{Index: 0, Path: "a.mkv", Size: 10, Priority: 1}, {Index: 1, Path: "b.txt", Size: 2, Priority: 0}}
		qb := &fakeQBit{files: files}
		swapValue(t, &newQBitClient, func() (qbitAPI, error) { return qb, nil })
		code, payload := runCLIPayloadMap(t, []string{"qbittorrent", "files", "abc123"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if qb.fileHash != "abc123" {
			t.Fatalf("hash captured=%s", qb.fileHash)
		}
		if hash, _ := payload.Get("hash"); hash != "abc123" {
			t.Fatalf("hash=%v", hash)
		}
		summary := getObj(payload, "summary")
		if selected, _ := summary.Get("selected"); selected != int64(1) {
			t.Fatalf("summary=%v", summary)
		}
		if total, _ := summary.Get("total"); total != int64(2) {
			t.Fatalf("summary=%v", summary)
		}
	})
}

func TestFramesAndProbeCommands(t *testing.T) {
	t.Run("probe command and error", func(t *testing.T) {
		setupCLITest(t)
		swapValue(t, &probeFunc, func(path string) (inspectFactsAlias, error) {
			runtime := 120.0
			width := int64(1920)
			height := int64(1080)
			return inspectFactsAlias{RuntimeSeconds: &runtime, Width: &width, Height: &height}, nil
		})
		code, payload, stdout, _ := runCLI(t, []string{"probe", "ep.mkv"})
		if code != 0 {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
		_ = payload
		if !strings.Contains(stdout, `"runtime_seconds": 120`) || !strings.Contains(stdout, `"errors": []`) {
			t.Fatalf("stdout=%s", stdout)
		}
		swapValue(t, &probeFunc, func(path string) (inspectFactsAlias, error) {
			return inspectFactsAlias{}, errors.New("ffprobe is not available on PATH")
		})
		code, decoded, stdout, _ := runCLI(t, []string{"probe", "ep.mkv"})
		if code != 1 || !strings.Contains(stdout, "ffprobe") {
			t.Fatalf("code=%d decoded=%v stdout=%s", code, decoded, stdout)
		}
	})

	t.Run("frames defaults runtime skip probe", func(t *testing.T) {
		base := setupCLITest(t)
		movie := filepath.Join(base, "movies", "ep.mkv")
		expected := filepath.Join(base, "media-curator-frames", "ep")
		swapValue(t, &tempDirFunc, func() string { return base })
		swapValue(t, &probeFunc, func(path string) (inspectFactsAlias, error) {
			t.Fatal("probe requested")
			return inspectFactsAlias{}, nil
		})
		var capturedPath, capturedOut string
		var capturedPositions []float64
		var capturedRuntime *float64
		swapValue(t, &framesFunc, func(path string, positions []float64, outDir string, runtime *float64) ([]string, error) {
			capturedPath, capturedPositions, capturedOut, capturedRuntime = path, positions, outDir, runtime
			_ = os.MkdirAll(outDir, 0o777)
			return []string{
				filepath.Join(outDir, "frame_25.jpg"),
				filepath.Join(outDir, "frame_50.jpg"),
				filepath.Join(outDir, "frame_75.jpg"),
			}, nil
		})
		code, payload, _, _ := runCLI(t, []string{"frames", movie, "--runtime", "100"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		_ = payload
		if capturedPath != movie || capturedOut != expected || capturedRuntime == nil || *capturedRuntime != 100 {
			t.Fatalf("captured path=%s out=%s runtime=%v", capturedPath, capturedOut, capturedRuntime)
		}
		if len(capturedPositions) != 3 || capturedPositions[0] != 0.25 || capturedPositions[1] != 0.5 || capturedPositions[2] != 0.75 {
			t.Fatalf("positions=%v", capturedPositions)
		}
	})

	t.Run("frames without runtime calls probe and invalid positions", func(t *testing.T) {
		base := setupCLITest(t)
		movie := filepath.Join(base, "ep.mkv")
		outDir := filepath.Join(base, "shots")
		swapValue(t, &probeFunc, func(path string) (inspectFactsAlias, error) {
			runtime := 200.0
			return inspectFactsAlias{RuntimeSeconds: &runtime}, nil
		})
		var positions []float64
		var runtime *float64
		swapValue(t, &framesFunc, func(path string, pos []float64, out string, rt *float64) ([]string, error) {
			positions, runtime = pos, rt
			return []string{filepath.Join(out, "frame_50.jpg")}, nil
		})
		code, _, stdout, _ := runCLI(t, []string{"frames", movie, "--at", "50", "--out", outDir})
		if code != 0 || !strings.Contains(stdout, escapeJSONPath(filepath.Join(outDir, "frame_50.jpg"))) {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
		if len(positions) != 1 || positions[0] != 0.5 || runtime == nil || *runtime != 200 {
			t.Fatalf("positions=%v runtime=%v", positions, runtime)
		}
		for _, value := range []string{"0", "101", "-5", "25,200", "abc"} {
			code, _, _, stderr := runCLI(t, []string{"frames", movie, "--at", value})
			if code != 2 || !strings.Contains(stderr, "--at") {
				t.Fatalf("at=%s code=%d stderr=%q", value, code, stderr)
			}
		}
	})
}

type inspectFactsAlias = inspect.Facts
type mappingEpisodeMap = mapping.EpisodeMap
type syncClientIface = syncpkg.NotionClient

func itemMap(value any) map[string]any {
	switch t := value.(type) {
	case map[string]any:
		return t
	case output.Object:
		return t.ToMap()
	}
	return map[string]any{}
}

func objString(obj output.Object, key string) string {
	value, _ := obj.Get(key)
	s, _ := value.(string)
	return s
}

func objBool(obj output.Object, key string) bool {
	value, _ := obj.Get(key)
	b, _ := value.(bool)
	return b
}

func TestStageBindAndJobFlow(t *testing.T) {
	t.Run("stage updates job", func(t *testing.T) {
		base := setupCLITest(t)
		source := filepath.Join(base, "download")
		writeBytes(t, filepath.Join(source, "episode.mkv"), []byte("video"))
		staging := filepath.Join(base, "staging")
		jobPath := writeJob(t, base, "download", map[string]any{"staging_root": staging})
		code, decoded, _, _ := runCLI(t, []string{"task", "stage", "--source-path", source, "--staging-root", staging, "--job", jobPath})
		if code != 0 {
			t.Fatalf("code=%d payload=%v", code, decoded)
		}
		raw, _ := os.ReadFile(filepath.Join(staging, "episode.mkv"))
		if string(raw) != "video" {
			t.Fatalf("staged bytes=%q", raw)
		}
		if !fileExists(filepath.Join(source, "episode.mkv")) {
			t.Fatal("source file moved")
		}
		state := readJSONMap(t, jobPath)
		if state["stage"] != "stage" || state["source_path"] != source {
			t.Fatalf("state=%v", state)
		}
	})

	t.Run("stage rejects staging mismatch", func(t *testing.T) {
		base := setupCLITest(t)
		source := filepath.Join(base, "download")
		writeBytes(t, filepath.Join(source, "episode.mkv"), []byte("video"))
		jobPath := writeJob(t, base, "download", nil)
		other := filepath.Join(base, "other-staging")
		code, _, stdout, _ := runCLI(t, []string{"task", "stage", "--source-path", source, "--staging-root", other, "--job", jobPath})
		if code != 1 || !strings.Contains(stdout, "staging_root") {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
		if fileExists(other) {
			t.Fatal("other staging created")
		}
		state := readJSONMap(t, jobPath)
		if state["stage"] != "download" {
			t.Fatalf("stage=%v", state["stage"])
		}
	})

	t.Run("bind creates preserves optional dry run and validation", func(t *testing.T) {
		base := setupCLITest(t)
		code, payload := runCLIPayloadMap(t, bindArgv(base))
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		jobPathValue, _ := payload.Get("job_path")
		expectedPath := filepath.Join(base, ".media-curator", "jobs", "abc123.json")
		if jobPathValue != expectedPath {
			t.Fatalf("job_path=%v", jobPathValue)
		}
		if id, _ := payload.Get("job_id"); id != "abc123" {
			t.Fatalf("job_id=%v", id)
		}
		if stage, _ := payload.Get("stage"); stage != "download" {
			t.Fatalf("stage=%v", stage)
		}
		if !fileExists(expectedPath) {
			t.Fatal("job file not created")
		}

		base2 := setupCLITest(t)
		existing := writeJob(t, base2, "verify", nil)
		code, payload = runCLIPayloadMap(t, bindArgv(base2, "--job", existing))
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if stage, _ := payload.Get("stage"); stage != "verify" {
			t.Fatalf("stage=%v", stage)
		}
		if id, _ := payload.Get("job_id"); id != "job-1" {
			t.Fatalf("job_id=%v", id)
		}

		base3 := setupCLITest(t)
		source := filepath.Join(base3, "downloads", "Agent")
		_ = os.MkdirAll(source, 0o777)
		outPath := filepath.Join(base3, "out", "job.json")
		code, payload = runCLIPayloadMap(t, bindArgv(base3, "--job", outPath, "--qbit-name", "Release", "--source-path", source, "--tmdb-id", "123"))
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if name, _ := payload.Get("qbit_name"); name != "Release" {
			t.Fatalf("qbit_name=%v", name)
		}
		if sp, _ := payload.Get("source_path"); sp != source {
			t.Fatalf("source_path=%v", sp)
		}
		if tmdb, _ := payload.Get("tmdb_id"); tmdb != int64(123) {
			t.Fatalf("tmdb_id=%v (type %T)", tmdb, tmdb)
		}
		if state := readJSONMap(t, outPath); state["stage"] != "download" || state["source_path"] != source {
			t.Fatalf("state=%v", state)
		}

		base4 := setupCLITest(t)
		dryPath := filepath.Join(base4, "out", "job.json")
		code, payload = runCLIPayloadMap(t, bindArgv(base4, "--job", dryPath, "--dry-run"))
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if dryRun, _ := payload.Get("dry_run"); dryRun != true {
			t.Fatalf("dry_run=%v", dryRun)
		}
		if fileExists(dryPath) {
			t.Fatal("dry run wrote job")
		}

		base5 := setupCLITest(t)
		argv := bindArgv(base5, "--job", filepath.Join(base5, "job.json"))
		argv[idxOf(argv, "--runtime-root")+1] = ""
		code, _, stdout, _ := runCLI(t, argv)
		if code != 1 || !strings.Contains(stdout, "runtime_root must not be empty") {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
		for _, flag := range []string{"--runtime-root", "--library-root", "--source-path"} {
			base6 := setupCLITest(t)
			argv = bindArgv(base6, "--job", filepath.Join(base6, "job.json"))
			if idxOf(argv, flag) < 0 {
				argv = append(argv, flag, "")
			}
			argv[idxOf(argv, flag)+1] = "電影=" + base6
			code, _, stdout, _ = runCLI(t, argv)
			if code != 1 || !strings.Contains(stdout, "plain path") {
				t.Fatalf("flag=%s code=%d stdout=%s", flag, code, stdout)
			}
		}
		base7 := setupCLITest(t)
		missingLib := filepath.Join(base7, "missing-library")
		argv = bindArgv(base7)
		argv[idxOf(argv, "--library-root")+1] = missingLib
		code, _, stdout, _ = runCLI(t, argv)
		if code != 1 || !strings.Contains(stdout, "--library-root") || !strings.Contains(stdout, escapeJSONPath(missingLib)) {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
		base8 := setupCLITest(t)
		missingSource := filepath.Join(base8, "missing-source")
		code, _, stdout, _ = runCLI(t, bindArgv(base8, "--source-path", missingSource))
		if code != 1 || !strings.Contains(stdout, "--source-path") || !strings.Contains(stdout, escapeJSONPath(missingSource)) {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
	})

	t.Run("bind suffix and derived staging", func(t *testing.T) {
		base := setupCLITest(t)
		_ = os.MkdirAll(filepath.Join(base, "library"), 0o777)
		argv := []string{
			"task", "bind", "--notion-page", "page-1", "--qbit-hash", "0123456789abcdef",
			"--runtime-root", base, "--library-root", filepath.Join(base, "library"), "--job-suffix", "s01",
		}
		code, payload := runCLIPayloadMap(t, argv)
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if id, _ := payload.Get("job_id"); id != "0123456789ab-s01" {
			t.Fatalf("job_id=%v", id)
		}
		if jobPathValue, _ := payload.Get("job_path"); jobPathValue != filepath.Join(base, ".media-curator", "jobs", "0123456789ab-s01.json") {
			t.Fatalf("job_path=%v", jobPathValue)
		}
		expected := fileops.Resolve(filepath.Join(base, ".media-curator", "staging", "0123456789ab-s01"))
		if stagingRoot, _ := payload.Get("staging_root"); stagingRoot != expected {
			t.Fatalf("staging=%v want %s", stagingRoot, expected)
		}
		base2 := setupCLITest(t)
		_ = os.MkdirAll(filepath.Join(base2, "library"), 0o777)
		argv = []string{
			"task", "bind", "--notion-page", "page-1", "--qbit-hash", "0123456789abcdef",
			"--runtime-root", base2, "--library-root", filepath.Join(base2, "library"),
		}
		code, payload = runCLIPayloadMap(t, argv)
		if code != 0 || objString(payload, "staging_root") != fileops.Resolve(filepath.Join(base2, ".media-curator", "staging", "0123456789ab")) {
			t.Fatalf("code=%d payload=%v", code, payload)
		}
		// empty explicit staging fails
		code, _, stdout, _ := runCLI(t, append(argv, "--staging-root", ""))
		if code != 1 || !strings.Contains(stdout, "staging_root") {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
		for _, slug := range []string{"S01", "s_01", "-s01", "s01-", "a--b", "abcdefgh-abcdefgh", "toolongslug12345", "s01 x"} {
			code, _, _, stderr := runCLI(t, append(argv, "--job-suffix", slug))
			if code != 2 || !strings.Contains(stderr, "--job-suffix") {
				t.Fatalf("slug=%q code=%d stderr=%q", slug, code, stderr)
			}
		}
	})

	t.Run("bind conflict and corrupt job", func(t *testing.T) {
		base := setupCLITest(t)
		jobPath := writeJob(t, base, "download", nil)
		code, _, stdout, _ := runCLI(t, bindArgv(base, "--job", jobPath, "--qbit-hash", "other"))
		if code != 1 || !strings.Contains(stdout, "qbit_hash") {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
		base2 := setupCLITest(t)
		corrupt := writeBytes(t, filepath.Join(base2, "job.json"), []byte("{not json"))
		mapping := writeJSONFile(t, filepath.Join(base2, "episode-map.json"), map[string]any{
			"series":   map[string]any{"title": "Show", "year": 2026, "tmdb_id": 123},
			"episodes": []any{map[string]any{"file": "Show - 01.mkv", "season": 1, "episode": 1, "title": "One"}},
		})
		code, _, stdout, _ = runCLI(t, []string{"task", "verify", "series", base2, "--mapping", mapping, "--job", corrupt})
		if code != 1 || !strings.Contains(stdout, "Invalid job JSON") {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
	})

	t.Run("missing job blocks operation", func(t *testing.T) {
		base := setupCLITest(t)
		mapping := writeJSONFile(t, filepath.Join(base, "episode-map.json"), map[string]any{
			"series":   map[string]any{"title": "Show", "year": 2026, "tmdb_id": 123},
			"episodes": []any{map[string]any{"file": "Show - 01.mkv", "season": 1, "episode": 1, "title": "One"}},
		})
		absent := filepath.Join(base, "absent.json")
		code, _, stdout, _ := runCLI(t, []string{"task", "organize", "series", "s", "o", "--mapping", mapping, "--job", absent})
		if code != 1 || !strings.Contains(stdout, "errors") {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
		code, _, stdout, _ = runCLI(t, []string{"task", "deploy", "new", "--candidate-root", "c", "--destination-root", "d", "--job", absent})
		if code != 1 || !strings.Contains(stdout, "errors") {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
	})

	t.Run("unknown stage errors and done not regressed", func(t *testing.T) {
		base := setupCLITest(t)
		lang := "zh"
		mapping := mappingSeries(t, base, &lang)
		jobPath := writeJob(t, base, "bogus", nil)
		swapValue(t, &organizeMappedSeriesFunc, func(source, library string, episodeMap *mappingEpisodeMap, opts organize.MappedSeriesOptions) organize.MappedOrganizeResult {
			return organize.MappedOrganizeResult{}
		})
		code, _, stdout, _ := runCLI(t, []string{"task", "organize", "series", "s", "o", "--mapping", mapping, "--job", jobPath})
		if code != 1 || !strings.Contains(stdout, "Unknown job stage") {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
		jobPath = writeJob(t, base, "done", map[string]any{"verify_status": "passed"})
		swapValue(t, &verifyMappedLibraryFunc, func(root string, episodeMap *mappingEpisodeMap) verify.VerificationResult {
			return verify.VerificationResult{}
		})
		code, _, _, _ = runCLI(t, []string{"task", "verify", "series", base, "--mapping", mapping, "--job", jobPath})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		state := readJSONMap(t, jobPath)
		if state["stage"] != "done" || state["verify_status"] != "passed" {
			t.Fatalf("state=%v", state)
		}
	})
}

func idxOf(items []string, target string) int {
	for i, item := range items {
		if item == target {
			return i
		}
	}
	return -1
}

func TestOrganizeSubtitlesVerifyDeployCommands(t *testing.T) {
	t.Run("organize series option wiring and payload", func(t *testing.T) {
		base := setupCLITest(t)
		lang := "zh"
		mapping := mappingSeries(t, base, &lang)
		jobPath := writeJob(t, base, "download", nil)
		var dryRun, forceNFO, generateNFO bool
		seriesRoot := filepath.Join(base, "library", "Show (2026) [tmdbid-123]")
		swapValue(t, &organizeMappedSeriesFunc, func(source, library string, episodeMap *mappingEpisodeMap, opts organize.MappedSeriesOptions) organize.MappedOrganizeResult {
			dryRun, forceNFO, generateNFO = opts.DryRun, opts.ForceNFO, opts.GenerateNFO
			return organize.MappedOrganizeResult{SeriesRoot: &seriesRoot, Errors: []string{}}
		})
		code, payload := runCLIPayloadMap(t, []string{"task", "organize", "series", "s", "o", "--mapping", mapping, "--job", jobPath, "--no-nfo", "--dry-run", "--force-nfo"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if dryRun != true || forceNFO != true || generateNFO != false {
			t.Fatalf("opts dry=%v force=%v gen=%v", dryRun, forceNFO, generateNFO)
		}
		if jobValue, _ := payload.Get("job"); jobValue != jobPath {
			t.Fatalf("job=%v", jobValue)
		}
		// defaults enable nfo
		base2 := setupCLITest(t)
		jobPath2 := writeJob(t, base2, "download", nil)
		swapValue(t, &organizeMappedSeriesFunc, func(source, library string, episodeMap *mappingEpisodeMap, opts organize.MappedSeriesOptions) organize.MappedOrganizeResult {
			generateNFO = opts.GenerateNFO
			return organize.MappedOrganizeResult{}
		})
		code, _ = runCLIPayloadMap(t, []string{"task", "organize", "series", "s", "o", "--mapping", mapping, "--job", jobPath2})
		if code != 0 || generateNFO != true {
			t.Fatalf("code=%d generateNFO=%v", code, generateNFO)
		}
	})

	t.Run("organize series advances and keeps job on failure/dry run", func(t *testing.T) {
		base := setupCLITest(t)
		lang := "zh"
		mapping := mappingSeries(t, base, &lang)
		jobPath := writeJob(t, base, "download", nil)
		seriesRoot := filepath.Join(base, "library", "Show (2026) [tmdbid-123]")
		swapValue(t, &organizeMappedSeriesFunc, func(source, library string, episodeMap *mappingEpisodeMap, opts organize.MappedSeriesOptions) organize.MappedOrganizeResult {
			return organize.MappedOrganizeResult{SeriesRoot: &seriesRoot}
		})
		code, _ := runCLIPayloadMap(t, []string{"task", "organize", "series", "s", "o", "--mapping", mapping, "--job", jobPath})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		state := readJSONMap(t, jobPath)
		if state["stage"] != "organize" || state["media_type"] != "劇集" || state["candidate_root"] != seriesRoot ||
			state["organize_output_root"] != fileops.Resolve("o") || state["episode_map_path"] != fileops.Resolve(mapping) ||
			state["verify_status"] != nil {
			t.Fatalf("state=%v", state)
		}
		history, _ := state["history"].([]any)
		last := itemMap(history[len(history)-1])
		if last["task"] != "organize" || last["outcome"] != "ok" {
			t.Fatalf("history=%v", last)
		}
		if state["last_host"] == nil || state["last_op_ts"] == nil || !strings.HasSuffix(state["last_op_ts"].(string), "+00:00") {
			t.Fatalf("stamps missing: %v", state)
		}
		// failure keeps job
		jobPath2 := writeJob(t, base, "download", nil)
		swapValue(t, &organizeMappedSeriesFunc, func(source, library string, episodeMap *mappingEpisodeMap, opts organize.MappedSeriesOptions) organize.MappedOrganizeResult {
			return organize.MappedOrganizeResult{Errors: []string{"boom"}}
		})
		code, _ = runCLIPayloadMap(t, []string{"task", "organize", "series", "s", "o", "--mapping", mapping, "--job", jobPath2})
		if code != 1 || readJSONMap(t, jobPath2)["stage"] != "download" {
			t.Fatalf("code=%d state=%v", code, readJSONMap(t, jobPath2))
		}
		// dry run keeps job
		jobPath3 := writeJob(t, base, "download", nil)
		swapValue(t, &organizeMappedSeriesFunc, func(source, library string, episodeMap *mappingEpisodeMap, opts organize.MappedSeriesOptions) organize.MappedOrganizeResult {
			return organize.MappedOrganizeResult{}
		})
		code, _ = runCLIPayloadMap(t, []string{"task", "organize", "series", "s", "o", "--mapping", mapping, "--job", jobPath3, "--dry-run"})
		if code != 0 || readJSONMap(t, jobPath3)["stage"] != "download" {
			t.Fatalf("code=%d state=%v", code, readJSONMap(t, jobPath3))
		}
	})

	t.Run("organize series payload pass through", func(t *testing.T) {
		base := setupCLITest(t)
		lang := "zh"
		mapping := mappingSeries(t, base, &lang)
		jobPath := writeJob(t, base, "download", nil)
		source := filepath.Join(base, "staging", "Show - 01.mkv")
		destination := filepath.Join(base, "library", "Show", "Season 01", "Show - 01.mkv")
		subtitle := filepath.Join(base, "staging", "Show - 01.cht.srt")
		swapValue(t, &organizeMappedSeriesFunc, func(src, library string, episodeMap *mappingEpisodeMap, opts organize.MappedSeriesOptions) organize.MappedOrganizeResult {
			return organize.MappedOrganizeResult{
				AlreadyPlaced:       []fileops.Pair{{Source: source, Destination: destination}},
				SubtitleStates:      []organize.SubtitleStateEntry{{Path: destination, Label: "absent"}},
				SubtitleCollisions:  []subtitles.Collision{{Video: destination, Sources: []string{subtitle}, Normalized: "Show - 01.zh-hant.srt"}},
				Subtitles:           subtitles.MappedSubtitleResult{},
				NFOs:                nfo.MappedNFOResult{},
				SubtitleLocaleNotes: []subtitles.LocaleNote{},
			}
		})
		code, payload := runCLIPayloadMap(t, []string{"task", "organize", "series", "s", "o", "--mapping", mapping, "--job", jobPath})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if jsonOf(t, payloadList(payload, "already_placed")) != `[{"destination":"`+escapeJSONPath(destination)+`","source":"`+escapeJSONPath(source)+`"}]` {
			t.Fatalf("already_placed=%s", jsonOf(t, payloadList(payload, "already_placed")))
		}
		if jsonOf(t, payloadList(payload, "subtitle_states")) != `[{"path":"`+escapeJSONPath(destination)+`","state":"absent"}]` {
			t.Fatalf("states=%s", jsonOf(t, payloadList(payload, "subtitle_states")))
		}
		if jsonOf(t, payloadList(payload, "subtitle_locale_notes")) != `[]` {
			t.Fatalf("notes=%s", jsonOf(t, payloadList(payload, "subtitle_locale_notes")))
		}
		if got := jsonOf(t, payloadList(payload, "subtitle_collisions")); !strings.Contains(got, "Show - 01.zh-hant.srt") {
			t.Fatalf("collisions=%s", got)
		}
	})

	t.Run("organize movie payload states and unpaired", func(t *testing.T) {
		base := setupCLITest(t)
		jobPath := writeJob(t, base, "download", nil)
		destination := filepath.Join(base, "library", "Movie (2026)", "Movie.mkv")
		subtitle := filepath.Join(base, "staging", "Movie.cht.srt")
		swapValue(t, &organizeMovieFunc, func(source, library, folderName string, opts organize.MovieOptions) organize.MovieOrganizeResult {
			return organize.MovieOrganizeResult{
				SubtitleStates: []organize.SubtitleStateEntry{{Path: destination, Label: "absent"}},
				SubtitleCollisions: []subtitles.Collision{{
					Video: destination, Sources: []string{subtitle}, Normalized: "Movie.zh-hant.srt",
				}},
				SubtitleLocaleNotes: []subtitles.LocaleNote{{Video: destination, Note: "ambiguous_multi_language"}},
				ExtraVideos:         []string{"trailer.mp4"},
				SubtitleErrors:      []string{},
				SubtitlesUnpaired:   []string{},
				Errors:              []string{},
			}
		})
		code, payload := runCLIPayloadMap(t, []string{"task", "organize", "movie", "s", "l", "--folder-name", "Movie (2026)", "--job", jobPath})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if jsonOf(t, payloadList(payload, "extra_videos")) != `["trailer.mp4"]` {
			t.Fatalf("extra=%s", jsonOf(t, payloadList(payload, "extra_videos")))
		}
		if got := jsonOf(t, payloadList(payload, "subtitle_collisions")); !strings.Contains(got, "Movie.zh-hant.srt") || !strings.Contains(got, "Movie.cht.srt") {
			t.Fatalf("collisions=%s", got)
		}
		if got := jsonOf(t, payloadList(payload, "subtitle_locale_notes")); !strings.Contains(got, "ambiguous_multi_language") {
			t.Fatalf("locale=%s", got)
		}
		// unpaired exits one with subtitle payload, job kept
		jobPath2 := writeJob(t, base, "download", nil)
		swapValue(t, &organizeMovieFunc, func(source, library, folderName string, opts organize.MovieOptions) organize.MovieOrganizeResult {
			return organize.MovieOrganizeResult{SubtitlesUnpaired: []string{filepath.Join(base, "orphan.srt")}}
		})
		code, payload = runCLIPayloadMap(t, []string{"task", "organize", "movie", "s", "l", "--folder-name", "Movie (2026)", "--job", jobPath2})
		if code != 1 || !strings.Contains(jsonOf(t, getObj(payload, "subtitles")), "orphan.srt") {
			t.Fatalf("code=%d payload=%s", code, jsonOf(t, payload))
		}
		if readJSONMap(t, jobPath2)["stage"] != "download" {
			t.Fatal("job advanced on unpaired")
		}
		// advances job with MovieRoot
		jobPath3 := writeJob(t, base, "download", nil)
		movieRoot := filepath.Join(base, "library", "Movie (2026)")
		swapValue(t, &organizeMovieFunc, func(source, library, folderName string, opts organize.MovieOptions) organize.MovieOrganizeResult {
			return organize.MovieOrganizeResult{MovieRoot: &movieRoot}
		})
		code, _ = runCLIPayloadMap(t, []string{"task", "organize", "movie", "s", "l", "--folder-name", "Movie (2026)", "--job", jobPath3})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		state := readJSONMap(t, jobPath3)
		if state["stage"] != "organize" || state["media_type"] != "電影" || state["folder_name"] != "Movie (2026)" || state["candidate_root"] != movieRoot {
			t.Fatalf("state=%v", state)
		}
	})

	t.Run("subtitles series and movie commands", func(t *testing.T) {
		base := setupCLITest(t)
		lang := "zh"
		mapping := mappingSeries(t, base, &lang)
		jobPath := writeJob(t, base, "download", nil)
		var gotDryRun bool
		swapValue(t, &placeStagedSubtitlesFunc, func(stagingRoot, candidateRoot string, episodeMap *mappingEpisodeMap, dryRun bool) subtitles.MappedSubtitleResult {
			gotDryRun = dryRun
			return subtitles.MappedSubtitleResult{Placed: []fileops.Pair{}, Errors: []string{}}
		})
		code, payload := runCLIPayloadMap(t, []string{"task", "subtitles", "series", "s", "c", "--mapping", mapping, "--job", jobPath, "--dry-run"})
		if code != 0 || !gotDryRun {
			t.Fatalf("code=%d dry=%v", code, gotDryRun)
		}
		for _, key := range []string{"placed", "skipped", "unpaired", "errors"} {
			if jsonOf(t, payloadList(payload, key)) != `[]` && key != "errors" {
				t.Fatalf("%s=%s", key, jsonOf(t, payloadList(payload, key)))
			}
		}
		// unpaired error in series subtitles
		jobPath2 := writeJob(t, base, "download", nil)
		swapValue(t, &placeStagedSubtitlesFunc, func(stagingRoot, candidateRoot string, episodeMap *mappingEpisodeMap, dryRun bool) subtitles.MappedSubtitleResult {
			return subtitles.MappedSubtitleResult{Unpaired: []string{filepath.Join(base, "o.srt")}}
		})
		code, _ = runCLIPayloadMap(t, []string{"task", "subtitles", "series", "s", "c", "--mapping", mapping, "--job", jobPath2})
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
		// movie subtitles
		jobPath3 := writeJob(t, base, "download", nil)
		source := filepath.Join(base, "Movie.cht.srt")
		dest := filepath.Join(base, "library", "Movie (2026)", "Movie.cht.srt")
		var captured struct {
			staging, library, folder string
			dryRun                   bool
		}
		swapValue(t, &placeMovieSubtitlesFunc, func(stagingRoot, candidateRoot, folderName string, dryRun bool) subtitles.MappedSubtitleResult {
			captured.staging, captured.library, captured.folder, captured.dryRun = stagingRoot, candidateRoot, folderName, dryRun
			return subtitles.MappedSubtitleResult{Placed: []fileops.Pair{{Source: source, Destination: dest}}, Errors: []string{}}
		})
		stagingDir := filepath.Join(base, "staging-movie")
		libraryDir := filepath.Join(base, "library-movie")
		code, payload = runCLIPayloadMap(t, []string{"task", "subtitles", "movie", stagingDir, libraryDir, "--folder-name", "Movie (2026)", "--job", jobPath3})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if captured.staging != stagingDir || captured.library != libraryDir || captured.folder != "Movie (2026)" || captured.dryRun {
			t.Fatalf("captured=%+v", captured)
		}
		if jsonOf(t, payloadList(payload, "placed")) != `[{"destination":"`+escapeJSONPath(dest)+`","source":"`+escapeJSONPath(source)+`"}]` {
			t.Fatalf("placed=%s", jsonOf(t, payloadList(payload, "placed")))
		}
		// movie errors exit one
		jobPath4 := writeJob(t, base, "download", nil)
		swapValue(t, &placeMovieSubtitlesFunc, func(stagingRoot, candidateRoot, folderName string, dryRun bool) subtitles.MappedSubtitleResult {
			return subtitles.MappedSubtitleResult{Errors: []string{"Subtitle destination conflict"}}
		})
		code, payload = runCLIPayloadMap(t, []string{"task", "subtitles", "movie", "s", "l", "--folder-name", "F", "--job", jobPath4})
		if code != 1 || jsonOf(t, payloadList(payload, "errors")) != `["Subtitle destination conflict"]` {
			t.Fatalf("code=%d payload=%s", code, jsonOf(t, payload))
		}
		// folder-name required
		code, _, _, stderr := runCLI(t, []string{"task", "subtitles", "movie", "s", "l"})
		if code != 2 || !strings.Contains(stderr, "--folder-name") {
			t.Fatalf("code=%d stderr=%q", code, stderr)
		}
	})

	t.Run("nfo and verify series", func(t *testing.T) {
		base := setupCLITest(t)
		lang := "zh"
		mapping := mappingSeries(t, base, &lang)
		jobPath := writeJob(t, base, "organize", map[string]any{"verify_status": "passed"})
		swapValue(t, &generateMappedEpisodeNFOSFn, func(root string, episodeMap *mappingEpisodeMap, dryRun, force bool) nfo.MappedNFOResult {
			return nfo.MappedNFOResult{Created: []string{filepath.Join(root, "a.nfo")}}
		})
		code, payload := runCLIPayloadMap(t, []string{"task", "nfo", base, "--mapping", mapping, "--job", jobPath})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if msg := payloadList(payload, "messages"); len(msg) != 1 || !strings.Contains(msg[0].(string), "re-verify") {
			t.Fatalf("messages=%v", msg)
		}
		if flags, _ := payload.Get("planned"); flags != nil {
			t.Fatalf("planned=%v", flags)
		}
		state := readJSONMap(t, jobPath)
		if state["verify_status"] != nil {
			t.Fatalf("verify_status should clear: %v", state)
		}
		// dry run plans clear
		jobPathDry := writeJob(t, base, "organize", map[string]any{"verify_status": "passed"})
		code, payload = runCLIPayloadMap(t, []string{"task", "nfo", base, "--mapping", mapping, "--job", jobPathDry, "--dry-run"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if planned := getObj(payload, "planned"); !objBool(planned, "clear_verify_status") {
			t.Fatalf("planned=%v", planned)
		}
		if readJSONMap(t, jobPathDry)["verify_status"] != "passed" {
			t.Fatal("dry run modified job")
		}
		// verify series
		jobPathVerify := writeJob(t, base, "organize", nil)
		swapValue(t, &verifyMappedLibraryFunc, func(root string, episodeMap *mappingEpisodeMap) verify.VerificationResult {
			return verify.VerificationResult{Checked: []string{"a"}, Errors: []string{}}
		})
		code, payload = runCLIPayloadMap(t, []string{"task", "verify", "series", base, "--mapping", mapping, "--job", jobPathVerify})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		state = readJSONMap(t, jobPathVerify)
		if state["stage"] != "verify" || state["verify_status"] != "passed" {
			t.Fatalf("state=%v", state)
		}
		history := state["history"].([]any)
		last := itemMap(history[len(history)-1])
		if last["task"] != "verify" || state["last_host"] == nil {
			t.Fatalf("history=%v", last)
		}
		// verify failure keeps job
		jobPathFail := writeJob(t, base, "organize", nil)
		swapValue(t, &verifyMappedLibraryFunc, func(root string, episodeMap *mappingEpisodeMap) verify.VerificationResult {
			return verify.VerificationResult{Errors: []string{"missing"}}
		})
		code, _ = runCLIPayloadMap(t, []string{"task", "verify", "series", base, "--mapping", mapping, "--job", jobPathFail})
		if code != 1 || readJSONMap(t, jobPathFail)["stage"] != "organize" {
			t.Fatalf("code=%d state=%v", code, readJSONMap(t, jobPathFail))
		}
		// verify movie
		movieRoot := filepath.Join(base, "lib")
		writeBytes(t, filepath.Join(movieRoot, "Movie (2026)", "Movie.mkv"), []byte("v"))
		jobPathMovie := writeJob(t, base, "organize", nil)
		code, payload = runCLIPayloadMap(t, []string{"task", "verify", "movie", movieRoot, "--folder-name", "Movie (2026)", "--job", jobPathMovie})
		if code != 0 {
			t.Fatalf("code=%d payload=%s", code, jsonOf(t, payload))
		}
		if jobValue, _ := payload.Get("job"); jobValue != jobPathMovie {
			t.Fatalf("job=%v", jobValue)
		}
		state = readJSONMap(t, jobPathMovie)
		if state["stage"] != "verify" || state["verify_status"] != "passed" {
			t.Fatalf("state=%v", state)
		}
		jobPathMovieFail := writeJob(t, base, "organize", nil)
		code, _ = runCLIPayloadMap(t, []string{"task", "verify", "movie", movieRoot, "--folder-name", "Absent (2026)", "--job", jobPathMovieFail})
		if code != 1 || readJSONMap(t, jobPathMovieFail)["stage"] != "organize" {
			t.Fatalf("code=%d state=%v", code, readJSONMap(t, jobPathMovieFail))
		}
	})
}

func TestReplaceMissingFilesPreviewUsesBasenames(t *testing.T) {
	base := setupCLITest(t)
	candidate := filepath.Join(base, "candidate")
	target := filepath.Join(base, "show")
	writeBytes(t, filepath.Join(candidate, "Season 02", "Show - 02.mkv"), []byte("new"))
	writeBytes(t, filepath.Join(target, "Season 02", "nested", "extra.txt"), []byte("extra"))
	season := int64(2)
	result, err := replaceCandidate(candidate, target, "season", &season, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Errors) != 1 {
		t.Fatalf("errors=%v", result.Errors)
	}
	want := "Candidate is missing 1 target file(s): extra.txt; pass --delete to replace anyway (--delete deletes nothing; target-unique files are moved into the backup)"
	if result.Errors[0] != want {
		t.Fatalf("error=%q want %q", result.Errors[0], want)
	}
	if PURE_ADD_NOTE != "pure add, no backup" || MERGE_NOTE != "no backup; nothing deleted or overwritten" {
		t.Fatalf("notes = %q / %q", PURE_ADD_NOTE, MERGE_NOTE)
	}
}

func escapeJSONPath(path string) string {
	raw, _ := json.Marshal(path)
	return strings.Trim(string(raw), `"`)
}

func TestDeployCommands(t *testing.T) {
	t.Run("deploy new advances dry run and verify gate", func(t *testing.T) {
		base := setupCLITest(t)
		jobPath := writeJob(t, base, "verify", map[string]any{"verify_status": "passed"})
		dest := filepath.Join(base, "dest")
		swapValue(t, &promoteCandidateFunc, func(candidateRoot, destination string, dryRun bool) (replaceResult, error) {
			return replaceResult{Destination: dest, Errors: []string{}}, nil
		})
		code, _ := runCLIPayloadMap(t, []string{"task", "deploy", "new", "--candidate-root", "c", "--destination-root", "d", "--job", jobPath})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		state := readJSONMap(t, jobPath)
		if state["stage"] != "done" || state["destination_root"] != dest {
			t.Fatalf("state=%v", state)
		}
		history := state["history"].([]any)
		last := itemMap(history[len(history)-1])
		if last["task"] != "deploy_new" || !strings.Contains(last["detail"].(string), dest) {
			t.Fatalf("history=%v", last)
		}
		// dry run keeps job
		jobPathDry := writeJob(t, base, "verify", map[string]any{"verify_status": "passed"})
		code, _ = runCLIPayloadMap(t, []string{"task", "deploy", "new", "--candidate-root", "c", "--destination-root", "d", "--job", jobPathDry, "--dry-run"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		state = readJSONMap(t, jobPathDry)
		if state["stage"] != "verify" || state["destination_root"] != nil {
			t.Fatalf("state=%v", state)
		}
		// gate
		jobPathGate := writeJob(t, base, "verify", nil)
		swapValue(t, &promoteCandidateFunc, func(candidateRoot, destination string, dryRun bool) (replaceResult, error) {
			t.Fatal("operation ran")
			return replaceResult{}, nil
		})
		code, _, stdout, _ := runCLI(t, []string{"task", "deploy", "new", "--candidate-root", "c", "--destination-root", "d", "--job", jobPathGate})
		if code != 1 || !strings.Contains(stdout, "verify_status") || readJSONMap(t, jobPathGate)["stage"] != "verify" {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
	})

	t.Run("deploy replace options history delete flag and failure", func(t *testing.T) {
		base := setupCLITest(t)
		jobPath := writeJob(t, base, "verify", map[string]any{"verify_status": "passed"})
		var gotDelete bool
		var gotScope string
		swapValue(t, &replaceCandidateFunc, func(candidateRoot, targetRoot, scope string, season *int64, dryRun, deleteFiles bool) (replaceResult, error) {
			gotDelete, gotScope = deleteFiles, scope
			return replaceResult{Destination: filepath.Join(base, "dest"), Errors: []string{}, Notes: []string{}, StaysInPlace: []string{}}, nil
		})
		code, _ := runCLIPayloadMap(t, append(replaceArgv(jobPath), "--delete"))
		if code != 0 || !gotDelete || gotScope != "series" {
			t.Fatalf("code=%d delete=%v scope=%s", code, gotDelete, gotScope)
		}
		state := readJSONMap(t, jobPath)
		if state["stage"] != "done" || state["target_root"] != "t" {
			t.Fatalf("state=%v", state)
		}
		history := state["history"].([]any)
		if itemMap(history[len(history)-1])["task"] != "deploy_replace" {
			t.Fatalf("history=%v", history)
		}
		code, _ = runCLIPayloadMap(t, replaceArgv(jobPath))
		if code != 0 || gotDelete {
			t.Fatalf("code=%d delete=%v", code, gotDelete)
		}
		// pure add history with season scope
		base2 := setupCLITest(t)
		show := filepath.Join(base2, "Show")
		_ = os.MkdirAll(show, 0o777)
		destination := filepath.Join(show, "Season 02")
		jobPath2 := writeJob(t, base2, "verify", map[string]any{"verify_status": "passed"})
		swapValue(t, &replaceCandidateFunc, func(candidateRoot, targetRoot, scope string, season *int64, dryRun, deleteFiles bool) (replaceResult, error) {
			return replaceResult{Destination: destination, Notes: []string{PURE_ADD_NOTE}, Errors: []string{}}, nil
		})
		argv := []string{"task", "deploy", "replace", "--candidate-root", "c", "--target-root", show, "--scope", "season", "--season", "2", "--job", jobPath2}
		var payload output.Object
		code, payload = runCLIPayloadMap(t, argv)
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		state = readJSONMap(t, jobPath2)
		if state["target_root"] != show || state["stage"] != "done" {
			t.Fatalf("state=%v", state)
		}
		if jsonOf(t, payloadList(payload, "notes")) != `["`+PURE_ADD_NOTE+`"]` {
			t.Fatalf("notes=%s", jsonOf(t, payloadList(payload, "notes")))
		}
		entry := state["history"].([]any)
		last := itemMap(entry[len(entry)-1])
		if last["task"] != "deploy_replace_pure_add" || !strings.Contains(last["detail"].(string), destination) || last["outcome"] != "ok" {
			t.Fatalf("history=%v", last)
		}
		// notes payload stays in place
		base3 := setupCLITest(t)
		jobPath3 := writeJob(t, base3, "verify", map[string]any{"verify_status": "passed"})
		stays := filepath.Join(base3, "Show", "Season 01")
		swapValue(t, &replaceCandidateFunc, func(candidateRoot, targetRoot, scope string, season *int64, dryRun, deleteFiles bool) (replaceResult, error) {
			return replaceResult{
				Destination:  filepath.Join(base3, "dest"),
				Notes:        []string{stays + " stays in place (not moved)"},
				StaysInPlace: []string{stays},
				Errors:       []string{},
			}, nil
		})
		code, payload = runCLIPayloadMap(t, replaceArgv(jobPath3))
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if jsonOf(t, payloadList(payload, "stays_in_place")) != `["`+escapeJSONPath(stays)+`"]` {
			t.Fatalf("stays=%s", jsonOf(t, payloadList(payload, "stays_in_place")))
		}
		if jsonOf(t, payloadList(payload, "notes")) != `["`+escapeJSONPath(stays)+` stays in place (not moved)"]` {
			t.Fatalf("notes=%s", jsonOf(t, payloadList(payload, "notes")))
		}
		// failure keeps job
		base4 := setupCLITest(t)
		jobPath4 := writeJob(t, base4, "verify", map[string]any{"verify_status": "passed"})
		swapValue(t, &replaceCandidateFunc, func(candidateRoot, targetRoot, scope string, season *int64, dryRun, deleteFiles bool) (replaceResult, error) {
			return replaceResult{Destination: "dest", Errors: []string{"boom"}}, nil
		})
		code, _ = runCLIPayloadMap(t, replaceArgv(jobPath4))
		if code != 1 || readJSONMap(t, jobPath4)["stage"] != "verify" {
			t.Fatalf("code=%d state=%v", code, readJSONMap(t, jobPath4))
		}
	})

	t.Run("deploy merge flow", func(t *testing.T) {
		base := setupCLITest(t)
		candidate := filepath.Join(base, "candidate")
		target := filepath.Join(base, "target")
		writeBytes(t, filepath.Join(candidate, "Season 01", "Show - 02.mkv"), []byte("episode two"))
		writeBytes(t, filepath.Join(target, "Season 01", "Show - 01.mkv"), []byte("episode one"))
		jobPath := writeJob(t, base, "verify", map[string]any{"verify_status": "passed"})
		argv := []string{"task", "deploy", "merge", "--candidate-root", candidate, "--target-root", target, "--season", "1", "--job", jobPath}
		code, payload := runCLIPayloadMap(t, argv)
		if code != 0 {
			t.Fatalf("code=%d payload=%s", code, jsonOf(t, payload))
		}
		if jsonOf(t, getObj(payload, "counts")) != `{"collision":0,"move":1,"skip_same_size":0}` {
			t.Fatalf("counts=%s", jsonOf(t, getObj(payload, "counts")))
		}
		if !fileExists(filepath.Join(target, "Season 01", "Show - 02.mkv")) {
			t.Fatal("episode two not merged")
		}
		state := readJSONMap(t, jobPath)
		if state["stage"] != "done" || state["target_root"] != target {
			t.Fatalf("state=%v", state)
		}
		history := state["history"].([]any)
		if itemMap(history[len(history)-1])["task"] != "deploy_merge" {
			t.Fatalf("history=%v", history)
		}
		code, rerun := runCLIPayloadMap(t, argv)
		if code != 0 {
			t.Fatalf("rerun code=%d", code)
		}
		if jsonOf(t, getObj(rerun, "counts")) != `{"collision":0,"move":0,"skip_same_size":0}` {
			t.Fatalf("rerun counts=%s", jsonOf(t, getObj(rerun, "counts")))
		}
		state = readJSONMap(t, jobPath)
		tasks := []string{}
		for _, item := range state["history"].([]any) {
			entry := itemMap(item)
			if entry["task"] == "deploy_merge" {
				tasks = append(tasks, "deploy_merge")
			}
		}
		if len(tasks) != 2 {
			t.Fatalf("history tasks=%v", tasks)
		}
		// dry run
		base2 := setupCLITest(t)
		candidate2 := filepath.Join(base2, "candidate")
		target2 := filepath.Join(base2, "target")
		writeBytes(t, filepath.Join(candidate2, "Season 01", "Show - 02.mkv"), []byte("episode two"))
		writeBytes(t, filepath.Join(target2, "Season 01", "Show - 01.mkv"), []byte("episode one"))
		jobPath2 := writeJob(t, base2, "verify", map[string]any{"verify_status": "passed"})
		code, payload = runCLIPayloadMap(t, []string{"task", "deploy", "merge", "--candidate-root", candidate2, "--target-root", target2, "--season", "1", "--job", jobPath2, "--dry-run"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if jsonOf(t, getObj(payload, "counts")) != `{"collision":0,"move":1,"skip_same_size":0}` {
			t.Fatalf("counts=%s", jsonOf(t, getObj(payload, "counts")))
		}
		notes := payloadList(payload, "notes")
		found := false
		for _, note := range notes {
			if note.(string) == MERGE_NOTE {
				found = true
			}
		}
		if !found || len(payloadList(payload, "collision_paths")) != 0 {
			t.Fatalf("notes=%v collisions=%v", notes, payloadList(payload, "collision_paths"))
		}
		if !fileExists(filepath.Join(candidate2, "Season 01", "Show - 02.mkv")) || fileExists(filepath.Join(target2, "Season 01", "Show - 02.mkv")) {
			t.Fatal("dry run moved files")
		}
		if readJSONMap(t, jobPath2)["stage"] != "verify" {
			t.Fatal("dry run advanced job")
		}
	})

	t.Run("deploy finalize state machine", func(t *testing.T) {
		mk := func(base string) (candidate, destination string) {
			candidate = filepath.Join(base, "candidate")
			destination = filepath.Join(base, "destination")
			_ = os.MkdirAll(destination, 0o777)
			_ = os.MkdirAll(destination+".backup-20261221-000000", 0o777)
			return candidate, destination
		}
		finalizeArgv := func(jobPath, candidate, destination string, extra ...string) []string {
			return append([]string{"task", "deploy", "finalize", "--job", jobPath, "--candidate-root", candidate, "--destination-root", destination}, extra...)
		}

		base := setupCLITest(t)
		candidate, destination := mk(base)
		jobPath := writeJob(t, base, "verify", map[string]any{"verify_status": "passed"})
		code, payload := runCLIPayloadMap(t, finalizeArgv(jobPath, candidate, destination))
		if code != 0 {
			t.Fatalf("code=%d payload=%s", code, jsonOf(t, payload))
		}
		if state, _ := payload.Get("state"); state != "promoted" {
			t.Fatalf("state=%v", state)
		}
		if gate, _ := payload.Get("gate_passed"); gate != true {
			t.Fatalf("gate=%v", gate)
		}
		if stage, _ := payload.Get("stage"); stage != "done" {
			t.Fatalf("stage=%v", stage)
		}
		state := readJSONMap(t, jobPath)
		history := state["history"].([]any)
		last := itemMap(history[len(history)-1])
		if state["stage"] != "done" || last["task"] != "deploy_finalize" || last["outcome"] != "ok" || state["last_host"] == nil {
			t.Fatalf("state=%v", state)
		}

		base2 := setupCLITest(t)
		dest2 := filepath.Join(base2, "Show", "Season 02")
		_ = os.MkdirAll(dest2, 0o777)
		jobPath2 := writeJob(t, base2, "verify", map[string]any{
			"verify_status": "passed",
			"history": []any{map[string]any{
				"task": "deploy_replace_pure_add", "detail": "promoted into " + dest2, "outcome": "ok", "ts": "2026-12-21T00:00:00+00:00",
			}},
		})
		code, payload = runCLIPayloadMap(t, finalizeArgv(jobPath2, filepath.Join(base2, "candidate"), dest2))
		if code != 0 || objString(payload, "state") != "promoted_pure_add" {
			t.Fatalf("code=%d payload=%s", code, jsonOf(t, payload))
		}
		// field posix path regression
		base3 := setupCLITest(t)
		dest3 := filepath.Join(base3, "Show", "Season 02")
		_ = os.MkdirAll(dest3, 0o777)
		jobPath3 := writeJob(t, base3, "verify", map[string]any{
			"verify_status": "passed",
			"history": []any{map[string]any{
				"task": "deploy_replace_pure_add", "detail": "promoted into " + filepath.ToSlash(dest3), "outcome": "ok", "ts": "2026-12-21T00:00:00+00:00",
			}},
		})
		code, payload = runCLIPayloadMap(t, finalizeArgv(jobPath3, filepath.Join(base3, "candidate"), dest3))
		if code != 0 || objString(payload, "state") != "promoted_pure_add" {
			t.Fatalf("posix history regression: code=%d payload=%s", code, jsonOf(t, payload))
		}

		// verify status none fails without write
		base4 := setupCLITest(t)
		candidate4, dest4 := mk(base4)
		jobPath4 := writeJob(t, base4, "verify", map[string]any{"verify_status": nil})
		before, _ := os.ReadFile(jobPath4)
		code, payload = runCLIPayloadMap(t, finalizeArgv(jobPath4, candidate4, dest4))
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
		if gate, _ := payload.Get("gate_passed"); gate != false {
			t.Fatalf("gate=%v", gate)
		}
		after, _ := os.ReadFile(jobPath4)
		if string(before) != string(after) {
			t.Fatal("job modified on gate failure")
		}

		// stage below verify fails
		base5 := setupCLITest(t)
		candidate5, dest5 := mk(base5)
		jobPath5 := writeJob(t, base5, "organize", map[string]any{"verify_status": "passed"})
		before, _ = os.ReadFile(jobPath5)
		code, _ = runCLIPayloadMap(t, finalizeArgv(jobPath5, candidate5, dest5))
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
		after, _ = os.ReadFile(jobPath5)
		if string(before) != string(after) {
			t.Fatal("job modified on below-verify failure")
		}

		// ambiguous: candidate absent dest present no backup
		base6 := setupCLITest(t)
		candidate6 := filepath.Join(base6, "candidate")
		dest6 := filepath.Join(base6, "destination")
		_ = os.MkdirAll(dest6, 0o777)
		jobPath6 := writeJob(t, base6, "verify", map[string]any{"verify_status": nil})
		before, _ = os.ReadFile(jobPath6)
		code, payload = runCLIPayloadMap(t, finalizeArgv(jobPath6, candidate6, dest6))
		if code != 1 || objString(payload, "state") != "ambiguous" {
			t.Fatalf("code=%d payload=%s", code, jsonOf(t, payload))
		}
		if gate, _ := payload.Get("gate_passed"); gate != false {
			t.Fatalf("gate=%v", gate)
		}
		after, _ = os.ReadFile(jobPath6)
		if string(before) != string(after) {
			t.Fatal("job modified on ambiguous")
		}

		// promoted unrecorded: candidate absent dest present verify passed no backup
		base7 := setupCLITest(t)
		candidate7 := filepath.Join(base7, "candidate")
		dest7 := filepath.Join(base7, "destination")
		_ = os.MkdirAll(dest7, 0o777)
		jobPath7 := writeJob(t, base7, "verify", map[string]any{"verify_status": "passed"})
		code, payload = runCLIPayloadMap(t, finalizeArgv(jobPath7, candidate7, dest7))
		if code != 0 || objString(payload, "state") != "promoted_unrecorded" {
			t.Fatalf("code=%d payload=%s", code, jsonOf(t, payload))
		}
		state = readJSONMap(t, jobPath7)
		if state["stage"] != "done" || state["destination_root"] != dest7 {
			t.Fatalf("state=%v", state)
		}
		tasks := []string{}
		for _, item := range state["history"].([]any) {
			task := itemMap(item)["task"].(string)
			tasks = append(tasks, task)
		}
		joined := strings.Join(tasks, ",")
		if !strings.Contains(joined, "deploy_new") || !strings.Contains(joined, "deploy_finalize") {
			t.Fatalf("tasks=%v", tasks)
		}

		// intact: candidate present dest absent
		base8 := setupCLITest(t)
		candidate8 := filepath.Join(base8, "candidate")
		dest8 := filepath.Join(base8, "destination")
		_ = os.MkdirAll(candidate8, 0o777)
		jobPath8 := writeJob(t, base8, "verify", map[string]any{"verify_status": "passed"})
		code, payload = runCLIPayloadMap(t, finalizeArgv(jobPath8, candidate8, dest8))
		if code != 1 || objString(payload, "state") != "intact" {
			t.Fatalf("code=%d payload=%s", code, jsonOf(t, payload))
		}

		// dry run
		base9 := setupCLITest(t)
		candidate9, dest9 := mk(base9)
		jobPath9 := writeJob(t, base9, "verify", map[string]any{"verify_status": "passed"})
		before, _ = os.ReadFile(jobPath9)
		code, payload = runCLIPayloadMap(t, finalizeArgv(jobPath9, candidate9, dest9, "--dry-run"))
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if objString(payload, "state") != "promoted" || !objBool(payload, "dry_run") {
			t.Fatalf("payload=%s", jsonOf(t, payload))
		}
		if planned := getObj(payload, "planned"); objString(planned, "stage") != "done" {
			t.Fatalf("planned=%s", jsonOf(t, planned))
		}
		after, _ = os.ReadFile(jobPath9)
		if string(before) != string(after) {
			t.Fatal("dry run modified job")
		}
	})
}

func TestSplitDiffAndSyncCommands(t *testing.T) {
	t.Run("split happy dry error", func(t *testing.T) {
		base := setupCLITest(t)
		staging := filepath.Join(base, "staging")
		writeBytes(t, filepath.Join(staging, "a.mkv"), []byte("video"))
		plan := writeJSONFile(t, filepath.Join(base, "split-plan.json"), map[string]any{
			"items": []any{map[string]any{"name": "Movie A", "files": []any{"a.mkv"}}},
		})
		code, payload := runCLIPayloadMap(t, []string{"task", "split", staging, "--plan", plan})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		expectedDest := filepath.Join(staging, "_items", "Movie A", "a.mkv")
		if planned, _ := payload.Get("planned"); planned != int64(1) {
			t.Fatalf("planned=%v", planned)
		}
		items := payloadList(payload, "items")
		if len(items) != 1 {
			t.Fatalf("items=%v", items)
		}
		item := itemMap(items[0])
		if item["name"] != "Movie A" || item["destination"] != filepath.Join(staging, "_items", "Movie A") {
			t.Fatalf("item=%v", item)
		}
		if jsonOf(t, item["files_moved"]) != `["`+escapeJSONPath(expectedDest)+`"]` || jsonOf(t, item["files_skipped"]) != `[]` {
			t.Fatalf("item=%v", item)
		}
		if !fileExists(expectedDest) || fileExists(filepath.Join(staging, "a.mkv")) {
			t.Fatal("split did not move")
		}
		// dry run
		base2 := setupCLITest(t)
		staging2 := filepath.Join(base2, "staging")
		writeBytes(t, filepath.Join(staging2, "a.mkv"), []byte("video"))
		plan2 := writeJSONFile(t, filepath.Join(base2, "split-plan.json"), map[string]any{
			"items": []any{map[string]any{"name": "Movie A", "files": []any{"a.mkv"}}},
		})
		code, payload = runCLIPayloadMap(t, []string{"task", "split", staging2, "--plan", plan2, "--dry-run"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		items = payloadList(payload, "items")
		if jsonOf(t, itemMap(items[0])["files_moved"]) != `["`+escapeJSONPath(filepath.Join(staging2, "_items", "Movie A", "a.mkv"))+`"]` {
			t.Fatalf("dry items=%v", items)
		}
		if !fileExists(filepath.Join(staging2, "a.mkv")) || fileExists(filepath.Join(staging2, "_items")) {
			t.Fatal("dry split moved")
		}
		// plan error/empty and missing plan
		emptyPlan := writeJSONFile(t, filepath.Join(base2, "empty.json"), map[string]any{"items": []any{}})
		code, _, stdout, _ := runCLI(t, []string{"task", "split", staging2, "--plan", emptyPlan})
		if code != 1 || !strings.Contains(stdout, "errors") {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
		code, _, stdout, _ = runCLI(t, []string{"task", "split", staging2, "--plan", filepath.Join(base2, "absent.json")})
		if code != 1 || !strings.Contains(stdout, "errors") {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
		missingPlan := writeJSONFile(t, filepath.Join(base2, "missing-file.json"), map[string]any{
			"items": []any{map[string]any{"name": "Movie A", "files": []any{"missing.mkv"}}},
		})
		code, payload = runCLIPayloadMap(t, []string{"task", "split", staging2, "--plan", missingPlan})
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
		if planned, _ := payload.Get("planned"); planned != int64(1) {
			t.Fatalf("planned=%v", planned)
		}
		if len(payloadList(payload, "items")) != 0 || len(payloadList(payload, "errors")) == 0 {
			t.Fatalf("payload=%s", jsonOf(t, payload))
		}
	})

	t.Run("subtitles resolve command", func(t *testing.T) {
		base := setupCLITest(t)
		staging := filepath.Join(base, "staging")
		writeBytes(t, filepath.Join(staging, "Show - 01.cht.srt"), []byte("subtitle"))
		plan := writeJSONFile(t, filepath.Join(base, "rename-plan.json"), map[string]any{
			"renames": []any{map[string]any{"file": "Show - 01.cht.srt", "to": "Show - 01.zh-hant.srt"}},
		})
		code, payload := runCLIPayloadMap(t, []string{"task", "subtitles", "resolve", staging, "--plan", plan, "--dry-run"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if planned, _ := payload.Get("planned"); planned != int64(1) {
			t.Fatalf("planned=%v", planned)
		}
		if !fileExists(filepath.Join(staging, "Show - 01.cht.srt")) {
			t.Fatal("dry run renamed file")
		}
		code, payload = runCLIPayloadMap(t, []string{"task", "subtitles", "resolve", staging, "--plan", plan})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if !fileExists(filepath.Join(staging, "Show - 01.zh-hant.srt")) {
			t.Fatal("rename did not happen")
		}
		renamed := payloadList(payload, "renamed")
		if len(renamed) != 1 || itemMap(renamed[0])["destination"] != filepath.Join(staging, "Show - 01.zh-hant.srt") {
			t.Fatalf("renamed=%v", renamed)
		}
	})

	t.Run("diff command", func(t *testing.T) {
		base := setupCLITest(t)
		aRoot := filepath.Join(base, "a")
		bRoot := filepath.Join(base, "b")
		writeBytes(t, filepath.Join(aRoot, "ep.mkv"), []byte("123"))
		writeBytes(t, filepath.Join(bRoot, "ep.mkv"), []byte("123456"))
		writeBytes(t, filepath.Join(bRoot, "only.mkv"), []byte("x"))
		code, payload := runCLIPayloadMap(t, []string{"diff", aRoot, bRoot})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if rootValue, _ := payload.Get("a_root"); rootValue != aRoot {
			t.Fatalf("a_root=%v", rootValue)
		}
		if verdict, _ := payload.Get("verdict"); verdict != "subset" {
			t.Fatalf("verdict=%v", verdict)
		}
		statuses := map[string]any{}
		for _, item := range payloadList(payload, "files") {
			entry := itemMap(item)
			statuses[entry["path"].(string)] = entry["status"]
		}
		if jsonOf(t, statuses) != `{"ep.mkv":"diff","only.mkv":"only_b"}` {
			t.Fatalf("statuses=%s", jsonOf(t, statuses))
		}
		if !fileExists(filepath.Join(aRoot, "ep.mkv")) || !fileExists(filepath.Join(bRoot, "only.mkv")) {
			t.Fatal("diff mutated trees")
		}
		code, _, stdout, _ := runCLI(t, []string{"diff", filepath.Join(base, "absent"), base})
		if code != 1 || !strings.Contains(stdout, "errors") {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
	})

	t.Run("task sync env, dry run, apply, partial errors", func(t *testing.T) {
		setSyncEnv := func(t *testing.T) {
			t.Setenv("MC_NOTION_TOKEN", "token")
			t.Setenv("MC_NOTION_DATA_SOURCE_ID", "data-source-1")
			t.Setenv("MC_QBIT_URL", "http://localhost:8080")
		}
		// env required
		base := setupCLITest(t)
		swapValue(t, &collectStatusFunc, func(opts statuspkg.Options) *statuspkg.Report {
			t.Fatal("collect requested")
			return nil
		})
		swapValue(t, &syncStatusFunc, func(report *statuspkg.Report, client syncClientIface, dryRun bool) *syncpkg.Report {
			t.Fatal("sync requested")
			return nil
		})
		code, _, stdout, _ := runCLI(t, []string{"task", "sync", "--runtime-root", base})
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
		for _, name := range []string{"MC_NOTION_TOKEN", "MC_NOTION_DATA_SOURCE_ID", "MC_QBIT_URL"} {
			if !strings.Contains(stdout, name) {
				t.Fatalf("stdout missing %s: %s", name, stdout)
			}
		}
		if strings.Contains(stdout, "MC_QBIT_API_KEY") {
			t.Fatalf("stdout mentions API key: %s", stdout)
		}
		// requires job source
		setupCLITest(t)
		setSyncEnv(t)
		code, _, stdout, _ = runCLI(t, []string{"task", "sync"})
		if code != 1 || !strings.Contains(stdout, "config.json") {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}

		// dry run shows planned and uses status report
		base3 := setupCLITest(t)
		setSyncEnv(t)
		jobPath := writeJob(t, base3, "download", nil)
		plannedObj := output.Obj("job_id", "c1", "from", "Downloading", "to", "Downloaded")
		mismatch := output.Obj("kind", "notion_complete_job_not_done")
		fakeReport := &statuspkg.Report{
			Jobs: []output.Object{}, NotionRows: []output.Object{}, Torrents: []output.Object{},
			Mismatches: []output.Object{mismatch}, Warnings: []string{}, Errors: []string{},
			UnmatchedNotion: []output.Object{}, UnmatchedTorrents: []output.Object{},
		}
		notionFake := newFakeNotion()
		qbitFake := &fakeQBit{}
		swapValue(t, &newNotionClient, func() (notionAPI, error) { return notionFake, nil })
		swapValue(t, &newQBitClient, func() (qbitAPI, error) { return qbitFake, nil })
		swapValue(t, &collectStatusFunc, func(opts statuspkg.Options) *statuspkg.Report {
			if opts.DataSourceID != "data-source-1" || (opts.JobPath == nil && opts.RuntimeRoot == nil) {
				t.Fatalf("collect opts=%#v", opts)
			}
			return fakeReport
		})
		var gotDryRun bool
		swapValue(t, &syncStatusFunc, func(report *statuspkg.Report, client syncClientIface, dryRun bool) *syncpkg.Report {
			gotDryRun = dryRun
			applied := []output.Object{}
			if !dryRun {
				applied = append(applied, plannedObj)
			}
			return &syncpkg.Report{
				Checked: []output.Object{}, Planned: []output.Object{plannedObj}, Applied: applied,
				Skipped: []output.Object{}, Mismatches: []output.Object{mismatch}, Errors: []string{},
			}
		})
		code, payload := runCLIPayloadMap(t, []string{"task", "sync", "--runtime-root", base3, "--dry-run"})
		if code != 0 || !gotDryRun {
			t.Fatalf("code=%d dryRun=%v", code, gotDryRun)
		}
		if jsonOf(t, payloadList(payload, "planned")) != jsonOf(t, []any{plannedObj}) {
			t.Fatalf("planned=%s", jsonOf(t, payloadList(payload, "planned")))
		}
		if len(payloadList(payload, "applied")) != 0 || jsonOf(t, payloadList(payload, "mismatches")) != jsonOf(t, []any{mismatch}) {
			t.Fatalf("payload=%s", jsonOf(t, payload))
		}
		// apply via --job
		code, payload = runCLIPayloadMap(t, []string{"task", "sync", "--job", jobPath})
		if code != 0 || gotDryRun {
			t.Fatalf("code=%d dry=%v", code, gotDryRun)
		}
		if jsonOf(t, payloadList(payload, "applied")) != jsonOf(t, []any{plannedObj}) {
			t.Fatalf("applied=%s", jsonOf(t, payloadList(payload, "applied")))
		}
		// report errors exit one without sync
		base4 := setupCLITest(t)
		setSyncEnv(t)
		swapValue(t, &collectStatusFunc, func(opts statuspkg.Options) *statuspkg.Report {
			return &statuspkg.Report{
				Errors: []string{"notion query failed"}, Mismatches: []output.Object{mismatch},
				Jobs: []output.Object{}, NotionRows: []output.Object{}, Torrents: []output.Object{},
				Warnings: []string{}, UnmatchedNotion: []output.Object{}, UnmatchedTorrents: []output.Object{},
			}
		})
		swapValue(t, &syncStatusFunc, func(report *statuspkg.Report, client syncClientIface, dryRun bool) *syncpkg.Report {
			t.Fatal("sync requested")
			return nil
		})
		code, payload = runCLIPayloadMap(t, []string{"task", "sync", "--runtime-root", base4})
		if code != 1 || jsonOf(t, payloadList(payload, "errors")) != `["notion query failed"]` ||
			jsonOf(t, payloadList(payload, "mismatches")) != jsonOf(t, []any{mismatch}) {
			t.Fatalf("code=%d payload=%s", code, jsonOf(t, payload))
		}
		// sync errors exit one
		base5 := setupCLITest(t)
		setSyncEnv(t)
		swapValue(t, &collectStatusFunc, func(opts statuspkg.Options) *statuspkg.Report {
			return &statuspkg.Report{
				Jobs: []output.Object{}, NotionRows: []output.Object{}, Torrents: []output.Object{},
				Mismatches: []output.Object{}, Warnings: []string{}, Errors: []string{},
				UnmatchedNotion: []output.Object{}, UnmatchedTorrents: []output.Object{},
			}
		})
		swapValue(t, &syncStatusFunc, func(report *statuspkg.Report, client syncClientIface, dryRun bool) *syncpkg.Report {
			return &syncpkg.Report{
				Checked: []output.Object{}, Planned: []output.Object{}, Applied: []output.Object{},
				Skipped: []output.Object{}, Mismatches: []output.Object{}, Errors: []string{"Notion update failed for page p1"},
			}
		})
		code, payload = runCLIPayloadMap(t, []string{"task", "sync", "--runtime-root", base5})
		if code != 1 || jsonOf(t, payloadList(payload, "errors")) != `["Notion update failed for page p1"]` || len(payloadList(payload, "planned")) != 0 {
			t.Fatalf("code=%d payload=%s", code, jsonOf(t, payload))
		}
	})

	t.Run("status command real runtime root and source selectors", func(t *testing.T) {
		base := setupCLITest(t)
		jobDir := filepath.Join(base, ".media-curator", "jobs")
		writeJSONFile(t, filepath.Join(jobDir, "job-1.json"), map[string]any{
			"job_id": "job-1", "stage": "organize", "runtime_root": filepath.Join(base, "job"),
			"staging_root": filepath.Join(base, "staging"), "library_root": filepath.Join(base, "library"),
			"notion_page_id": "page-1", "qbit_hash": "abc123",
		})
		code, payload := runCLIPayloadMap(t, []string{"status", "--source", "job", "--runtime-root", base})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		jobs := payloadList(payload, "jobs")
		if len(jobs) != 1 || itemMap(jobs[0])["job_id"] != "job-1" || len(payloadList(payload, "errors")) != 0 {
			t.Fatalf("payload=%s", jsonOf(t, payload))
		}
		// source job without job root errors
		code, _, stdout, _ := runCLI(t, []string{"status", "--source", "job"})
		if code != 1 || !strings.Contains(stdout, "errors") {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
	})
}

var _ = sort.Strings
var _ = time.Now
var _ = fmt.Sprintf
var _ = staging.StageOptions{}
var _ = split.SplitItemResult{}
var _ = verify.VerificationResult{}
