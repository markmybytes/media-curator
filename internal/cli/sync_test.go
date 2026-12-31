package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/markmybytes/media-curator/internal/job"
	"github.com/markmybytes/media-curator/internal/output"
	"github.com/markmybytes/media-curator/internal/qbittorrent"
	statuspkg "github.com/markmybytes/media-curator/internal/status"
	syncpkg "github.com/markmybytes/media-curator/internal/sync"
)

type syncUpdate struct {
	pageID     string
	properties map[string]any
}

type syncNotionFake struct {
	updates          []syncUpdate
	failPages        map[string]bool
	torrentNames     string
	failGetPages     map[string]bool
	failTorrentPages map[string]bool
}

func newSyncNotion() *syncNotionFake { return &syncNotionFake{} }

func (f *syncNotionFake) GetPage(pageID string) (map[string]any, error) {
	if f.failGetPages[pageID] {
		return nil, fmt.Errorf("read denied %s", pageID)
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

func (f *syncNotionFake) UpdatePageProperties(pageID string, properties map[string]any) (map[string]any, error) {
	if f.failPages[pageID] {
		return nil, fmt.Errorf("denied %s", pageID)
	}
	if f.failTorrentPages[pageID] {
		if _, has := properties["Torrent Name"]; has {
			return nil, fmt.Errorf("torrent name denied %s", pageID)
		}
	}
	f.updates = append(f.updates, syncUpdate{pageID: pageID, properties: properties})
	return map[string]any{"id": pageID}, nil
}

func syncJobObj(jobID string, fields map[string]any) output.Object {
	obj := output.Obj(
		"job_id", jobID,
		"stage", "download",
		"runtime_root", "/media",
		"notion_page_id", "p1",
		"qbit_hash", "h1",
	)
	for key, value := range fields {
		obj.Set(key, value)
	}
	return obj
}

func syncRow(pageID, status string) output.Object {
	return output.Obj("page_id", pageID, "status", status)
}

func syncTorrent(hash string, fields map[string]any) output.Object {
	obj := output.Obj(
		"hash", hash,
		"name", "Release",
		"state", "uploading",
		"progress", 1.0,
		"completion_on", int64(1),
		"content_path", "/downloads/Release",
		"size", int64(10),
		"complete", true,
	)
	for key, value := range fields {
		obj.Set(key, value)
	}
	return obj
}

func makeReport(jobs []output.Object, rows []output.Object, torrents []output.Object, mismatches ...output.Object) *statuspkg.Report {
	report := &statuspkg.Report{
		Jobs:              []output.Object{},
		NotionRows:        []output.Object{},
		Torrents:          []output.Object{},
		Mismatches:        []output.Object{},
		Warnings:          []string{},
		Errors:            []string{},
		UnmatchedNotion:   []output.Object{},
		UnmatchedTorrents: []output.Object{},
	}
	if jobs != nil {
		report.Jobs = jobs
	}
	if rows != nil {
		report.NotionRows = rows
	}
	if torrents != nil {
		report.Torrents = torrents
	}
	if mismatches != nil {
		report.Mismatches = mismatches
	}
	return report
}

func appliedTargets(result *syncpkg.Report) []string {
	out := make([]string, 0, len(result.Applied))
	for _, item := range result.Applied {
		value, _ := item.Get("to")
		s, _ := value.(string)
		out = append(out, s)
	}
	return out
}

func plannedTargets(result *syncpkg.Report) []string {
	out := make([]string, 0, len(result.Planned))
	for _, item := range result.Planned {
		value, _ := item.Get("to")
		s, _ := value.(string)
		out = append(out, s)
	}
	return out
}

func skipReasons(result *syncpkg.Report) []string {
	out := make([]string, 0, len(result.Skipped))
	for _, item := range result.Skipped {
		value, _ := item.Get("reason")
		s, _ := value.(string)
		out = append(out, s)
	}
	return out
}

func writeSyncJob(t *testing.T, root, jobID string, fields map[string]any) (output.Object, string) {
	t.Helper()
	data := map[string]any{
		"job_id":         jobID,
		"stage":          "download",
		"runtime_root":   root,
		"staging_root":   filepath.Join(root, "staging"),
		"library_root":   filepath.Join(root, "library"),
		"notion_page_id": "p1",
		"qbit_hash":      "h1",
	}
	for key, value := range fields {
		data[key] = value
	}
	path := filepath.Join(root, ".media-curator", "jobs", jobID+".json")
	writeJSONFile(t, path, data)
	loaded, err := job.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return loaded, path
}

func TestSyncStatusTransitions(t *testing.T) {
	updatesProps := func(client *syncNotionFake, index int) map[string]any {
		return client.updates[index].properties
	}
	expectUpdate := func(t *testing.T, client *syncNotionFake, want map[string]any) {
		t.Helper()
		if len(client.updates) == 0 {
			t.Fatalf("expected updates, got none")
		}
		got := client.updates[0].properties
		if jsonOf(t, got) != jsonOf(t, want) {
			t.Fatalf("update properties = %#v, want %#v", got, want)
		}
	}

	for _, current := range []string{"Todo", "Downloading"} {
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", nil)},
			[]output.Object{syncRow("p1", current)},
			[]output.Object{syncTorrent("h1", nil)},
		), client, false)
		if got := appliedTargets(result); len(got) != 1 || got[0] != "Downloaded" {
			t.Fatalf("current=%s applied=%v", current, got)
		}
		props := updatesProps(client, 0)
		if jsonOf(t, props["Status"]) != `{"select":{"name":"Downloaded"}}` {
			t.Fatalf("props=%s", output.Repr(props))
		}
	}

	{ // stage does not write waiting subtitles
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", map[string]any{"stage": "stage"})},
			[]output.Object{syncRow("p1", "Downloaded")},
			[]output.Object{syncTorrent("h1", nil)},
		), client, false)
		if len(result.Planned) != 0 || len(client.updates) != 0 || skipReasons(result)[0] != "no_transition" {
			t.Fatalf("planned=%v updates=%d skipped=%v", result.Planned, len(client.updates), skipReasons(result))
		}
	}

	{ // legacy waiting subtitles
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", map[string]any{"stage": "stage"})},
			[]output.Object{syncRow("p1", "待字幕")},
			[]output.Object{syncTorrent("h1", nil)},
		), client, false)
		if len(result.Planned) != 0 || len(client.updates) != 0 {
			t.Fatal("legacy waiting subtitles changed")
		}
	}

	{ // done stage marks complete
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", map[string]any{"stage": "done", "verify_status": "passed"})},
			[]output.Object{syncRow("p1", "Downloaded")},
			[]output.Object{syncTorrent("h1", nil)},
		), client, false)
		if got := appliedTargets(result); len(got) != 1 || got[0] != "Done" {
			t.Fatalf("applied=%v", got)
		}
	}

	{ // done without verification
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", map[string]any{"stage": "done"})},
			[]output.Object{syncRow("p1", "Downloaded")},
			[]output.Object{syncTorrent("h1", nil)},
		), client, false)
		if len(result.Planned) != 0 || len(client.updates) != 0 || skipReasons(result)[0] != "no_transition" {
			t.Fatalf("planned=%v skipped=%v", result.Planned, skipReasons(result))
		}
	}

	for _, state := range []string{"error", "missingFiles"} {
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", nil)},
			[]output.Object{syncRow("p1", "Downloading")},
			[]output.Object{syncTorrent("h1", map[string]any{"state": state, "complete": false})},
		), client, false)
		if got := appliedTargets(result); len(got) != 1 || got[0] != "Blocked" {
			t.Fatalf("state=%s applied=%v", state, got)
		}
	}

	{ // blocked recovers
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", nil)},
			[]output.Object{syncRow("p1", "Blocked")},
			[]output.Object{syncTorrent("h1", nil)},
		), client, false)
		if got := appliedTargets(result); len(got) != 1 || got[0] != "Downloaded" {
			t.Fatalf("applied=%v", got)
		}
	}

	{ // blocked not rewritten
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", nil)},
			[]output.Object{syncRow("p1", "Blocked")},
			[]output.Object{syncTorrent("h1", map[string]any{"state": "error", "complete": false})},
		), client, false)
		if len(result.Planned) != 0 || len(client.updates) != 0 || skipReasons(result)[0] != "no_transition" {
			t.Fatalf("planned=%v skipped=%v", result.Planned, skipReasons(result))
		}
	}

	{ // broken torrent
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", nil)},
			[]output.Object{syncRow("p1", "Downloading")},
			[]output.Object{syncTorrent("h1", map[string]any{"state": "broken", "complete": false})},
		), client, false)
		if len(result.Planned) != 0 || len(result.Applied) != 0 || skipReasons(result)[0] != "no_transition" {
			t.Fatalf("planned=%v skipped=%v", result.Planned, skipReasons(result))
		}
	}

	for _, tc := range []struct {
		stage, state string
		complete     bool
	}{
		{"done", "uploading", true},
		{"stage", "error", false},
		{"verify", "uploading", true},
	} {
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", map[string]any{"stage": tc.stage, "verify_status": "passed"})},
			[]output.Object{syncRow("p1", "Done")},
			[]output.Object{syncTorrent("h1", map[string]any{"state": tc.state, "complete": tc.complete})},
		), client, false)
		if len(result.Planned) != 0 || len(client.updates) != 0 || skipReasons(result)[0] != "terminal" {
			t.Fatalf("%+v: planned=%v skipped=%v", tc, result.Planned, skipReasons(result))
		}
	}

	{ // already downloaded
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", nil)},
			[]output.Object{syncRow("p1", "Downloaded")},
			[]output.Object{syncTorrent("h1", nil)},
		), client, false)
		if len(result.Planned) != 0 || skipReasons(result)[0] != "no_transition" {
			t.Fatalf("planned=%v skipped=%v", result.Planned, skipReasons(result))
		}
	}

	{ // unmatched notion row
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", map[string]any{"notion_page_id": "p9"})},
			[]output.Object{syncRow("p1", "Downloading")},
			[]output.Object{syncTorrent("h1", nil)},
		), client, false)
		if len(result.Planned) != 0 || len(client.updates) != 0 || skipReasons(result)[0] != "unmatched_notion" {
			t.Fatalf("planned=%v skipped=%v", result.Planned, skipReasons(result))
		}
	}

	{ // missing torrent blocks
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", map[string]any{"qbit_hash": "h9"})},
			[]output.Object{syncRow("p1", "Downloading")},
			[]output.Object{syncTorrent("h1", nil)},
		), client, false)
		if len(result.Planned) != 1 {
			t.Fatalf("planned=%v", result.Planned)
		}
		to, _ := result.Planned[0].Get("to")
		reason, _ := result.Planned[0].Get("reason")
		from, _ := result.Planned[0].Get("from")
		if to != "Blocked" || reason != "torrent no longer in qBit" || from != "Downloading" {
			t.Fatalf("planned: %#v", result.Planned[0])
		}
		if got := appliedTargets(result); len(got) != 1 || got[0] != "Blocked" {
			t.Fatalf("applied=%v", got)
		}
		expectUpdate(t, client, map[string]any{"Status": map[string]any{"select": map[string]any{"name": "Blocked"}}})
	}

	{ // missing torrent on done job is terminal skip
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", map[string]any{"stage": "done", "verify_status": "passed", "qbit_hash": "h9"})},
			[]output.Object{syncRow("p1", "Done")},
			[]output.Object{syncTorrent("h1", nil)},
		), client, false)
		if len(result.Planned) != 0 || len(client.updates) != 0 || skipReasons(result)[0] != "terminal" {
			t.Fatalf("planned=%v skipped=%v", result.Planned, skipReasons(result))
		}
	}

	{ // dry run missing torrent plans blocked
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", map[string]any{"qbit_hash": "h9"})},
			[]output.Object{syncRow("p1", "Downloading")},
			[]output.Object{},
		), client, true)
		if got := plannedTargets(result); len(got) != 1 || got[0] != "Blocked" {
			t.Fatalf("planned=%v", got)
		}
		reason, _ := result.Planned[0].Get("reason")
		if reason != "torrent no longer in qBit" || len(result.Applied) != 0 || len(client.updates) != 0 {
			t.Fatalf("planned=%#v applied=%v", result.Planned, result.Applied)
		}
	}

	{ // dry run plans without applying
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", nil)},
			[]output.Object{syncRow("p1", "Downloading")},
			[]output.Object{syncTorrent("h1", nil)},
		), client, true)
		if got := plannedTargets(result); len(got) != 1 || got[0] != "Downloaded" || len(result.Applied) != 0 || len(client.updates) != 0 {
			t.Fatalf("planned=%v applied=%v updates=%d", got, result.Applied, len(client.updates))
		}
	}

	{ // failed patch continues remaining writes
		client := newSyncNotion()
		client.failPages = map[string]bool{"p1": true}
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{
				syncJobObj("c1", map[string]any{"job_id": "c1", "notion_page_id": "p1", "qbit_hash": "h1"}),
				syncJobObj("c2", map[string]any{"job_id": "c2", "notion_page_id": "p2", "qbit_hash": "h2"}),
			},
			[]output.Object{syncRow("p1", "Downloading"), syncRow("p2", "Downloading")},
			[]output.Object{syncTorrent("h1", nil), syncTorrent("h2", nil)},
		), client, false)
		if len(result.Applied) != 1 {
			t.Fatalf("applied=%v", result.Applied)
		}
		if pageID, _ := result.Applied[0].Get("notion_page_id"); pageID != "p2" {
			t.Fatalf("applied page=%v", pageID)
		}
		if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "p1") {
			t.Fatalf("errors=%v", result.Errors)
		}
	}

	{ // property payload select only
		client := newSyncNotion()
		syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", nil)},
			[]output.Object{syncRow("p1", "Downloading")},
			[]output.Object{syncTorrent("h1", nil)},
		), client, false)
		expectUpdate(t, client, map[string]any{"Status": map[string]any{"select": map[string]any{"name": "Downloaded"}}})
	}

	{ // torrent name filled from job
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", map[string]any{"qbit_name": "Release One"})},
			[]output.Object{syncRow("p1", "Downloading")},
			[]output.Object{syncTorrent("h1", nil)},
		), client, false)
		if len(result.Errors) != 0 || len(client.updates) != 2 {
			t.Fatalf("errors=%v updates=%#v", result.Errors, client.updates)
		}
		if jsonOf(t, client.updates[1].properties["Torrent Name"]) == `""` ||
			!strings.Contains(jsonOf(t, client.updates[1].properties["Torrent Name"]), "Release One") {
			t.Fatalf("torrent name props=%s", output.Repr(client.updates[1].properties))
		}
	}

	{ // appends second torrent name without rewriting
		client := newSyncNotion()
		client.torrentNames = "Release One"
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", map[string]any{"qbit_name": "Release Two"})},
			[]output.Object{syncRow("p1", "Downloaded")},
			[]output.Object{syncTorrent("h1", nil)},
		), client, false)
		if len(result.Errors) != 0 || len(client.updates) != 1 {
			t.Fatalf("errors=%v updates=%#v", result.Errors, client.updates)
		}
		text := extractRichText(client.updates[0].properties["Torrent Name"])
		if text != "Release One\nRelease Two" {
			t.Fatalf("text=%q", text)
		}
	}

	{ // rerun torrent name is noop
		client := newSyncNotion()
		client.torrentNames = "Release One"
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", map[string]any{"qbit_name": "Release One"})},
			[]output.Object{syncRow("p1", "Downloaded")},
			[]output.Object{syncTorrent("h1", nil)},
		), client, false)
		if len(result.Errors) != 0 || len(client.updates) != 0 {
			t.Fatalf("errors=%v updates=%#v", result.Errors, client.updates)
		}
	}

	{ // torrent name failures keep status write
		for _, failure := range []string{"read", "write"} {
			client := newSyncNotion()
			if failure == "read" {
				client.failGetPages = map[string]bool{"p1": true}
			} else {
				client.failTorrentPages = map[string]bool{"p1": true}
			}
			result := syncpkg.SyncStatus(makeReport(
				[]output.Object{syncJobObj("c1", map[string]any{"qbit_name": "Release One"})},
				[]output.Object{syncRow("p1", "Downloading")},
				[]output.Object{syncTorrent("h1", nil)},
			), client, false)
			if got := appliedTargets(result); len(got) != 1 || got[0] != "Downloaded" {
				t.Fatalf("failure=%s applied=%v", failure, got)
			}
			if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "Torrent Name") {
				t.Fatalf("failure=%s errors=%v", failure, result.Errors)
			}
			if len(client.updates) != 1 || jsonOf(t, client.updates[0].properties["Status"]) != `{"select":{"name":"Downloaded"}}` {
				t.Fatalf("failure=%s updates=%#v", failure, client.updates)
			}
		}
	}

	{ // dry run does not write torrent name
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", map[string]any{"qbit_name": "Release One"})},
			[]output.Object{syncRow("p1", "Downloading")},
			[]output.Object{syncTorrent("h1", nil)},
		), client, true)
		if got := plannedTargets(result); len(got) != 1 || got[0] != "Downloaded" || len(client.updates) != 0 {
			t.Fatalf("planned=%v updates=%d", got, len(client.updates))
		}
	}

	{ // reverse mismatch carried but not written
		client := newSyncNotion()
		mismatch := output.Obj("kind", "notion_complete_job_not_done", "job_id", "c1", "notion_page_id", "p1")
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", nil)},
			[]output.Object{syncRow("p1", "Done")},
			[]output.Object{syncTorrent("h1", nil)},
			mismatch,
		), client, false)
		if len(result.Mismatches) != 1 || len(result.Planned) != 0 || len(client.updates) != 0 || skipReasons(result)[0] != "terminal" {
			t.Fatalf("mismatches=%v planned=%v skipped=%v", result.Mismatches, result.Planned, skipReasons(result))
		}
	}

	{ // snapshot errors carried
		client := newSyncNotion()
		report := makeReport(
			[]output.Object{syncJobObj("c1", nil)},
			[]output.Object{syncRow("p1", "Downloading")},
			[]output.Object{},
		)
		report.Errors = append(report.Errors, "Notion query failed: down")
		report.Torrents = []output.Object{syncTorrent("h1", nil)}
		result := syncpkg.SyncStatus(report, client, false)
		found := false
		for _, item := range result.Errors {
			if item == "Notion query failed: down" {
				found = true
			}
		}
		if !found {
			t.Fatalf("errors=%v", result.Errors)
		}
	}

	{ // rerun idempotent
		client := newSyncNotion()
		first := makeReport(
			[]output.Object{syncJobObj("c1", nil)},
			[]output.Object{syncRow("p1", "Downloading")},
			[]output.Object{syncTorrent("h1", nil)},
		)
		applied := syncpkg.SyncStatus(first, client, false)
		if len(applied.Applied) != 1 {
			t.Fatalf("applied=%v", applied.Applied)
		}
		second := makeReport(
			[]output.Object{syncJobObj("c1", nil)},
			[]output.Object{syncRow("p1", "Downloaded")},
			[]output.Object{syncTorrent("h1", nil)},
		)
		rerun := syncpkg.SyncStatus(second, client, false)
		if len(rerun.Planned) != 0 || len(rerun.Applied) != 0 || len(client.updates) != 1 {
			t.Fatalf("rerun planned=%v applied=%v updates=%d", rerun.Planned, rerun.Applied, len(client.updates))
		}
	}

	{ // dry run to_dict
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", nil)},
			[]output.Object{syncRow("p1", "Downloading")},
			[]output.Object{syncTorrent("h1", nil)},
		), client, true)
		payload := result.ToDict()
		plannedValue, _ := payload.Get("planned")
		appliedValue, _ := payload.Get("applied")
		if list, ok := plannedValue.([]any); !ok || len(list) != 1 {
			t.Fatalf("planned payload=%#v", plannedValue)
		}
		if list, ok := appliedValue.([]any); !ok || len(list) != 0 {
			t.Fatalf("applied payload=%#v", appliedValue)
		}
	}

	{ // done same hash stale evidence does not downgrade
		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{syncJobObj("c1", map[string]any{"stage": "done", "verify_status": "passed", "qbit_hash": "h1"})},
			[]output.Object{syncRow("p1", "Done")},
			[]output.Object{syncTorrent("h1", map[string]any{"state": "missingFiles", "complete": false})},
		), client, false)
		if len(result.Planned) != 0 || len(result.Applied) != 0 || len(client.updates) != 0 || skipReasons(result)[0] != "terminal" {
			t.Fatalf("planned=%v applied=%v skipped=%v", result.Planned, result.Applied, skipReasons(result))
		}
	}
}

func extractRichText(value any) string {
	obj, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	items, ok := obj["rich_text"].([]any)
	if !ok {
		return ""
	}
	var parts []string
	for _, item := range items {
		if entry, ok := item.(map[string]any); ok {
			if text, ok := entry["text"].(map[string]any); ok {
				if content, ok := text["content"].(string); ok {
					parts = append(parts, content)
				}
			}
			if text, ok := entry["plain_text"].(string); ok {
				parts = append(parts, text)
			}
		}
	}
	return strings.Join(parts, "")
}

func reopenJobs(t *testing.T, tmpDir string) ([]output.Object, string) {
	oldJob, _ := writeSyncJob(t, tmpDir, "old", map[string]any{
		"notion_page_id": "p1",
		"qbit_hash":      "oldhash000000000000000",
		"stage":          "done",
		"verify_status":  "passed",
	})
	newJob, newPath := writeSyncJob(t, tmpDir, "new", map[string]any{
		"notion_page_id": "p1",
		"qbit_hash":      "newhashabcdef123456",
		"qbit_name":      "Release Two",
	})
	return []output.Object{oldJob, newJob}, newPath
}

func historyLastTask(t *testing.T, path string) (string, string) {
	t.Helper()
	state, err := job.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	raw, ok := state.Get("history")
	if !ok {
		t.Fatalf("no history in %v", state)
	}
	var last output.Object
	switch entries := raw.(type) {
	case []any:
		if len(entries) == 0 {
			t.Fatal("empty history")
		}
		switch item := entries[len(entries)-1].(type) {
		case output.Object:
			last = item
		case map[string]any:
			last = output.Object{}
			for k, v := range item {
				last.Set(k, v)
			}
		default:
			t.Fatalf("unexpected history entry %T", item)
		}
	case []output.Object:
		if len(entries) == 0 {
			t.Fatal("empty history")
		}
		last = entries[len(entries)-1]
	default:
		t.Fatalf("unexpected history type %T", raw)
	}
	taskVal, _ := last.Get("task")
	detailVal, _ := last.Get("detail")
	task, _ := taskVal.(string)
	detail, _ := detailVal.(string)
	return task, detail
}

func TestSyncStatusReopen(t *testing.T) {
	today := syncpkg.Today()
	newHash := "newhashabcdef123456"
	wantDetail := fmt.Sprintf("[%s] re-open: Done row received new hash newhashabcde (Release Two)", today)

	{ // incomplete reopen
		tmp := t.TempDir()
		client := newSyncNotion()
		jobs, newPath := reopenJobs(t, tmp)
		result := syncpkg.SyncStatus(makeReport(
			jobs,
			[]output.Object{syncRow("p1", "Done")},
			[]output.Object{syncTorrent(newHash, map[string]any{"name": "Release Two", "state": "downloading", "complete": false})},
		), client, false)
		if len(result.Errors) != 0 || len(result.Planned) != 1 || len(result.Applied) != 1 {
			t.Fatalf("errors=%v planned=%v applied=%v", result.Errors, result.Planned, result.Applied)
		}
		planned := result.Planned[0]
		if v, _ := planned.Get("job_id"); v != "new" {
			t.Fatalf("job_id=%v", v)
		}
		if v, _ := planned.Get("from"); v != "Done" {
			t.Fatalf("from=%v", v)
		}
		if v, _ := planned.Get("to"); v != "Downloading" {
			t.Fatalf("to=%v", v)
		}
		if len(client.updates) != 2 || jsonOf(t, client.updates[0].properties["Status"]) != `{"select":{"name":"Downloading"}}` {
			t.Fatalf("updates=%#v", client.updates)
		}
		task, detail := historyLastTask(t, newPath)
		if task != "row_reopened" || detail != wantDetail {
			t.Fatalf("history task=%q detail=%q", task, detail)
		}
	}

	{ // complete reopen
		tmp := t.TempDir()
		client := newSyncNotion()
		jobs, newPath := reopenJobs(t, tmp)
		result := syncpkg.SyncStatus(makeReport(
			jobs,
			[]output.Object{syncRow("p1", "Done")},
			[]output.Object{syncTorrent(newHash, map[string]any{"name": "Release Two", "complete": true})},
		), client, false)
		if len(result.Errors) != 0 || appliedTargets(result)[0] != "Downloaded" {
			t.Fatalf("errors=%v applied=%v", result.Errors, result.Applied)
		}
		if len(client.updates) == 0 || jsonOf(t, client.updates[0].properties["Status"]) != `{"select":{"name":"Downloaded"}}` {
			t.Fatalf("updates=%#v", client.updates)
		}
		if _, detail := historyLastTask(t, newPath); detail != wantDetail {
			t.Fatalf("detail=%q", detail)
		}
	}

	{ // dry run reopen
		tmp := t.TempDir()
		client := newSyncNotion()
		jobs, newPath := reopenJobs(t, tmp)
		result := syncpkg.SyncStatus(makeReport(
			jobs,
			[]output.Object{syncRow("p1", "Done")},
			[]output.Object{syncTorrent(newHash, map[string]any{"complete": false})},
		), client, true)
		if got := plannedTargets(result); len(got) != 1 || got[0] != "Downloading" || len(result.Applied) != 0 || len(client.updates) != 0 {
			t.Fatalf("planned=%v applied=%v updates=%d", got, result.Applied, len(client.updates))
		}
		state, err := job.Load(newPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, has := state.Get("history"); has {
			t.Fatal("history should not be written on dry run")
		}
	}

	{ // history failure keeps status write
		tmp := t.TempDir()
		client := newSyncNotion()
		jobs, newPath := reopenJobs(t, tmp)
		writeBytes(t, newPath, []byte("{not json"))
		result := syncpkg.SyncStatus(makeReport(
			jobs,
			[]output.Object{syncRow("p1", "Done")},
			[]output.Object{syncTorrent(newHash, map[string]any{"complete": false})},
		), client, false)
		if got := appliedTargets(result); len(got) != 1 || got[0] != "Downloading" {
			t.Fatalf("applied=%v", got)
		}
		if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "history") {
			t.Fatalf("errors=%v", result.Errors)
		}
		if len(client.updates) == 0 || jsonOf(t, client.updates[0].properties["Status"]) != `{"select":{"name":"Downloading"}}` {
			t.Fatalf("updates=%#v", client.updates)
		}
	}

	{ // multi-job reopen records history for every new job
		tmp := t.TempDir()
		client := newSyncNotion()
		oldJob, _ := writeSyncJob(t, tmp, "old", map[string]any{
			"notion_page_id": "p1", "qbit_hash": "oldhash000000000", "stage": "done", "verify_status": "passed",
		})
		n1Job, n1Path := writeSyncJob(t, tmp, "n1", map[string]any{
			"notion_page_id": "p1", "qbit_hash": "newone0000000000", "qbit_name": "Part One",
		})
		n2Job, n2Path := writeSyncJob(t, tmp, "n2", map[string]any{
			"notion_page_id": "p1", "qbit_hash": "newtwo0000000000", "qbit_name": "Part Two",
		})
		h1, _ := n1Job.Get("qbit_hash")
		h2, _ := n2Job.Get("qbit_hash")
		result := syncpkg.SyncStatus(makeReport(
			[]output.Object{oldJob, n1Job, n2Job},
			[]output.Object{syncRow("p1", "Done")},
			[]output.Object{
				syncTorrent(h1.(string), map[string]any{"name": "Part One", "state": "downloading", "complete": false}),
				syncTorrent(h2.(string), map[string]any{"name": "Part Two", "state": "downloading", "complete": false}),
			},
		), client, false)
		if len(result.Errors) != 0 || appliedTargets(result)[0] != "Downloading" {
			t.Fatalf("errors=%v applied=%v", result.Errors, result.Applied)
		}
		if len(client.updates) < 2 || extractRichText(client.updates[1].properties["Torrent Name"]) != "Part One\nPart Two" {
			t.Fatalf("updates=%#v", client.updates)
		}
		_, detail1 := historyLastTask(t, n1Path)
		_, detail2 := historyLastTask(t, n2Path)
		if !strings.Contains(detail1, h1.(string)[:12]) || !strings.Contains(detail2, h2.(string)[:12]) || detail1 == detail2 {
			t.Fatalf("detail1=%q detail2=%q", detail1, detail2)
		}
	}

	{ // multi job page aggregation
		mk := func() []output.Object {
			return []output.Object{
				syncJobObj("j1", map[string]any{"job_id": "j1", "notion_page_id": "p1", "qbit_hash": "hash-one00000000"}),
				syncJobObj("j2", map[string]any{"job_id": "j2", "notion_page_id": "p1", "qbit_hash": "hash-two00000000"}),
			}
		}
		h1, h2 := "hash-one00000000", "hash-two00000000"

		client := newSyncNotion()
		result := syncpkg.SyncStatus(makeReport(mk(), []output.Object{syncRow("p1", "Downloading")}, []output.Object{
			syncTorrent(h1, nil),
			syncTorrent(h2, map[string]any{"state": "downloading", "complete": false}),
		}), client, false)
		if len(result.Planned) != 0 || len(client.updates) != 0 || skipReasons(result)[0] != "no_transition" {
			t.Fatalf("planned=%v skipped=%v", result.Planned, skipReasons(result))
		}

		client = newSyncNotion()
		result = syncpkg.SyncStatus(makeReport(mk(), []output.Object{syncRow("p1", "Downloading")}, []output.Object{
			syncTorrent(h1, nil), syncTorrent(h2, nil),
		}), client, false)
		if exported := appliedTargets(result); len(exported) != 1 || exported[0] != "Downloaded" || len(client.updates) != 1 {
			t.Fatalf("applied=%v updates=%d", exported, len(client.updates))
		}

		client = newSyncNotion()
		result = syncpkg.SyncStatus(makeReport(mk(), []output.Object{syncRow("p1", "Downloading")}, []output.Object{
			syncTorrent(h1, nil),
			syncTorrent(h2, map[string]any{"state": "missingFiles", "complete": false}),
		}), client, false)
		if got := appliedTargets(result); len(got) != 1 || got[0] != "Blocked" {
			t.Fatalf("applied=%v", got)
		}

		client = newSyncNotion()
		result = syncpkg.SyncStatus(makeReport(mk(), []output.Object{syncRow("p1", "Todo")}, []output.Object{
			syncTorrent(h1, nil),
			syncTorrent(h2, map[string]any{"state": "downloading", "complete": false}),
		}), client, false)
		if got := appliedTargets(result); len(got) != 1 || got[0] != "Downloading" {
			t.Fatalf("applied=%v", got)
		}
	}
}

var _ = qbittorrent.TorrentStatus{}
var _ = os.Stat

func jsonOf(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(plainValue(value))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func plainValue(value any) any {
	switch t := value.(type) {
	case output.Object:
		return t.ToMap()
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, v := range t {
			out[k] = plainValue(v)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, v := range t {
			out[i] = plainValue(v)
		}
		return out
	case []output.Object:
		out := make([]any, len(t))
		for i, v := range t {
			out[i] = plainValue(v)
		}
		return out
	default:
		return value
	}
}
