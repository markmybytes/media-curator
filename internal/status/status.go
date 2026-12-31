// Package status ports media_curator/status.py: read-only cross-source status.
package status

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/markmybytes/media-curator/internal/job"
	"github.com/markmybytes/media-curator/internal/notion"
	"github.com/markmybytes/media-curator/internal/output"
	"github.com/markmybytes/media-curator/internal/qbittorrent"
)

// DefaultDataSourceID is the Notion data source used when none is supplied.
const DefaultDataSourceID = "428494c3-1912-81c9-bc35-000b5d0b5b22"

// NotionClient is the minimal Notion query surface used by status.
type NotionClient interface {
	QueryDataSource(dataSourceID string, opts notion.QueryOptions) (map[string]any, error)
}

// QBitClient is the minimal qBittorrent surface used by status.
type QBitClient interface {
	Torrents(hashes []string) ([]qbittorrent.TorrentStatus, error)
}

// Report is the aggregated read-only status across every source.
type Report struct {
	NotionRows        []output.Object
	Torrents          []output.Object
	Jobs              []output.Object
	Mismatches        []output.Object
	Warnings          []string
	Errors            []string
	UnmatchedNotion   []output.Object
	UnmatchedTorrents []output.Object
}

func objectList(items []output.Object) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func stringList(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

// ToDict returns the ordered JSON view of the report.
func (r *Report) ToDict() output.Object {
	return output.Obj(
		"notion_rows", objectList(r.NotionRows),
		"torrents", objectList(r.Torrents),
		"jobs", objectList(r.Jobs),
		"mismatches", objectList(r.Mismatches),
		"warnings", stringList(r.Warnings),
		"errors", stringList(r.Errors),
		"unmatched_notion", objectList(r.UnmatchedNotion),
		"unmatched_torrents", objectList(r.UnmatchedTorrents),
	)
}

// Options select sources and filters for one collect_status call.
type Options struct {
	RuntimeRoot   *string
	JobPath       *string
	Stage         *string
	NotionStatus  *string
	QbitState     *string
	NotionClient  NotionClient
	QbitClient    QBitClient
	DataSourceID  string
	IncludeNotion bool
	IncludeQbit   bool
	IncludeJobs   bool
}

func valueString(obj output.Object, key string) (string, any, bool) {
	v, ok := obj.Get(key)
	s, isStr := v.(string)
	return s, v, ok && isStr
}

func truthy(value any) bool {
	switch t := value.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != ""
	case int64:
		return t != 0
	case float64:
		return t != 0
	case []any:
		return len(t) > 0
	default:
		return true
	}
}

func loadJobs(opts Options, warnings, errors *[]string) []output.Object {
	loaded := make([]output.Object, 0)
	if opts.JobPath != nil {
		state, err := job.Load(*opts.JobPath)
		if err != nil {
			*errors = append(*errors, fmt.Sprintf("Failed to load job %s: %s", *opts.JobPath, err))
			return loaded
		}
		return append(loaded, state)
	}
	if opts.RuntimeRoot == nil {
		return loaded
	}
	jobsDir := job.JobsDir(*opts.RuntimeRoot)
	info, statErr := os.Stat(jobsDir)
	if statErr != nil || !info.IsDir() {
		*errors = append(*errors, fmt.Sprintf("Jobs directory missing or unreadable: %s", jobsDir))
		return loaded
	}
	entries, readErr := os.ReadDir(jobsDir)
	if readErr != nil {
		*errors = append(*errors, fmt.Sprintf("Jobs directory unreadable: %s: %s", jobsDir, readErr))
		return loaded
	}
	names := make([]string, 0)
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		path := filepath.Join(jobsDir, name)
		state, err := job.Load(path)
		if err != nil {
			*warnings = append(*warnings, fmt.Sprintf("Skipped corrupt job %s: %s", path, err))
			continue
		}
		loaded = append(loaded, state)
	}
	return loaded
}

func fetchNotionRows(client NotionClient, dataSourceID string, errors *[]string) ([]output.Object, bool) {
	rows := make([]output.Object, 0)
	var cursor *string
	for {
		response, err := client.QueryDataSource(dataSourceID, notion.QueryOptions{
			Filter:        nil,
			StartCursor:   cursor,
			PropertyNames: notion.ReadProperties,
		})
		if err != nil {
			*errors = append(*errors, fmt.Sprintf("Notion query failed: %s", err))
			return nil, false
		}
		if results, ok := response["results"].([]any); ok {
			for _, item := range results {
				page, isMap := item.(map[string]any)
				if !isMap {
					if obj, isObj := item.(output.Object); isObj {
						page = obj.ToMap()
						isMap = true
					}
				}
				if isMap {
					rows = append(rows, notion.NormalizePage(page))
				}
			}
		}
		if !truthy(response["has_more"]) {
			break
		}
		next, isStr := response["next_cursor"].(string)
		if !isStr {
			break
		}
		cursor = &next
	}
	return rows, true
}

func torrentObject(t qbittorrent.TorrentStatus) output.Object {
	return output.Obj(
		"hash", t.Hash,
		"name", t.Name,
		"state", t.State,
		"progress", t.Progress,
		"completion_on", t.CompletionOn,
		"content_path", t.ContentPath,
		"size", t.Size,
		"complete", t.IsComplete(),
	)
}

func fetchTorrents(client QBitClient, errors *[]string) ([]output.Object, bool) {
	statuses, err := client.Torrents(nil)
	if err != nil {
		*errors = append(*errors, fmt.Sprintf("qBittorrent query failed: %s", err))
		return nil, false
	}
	torrents := make([]output.Object, 0, len(statuses))
	for _, status := range statuses {
		torrents = append(torrents, torrentObject(status))
	}
	return torrents, true
}

func jobMismatches(
	jobs []output.Object,
	notionByID map[string]output.Object,
	torrentByHash map[string]output.Object,
	notionOK, qbitOK bool,
) []output.Object {
	mismatches := make([]output.Object, 0)
	pageHasTorrent := map[string]bool{}
	for _, item := range jobs {
		pageID, _, hasPage := valueString(item, "notion_page_id")
		if !hasPage {
			continue
		}
		torrentHash, _, hasHash := valueString(item, "qbit_hash")
		present := false
		if hasHash {
			_, exists := torrentByHash[torrentHash]
			present = exists
		}
		pageHasTorrent[pageID] = pageHasTorrent[pageID] || present
	}
	missingQbitPages := map[string]bool{}
	for _, item := range jobs {
		jobID, _ := item.Get("job_id")
		pageID, pageAny, hasPage := valueString(item, "notion_page_id")
		torrentHash, _, hasHash := valueString(item, "qbit_hash")
		var notionRow output.Object
		var hasNotionRow bool
		if hasPage {
			notionRow, hasNotionRow = notionByID[pageID]
		}
		var torrent output.Object
		var hasTorrent bool
		if hasHash {
			torrent, hasTorrent = torrentByHash[torrentHash]
		}
		if notionOK && hasPage && !hasNotionRow {
			mismatches = append(mismatches, output.Obj(
				"kind", "missing_notion_page",
				"job_id", jobID,
				"notion_page_id", pageID,
			))
		}
		if qbitOK && hasHash && !hasTorrent {
			if !hasPage {
				mismatches = append(mismatches, output.Obj(
					"kind", "missing_qbit_torrent",
					"job_id", jobID,
					"qbit_hash", torrentHash,
				))
			} else if !pageHasTorrent[pageID] && !missingQbitPages[pageID] {
				missingQbitPages[pageID] = true
				mismatches = append(mismatches, output.Obj(
					"kind", "missing_qbit_torrent",
					"job_id", jobID,
					"qbit_hash", torrentHash,
				))
			}
		}
		if hasNotionRow && hasTorrent {
			notionStatusVal, _ := notionRow.Get("status")
			notionStatus, _ := notionStatusVal.(string)
			completeVal, _ := torrent.Get("complete")
			complete, _ := completeVal.(bool)
			if complete && notionStatus == "Downloading" {
				mismatches = append(mismatches, output.Obj(
					"kind", "qbit_complete_notion_downloading",
					"job_id", jobID,
					"notion_page_id", pageAny,
					"qbit_hash", torrentHash,
				))
			}
			if !complete && notionStatus == "Downloaded" {
				mismatches = append(mismatches, output.Obj(
					"kind", "notion_complete_qbit_incomplete",
					"job_id", jobID,
					"notion_page_id", pageAny,
					"qbit_hash", torrentHash,
				))
			}
		}
		stage, _, _ := valueString(item, "stage")
		if notionOK && hasNotionRow && stage == "done" {
			notionStatusVal, _ := notionRow.Get("status")
			if s, _ := notionStatusVal.(string); s != "Done" {
				mismatches = append(mismatches, output.Obj(
					"kind", "job_done_notion_incomplete",
					"job_id", jobID,
					"notion_page_id", pageAny,
					"notion_status", notionStatusVal,
				))
			}
		}
		if notionOK && hasNotionRow && stage != "done" {
			notionStatusVal, _ := notionRow.Get("status")
			if s, _ := notionStatusVal.(string); s == "Done" {
				mismatches = append(mismatches, output.Obj(
					"kind", "notion_complete_job_not_done",
					"job_id", jobID,
					"notion_page_id", pageAny,
					"job_stage", stage,
				))
			}
		}
	}
	return mismatches
}

// CollectStatus collects job, Notion and qBittorrent status without mutating anything.
func CollectStatus(opts Options) *Report {
	report := &Report{
		NotionRows:        make([]output.Object, 0),
		Torrents:          make([]output.Object, 0),
		Jobs:              make([]output.Object, 0),
		Mismatches:        make([]output.Object, 0),
		Warnings:          make([]string, 0),
		Errors:            make([]string, 0),
		UnmatchedNotion:   make([]output.Object, 0),
		UnmatchedTorrents: make([]output.Object, 0),
	}
	dataSourceID := opts.DataSourceID
	if dataSourceID == "" {
		dataSourceID = DefaultDataSourceID
	}
	jobsBefore := len(report.Errors)
	loadedJobs := make([]output.Object, 0)
	if opts.IncludeJobs {
		loadedJobs = loadJobs(opts, &report.Warnings, &report.Errors)
	}
	jobSourceOK := len(report.Errors) == jobsBefore
	jobs := loadedJobs
	if opts.Stage != nil {
		filtered := make([]output.Object, 0, len(jobs))
		for _, item := range jobs {
			if stage, _, _ := valueString(item, "stage"); stage == *opts.Stage {
				filtered = append(filtered, item)
			}
		}
		jobs = filtered
	}
	report.Jobs = jobs

	var notionRows []output.Object
	if opts.IncludeNotion {
		if opts.NotionClient == nil {
			report.Warnings = append(report.Warnings, "Notion client not supplied; notion_rows unavailable")
		} else {
			rows, ok := fetchNotionRows(opts.NotionClient, dataSourceID, &report.Errors)
			if ok {
				notionRows = rows
				filtered := make([]output.Object, 0, len(rows))
				for _, row := range rows {
					if opts.NotionStatus == nil {
						filtered = append(filtered, row)
						continue
					}
					statusVal, _ := row.Get("status")
					if s, isStr := statusVal.(string); isStr && s == *opts.NotionStatus {
						filtered = append(filtered, row)
					}
				}
				report.NotionRows = filtered
			}
		}
	}

	var torrents []output.Object
	if opts.IncludeQbit {
		if opts.QbitClient == nil {
			report.Warnings = append(report.Warnings, "qBittorrent client not supplied; torrents unavailable")
		} else {
			items, ok := fetchTorrents(opts.QbitClient, &report.Errors)
			if ok {
				torrents = items
				filtered := make([]output.Object, 0, len(items))
				for _, torrent := range items {
					if opts.QbitState == nil {
						filtered = append(filtered, torrent)
						continue
					}
					stateVal, _ := torrent.Get("state")
					if s, isStr := stateVal.(string); isStr && s == *opts.QbitState {
						filtered = append(filtered, torrent)
					}
				}
				report.Torrents = filtered
			}
		}
	}

	if opts.IncludeJobs && (opts.JobPath != nil || opts.RuntimeRoot != nil) && jobSourceOK &&
		len(loadedJobs) == 0 && len(report.NotionRows) > 0 {
		var rootForMessage string
		if opts.RuntimeRoot != nil {
			rootForMessage = *opts.RuntimeRoot
		} else if opts.JobPath != nil {
			rootForMessage = *opts.JobPath
		}
		report.Errors = append(report.Errors, fmt.Sprintf(
			"%d Notion rows but no job records under %s — bind or pass --runtime-root",
			len(report.NotionRows), rootForMessage))
	}

	notionByID := map[string]output.Object{}
	for _, row := range notionRows {
		if pageID, _, hasPage := valueString(row, "page_id"); hasPage {
			notionByID[pageID] = row
		}
	}
	torrentByHash := map[string]output.Object{}
	for _, torrent := range torrents {
		if hash, _, hasHash := valueString(torrent, "hash"); hasHash {
			torrentByHash[hash] = torrent
		}
	}
	notionOK := notionRows != nil
	qbitOK := torrents != nil
	report.Mismatches = jobMismatches(jobs, notionByID, torrentByHash, notionOK, qbitOK)

	if opts.IncludeJobs && (opts.JobPath != nil || opts.RuntimeRoot != nil) {
		referencedPages := map[string]bool{}
		referencedHashes := map[string]bool{}
		for _, item := range jobs {
			if pageID, _, ok := valueString(item, "notion_page_id"); ok {
				referencedPages[pageID] = true
			}
			if hash, _, ok := valueString(item, "qbit_hash"); ok {
				referencedHashes[hash] = true
			}
		}
		if notionRows != nil {
			unmatched := make([]output.Object, 0)
			for _, row := range notionRows {
				pageID, _, _ := valueString(row, "page_id")
				if !referencedPages[pageID] {
					unmatched = append(unmatched, row)
				}
			}
			report.UnmatchedNotion = unmatched
		}
		if torrents != nil {
			unmatched := make([]output.Object, 0)
			for _, torrent := range torrents {
				hash, _, _ := valueString(torrent, "hash")
				if !referencedHashes[hash] {
					unmatched = append(unmatched, torrent)
				}
			}
			report.UnmatchedTorrents = unmatched
		}
	}
	return report
}
