package cli

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/markmybytes/media-curator/internal/notion"
	"github.com/markmybytes/media-curator/internal/output"
	"github.com/markmybytes/media-curator/internal/qbittorrent"
	statuspkg "github.com/markmybytes/media-curator/internal/status"
)

type statusNotionFake struct {
	pages []map[string]any
	err   error
	calls []queryCall
}

func (f *statusNotionFake) QueryDataSource(dataSourceID string, opts notion.QueryOptions) (map[string]any, error) {
	f.calls = append(f.calls, queryCall{DataSourceID: dataSourceID, Opts: opts})
	if f.err != nil {
		return nil, f.err
	}
	results := make([]any, 0, len(f.pages))
	for _, page := range f.pages {
		results = append(results, page)
	}
	return map[string]any{"results": results, "has_more": false}, nil
}

type statusQBitFake struct {
	torrents []qbittorrent.TorrentStatus
	err      error
}

func (f *statusQBitFake) Torrents(hashes []string) ([]qbittorrent.TorrentStatus, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.torrents, nil
}

func statusPage(pageID string, properties map[string]any) map[string]any {
	return map[string]any{"id": pageID, "properties": properties}
}

func statusTitle(text string) map[string]any {
	return map[string]any{"title": []any{map[string]any{"plain_text": text}}}
}
func statusRichText(text string) map[string]any {
	return map[string]any{"rich_text": []any{map[string]any{"plain_text": text}}}
}
func statusSelect(name string) map[string]any {
	return map[string]any{"select": map[string]any{"name": name}}
}
func statusNumber(value int64) map[string]any {
	return map[string]any{"number": value}
}

func statusTorrent(hash string, overrides map[string]any) qbittorrent.TorrentStatus {
	status := qbittorrent.TorrentStatus{
		Hash: hash, Name: "Release", State: "uploading", Progress: 1.0,
		CompletionOn: 1, ContentPath: "/downloads/Release", Size: 10,
	}
	if state, ok := overrides["state"].(string); ok {
		status.State = state
	}
	if progress, ok := overrides["progress"].(float64); ok {
		status.Progress = progress
	}
	if completion, ok := overrides["completion_on"].(int64); ok {
		status.CompletionOn = completion
	}
	if name, ok := overrides["name"].(string); ok {
		status.Name = name
	}
	return status
}

func writeStatusJob(t *testing.T, root, name string, fields map[string]any) string {
	t.Helper()
	data := map[string]any{
		"job_id":         name,
		"stage":          "download",
		"runtime_root":   "/m",
		"staging_root":   "/s",
		"library_root":   "/l",
		"notion_page_id": "page-1",
		"qbit_hash":      "h1",
	}
	for key, value := range fields {
		data[key] = value
	}
	return writeJSONFile(t, filepath.Join(root, ".media-curator", "jobs", name+".json"), data)
}

func allJobsAndSources() statuspkg.Options {
	return statuspkg.Options{IncludeNotion: true, IncludeQbit: true, IncludeJobs: true}
}

func strptr(s string) *string { return &s }

func statusPageIDs(rows []output.Object) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		value, _ := row.Get("page_id")
		s, _ := value.(string)
		out = append(out, s)
	}
	return out
}

func statusKinds(mismatches []output.Object) []string {
	out := make([]string, 0, len(mismatches))
	for _, item := range mismatches {
		value, _ := item.Get("kind")
		s, _ := value.(string)
		out = append(out, s)
	}
	return out
}

func TestNormalizeNotionPageFlattensProperties(t *testing.T) {
	page := statusPage("p1", map[string]any{
		"Name":         statusTitle("Frieren"),
		"Destination":  statusSelect("劇集"),
		"Season":       statusNumber(1),
		"Release Year": statusNumber(2023),
		"Status":       statusSelect("Downloading"),
		"TMDB ID":      statusNumber(209867),
		"Notes":        statusRichText("user note"),
	})
	normalized := notion.NormalizePage(page).ToMap()
	want := map[string]any{
		"page_id": "p1", "title": "Frieren", "destination": "劇集", "season": int64(1),
		"release_year": int64(2023), "status": "Downloading", "tmdb_id": int64(209867), "notes": "user note",
	}
	if got := jsonOf(t, normalized); got != jsonOf(t, want) {
		t.Fatalf("normalized=%s want %s", got, jsonOf(t, want))
	}
	missing := notion.NormalizePage(map[string]any{}).ToMap()
	for _, key := range []string{"page_id", "title", "destination", "season", "release_year", "status", "tmdb_id", "notes"} {
		if value, ok := missing[key]; !ok || value != nil {
			t.Fatalf("missing[%s]=%v (present=%v)", key, value, ok)
		}
	}
}

func TestCollectStatusFiltersAndMismatches(t *testing.T) {
	t.Run("notion filter only shapes output", func(t *testing.T) {
		client := &statusNotionFake{pages: []map[string]any{
			statusPage("p1", map[string]any{"Status": statusSelect("Downloading")}),
			statusPage("p2", map[string]any{"Status": statusSelect("Done")}),
		}}
		opts := allJobsAndSources()
		opts.NotionClient = client
		opts.NotionStatus = strptr("Downloading")
		report := statuspkg.CollectStatus(opts)
		if len(client.calls) == 0 || client.calls[0].DataSourceID != statuspkg.DefaultDataSourceID {
			t.Fatalf("data source: %#v", client.calls)
		}
		if client.calls[0].Opts.Filter != nil {
			t.Fatalf("filter should be nil: %#v", client.calls[0].Opts)
		}
		if got := statusPageIDs(report.NotionRows); len(got) != 1 || got[0] != "p1" {
			t.Fatalf("rows: %v", got)
		}
		if len(report.Errors) != 0 {
			t.Fatalf("errors: %v", report.Errors)
		}
	})

	t.Run("filtered notion row does not create missing mismatch", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "jobs")
		writeStatusJob(t, root, "one", map[string]any{"stage": "done", "notion_page_id": "p1", "qbit_hash": "h1"})
		notion := &statusNotionFake{pages: []map[string]any{
			statusPage("p1", map[string]any{"Status": statusSelect("Done")}),
			statusPage("p2", map[string]any{"Status": statusSelect("Downloading")}),
		}}
		qbit := &statusQBitFake{torrents: []qbittorrent.TorrentStatus{statusTorrent("h1", nil)}}
		opts := allJobsAndSources()
		opts.RuntimeRoot = &root
		opts.NotionClient = notion
		opts.QbitClient = qbit
		opts.NotionStatus = strptr("Downloading")
		report := statuspkg.CollectStatus(opts)
		if got := statusPageIDs(report.NotionRows); len(got) != 1 || got[0] != "p2" {
			t.Fatalf("rows: %v", got)
		}
		if len(report.Mismatches) != 0 {
			t.Fatalf("mismatches: %#v", report.Mismatches)
		}
		if got := statusPageIDs(report.UnmatchedNotion); len(got) != 1 || got[0] != "p2" {
			t.Fatalf("unmatched: %v", got)
		}
	})

	t.Run("filtered qbit torrent does not create missing mismatch", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "jobs")
		writeStatusJob(t, root, "one", map[string]any{"stage": "done", "notion_page_id": "p1", "qbit_hash": "h1"})
		notion := &statusNotionFake{pages: []map[string]any{statusPage("p1", map[string]any{"Status": statusSelect("Done")})}}
		qbit := &statusQBitFake{torrents: []qbittorrent.TorrentStatus{
			statusTorrent("h1", nil),
			statusTorrent("h2", map[string]any{"state": "downloading", "progress": 0.4, "completion_on": int64(0)}),
		}}
		opts := allJobsAndSources()
		opts.RuntimeRoot = &root
		opts.NotionClient = notion
		opts.QbitClient = qbit
		opts.QbitState = strptr("downloading")
		report := statuspkg.CollectStatus(opts)
		if len(report.Torrents) != 1 {
			t.Fatalf("torrents: %#v", report.Torrents)
		}
		if hash, _ := report.Torrents[0].Get("hash"); hash != "h2" {
			t.Fatalf("hash: %v", hash)
		}
		if len(report.Mismatches) != 0 {
			t.Fatalf("mismatches: %#v", report.Mismatches)
		}
		if len(report.UnmatchedTorrents) != 1 {
			t.Fatalf("unmatched: %#v", report.UnmatchedTorrents)
		}
	})

	t.Run("custom data source and state filter", func(t *testing.T) {
		client := &statusNotionFake{}
		opts := allJobsAndSources()
		opts.NotionClient = client
		opts.DataSourceID = "custom-source"
		report := statuspkg.CollectStatus(opts)
		if client.calls[0].DataSourceID != "custom-source" || len(report.Errors) != 0 {
			t.Fatalf("calls=%#v errors=%v", client.calls, report.Errors)
		}
		qbit := &statusQBitFake{torrents: []qbittorrent.TorrentStatus{
			statusTorrent("h1", nil),
			statusTorrent("h2", map[string]any{"state": "downloading", "progress": 0.4, "completion_on": int64(0)}),
		}}
		opts2 := allJobsAndSources()
		opts2.QbitClient = qbit
		opts2.QbitState = strptr("downloading")
		report2 := statuspkg.CollectStatus(opts2)
		if len(report2.Torrents) != 1 {
			t.Fatalf("torrents: %#v", report2.Torrents)
		}
	})

	t.Run("stage filter job path glob corrupt and missing", func(t *testing.T) {
		tmp := t.TempDir()
		root := filepath.Join(tmp, "jobs")
		writeStatusJob(t, root, "one", map[string]any{"stage": "download"})
		writeStatusJob(t, root, "two", map[string]any{"stage": "done"})
		opts := statuspkg.Options{IncludeJobs: true, RuntimeRoot: &root, Stage: strptr("done")}
		report := statuspkg.CollectStatus(opts)
		if len(report.Jobs) != 1 || mustJobID(report.Jobs[0]) != "two" {
			t.Fatalf("jobs: %#v", report.Jobs)
		}
		opts2 := statuspkg.Options{IncludeJobs: true, RuntimeRoot: &root}
		report2 := statuspkg.CollectStatus(opts2)
		if len(report2.Jobs) != 2 {
			t.Fatalf("jobs: %#v", report2.Jobs)
		}
		path := writeJSONFile(t, filepath.Join(tmp, "single.json"), map[string]any{
			"job_id": "single", "stage": "download", "runtime_root": "/m", "staging_root": "/s",
			"library_root": "/l", "notion_page_id": "page-1", "qbit_hash": "h1",
		})
		opts3 := statuspkg.Options{IncludeJobs: true, JobPath: &path}
		report3 := statuspkg.CollectStatus(opts3)
		if len(report3.Jobs) != 1 || len(report3.Errors) != 0 {
			t.Fatalf("jobs=%#v errors=%v", report3.Jobs, report3.Errors)
		}
		corrupt := filepath.Join(tmp, "corrupt.json")
		writeBytes(t, corrupt, []byte("{not json"))
		opts4 := statuspkg.Options{IncludeJobs: true, JobPath: &corrupt}
		report4 := statuspkg.CollectStatus(opts4)
		if len(report4.Jobs) != 0 || len(report4.Errors) != 1 {
			t.Fatalf("jobs=%#v errors=%v", report4.Jobs, report4.Errors)
		}
		for _, warning := range report4.Warnings {
			if strings.Contains(strings.ToLower(warning), "job") {
				t.Fatalf("warning should not contain job: %v", report4.Warnings)
			}
		}
		bad := filepath.Join(root, ".media-curator", "jobs", "bad.json")
		writeBytes(t, bad, []byte("{not json"))
		report5 := statuspkg.CollectStatus(opts2)
		if len(report5.Jobs) != 2 || len(report5.Errors) != 0 {
			t.Fatalf("jobs=%#v errors=%v", report5.Jobs, report5.Errors)
		}
		jobWarnings := 0
		for _, warning := range report5.Warnings {
			if strings.Contains(strings.ToLower(warning), "job") {
				jobWarnings++
				if !strings.Contains(warning, "bad") {
					t.Fatalf("warning: %s", warning)
				}
			}
		}
		if jobWarnings != 1 {
			t.Fatalf("warnings: %v", report5.Warnings)
		}
		missing := filepath.Join(tmp, "wrong-root")
		os.MkdirAll(missing, 0o777)
		opts6 := statuspkg.Options{IncludeJobs: true, RuntimeRoot: &missing}
		report6 := statuspkg.CollectStatus(opts6)
		if len(report6.Errors) != 1 || !strings.Contains(report6.Errors[0], filepath.Join(missing, ".media-curator", "jobs")) {
			t.Fatalf("errors: %v", report6.Errors)
		}
		unreadable := filepath.Join(tmp, "unreadable")
		jobsDir := filepath.Join(unreadable, ".media-curator", "jobs")
		writeBytes(t, jobsDir, []byte("not a directory"))
		opts7 := statuspkg.Options{IncludeJobs: true, RuntimeRoot: &unreadable}
		report7 := statuspkg.CollectStatus(opts7)
		if len(report7.Errors) != 1 || !strings.Contains(report7.Errors[0], jobsDir) {
			t.Fatalf("errors: %v", report7.Errors)
		}
	})

	t.Run("empty jobs with notion rows is error", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "root")
		os.MkdirAll(filepath.Join(root, ".media-curator", "jobs"), 0o777)
		notion := &statusNotionFake{pages: []map[string]any{statusPage("p1", nil), statusPage("p2", nil)}}
		opts := allJobsAndSources()
		opts.RuntimeRoot = &root
		opts.NotionClient = notion
		report := statuspkg.CollectStatus(opts)
		want := "2 Notion rows but no job records under " + root + " — bind or pass --runtime-root"
		if len(report.Errors) != 1 || report.Errors[0] != want {
			t.Fatalf("errors: %v", report.Errors)
		}
	})

	t.Run("missing qbit torrent page level semantics", func(t *testing.T) {
		tmp := t.TempDir()
		root := filepath.Join(tmp, "jobs")
		writeStatusJob(t, root, "one", map[string]any{"notion_page_id": "p1", "qbit_hash": "h1"})
		writeStatusJob(t, root, "two", map[string]any{"notion_page_id": "p1", "qbit_hash": "h2"})
		notion := &statusNotionFake{pages: []map[string]any{statusPage("p1", map[string]any{"Status": statusSelect("Downloading")})}}
		opts := allJobsAndSources()
		opts.RuntimeRoot = &root
		opts.NotionClient = notion
		opts.QbitClient = &statusQBitFake{torrents: []qbittorrent.TorrentStatus{statusTorrent("h1", nil)}}
		report := statuspkg.CollectStatus(opts)
		count := 0
		for _, kind := range statusKinds(report.Mismatches) {
			if kind == "missing_qbit_torrent" {
				count++
			}
		}
		if count != 0 {
			t.Fatalf("count=%d mismatches=%#v", count, report.Mismatches)
		}
		opts.QbitClient = &statusQBitFake{torrents: []qbittorrent.TorrentStatus{statusTorrent("h9", nil)}}
		report2 := statuspkg.CollectStatus(opts)
		count = 0
		for _, kind := range statusKinds(report2.Mismatches) {
			if kind == "missing_qbit_torrent" {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("count=%d mismatches=%#v", count, report2.Mismatches)
		}
	})

	t.Run("join uses stored ids not names", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "jobs")
		writeStatusJob(t, root, "one", map[string]any{"stage": "done", "notion_page_id": "p1", "qbit_hash": "h1"})
		notion := &statusNotionFake{pages: []map[string]any{statusPage("p1", map[string]any{
			"Name": statusTitle("Other"), "Status": statusSelect("Done"),
		})}}
		opts := allJobsAndSources()
		opts.RuntimeRoot = &root
		opts.NotionClient = notion
		opts.QbitClient = &statusQBitFake{torrents: []qbittorrent.TorrentStatus{statusTorrent("h1", map[string]any{"name": "Unrelated"})}}
		report := statuspkg.CollectStatus(opts)
		if len(report.Mismatches) != 0 || len(report.UnmatchedNotion) != 0 || len(report.UnmatchedTorrents) != 0 {
			t.Fatalf("mismatches=%#v unmatched=%#v/%#v", report.Mismatches, report.UnmatchedNotion, report.UnmatchedTorrents)
		}
	})

	t.Run("same name never matches", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "jobs")
		writeStatusJob(t, root, "one", map[string]any{"notion_page_id": "p1", "qbit_hash": "h1"})
		notion := &statusNotionFake{pages: []map[string]any{statusPage("p2", map[string]any{
			"Name": statusTitle("Release"), "Status": statusSelect("Done"),
		})}}
		opts := allJobsAndSources()
		opts.RuntimeRoot = &root
		opts.NotionClient = notion
		opts.QbitClient = &statusQBitFake{torrents: []qbittorrent.TorrentStatus{statusTorrent("h2", map[string]any{"name": "Release"})}}
		report := statuspkg.CollectStatus(opts)
		kinds := statusKinds(report.Mismatches)
		sort.Strings(kinds)
		if len(kinds) != 2 || kinds[0] != "missing_notion_page" || kinds[1] != "missing_qbit_torrent" {
			t.Fatalf("kinds: %v", kinds)
		}
		if got := statusPageIDs(report.UnmatchedNotion); len(got) != 1 || got[0] != "p2" {
			t.Fatalf("unmatched notion: %v", got)
		}
		if len(report.UnmatchedTorrents) != 1 {
			t.Fatalf("unmatched torrents: %#v", report.UnmatchedTorrents)
		}
		if len(report.Errors) != 0 {
			t.Fatalf("errors: %v", report.Errors)
		}
	})

	t.Run("mismatch detection matrix", func(t *testing.T) {
		cases := []struct {
			stage, notionStatus string
			complete            bool
			want                string
		}{
			{"download", "Downloading", true, "qbit_complete_notion_downloading"},
			{"download", "Downloaded", false, "notion_complete_qbit_incomplete"},
			{"download", "Done", true, "notion_complete_job_not_done"},
			{"done", "Organizing", true, "job_done_notion_incomplete"},
		}
		for _, tc := range cases {
			root := filepath.Join(t.TempDir(), "jobs")
			writeStatusJob(t, root, "one", map[string]any{"stage": tc.stage, "notion_page_id": "p1", "qbit_hash": "h1"})
			notion := &statusNotionFake{pages: []map[string]any{statusPage("p1", map[string]any{"Status": statusSelect(tc.notionStatus)})}}
			state := "downloading"
			progress := 0.2
			completion := int64(0)
			if tc.complete {
				state, progress, completion = "uploading", 1.0, 1
			}
			opts := allJobsAndSources()
			opts.RuntimeRoot = &root
			opts.NotionClient = notion
			opts.QbitClient = &statusQBitFake{torrents: []qbittorrent.TorrentStatus{statusTorrent("h1", map[string]any{
				"state": state, "progress": progress, "completion_on": completion,
			})}}
			report := statuspkg.CollectStatus(opts)
			found := false
			for _, kind := range statusKinds(report.Mismatches) {
				if kind == tc.want {
					found = true
				}
			}
			if !found || len(report.Errors) != 0 {
				t.Errorf("%+v: found=%v mismatches=%#v errors=%v", tc, found, report.Mismatches, report.Errors)
			}
		}
	})

	t.Run("notion complete job not done", func(t *testing.T) {
		for _, tc := range []struct {
			stage string
			want  bool
		}{{"download", true}, {"done", false}} {
			root := filepath.Join(t.TempDir(), "jobs")
			writeStatusJob(t, root, "one", map[string]any{"stage": tc.stage, "notion_page_id": "p1", "qbit_hash": "h1"})
			notion := &statusNotionFake{pages: []map[string]any{statusPage("p1", map[string]any{"Status": statusSelect("Done")})}}
			opts := allJobsAndSources()
			opts.RuntimeRoot = &root
			opts.NotionClient = notion
			opts.QbitClient = &statusQBitFake{torrents: []qbittorrent.TorrentStatus{statusTorrent("h1", nil)}}
			report := statuspkg.CollectStatus(opts)
			found := false
			for _, kind := range statusKinds(report.Mismatches) {
				if kind == "notion_complete_job_not_done" {
					found = true
				}
			}
			if found != tc.want || len(report.Errors) != 0 || len(report.Warnings) != 0 {
				t.Errorf("%+v: found=%v mismatches=%#v errors=%v warnings=%v", tc, found, report.Mismatches, report.Errors, report.Warnings)
			}
		}
	})

	t.Run("partial source failure and client warnings", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "jobs")
		writeStatusJob(t, root, "one", map[string]any{"notion_page_id": "p1", "qbit_hash": "h1"})
		notion := &statusNotionFake{err: errors.New("notion down")}
		opts := allJobsAndSources()
		opts.RuntimeRoot = &root
		opts.NotionClient = notion
		opts.QbitClient = &statusQBitFake{torrents: []qbittorrent.TorrentStatus{statusTorrent("h1", nil)}}
		report := statuspkg.CollectStatus(opts)
		if len(report.NotionRows) != 0 || len(report.Torrents) != 1 || len(report.Errors) != 1 ||
			!strings.Contains(report.Errors[0], "notion down") || len(report.Mismatches) != 0 || len(report.UnmatchedNotion) != 0 {
			t.Fatalf("report: %#v", report)
		}

		plain := statuspkg.CollectStatus(allJobsAndSources())
		if len(plain.Errors) != 0 || len(plain.Warnings) != 2 {
			t.Fatalf("warnings=%v errors=%v", plain.Warnings, plain.Errors)
		}
		dict := plain.ToDict()
		warningsValue, _ := dict.Get("warnings")
		if list, ok := warningsValue.([]any); !ok || len(list) != 2 {
			t.Fatalf("warnings payload: %#v", warningsValue)
		}
		excluded := statuspkg.CollectStatus(statuspkg.Options{IncludeNotion: false, IncludeQbit: true, IncludeJobs: true})
		if len(excluded.Warnings) != 1 || excluded.Warnings[0] != "qBittorrent client not supplied; torrents unavailable" {
			t.Fatalf("warnings: %v", excluded.Warnings)
		}
		excluded2 := statuspkg.CollectStatus(statuspkg.Options{IncludeNotion: false, IncludeQbit: false, IncludeJobs: true})
		if len(excluded2.Warnings) != 0 || len(excluded2.Errors) != 0 {
			t.Fatalf("warnings=%v errors=%v", excluded2.Warnings, excluded2.Errors)
		}
		n := &statusNotionFake{pages: []map[string]any{statusPage("p1", nil)}}
		q := &statusQBitFake{torrents: []qbittorrent.TorrentStatus{statusTorrent("h1", nil)}}
		report3 := statuspkg.CollectStatus(statuspkg.Options{NotionClient: n, QbitClient: q})
		if len(n.calls) != 0 || len(report3.NotionRows) != 0 || len(report3.Torrents) != 0 || len(report3.Warnings) != 0 {
			t.Fatalf("excluded sources queried: calls=%d report=%#v", len(n.calls), report3)
		}
	})
}

func mustJobID(job output.Object) string {
	value, _ := job.Get("job_id")
	s, _ := value.(string)
	return s
}
