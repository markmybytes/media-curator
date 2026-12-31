// Package workspace ports media_curator config, init, preflight and CONTEXT.md logic.
package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/markmybytes/media-curator/internal/output"
)

// Config is the ordered config.json object; unknown keys are preserved.
type Config = output.Object

var drivePath = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

var (
	configPathKeys              = []string{"runtime_root", "qbit_mount"}
	configTrailingSeparatorKeys = []string{"qbit_root"}
	errHomeDirectoryUnavailable = errors.New("home directory could not be resolved")
)

// ConfigPath returns the per-host config location:
// ~/.config/media-curator/config.json on all platforms.
var ConfigPath = defaultConfigPath

// NormalizePath normalizes path text: forward slashes, forward-slash UNC and
// no trailing separator. Backslash UNC and the mangled single-backslash form
// become //host/share. POSIX paths pass through unchanged.
func NormalizePath(value string) string {
	text := value
	if text == "" {
		return text
	}
	if strings.HasPrefix(text, `\\`) || strings.HasPrefix(text, "//") {
		body := strings.TrimRight(strings.TrimLeft(text, `\/`), "/")
		body = strings.ReplaceAll(body, `\`, "/")
		body = strings.TrimRight(body, "/")
		if body != "" {
			return "//" + body
		}
		return text
	}
	if strings.HasPrefix(text, `\`) && (strings.Contains(text[1:], `\`) || strings.Contains(text[1:], "/")) {
		body := strings.ReplaceAll(text, `\`, "/")
		body = strings.TrimRight(strings.TrimLeft(body, "/"), "/")
		if body != "" {
			return "//" + body
		}
		return text
	}
	if drivePath.MatchString(text) {
		normalized := strings.TrimRight(strings.ReplaceAll(text, `\`, "/"), "/")
		if len(normalized) > 2 {
			return normalized
		}
		return normalized + "/"
	}
	if strings.Contains(text, `\`) {
		text = strings.ReplaceAll(text, `\`, "/")
	}
	if strings.TrimRight(text, "/") == "" {
		return "/"
	}
	return strings.TrimRight(text, "/")
}

// StripTrailingSeparators strips trailing path separators without changing the
// path style.
func StripTrailingSeparators(value string) string {
	stripped := strings.TrimRight(value, `/\`)
	if stripped != "" {
		return stripped
	}
	if value != "" {
		return value[:1]
	}
	return stripped
}

// ConfigPath returns the per-host config location:
// ~/.config/media-curator/config.json on all platforms.
func defaultConfigPath() (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", false
	}
	return filepath.Join(home, ".config", "media-curator", "config.json"), true
}

// ReadConfig returns (config, error); a missing file yields an empty config.
// Path values are normalized: runtime_root and qbit_mount through NormalizePath,
// qbit_root through StripTrailingSeparators.
var ReadConfig = readConfig

func readConfig() (Config, error) {
	path, ok := ConfigPath()
	if !ok {
		return Config{}, errHomeDirectoryUnavailable
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Config{}, nil
		}
		return Config{}, fmt.Errorf("cannot read %s: %v", path, err)
	}
	value, err := output.Decode(data)
	if err != nil {
		return Config{}, fmt.Errorf("cannot parse %s: %v", path, err)
	}
	obj, ok := value.(output.Object)
	if !ok {
		return Config{}, fmt.Errorf("cannot parse %s: not a JSON object", path)
	}
	for _, key := range configPathKeys {
		v, ok := obj.Get(key)
		if !ok {
			continue
		}
		if s, ok := v.(string); ok && s != "" {
			obj.Set(key, NormalizePath(s))
		}
	}
	for _, key := range configTrailingSeparatorKeys {
		v, ok := obj.Get(key)
		if !ok {
			continue
		}
		if s, ok := v.(string); ok && s != "" {
			obj.Set(key, StripTrailingSeparators(s))
		}
	}
	return obj, nil
}

// LoadConfig reads config.json; missing or invalid files read as an empty config.
var LoadConfig = loadConfig

func loadConfig() Config {
	cfg, _ := ReadConfig()
	return cfg
}

// WriteConfig seeds/writes config.json like Python's init writer: UTF-8 JSON,
// ensure_ascii=False, indent=2 and a trailing newline.
var WriteConfig = writeConfig

func writeConfig(path string, cfg Config) error {
	data, err := output.Marshal(cfg)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o666)
}

// RuntimeRootFrom resolves the runtime root from the --runtime-root flag or
// config.json. It returns (root, source) where an empty root means unset.
var RuntimeRootFrom = runtimeRootFrom

func runtimeRootFrom(flag *string) (string, string) {
	if flag != nil {
		return NormalizePath(*flag), "flag"
	}
	v, ok := LoadConfig().Get("runtime_root")
	if !ok {
		return "", ""
	}
	if s, ok := v.(string); ok && s != "" {
		return NormalizePath(s), "config"
	}
	return "", ""
}
