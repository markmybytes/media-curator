package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/markmybytes/media-curator/internal/notion"
	"github.com/markmybytes/media-curator/internal/output"
	"github.com/markmybytes/media-curator/internal/qbittorrent"
)

var mcEnvNames = []string{
	"MC_QBIT_URL",
	"MC_QBIT_API_KEY",
	"MC_QBIT_AUTH",
	"MC_QBIT_USER",
	"MC_QBIT_PASSWORD",
	"MC_QBIT_PROXY_USER",
	"MC_QBIT_PROXY_PASSWORD",
	"MC_NOTION_TOKEN",
	"MC_NOTION_DATA_SOURCE_ID",
	"MC_RUNTIME_ROOT",
	"MC_QBIT_MOUNT",
}

// isolateMediaEnv clears MC_* vars and redirects the home directory for tests.
func isolateMediaEnv(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	setIsolatedHome(t, base)
	return filepath.Join(base, "home")
}

func isolateMediaEnvIn(t *testing.T, base string) string {
	t.Helper()
	setIsolatedHome(t, base)
	return filepath.Join(base, "home")
}

func setIsolatedHome(t *testing.T, base string) {
	t.Helper()
	for _, name := range mcEnvNames {
		t.Setenv(name, "")
	}
	home := filepath.Join(base, "home")
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
}

func swapValue[T any](t *testing.T, target *T, value T) {
	t.Helper()
	old := *target
	*target = value
	t.Cleanup(func() { *target = old })
}

type queryCall struct {
	DataSourceID string
	Opts         notion.QueryOptions
}

type writeCall struct {
	PageID     string
	Properties map[string]any
}

type createCall struct {
	DataSourceID string
	Properties   map[string]any
}

type fakeNotion struct {
	queryPages       []map[string]any
	err              error
	failPages        map[string]bool
	failGetPages     map[string]bool
	failTorrentPages map[string]bool
	torrentNames     string
	responses        []map[string]any
	callCount        int
	queryCalls       []queryCall
	pages            map[string]map[string]any
	writes           []writeCall
	created          []createCall
	createReply      map[string]any
	getPageErr       error
}

func newFakeNotion(responses ...map[string]any) *fakeNotion {
	if len(responses) == 0 {
		responses = []map[string]any{{"results": []any{}, "has_more": false, "next_cursor": nil}}
	}
	return &fakeNotion{responses: responses, pages: map[string]map[string]any{}}
}

func (f *fakeNotion) QueryDataSource(dataSourceID string, opts notion.QueryOptions) (map[string]any, error) {
	f.queryCalls = append(f.queryCalls, queryCall{DataSourceID: dataSourceID, Opts: opts})
	if f.err != nil {
		return nil, f.err
	}
	if f.queryPages != nil {
		results := make([]any, 0, len(f.queryPages))
		for _, page := range f.queryPages {
			results = append(results, page)
		}
		return map[string]any{"results": results, "has_more": false}, nil
	}
	if len(f.responses) == 0 {
		return map[string]any{"results": []any{}, "has_more": false}, nil
	}
	index := f.callCount
	if index >= len(f.responses) {
		index = len(f.responses) - 1
	}
	f.callCount++
	return f.responses[index], nil
}

func (f *fakeNotion) ListRows(dataSourceID string, filter any, limit *int) (output.Object, error) {
	if f.err != nil {
		return nil, f.err
	}
	rows := make([]output.Object, 0)
	var cursor *string
	limited := false
	for {
		pageSize := 100
		if limit != nil {
			remaining := *limit - len(rows)
			if remaining < 1 {
				remaining = 1
			}
			if remaining > 100 {
				remaining = 100
			}
			pageSize = remaining
		}
		response, err := f.QueryDataSource(dataSourceID, notion.QueryOptions{
			Filter:        filter,
			StartCursor:   cursor,
			PageSize:      pageSize,
			PropertyNames: notion.ReadProperties,
		})
		if err != nil {
			return nil, err
		}
		if results, ok := response["results"].([]any); ok {
			for _, item := range results {
				if page, ok := item.(map[string]any); ok {
					rows = append(rows, notion.NormalizePage(page))
				}
			}
		}
		hasMore := false
		if value, ok := response["has_more"].(bool); ok {
			hasMore = value
		}
		cursor = nil
		if next, ok := response["next_cursor"].(string); ok && next != "" {
			cursor = &next
		}
		if limit != nil && len(rows) >= *limit {
			if len(rows) > *limit || hasMore {
				limited = true
			}
			rows = rows[:*limit]
			break
		}
		if !hasMore || cursor == nil {
			break
		}
	}
	list := make([]any, len(rows))
	for i, row := range rows {
		list[i] = row
	}
	return output.Obj("rows", list, "limited", limited), nil
}

func (f *fakeNotion) GetPage(pageID string) (map[string]any, error) {
	if f.failGetPages[pageID] {
		return nil, fmt.Errorf("read denied %s", pageID)
	}
	if f.err != nil {
		return nil, f.err
	}
	if f.getPageErr != nil {
		return nil, f.getPageErr
	}
	if page, ok := f.pages[pageID]; ok {
		return page, nil
	}
	items := []any{}
	if f.torrentNames != "" {
		items = append(items, map[string]any{"plain_text": f.torrentNames})
	}
	return map[string]any{
		"id": pageID,
		"properties": map[string]any{
			"Torrent Name": map[string]any{"rich_text": items},
		},
	}, nil
}

func (f *fakeNotion) UpdatePageProperties(pageID string, properties map[string]any) (map[string]any, error) {
	if f.failPages[pageID] {
		return nil, fmt.Errorf("denied %s", pageID)
	}
	if f.failTorrentPages[pageID] {
		if _, has := properties["Torrent Name"]; has {
			return nil, fmt.Errorf("torrent name denied %s", pageID)
		}
	}
	if f.err != nil {
		return nil, f.err
	}
	f.writes = append(f.writes, writeCall{PageID: pageID, Properties: properties})
	return map[string]any{"id": pageID}, nil
}

func (f *fakeNotion) CreatePage(dataSourceID string, properties map[string]any) (map[string]any, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.created = append(f.created, createCall{DataSourceID: dataSourceID, Properties: properties})
	if f.createReply != nil {
		return f.createReply, nil
	}
	return map[string]any{"id": "page-9", "url": "https://notion.so/page-9"}, nil
}

type fakeQBit struct {
	err           error
	torrents      []qbittorrent.TorrentStatus
	files         []qbittorrent.TorrentFile
	exportContent []byte
	exported      string
	fileHash      string
}

func (f *fakeQBit) Torrents(hashes []string) ([]qbittorrent.TorrentStatus, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.torrents, nil
}

func (f *fakeQBit) TorrentFiles(torrentHash string) ([]qbittorrent.TorrentFile, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.fileHash = torrentHash
	return f.files, nil
}

func (f *fakeQBit) ExportTorrent(torrentHash, destination string) error {
	if f.err != nil {
		return f.err
	}
	f.exported = torrentHash
	content := f.exportContent
	if content == nil {
		content = []byte("torrent:" + torrentHash)
	}
	return os.WriteFile(destination, content, 0o666)
}

func runCLI(t *testing.T, argv []string) (int, any, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := RunCLI(argv, &out, &errOut, "test-version")
	decoded, err := output.Decode(out.Bytes())
	if err != nil {
		return code, nil, out.String(), errOut.String()
	}
	return code, decoded, out.String(), errOut.String()
}

func runCLIPayload(t *testing.T, argv []string) (int, map[string]any) {
	t.Helper()
	code, decoded, stdout, stderr := runCLI(t, argv)
	payload, ok := decoded.(output.Object)
	if !ok {
		t.Fatalf("payload is not a JSON object for %v: stdout=%q stderr=%q", argv, stdout, stderr)
	}
	return code, payload.ToMap()
}

func writeJob(t *testing.T, tmpDir, stage string, fields map[string]any) string {
	t.Helper()
	data := map[string]any{
		"job_id":         "job-1",
		"stage":          stage,
		"runtime_root":   filepath.Join(tmpDir, "job"),
		"staging_root":   filepath.Join(tmpDir, "staging"),
		"library_root":   filepath.Join(tmpDir, "library"),
		"notion_page_id": "page-1",
		"qbit_hash":      "abc123",
	}
	for key, value := range fields {
		data[key] = value
	}
	path := filepath.Join(tmpDir, "job.json")
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o666); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeJSONFile(t *testing.T, path string, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o666); err != nil {
		t.Fatal(err)
	}
	return path
}

func readJSONMap(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	return data
}

func writeBytes(t *testing.T, path string, content []byte) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o666); err != nil {
		t.Fatal(err)
	}
	return path
}

func mappingSeries(t *testing.T, tmpDir string, originalLanguage *string) string {
	t.Helper()
	series := map[string]any{"title": "Show", "year": 2026, "tmdb_id": 123}
	if originalLanguage != nil {
		series["original_language"] = *originalLanguage
	}
	return writeJSONFile(t, filepath.Join(tmpDir, "episode-map.json"), map[string]any{
		"series": series,
		"episodes": []any{
			map[string]any{"file": "Show - 01.mkv", "season": 1, "episode": 1, "title": "One"},
			map[string]any{"file": "Show - 02.mkv", "season": 1, "episode": 2, "title": "Two"},
		},
	})
}

func pageFixture(pageID, status, title string) map[string]any {
	return map[string]any{
		"id": pageID,
		"properties": map[string]any{
			"Name":        map[string]any{"title": []any{map[string]any{"plain_text": title}}},
			"Destination": map[string]any{"select": map[string]any{"name": "劇集"}},
			"Season":      map[string]any{"number": 1},
			"Release Year": map[string]any{
				"number": 2026,
			},
			"Status":  map[string]any{"select": map[string]any{"name": status}},
			"TMDB ID": map[string]any{"number": 123},
			"Notes":   map[string]any{"rich_text": []any{map[string]any{"plain_text": "note"}}},
		},
	}
}

// ---- contract normalization ----

var (
	isoTSRe    = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})?$`)
	backupTSRe = regexp.MustCompile(`\d{8}-\d{6}`)
	absPathRe  = regexp.MustCompile(`^(?:[A-Za-z]:[\\/]|/|\\\\)`)
)

func asPosix(path string) string {
	return strings.ReplaceAll(path, `\`, "/")
}

func normalizePayload(value any, tmpRoot string) any {
	resolved := tmpRoot
	if eval, err := filepath.EvalSymlinks(tmpRoot); err == nil {
		resolved = eval
	}
	rootSet := map[string]bool{}
	for _, root := range []string{tmpRoot, resolved, asPosix(tmpRoot), asPosix(resolved)} {
		if root != "" {
			rootSet[root] = true
		}
	}
	roots := make([]string, 0, len(rootSet))
	for root := range rootSet {
		roots = append(roots, root)
	}
	sort.Slice(roots, func(i, j int) bool {
		if len(roots[i]) != len(roots[j]) {
			return len(roots[i]) > len(roots[j])
		}
		return roots[i] < roots[j]
	})
	quoted := make([]string, 0, len(roots))
	for _, root := range roots {
		quoted = append(quoted, regexp.QuoteMeta(root))
	}
	rootPattern := regexp.MustCompile("(?i)" + strings.Join(quoted, "|"))
	return normalizeWalk(value, rootPattern)
}

func normalizeWalk(value any, rootPattern *regexp.Regexp) any {
	switch t := value.(type) {
	case output.Object:
		out := make(map[string]any, len(t))
		for _, field := range t {
			out[field.Key] = normalizeWalk(field.Value, rootPattern)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for key, item := range t {
			out[key] = normalizeWalk(item, rootPattern)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = normalizeWalk(item, rootPattern)
		}
		return out
	case string:
		if isoTSRe.MatchString(t) {
			return "<TS>"
		}
		if rootPattern.MatchString(t) {
			text := rootPattern.ReplaceAllString(t, "<PATH>")
			text = strings.ReplaceAll(text, `\`, "/")
			return backupTSRe.ReplaceAllString(text, "<TS>")
		}
		if absPathRe.MatchString(t) {
			return "<PATH>"
		}
		return t
	default:
		return value
	}
}

func decodeGolden(t *testing.T, path string) any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	value, err := output.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
