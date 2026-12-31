// Package sync ports media_curator/sync.py: deterministic Notion status sync.
package sync

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/markmybytes/media-curator/internal/job"
	"github.com/markmybytes/media-curator/internal/notion"
	"github.com/markmybytes/media-curator/internal/output"
	"github.com/markmybytes/media-curator/internal/status"
)

// Today returns the local ISO date; tests may override.
var Today = func() string { return time.Now().Format("2006-01-02") }

// NotionClient is the minimal Notion surface used by sync.
type NotionClient interface {
	GetPage(pageID string) (map[string]any, error)
	UpdatePageProperties(pageID string, properties map[string]any) (map[string]any, error)
}

// Report holds transitions evaluated, planned and applied by one sync pass.
type Report struct {
	Checked    []output.Object
	Planned    []output.Object
	Applied    []output.Object
	Skipped    []output.Object
	Mismatches []output.Object
	Errors     []string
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
		"checked", objectList(r.Checked),
		"planned", objectList(r.Planned),
		"applied", objectList(r.Applied),
		"skipped", objectList(r.Skipped),
		"mismatches", objectList(r.Mismatches),
		"errors", stringList(r.Errors),
	)
}

const (
	pendingDownload   = "Todo"
	downloading       = "Downloading"
	downloaded        = "Downloaded"
	blocked           = "Blocked"
	done              = "Done"
	missingTorrentMsg = "torrent no longer in qBit"
)

var redownloadable = map[string]bool{pendingDownload: true, downloading: true, blocked: true}

var blockingStates = map[string]bool{"error": true, "missingFiles": true}

type entry struct {
	job     output.Object
	torrent *output.Object
}

func getString(item output.Object, key string) (string, bool) {
	v, ok := item.Get(key)
	if !ok {
		return "", false
	}
	s, isStr := v.(string)
	return s, isStr
}

func torrentComplete(t *output.Object) bool {
	if t == nil {
		return false
	}
	v, _ := t.Get("complete")
	b, _ := v.(bool)
	return b
}

func torrentState(t *output.Object) string {
	if t == nil {
		return ""
	}
	v, _ := t.Get("state")
	s, _ := v.(string)
	return s
}

func missingTorrent(entries []entry) bool {
	for _, e := range entries {
		stage, _ := getString(e.job, "stage")
		if e.torrent == nil && stage != "done" {
			return true
		}
	}
	return false
}

func aggregateEvidence(entries []entry) string {
	for _, e := range entries {
		if e.torrent != nil && blockingStates[torrentState(e.torrent)] {
			return "blocked"
		}
	}
	if missingTorrent(entries) {
		return "blocked"
	}
	for _, e := range entries {
		if e.torrent == nil || !torrentComplete(e.torrent) {
			return "downloading"
		}
	}
	return "downloaded"
}

func targetForPage(entries []entry, row output.Object, newEntries []entry) *string {
	currentVal, _ := row.Get("status")
	current, currentIsStr := currentVal.(string)
	evidence := aggregateEvidence(entries)
	if currentIsStr && current == done {
		if len(newEntries) == 0 {
			return nil
		}
		newEvidence := aggregateEvidence(newEntries)
		var target string
		switch newEvidence {
		case "downloaded":
			target = downloaded
		case "blocked":
			target = blocked
		default:
			target = downloading
		}
		return &target
	}
	if evidence == "downloaded" && currentIsStr && redownloadable[current] {
		t := downloaded
		return &t
	}
	allDone := true
	for _, e := range entries {
		stage, _ := getString(e.job, "stage")
		verifyStatus, _ := getString(e.job, "verify_status")
		if stage != "done" || verifyStatus != "passed" {
			allDone = false
			break
		}
	}
	if allDone && !(currentIsStr && current == done) {
		t := done
		return &t
	}
	if evidence == "blocked" {
		t := blocked
		return &t
	}
	if evidence == "downloading" {
		if currentIsStr && redownloadable[current] {
			t := downloading
			return &t
		}
		return nil
	}
	return nil
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func propertyText(page map[string]any, propertyName string) string {
	properties, ok := page["properties"].(map[string]any)
	if !ok {
		return ""
	}
	prop, ok := properties[propertyName].(map[string]any)
	if !ok {
		return ""
	}
	items, ok := prop["rich_text"].([]any)
	if !ok {
		return ""
	}
	var sb strings.Builder
	for _, item := range items {
		dict, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if text, ok := dict["plain_text"].(string); ok {
			sb.WriteString(text)
			continue
		}
		if nested, ok := dict["text"].(map[string]any); ok {
			if text, ok := nested["content"].(string); ok {
				sb.WriteString(text)
			}
		}
	}
	return sb.String()
}

func ensureTorrentName(client NotionClient, pageID string, names []string, errors *[]string) {
	if len(names) == 0 {
		return
	}
	page, err := client.GetPage(pageID)
	if err != nil {
		*errors = append(*errors, fmt.Sprintf("Notion %s read failed for page %s: %s", notion.TorrentNameProperty, pageID, err))
		return
	}
	if page == nil {
		*errors = append(*errors, fmt.Sprintf("Notion %s read failed for page %s: Notion page response is not an object", notion.TorrentNameProperty, pageID))
		return
	}
	existing := propertyText(page, notion.TorrentNameProperty)
	lines := splitLines(existing)
	present := map[string]bool{}
	for _, line := range lines {
		present[line] = true
	}
	missing := make([]string, 0)
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		if !present[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return
	}
	text := existing
	for _, name := range missing {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += name
	}
	if _, err := client.UpdatePageProperties(pageID, map[string]any{
		notion.TorrentNameProperty: notion.RichText(text),
	}); err != nil {
		*errors = append(*errors, fmt.Sprintf("Notion %s update failed for page %s: %s", notion.TorrentNameProperty, pageID, err))
	}
}

func recordReopen(jobData output.Object, torrent *output.Object, torrentHash string, errors *[]string) {
	runtimeRoot, okRoot := getString(jobData, "runtime_root")
	jobID, okID := getString(jobData, "job_id")
	if !okRoot || runtimeRoot == "" || !okID || jobID == "" {
		return
	}
	path := job.JobPath(runtimeRoot, jobID)
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return
	}
	name, okName := getString(jobData, "qbit_name")
	if !okName || name == "" {
		okName = false
		if torrent != nil {
			if s, ok := getString(*torrent, "name"); ok {
				name = s
				okName = true
			}
		}
	}
	runes := []rune(torrentHash)
	if len(runes) > 12 {
		runes = runes[:12]
	}
	detail := fmt.Sprintf("[%s] re-open: Done row received new hash %s", Today(), string(runes))
	if okName && name != "" {
		detail += " (" + name + ")"
	}
	if err := job.AppendHistory(path, "row_reopened", detail, "ok"); err != nil {
		*errors = append(*errors, fmt.Sprintf("Job history update failed for %s: %s", path, err))
	}
}

type groupKey struct {
	isString bool
	value    string
}

func sameValue(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return output.Repr(a) == output.Repr(b)
}

// SyncStatus plans, and by default applies, safe Notion status transitions.
func SyncStatus(report *status.Report, client NotionClient, dryRun bool) *Report {
	result := &Report{
		Checked:    make([]output.Object, 0),
		Planned:    make([]output.Object, 0),
		Applied:    make([]output.Object, 0),
		Skipped:    make([]output.Object, 0),
		Mismatches: append([]output.Object{}, report.Mismatches...),
		Errors:     append([]string{}, report.Errors...),
	}
	notionByID := map[string]output.Object{}
	for _, row := range report.NotionRows {
		if pageID, ok := getString(row, "page_id"); ok {
			notionByID[pageID] = row
		}
	}
	torrentByHash := map[string]output.Object{}
	for _, torrent := range report.Torrents {
		if hash, ok := getString(torrent, "hash"); ok {
			torrentByHash[hash] = torrent
		}
	}

	groups := map[groupKey][]entry{}
	order := make([]groupKey, 0)
	for _, item := range report.Jobs {
		pageKey := groupKey{}
		if pageID, ok := getString(item, "notion_page_id"); ok {
			pageKey = groupKey{isString: true, value: pageID}
		}
		var torrentPtr *output.Object
		if hash, ok := getString(item, "qbit_hash"); ok {
			if torrent, exists := torrentByHash[hash]; exists {
				t := torrent
				torrentPtr = &t
			}
		}
		if _, exists := groups[pageKey]; !exists {
			order = append(order, pageKey)
		}
		groups[pageKey] = append(groups[pageKey], entry{job: item, torrent: torrentPtr})
	}

	for _, key := range order {
		entries := groups[key]
		var row output.Object
		hasRow := false
		if key.isString {
			row, hasRow = notionByID[key.value]
		}
		var currentVal any
		currentStr := ""
		currentIsStr := false
		if hasRow {
			currentVal, _ = row.Get("status")
			currentStr, currentIsStr = currentVal.(string)
		}
		var newEntries []entry
		if hasRow && currentIsStr && currentStr == done && key.isString {
			doneHashes := map[string]bool{}
			for _, e := range entries {
				stage, _ := getString(e.job, "stage")
				if stage == "done" {
					if hash, ok := getString(e.job, "qbit_hash"); ok {
						doneHashes[hash] = true
					}
				}
			}
			if len(doneHashes) > 0 {
				list := make([]entry, 0)
				for _, e := range entries {
					stage, _ := getString(e.job, "stage")
					if stage == "done" {
						continue
					}
					if hash, ok := getString(e.job, "qbit_hash"); ok && !doneHashes[hash] {
						list = append(list, e)
					}
				}
				if len(list) > 0 {
					newEntries = list
				}
			}
		}
		var target *string
		if hasRow {
			target = targetForPage(entries, row, newEntries)
		}
		var targetVal any
		if target != nil {
			targetVal = *target
		}

		checks := make([]output.Object, 0, len(entries))
		for _, e := range entries {
			jobID, _ := e.job.Get("job_id")
			notionPageID, _ := e.job.Get("notion_page_id")
			qbitHash, _ := e.job.Get("qbit_hash")
			stage, _ := e.job.Get("stage")
			checked := output.Obj(
				"job_id", jobID,
				"notion_page_id", notionPageID,
				"qbit_hash", qbitHash,
				"stage", stage,
				"current", currentVal,
				"target", targetVal,
			)
			result.Checked = append(result.Checked, checked)
			checks = append(checks, checked)
		}

		repJob := entries[0].job
		if hasRow && currentIsStr && currentStr == done && len(newEntries) > 0 {
			repJob = newEntries[0].job
		}
		checked := checks[0]
		repJobID, _ := repJob.Get("job_id")
		for _, item := range checks {
			itemJobID, _ := item.Get("job_id")
			if sameValue(itemJobID, repJobID) {
				checked = item
				break
			}
		}

		if !hasRow || !key.isString {
			skipped := checked.Clone()
			skipped.Set("reason", "unmatched_notion")
			result.Skipped = append(result.Skipped, skipped)
			continue
		}

		transitioned := false
		if target != nil && !(currentIsStr && *target == currentStr) {
			write := output.Obj(
				"job_id", repJobID,
				"notion_page_id", key.value,
				"from", currentVal,
				"to", *target,
			)
			evidence := entries
			if currentIsStr && currentStr == done && newEntries != nil {
				evidence = newEntries
			}
			if *target == blocked && missingTorrent(evidence) {
				write.Set("reason", missingTorrentMsg)
			}
			result.Planned = append(result.Planned, write)
			if !dryRun {
				if _, err := client.UpdatePageProperties(key.value, map[string]any{
					"Status": notion.Select(*target),
				}); err != nil {
					result.Errors = append(result.Errors, fmt.Sprintf("Notion update failed for page %s: %s", key.value, err))
					continue
				}
				result.Applied = append(result.Applied, write)
				transitioned = true
			}
		} else {
			reason := "no_transition"
			if currentIsStr && currentStr == done {
				reason = "terminal"
			}
			skipped := checked.Clone()
			skipped.Set("reason", reason)
			result.Skipped = append(result.Skipped, skipped)
		}

		if dryRun {
			continue
		}

		names := make([]string, 0)
		for _, e := range entries {
			if name, ok := getString(e.job, "qbit_name"); ok && name != "" {
				names = append(names, name)
			}
		}
		ensureTorrentName(client, key.value, names, &result.Errors)

		if transitioned && currentIsStr && currentStr == done && len(newEntries) > 0 {
			for _, e := range newEntries {
				if hash, ok := getString(e.job, "qbit_hash"); ok {
					recordReopen(e.job, e.torrent, hash, &result.Errors)
				}
			}
		}
	}
	return result
}
