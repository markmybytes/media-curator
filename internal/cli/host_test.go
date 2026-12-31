package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/markmybytes/media-curator/internal/output"
	statuspkg "github.com/markmybytes/media-curator/internal/status"
)

func isoAgo(d time.Duration) string {
	return time.Now().UTC().Add(-d).Format("2006-01-01T15:04:05+00:00")
}

func otherHost(t *testing.T) (string, string) {
	t.Helper()
	current, err := os.Hostname()
	if err != nil {
		current = "host-b"
	}
	other := "host-a"
	if current == other {
		other = "host-b"
	}
	return current, other
}

func TestHostGuardRaces(t *testing.T) {
	now := time.Now().UTC()
	currentHost, otherHostName := otherHost(t)

	t.Run("stage rejects recent other host and accepts stale", func(t *testing.T) {
		base := setupCLITest(t)
		source := filepath.Join(base, "download")
		writeBytes(t, filepath.Join(source, "episode.mkv"), []byte("video"))
		staging := filepath.Join(base, "staging")
		recent := now.Add(-5 * time.Minute).Format("2006-01-02T15:04:05+00:00")
		jobPath := writeJob(t, base, "download", map[string]any{
			"staging_root": staging, "last_host": otherHostName, "last_op_ts": recent,
		})
		before, _ := os.ReadFile(jobPath)
		code, decoded, _, _ := runCLI(t, []string{
			"task", "stage", "--source-path", source, "--staging-root", staging, "--job", jobPath,
		})
		if code != 1 {
			t.Fatalf("code=%d payload=%v", code, decoded)
		}
		payload := decoded.(output.Object)
		errorText := payloadList(payload, "errors")[0].(string)
		if !strings.Contains(errorText, otherHostName) || !strings.Contains(errorText, currentHost) {
			t.Fatalf("error missing hosts: %s", errorText)
		}
		if !strings.Contains(errorText, recent) {
			t.Fatalf("error missing timestamp %s: %s", recent, errorText)
		}
		after, _ := os.ReadFile(jobPath)
		if string(before) != string(after) {
			t.Fatal("job modified on guard failure")
		}

		stale := now.Add(-31 * time.Minute).Format("2006-01-02T15:04:05+00:00")
		jobPath2 := writeJob(t, base, "download", map[string]any{
			"staging_root": staging, "last_host": otherHostName, "last_op_ts": stale,
		})
		code, _, stdout, _ := runCLI(t, []string{
			"task", "stage", "--source-path", source, "--staging-root", staging, "--job", jobPath2,
		})
		if code != 0 {
			t.Fatalf("code=%d stdout=%s", code, stdout)
		}
		state := readJSONMap(t, jobPath2)
		if state["last_host"] != currentHost {
			t.Fatalf("last_host=%v want %s", state["last_host"], currentHost)
		}
		if ts, _ := state["last_op_ts"].(string); ts == "" || !strings.Contains(ts, "T") {
			t.Fatalf("last_op_ts=%v", state["last_op_ts"])
		}
	})

	t.Run("bind existing rejects recent other host", func(t *testing.T) {
		base := setupCLITest(t)
		recent := now.Add(-2 * time.Minute).Format("2006-01-02T15:04:05+00:00")
		jobPath := writeJob(t, base, "download", map[string]any{
			"last_host": otherHostName, "last_op_ts": recent,
		})
		before, _ := os.ReadFile(jobPath)
		argv := bindArgv(base, "--job", jobPath)
		code, decoded, _, _ := runCLI(t, argv)
		if code != 1 {
			t.Fatalf("code=%d payload=%v", code, decoded)
		}
		errorText := payloadList(decoded.(output.Object), "errors")[0].(string)
		if !strings.Contains(errorText, otherHostName) || !strings.Contains(errorText, currentHost) {
			t.Fatalf("error=%s", errorText)
		}
		after, _ := os.ReadFile(jobPath)
		if string(before) != string(after) {
			t.Fatal("job modified on guard failure")
		}
	})

	t.Run("task sync rejects recent other host before collect", func(t *testing.T) {
		base := setupCLITest(t)
		t.Setenv("MC_NOTION_TOKEN", "token")
		t.Setenv("MC_NOTION_DATA_SOURCE_ID", "source-1")
		t.Setenv("MC_QBIT_URL", "http://localhost:8080")
		recent := now.Add(-3 * time.Minute).Format("2006-01-02T15:04:05+00:00")
		root := filepath.Join(base, "root")
		jobPath := writeJSONFile(t, filepath.Join(root, ".media-curator", "jobs", "job-1.json"), map[string]any{
			"job_id": "job-1", "stage": "download", "runtime_root": root,
			"staging_root": filepath.Join(root, "staging"), "library_root": filepath.Join(root, "library"),
			"notion_page_id": "page-1", "qbit_hash": "abc123",
			"last_host": otherHostName, "last_op_ts": recent,
		})
		swapValue(t, &collectStatusFunc, func(opts statuspkg.Options) *statuspkg.Report {
			t.Fatal("collect requested")
			return nil
		})
		code, decoded, _, _ := runCLI(t, []string{"task", "sync", "--runtime-root", root, "--dry-run"})
		if code != 1 {
			t.Fatalf("code=%d payload=%v", code, decoded)
		}
		errorText := payloadList(decoded.(output.Object), "errors")[0].(string)
		if !strings.Contains(errorText, otherHostName) || !strings.Contains(errorText, currentHost) || !strings.Contains(errorText, recent) {
			t.Fatalf("error=%s", errorText)
		}
		if !fileExists(jobPath) {
			t.Fatal("job file vanished")
		}
	})
}
