// Package preflight ports media_curator/preflight.py: read-only host setup state.
package preflight

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/markmybytes/media-curator/internal/config"
	initpkg "github.com/markmybytes/media-curator/internal/init"
	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/notion"
	"github.com/markmybytes/media-curator/internal/output"
	"github.com/markmybytes/media-curator/internal/qbittorrent"
)

const (
	noRuntimeRootMessage = "runtime_root is not set in config.json on this host. Ask the user: set up a new runtime " +
		"data root, or use an existing one. Recommended default: place .media-curator/ under the " +
		"library root (the media share root), e.g. <library root>/.media-curator/. Then ask " +
		"for the share root path as this host mounts it. Then run: " +
		"init --runtime-root <path>. Never guess the path. Point the user at the share env file " +
		"and line; the user types each secret there."
	runtimeRootMissingMessage = "runtime_root=%s (from %s) is not an existing directory on this host. " +
		"Ask the user to confirm this host's mount path. Do not run init or any task until " +
		"it exists."
	needsInitMessage = "%s has no .media-curator/ directory. Ask the user: create a new runtime data root at " +
		"this path, or use another path. Recommended default: place .media-curator/ under the " +
		"library root (the media share root), e.g. <library root>/.media-curator/. Create only " +
		"after the user confirms: run init --runtime-root %s."
	needsContextMessage = "CONTEXT.md at %s is missing or still has the STATUS: template line. " +
		"Ask the user about any names to add under Ignored and any notes to add under Notes; " +
		"remove the STATUS: template line only after the user approves. " +
		"Missing file: run init --runtime-root %s first. Start no task before this is done."
	readyMessage             = "Host is ready. Report the observed state and suggest one next step. Write nothing before the user approves."
	setupIncompleteSuffix    = " Setup incomplete. Ask the user for: %s before any task."
	notionTokenEnv           = "MC_NOTION_TOKEN"
	notionDataSourceEnv      = "MC_NOTION_DATA_SOURCE_ID"
	qbitURLEnv               = "MC_QBIT_URL"
)

var requiredSecrets = []string{notionTokenEnv, notionDataSourceEnv, qbitURLEnv}

// Secret resolves a secret name from the real environment or share env.
type Secret func(name string) *string

// NotionPingClient is the minimal Notion client used by a live ping.
type NotionPingClient interface {
	QueryDataSource(dataSourceID string, opts notion.QueryOptions) (map[string]any, error)
}

// QBitPingClient is the minimal qBittorrent client used by a live ping.
type QBitPingClient interface {
	Torrents(hashes []string) ([]qbittorrent.TorrentStatus, error)
}

// LookPath is a test hook for shutil.which.
var LookPath = exec.LookPath

// LoadConfig and RuntimeRootFrom are test hooks for the config package.
var (
	LoadConfig      = config.LoadConfig
	RuntimeRootFrom = config.RuntimeRootFrom
)

// NewNotionClient is a test hook for NotionClient construction during pings.
var NewNotionClient = func(cfg notion.NotionConfig) NotionPingClient {
	return notion.NewNotionClient(cfg)
}

// NewQBitClient is a test hook for QBitClient construction during pings.
var NewQBitClient = func(cfg qbittorrent.QBitConfig) (QBitPingClient, error) {
	return qbittorrent.NewQBitClient(cfg)
}

func withSetupBlock(message string, missing []string) string {
	if len(missing) == 0 {
		return message
	}
	return message + fmt.Sprintf(setupIncompleteSuffix, strings.Join(missing, ", "))
}

func readShareEnv(runtimeRoot string) (*string, bool) {
	if runtimeRoot == "" {
		return nil, false
	}
	path := filepath.Join(runtimeRoot, ".media-curator", ".env")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			empty := ""
			return &empty, false
		}
		return nil, true
	}
	text := string(data)
	return &text, false
}

func resolveEnvSource(name string, shareText *string) *string {
	if os.Getenv(name) != "" {
		source := "environment"
		return &source
	}
	if shareText != nil && *shareText != "" {
		if value, ok := initpkg.EnvFileValue(*shareText, name); ok && value != "" {
			source := "share env"
			return &source
		}
	}
	return nil
}

func secretResolver(shareText *string) Secret {
	return func(name string) *string {
		if value := os.Getenv(name); value != "" {
			return &value
		}
		if shareText != nil && *shareText != "" {
			if value, ok := initpkg.EnvFileValue(*shareText, name); ok && value != "" {
				return &value
			}
		}
		return nil
	}
}

func contextReady(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, line := range initpkg.SplitLines(string(data)) {
		if strings.Contains(line, "STATUS: template") {
			return false
		}
	}
	return true
}

func ffmpegCapability() output.Object {
	missing := make([]string, 0)
	for _, name := range []string{"ffprobe", "ffmpeg"} {
		if _, err := LookPath(name); err != nil {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return output.Obj("ok", true)
	}
	return output.Obj("ok", false, "detail", "missing: "+strings.Join(missing, ", "))
}

func notionPing(secret Secret) (string, error) {
	token := secret(notionTokenEnv)
	if token == nil || *token == "" {
		return "", errors.New("MC_NOTION_TOKEN is required")
	}
	dataSourceID := secret(notionDataSourceEnv)
	if dataSourceID == nil || *dataSourceID == "" {
		return "", errors.New("MC_NOTION_DATA_SOURCE_ID is required")
	}
	client := NewNotionClient(notion.NotionConfig{Token: *token})
	if _, err := client.QueryDataSource(*dataSourceID, notion.QueryOptions{PageSize: 1}); err != nil {
		return "", err
	}
	return "data source query ok", nil
}

func qbitPing(secret Secret) (string, error) {
	baseURL := secret(qbitURLEnv)
	if baseURL == nil || *baseURL == "" {
		return "", errors.New("MC_QBIT_URL is required")
	}
	get := func(name string) string {
		if value := secret(name); value != nil {
			return *value
		}
		return ""
	}
	appAuth := get("MC_QBIT_AUTH")
	if appAuth == "" {
		appAuth = "auto"
	}
	qbitConfig := qbittorrent.QBitConfig{
		BaseURL:       *baseURL,
		AppAuth:       appAuth,
		APIKey:        get("MC_QBIT_API_KEY"),
		Username:      get("MC_QBIT_USER"),
		Password:      get("MC_QBIT_PASSWORD"),
		ProxyUser:     get("MC_QBIT_PROXY_USER"),
		ProxyPassword: get("MC_QBIT_PROXY_PASSWORD"),
	}
	client, err := NewQBitClient(qbitConfig)
	if err != nil {
		return "", err
	}
	torrents, err := client.Torrents(nil)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d torrent(s) listed", len(torrents)), nil
}

func capability(ping func(Secret) (string, error), secret Secret) output.Object {
	if _, err := ping(secret); err != nil {
		return output.Obj("ok", false, "detail", err.Error())
	}
	return output.Obj("ok", true)
}

func capabilities(live bool, shareText *string) output.Object {
	caps := output.Obj("ffmpeg", ffmpegCapability())
	if live {
		secret := secretResolver(shareText)
		caps.Set("notion", capability(notionPing, secret))
		caps.Set("qbittorrent", capability(qbitPing, secret))
	}
	return caps
}

func configMissing(shareText *string, shareUnreadable bool) []string {
	missing := make([]string, 0)
	for _, name := range requiredSecrets {
		if resolveEnvSource(name, shareText) == nil {
			item := name + " (real env or share env)"
			if shareUnreadable {
				item += ": share env unreadable"
			}
			missing = append(missing, item)
		}
	}
	loaded := LoadConfig()
	if mountValue, ok := loaded.Get("qbit_mount"); !ok {
		missing = append(missing, "qbit_mount (config.json)")
	} else if mount, isStr := mountValue.(string); !isStr || mount == "" {
		missing = append(missing, "qbit_mount (config.json)")
	} else if !initpkg.IsDirExpanded(mount) {
		missing = append(missing, fmt.Sprintf("qbit_mount (config.json): not a directory: %s", mount))
	}
	if qbitRootValue, ok := loaded.Get("qbit_root"); !ok {
		missing = append(missing, "qbit_root (config.json)")
	} else if qbitRoot, isStr := qbitRootValue.(string); !isStr || qbitRoot == "" {
		missing = append(missing, "qbit_root (config.json)")
	}
	return missing
}

func configObject(missing []string) output.Object {
	items := make([]any, 0, len(missing))
	for _, item := range missing {
		items = append(items, item)
	}
	return output.Obj("ok", len(missing) == 0, "missing", items)
}

func stringItems(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func contextObject(path string, filled bool) output.Object {
	return output.Obj("path", path, "filled", filled)
}

// Options configure one preflight run.
type Options struct {
	RuntimeRootFlag *string
	Live            bool
}

// Run performs the read-only preflight and returns the ordered payload.
func Run(opts Options) output.Object {
	rawRoot, source := RuntimeRootFrom(opts.RuntimeRootFlag)
	shareText, shareUnreadable := readShareEnv(rawRoot)
	caps := capabilities(opts.Live, shareText)
	if rawRoot == "" || source == "" {
		return output.Obj(
			"state", "no_runtime_root",
			"message", noRuntimeRootMessage,
			"runtime_root", nil,
			"runtime_root_source", nil,
			"context", nil,
			"top_level_dirs", []any{},
			"config", nil,
			"capabilities", caps,
			"errors", []any{},
		)
	}
	root := rawRoot
	runtimeRoot := config.NormalizePath(rawRoot)
	contextFile := filepath.Join(root, ".media-curator", "CONTEXT.md")
	if !fileops.IsDir(root) {
		missing := configMissing(shareText, shareUnreadable)
		return output.Obj(
			"state", "runtime_root_missing",
			"message", withSetupBlock(fmt.Sprintf(runtimeRootMissingMessage, runtimeRoot, source), missing),
			"runtime_root", runtimeRoot,
			"runtime_root_source", source,
			"context", nil,
			"top_level_dirs", []any{},
			"config", configObject(missing),
			"capabilities", caps,
			"errors", []any{},
		)
	}
	if !fileops.IsDir(filepath.Join(root, ".media-curator")) {
		missing := configMissing(shareText, shareUnreadable)
		return output.Obj(
			"state", "needs_init",
			"message", withSetupBlock(fmt.Sprintf(needsInitMessage, runtimeRoot, runtimeRoot), missing),
			"runtime_root", runtimeRoot,
			"runtime_root_source", source,
			"context", contextObject(config.NormalizePath(contextFile), false),
			"top_level_dirs", []any{},
			"config", configObject(missing),
			"capabilities", caps,
			"errors", []any{},
		)
	}
	topLevel := initpkg.TopLevelDirs(root)
	if !contextReady(contextFile) {
		missing := configMissing(shareText, shareUnreadable)
		return output.Obj(
			"state", "needs_context",
			"message", withSetupBlock(fmt.Sprintf(needsContextMessage, config.NormalizePath(contextFile), runtimeRoot), missing),
			"runtime_root", runtimeRoot,
			"runtime_root_source", source,
			"context", contextObject(config.NormalizePath(contextFile), false),
			"top_level_dirs", stringItems(topLevel),
			"config", configObject(missing),
			"capabilities", caps,
			"errors", []any{},
		)
	}
	missing := configMissing(shareText, shareUnreadable)
	return output.Obj(
		"state", "ready",
		"message", withSetupBlock(readyMessage, missing),
		"runtime_root", runtimeRoot,
		"runtime_root_source", source,
		"context", contextObject(config.NormalizePath(contextFile), true),
		"top_level_dirs", stringItems(topLevel),
		"config", configObject(missing),
		"capabilities", caps,
		"errors", []any{},
	)
}
