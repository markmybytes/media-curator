// Package init ports media_curator/init.py: workspace setup and environment checks.
package init

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/markmybytes/media-curator/internal/config"
	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/inspect"
	"github.com/markmybytes/media-curator/internal/notion"
	"github.com/markmybytes/media-curator/internal/output"
	"github.com/markmybytes/media-curator/internal/qbittorrent"
	"github.com/markmybytes/media-curator/internal/templates"
)

// RequiredEnv is the list of required secret names.
var RequiredEnv = []string{"MC_NOTION_TOKEN", "MC_NOTION_DATA_SOURCE_ID", "MC_QBIT_URL"}

// ConfigPath resolves the per-host config.json location; a test hook for the
// config package's unexported override.
var ConfigPath = config.ConfigPath

// ReadConfig and WriteConfig are test hooks for the config package.
var (
	ReadConfig  = config.ReadConfig
	WriteConfig = config.WriteConfig
)

// NotionPingClient is the minimal Notion client used by the live ping.
type NotionPingClient interface {
	QueryDataSource(dataSourceID string, opts notion.QueryOptions) (map[string]any, error)
}

// QBitPingClient is the minimal qBittorrent client used by the live ping.
type QBitPingClient interface {
	Torrents(hashes []string) ([]qbittorrent.TorrentStatus, error)
}

// Options mirror the keyword arguments of run_init.
type Options struct {
	Live            bool
	NotionClient    NotionPingClient
	QBitClient      QBitPingClient
	QbitMount       *string
	QbitRoot        *string
	SkipFFmpegCheck bool
}

// Layout is the reported directory layout.
type Layout struct {
	JobFiles       string   `json:"job_files"`
	StagingPattern string   `json:"staging_pattern"`
	TopLevelDirs   []string `json:"top_level_dirs"`
}

// InitReport is the result of one init run.
type InitReport struct {
	RuntimeRoot string
	Layout      Layout
	Checks      []output.Object
	Errors      []string
}

// ToDict returns the ordered JSON view of the report.
func (r InitReport) ToDict() output.Object {
	checks := make([]any, 0, len(r.Checks))
	for _, check := range r.Checks {
		checks = append(checks, check)
	}
	errs := make([]any, 0, len(r.Errors))
	for _, err := range r.Errors {
		errs = append(errs, err)
	}
	return output.Obj(
		"runtime_root", r.RuntimeRoot,
		"layout", r.Layout,
		"checks", checks,
		"errors", errs,
	)
}

func check(name string, ok bool, detail string) output.Object {
	return output.Obj("name", name, "ok", ok, "detail", detail)
}

func ensureDir(name, directory string, checks *[]output.Object, errors *[]string) {
	existed := fileops.IsDir(directory)
	if err := os.MkdirAll(directory, 0o777); err != nil {
		*checks = append(*checks, check(name, false, fmt.Sprintf("cannot create %s: %s", directory, err)))
		*errors = append(*errors, fmt.Sprintf("Failed to create %s directory %s: %s", name, directory, err))
		return
	}
	prefix := "created"
	if existed {
		prefix = "already present"
	}
	*checks = append(*checks, check(name, true, prefix+" "+directory))
}

func ping(label, name string, fn func() (string, error), checks *[]output.Object, errors *[]string) {
	detail, err := fn()
	if err != nil {
		*checks = append(*checks, check(name, false, err.Error()))
		*errors = append(*errors, fmt.Sprintf("%s failed: %s", label, err))
		return
	}
	if detail == "" {
		detail = "ok"
	}
	*checks = append(*checks, check(name, true, detail))
}

func ensureContextFile(target string, checks *[]output.Object, errors *[]string) {
	if _, err := os.Stat(target); err == nil {
		*checks = append(*checks, check("context_file", true, "already present "+target))
		return
	}
	if err := os.WriteFile(target, []byte(templates.ContextTemplate()), 0o666); err != nil {
		*checks = append(*checks, check("context_file", false, fmt.Sprintf("cannot create %s: %s", target, err)))
		*errors = append(*errors, fmt.Sprintf("Failed to create context file %s: %s", target, err))
		return
	}
	*checks = append(*checks, check("context_file", true,
		fmt.Sprintf("created %s (template; remove STATUS: template before first use)", target)))
}

// ParseEnvAssignment parses one dotenv assignment line into a key/value pair.
func ParseEnvAssignment(line string) (string, string, bool) {
	stripped := strings.TrimSpace(line)
	if stripped == "" || strings.HasPrefix(stripped, "#") {
		return "", "", false
	}
	if strings.HasPrefix(stripped, "export ") {
		stripped = strings.TrimSpace(stripped[len("export "):])
	}
	key, value, found := strings.Cut(stripped, "=")
	if !found {
		return "", "", false
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", "", false
	}
	value = strings.TrimSpace(value)
	if len(value) >= 2 && value[0] == value[len(value)-1] && (value[0] == '\'' || value[0] == '"') {
		value = value[1 : len(value)-1]
	}
	return key, value, true
}

// EnvFileValue returns the first value assigned to name in dotenv text.
func EnvFileValue(text, name string) (string, bool) {
	for _, line := range SplitLines(text) {
		key, value, ok := ParseEnvAssignment(line)
		if ok && key == name {
			return value, true
		}
	}
	return "", false
}

// SplitLines mirrors Python str.splitlines for \r\n and \n.
func SplitLines(text string) []string {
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

func seedConfig(resolvedRoot string, qbitMount, qbitRoot *string, checks *[]output.Object, errors *[]string) {
	path, ok := ConfigPath()
	if !ok {
		detail := "home directory could not be resolved; not seeded"
		*checks = append(*checks,
			check("runtime_root", false, detail),
			check("qbit_mount", false, detail),
			check("qbit_root", false, detail),
		)
		return
	}
	data, readErr := ReadConfig()
	if readErr != nil {
		detail := readErr.Error()
		*checks = append(*checks,
			check("runtime_root", false, detail),
			check("qbit_mount", false, detail),
			check("qbit_root", false, detail),
		)
		return
	}
	if data == nil {
		data = output.Object{}
	}
	expectedRoot := config.NormalizePath(resolvedRoot)
	var expectedMount string
	if qbitMount != nil {
		expectedMount = config.NormalizePath(fileops.Resolve(ExpandUser(*qbitMount)))
	}
	var expectedQbitRoot string
	if qbitRoot != nil {
		expectedQbitRoot = config.StripTrailingSeparators(*qbitRoot)
	}

	rootAction := "already"
	var rootValue string
	if raw, exists := data.Get("runtime_root"); !exists {
		data.Set("runtime_root", expectedRoot)
		rootAction = "created"
	} else if s, isStr := raw.(string); !isStr || s == "" {
		data.Set("runtime_root", expectedRoot)
		rootAction = "created"
	} else {
		rootValue = s
		if s != expectedRoot {
			rootAction = "differs"
		}
	}

	mountAction := "already"
	var mountValue string
	if raw, exists := data.Get("qbit_mount"); !exists {
		if qbitMount != nil {
			data.Set("qbit_mount", expectedMount)
			mountAction = "created"
		} else {
			mountAction = "missing"
		}
	} else if s, isStr := raw.(string); !isStr || s == "" {
		if qbitMount != nil {
			data.Set("qbit_mount", expectedMount)
			mountAction = "created"
		} else {
			mountAction = "missing"
		}
	} else {
		mountValue = s
		if qbitMount != nil && s != expectedMount {
			mountAction = "differs"
		}
	}

	qbitRootAction := "already"
	var qbitRootValue string
	if raw, exists := data.Get("qbit_root"); !exists {
		if qbitRoot != nil {
			data.Set("qbit_root", expectedQbitRoot)
			qbitRootAction = "created"
		} else {
			qbitRootAction = "missing"
		}
	} else if s, isStr := raw.(string); !isStr || s == "" {
		if qbitRoot != nil {
			data.Set("qbit_root", expectedQbitRoot)
			qbitRootAction = "created"
		} else {
			qbitRootAction = "missing"
		}
	} else {
		qbitRootValue = s
		if qbitRoot != nil && s != expectedQbitRoot {
			qbitRootAction = "differs"
		}
	}

	if rootAction == "created" || mountAction == "created" || qbitRootAction == "created" {
		if err := WriteConfig(path, data); err != nil {
			detail := fmt.Sprintf("cannot create %s: %s", path, err)
			*checks = append(*checks,
				check("runtime_root", false, detail),
				check("qbit_mount", false, detail),
				check("qbit_root", false, detail),
			)
			*errors = append(*errors, fmt.Sprintf("Failed to create config file %s: %s", path, err))
			return
		}
	}

	switch rootAction {
	case "created":
		*checks = append(*checks, check("runtime_root", true, "created "+path))
	case "differs":
		*checks = append(*checks, check("runtime_root", false, "differs: "+rootValue))
	default:
		*checks = append(*checks, check("runtime_root", true, "already present "+path))
	}
	switch mountAction {
	case "created":
		*checks = append(*checks, check("qbit_mount", true, "created "+path))
	case "differs":
		*checks = append(*checks, check("qbit_mount", false, "differs: "+mountValue))
	case "missing":
		*checks = append(*checks, check("qbit_mount", false, "qbit_mount missing"))
	default:
		*checks = append(*checks, check("qbit_mount", true, "already present "+path))
	}
	switch qbitRootAction {
	case "created":
		*checks = append(*checks, check("qbit_root", true, "created "+path))
	case "differs":
		*checks = append(*checks, check("qbit_root", false, "differs: "+qbitRootValue))
	case "missing":
		*checks = append(*checks, check("qbit_root", false, "qbit_root missing"))
	default:
		*checks = append(*checks, check("qbit_root", true, "already present "+path))
	}
}

func seedShareEnv(resolvedRoot string, checks *[]output.Object, errors *[]string) {
	shareEnv := filepath.Join(resolvedRoot, ".media-curator", ".env")
	if _, err := os.Stat(shareEnv); err == nil {
		data, readErr := os.ReadFile(shareEnv)
		if readErr != nil {
			*checks = append(*checks, check("env_share", false, fmt.Sprintf("cannot read %s: %s", shareEnv, readErr)))
			return
		}
		*checks = append(*checks, check("env_share", true, "already present "+shareEnv))
		if _, found := EnvFileValue(string(data), "MC_RUNTIME_ROOT"); found {
			*checks = append(*checks, check("env_runtime_root_in_share", false,
				"runtime_root belongs in config.json, not the share env"))
		}
		return
	}
	if err := os.MkdirAll(filepath.Dir(shareEnv), 0o777); err != nil {
		*checks = append(*checks, check("env_share", false, fmt.Sprintf("cannot create %s: %s", shareEnv, err)))
		*errors = append(*errors, fmt.Sprintf("Failed to create share env file %s: %s", shareEnv, err))
		return
	}
	if err := os.WriteFile(shareEnv, []byte(templates.EnvSample()), 0o666); err != nil {
		*checks = append(*checks, check("env_share", false, fmt.Sprintf("cannot create %s: %s", shareEnv, err)))
		*errors = append(*errors, fmt.Sprintf("Failed to create share env file %s: %s", shareEnv, err))
		return
	}
	*checks = append(*checks, check("env_share", true, "created "+shareEnv))
}

// TopLevelDirs returns sorted names of non-hidden directories under root.
func TopLevelDirs(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return []string{}
	}
	out := make([]string, 0)
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		isDir := entry.IsDir()
		if !isDir && entry.Type()&os.ModeSymlink != 0 {
			if info, statErr := os.Stat(filepath.Join(root, name)); statErr == nil && info.IsDir() {
				isDir = true
			}
		}
		if isDir {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// IsDirExpanded reports whether value (with ~ expanded) is a directory.
func IsDirExpanded(value string) bool {
	return fileops.IsDir(ExpandUser(value))
}

// ExpandUser expands a leading ~ to the home directory.
func ExpandUser(value string) string {
	if value == "~" || strings.HasPrefix(value, "~/") || strings.HasPrefix(value, `~\`) {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, value[1:])
		}
	}
	return value
}

// RunInit validates the workspace and creates its .media-curator directories.
func RunInit(runtimeRoot string, opts Options) InitReport {
	expanded := ExpandUser(runtimeRoot)
	resolved := fileops.Resolve(expanded)
	resolvedRoot := config.NormalizePath(resolved)
	jobsDir := filepath.Join(resolved, ".media-curator", "jobs")
	stagingDir := filepath.Join(resolved, ".media-curator", "staging")
	contextFile := filepath.Join(resolved, ".media-curator", "CONTEXT.md")
	checks := make([]output.Object, 0)
	errors := make([]string, 0)

	rootOK := fileops.IsDir(resolved)
	if !rootOK {
		checks = append(checks, check("runtime_root", false, "not a directory"))
		errors = append(errors, fmt.Sprintf("runtime_root does not exist or is not a directory: %s", runtimeRoot))
	} else {
		ensureDir("jobs_dir", jobsDir, &checks, &errors)
		ensureDir("staging_dir", stagingDir, &checks, &errors)
		ensureContextFile(contextFile, &checks, &errors)
		seedConfig(resolved, opts.QbitMount, opts.QbitRoot, &checks, &errors)
		seedShareEnv(resolved, &checks, &errors)
	}

	topLevel := []string{}
	if rootOK {
		topLevel = TopLevelDirs(resolved)
	}
	layout := Layout{
		JobFiles:       config.NormalizePath(jobsDir),
		StagingPattern: config.NormalizePath(stagingDir) + "/<job_id>/",
		TopLevelDirs:   topLevel,
	}

	missingEnv := make([]string, 0)
	for _, name := range RequiredEnv {
		if os.Getenv(name) == "" {
			missingEnv = append(missingEnv, name)
		}
	}
	for _, name := range RequiredEnv {
		present := true
		for _, missing := range missingEnv {
			if missing == name {
				present = false
				break
			}
		}
		detail := "missing"
		if present {
			detail = "present"
		}
		checks = append(checks, check("env:"+name, present, detail))
	}
	for _, name := range missingEnv {
		errors = append(errors, "Missing required environment variable: "+name)
	}

	if opts.Live {
		dataSourceID := os.Getenv("MC_NOTION_DATA_SOURCE_ID")
		if opts.NotionClient != nil {
			client := opts.NotionClient
			ping("Notion ping", "notion_ping", func() (string, error) {
				if dataSourceID == "" {
					return "", fmt.Errorf("MC_NOTION_DATA_SOURCE_ID is required")
				}
				if _, err := client.QueryDataSource(dataSourceID, notion.QueryOptions{PageSize: 1}); err != nil {
					return "", err
				}
				return "data source query ok", nil
			}, &checks, &errors)
		} else if len(missingEnv) == 0 {
			checks = append(checks, check("notion_ping", false, "client not provided"))
			errors = append(errors, "Notion ping failed: client not provided")
		}

		if opts.QBitClient != nil {
			client := opts.QBitClient
			ping("qBittorrent ping", "qbit_ping", func() (string, error) {
				torrents, err := client.Torrents(nil)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("%d torrent(s) listed", len(torrents)), nil
			}, &checks, &errors)
		} else if len(missingEnv) == 0 {
			checks = append(checks, check("qbit_ping", false, "client not provided"))
			errors = append(errors, "qBittorrent ping failed: client not provided")
		}
	}

	if !opts.SkipFFmpegCheck {
		available := inspect.ProbeAvailable()
		detail := "missing (ffprobe not on PATH)"
		if available {
			detail = "available"
		}
		checks = append(checks, check("ffmpeg", available, detail))
	}

	return InitReport{
		RuntimeRoot: resolvedRoot,
		Layout:      layout,
		Checks:      checks,
		Errors:      errors,
	}
}
