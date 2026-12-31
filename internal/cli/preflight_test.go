package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/markmybytes/media-curator/internal/config"
	"github.com/markmybytes/media-curator/internal/notion"
	"github.com/markmybytes/media-curator/internal/output"
	preflightpkg "github.com/markmybytes/media-curator/internal/preflight"
	"github.com/markmybytes/media-curator/internal/qbittorrent"
)

func setupPreflightTest(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	isolateMediaEnvIn(t, base)
	cwd := filepath.Join(base, "cwd")
	if err := os.MkdirAll(cwd, 0o777); err != nil {
		t.Fatal(err)
	}
	oldWd, _ := os.Getwd()
	if err := os.Chdir(cwd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	swapValue(t, &preflightpkg.LookPath, func(string) (string, error) { return "", errors.New("missing") })
	configFile := filepath.Join(base, "home", "media-curator", "config.json")
	loadCfg := func() config.Config {
		raw, err := os.ReadFile(configFile)
		if err != nil {
			return config.Config{}
		}
		decoded, err := output.Decode(raw)
		if err != nil {
			return config.Config{}
		}
		cfg, ok := decoded.(output.Object)
		if !ok {
			return config.Config{}
		}
		for i := range cfg {
			if s, isStr := cfg[i].Value.(string); isStr && s != "" {
				switch cfg[i].Key {
				case "runtime_root", "qbit_mount":
					cfg[i].Value = config.NormalizePath(s)
				case "qbit_root":
					cfg[i].Value = config.StripTrailingSeparators(s)
				}
			}
		}
		return cfg
	}
	swapValue(t, &preflightpkg.LoadConfig, loadCfg)
	swapValue(t, &preflightpkg.RuntimeRootFrom, func(flag *string) (string, string) {
		if flag != nil {
			return config.NormalizePath(*flag), "flag"
		}
		cfg := loadCfg()
		if value, ok := cfg.Get("runtime_root"); ok {
			if s, isStr := value.(string); isStr && s != "" {
				return config.NormalizePath(s), "config"
			}
		}
		return "", ""
	})
	return base
}

func writePreflightConfig(t *testing.T, base string, data map[string]any) {
	t.Helper()
	writeJSONFile(t, filepath.Join(base, "home", "media-curator", "config.json"), data)
}

func runPreflight(t *testing.T, extra ...string) (int, output.Object) {
	t.Helper()
	argv := append([]string{"preflight"}, extra...)
	code, payload := runCLIPayloadMap(t, argv)
	return code, payload
}

func runCLIPayloadMap(t *testing.T, argv []string) (int, output.Object) {
	t.Helper()
	code, decoded, stdout, stderr := runCLI(t, argv)
	obj, ok := decoded.(output.Object)
	if !ok {
		t.Fatalf("payload is not a JSON object: stdout=%q stderr=%q", stdout, stderr)
	}
	return code, obj
}

func payloadString(obj output.Object, key string) (string, bool) {
	value, ok := obj.Get(key)
	s, isStr := value.(string)
	return s, ok && isStr
}

func getObj(obj output.Object, key string) output.Object {
	value, _ := obj.Get(key)
	child, _ := value.(output.Object)
	return child
}

func getVal(obj output.Object, key string) any {
	value, _ := obj.Get(key)
	return value
}

func payloadList(obj output.Object, key string) []any {
	value, _ := obj.Get(key)
	list, _ := value.([]any)
	return list
}

func readyRoot(t *testing.T, base string) string {
	t.Helper()
	root := filepath.Join(base, "media")
	meta := filepath.Join(root, ".media-curator")
	if err := os.MkdirAll(meta, 0o777); err != nil {
		t.Fatal(err)
	}
	writeBytes(t, filepath.Join(meta, "CONTEXT.md"), []byte("# media-curator context\n\n## Notes\n"))
	return root
}

func setupSuffix(items ...string) string {
	return " Setup incomplete. Ask the user for: " + strings.Join(items, ", ") + " before any task."
}

var allSetupItems = []string{
	"MC_NOTION_TOKEN (real env or share env)",
	"MC_NOTION_DATA_SOURCE_ID (real env or share env)",
	"MC_QBIT_URL (real env or share env)",
	"qbit_mount (config.json)",
	"qbit_root (config.json)",
}

func completeReadySetup(t *testing.T, base, root string) {
	t.Helper()
	qbitMount := filepath.Join(base, "downloads")
	if err := os.MkdirAll(qbitMount, 0o777); err != nil {
		t.Fatal(err)
	}
	writePreflightConfig(t, base, map[string]any{
		"runtime_root": root,
		"qbit_mount":   qbitMount,
		"qbit_root":    "/downloads",
	})
	writeBytes(t, filepath.Join(root, ".media-curator", ".env"),
		[]byte("MC_NOTION_TOKEN=t\nMC_NOTION_DATA_SOURCE_ID=ds\nMC_QBIT_URL=http://qb:8080\n"))
}

func TestPreflightStates(t *testing.T) {
	t.Run("no runtime root", func(t *testing.T) {
		setupPreflightTest(t)
		code, payload := runPreflight(t)
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
		want := "runtime_root is not set in config.json on this host. Ask the user: set up a new " +
			"runtime data root, or use an existing one. Recommended default: place " +
			".media-curator/ under the library root (the media share root), e.g. " +
			"<library root>/.media-curator/. Then ask for the share root path as this host " +
			"mounts it. Then run: init --runtime-root <path>. Never guess the path. Point the " +
			"user at the share env file and line; the user types each secret there."
		if state, _ := payloadString(payload, "state"); state != "no_runtime_root" {
			t.Fatalf("state=%s", state)
		}
		if message, _ := payloadString(payload, "message"); message != want {
			t.Fatalf("message=%q", message)
		}
		if v, ok := payload.Get("runtime_root"); !ok || v != nil {
			t.Fatalf("runtime_root=%v", v)
		}
		if v, _ := payload.Get("runtime_root_source"); v != nil {
			t.Fatalf("source=%v", v)
		}
		if v, _ := payload.Get("context"); v != nil {
			t.Fatalf("context=%v", v)
		}
		if dirs := payloadList(payload, "top_level_dirs"); len(dirs) != 0 {
			t.Fatalf("top_level_dirs=%v", dirs)
		}
		if v, _ := payload.Get("config"); v != nil {
			t.Fatalf("config=%v", v)
		}
		caps, _ := payload.Get("capabilities")
		ffmpeg := getObj(caps.(output.Object), "ffmpeg")
		if ok, _ := ffmpeg.Get("ok"); ok != false {
			t.Fatalf("ffmpeg=%v", ffmpeg)
		}
		if detail, _ := ffmpeg.Get("detail"); detail != "missing: ffprobe, ffmpeg" {
			t.Fatalf("detail=%v", detail)
		}
	})

	t.Run("dead env variables are ignored", func(t *testing.T) {
		base := setupPreflightTest(t)
		root := filepath.Join(base, "media")
		_ = os.MkdirAll(root, 0o777)
		for _, name := range []string{"MC_RUNTIME_ROOT", "MC_QBIT_MOUNT", "MC_ENV_FILE"} {
			t.Setenv(name, filepath.Join(base, "elsewhere"))
		}
		code, payload := runPreflight(t)
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
		if state, _ := payloadString(payload, "state"); state != "no_runtime_root" {
			t.Fatalf("state=%s", state)
		}
		if v, _ := payload.Get("runtime_root"); v != nil {
			t.Fatalf("runtime_root=%v", v)
		}
	})

	t.Run("config and flag resolution", func(t *testing.T) {
		base := setupPreflightTest(t)
		root := filepath.Join(base, "media")
		_ = os.MkdirAll(root, 0o777)
		writePreflightConfig(t, base, map[string]any{"runtime_root": root})
		_, payload := runPreflight(t)
		if source, _ := payloadString(payload, "runtime_root_source"); source != "config" {
			t.Fatalf("source=%s", source)
		}
		if value, _ := payloadString(payload, "runtime_root"); value != config.NormalizePath(root) {
			t.Fatalf("root=%s", value)
		}
		configured := filepath.Join(base, "configured")
		flagged := filepath.Join(base, "flagged")
		_ = os.MkdirAll(configured, 0o777)
		_ = os.MkdirAll(flagged, 0o777)
		writePreflightConfig(t, base, map[string]any{"runtime_root": configured})
		_, payload = runPreflight(t, "--runtime-root", flagged)
		if source, _ := payloadString(payload, "runtime_root_source"); source != "flag" {
			t.Fatalf("source=%s", source)
		}
		if value, _ := payloadString(payload, "runtime_root"); value != config.NormalizePath(flagged) {
			t.Fatalf("root=%s", value)
		}
	})

	t.Run("runtime root missing", func(t *testing.T) {
		base := setupPreflightTest(t)
		missing := filepath.Join(base, "missing")
		writePreflightConfig(t, base, map[string]any{"runtime_root": missing})
		code, payload := runPreflight(t)
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
		missingText := config.NormalizePath(missing)
		wantMessage := "runtime_root=" + missingText + " (from config) is not an existing directory on this host. " +
			"Ask the user to confirm this host's mount path. Do not run init or any task until " +
			"it exists." + setupSuffix(allSetupItems...)
		if state, _ := payloadString(payload, "state"); state != "runtime_root_missing" {
			t.Fatalf("state=%s", state)
		}
		if message, _ := payloadString(payload, "message"); message != wantMessage {
			t.Fatalf("message=%q want=%q", message, wantMessage)
		}
		cfg := getObj(payload, "config")
		if ok, _ := cfg.Get("ok"); ok != false {
			t.Fatalf("config=%v", cfg)
		}
		missingList := payloadList(cfg, "missing")
		if len(missingList) != len(allSetupItems) {
			t.Fatalf("missing=%v", missingList)
		}
		for i, item := range allSetupItems {
			if missingList[i] != item {
				t.Fatalf("missing[%d]=%v want %s", i, missingList[i], item)
			}
		}
	})

	t.Run("needs init", func(t *testing.T) {
		base := setupPreflightTest(t)
		root := filepath.Join(base, "media")
		_ = os.MkdirAll(filepath.Join(root, "alpha"), 0o777)
		writePreflightConfig(t, base, map[string]any{"runtime_root": root})
		code, payload := runPreflight(t)
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
		if state, _ := payloadString(payload, "state"); state != "needs_init" {
			t.Fatalf("state=%s", state)
		}
		rootText := config.NormalizePath(root)
		wantMessage := rootText + " has no .media-curator/ directory. Ask the user: create a new runtime " +
			"data root at this path, or use another path. Recommended default: place " +
			".media-curator/ under the library root (the media share root), e.g. " +
			"<library root>/.media-curator/. Create only after the user confirms: run " +
			"init --runtime-root " + rootText + "." + setupSuffix(allSetupItems...)
		if message, _ := payloadString(payload, "message"); message != wantMessage {
			t.Fatalf("message=%q want=%q", message, wantMessage)
		}
		ctx := getObj(payload, "context")
		if path, _ := ctx.Get("path"); path != config.NormalizePath(filepath.Join(root, ".media-curator", "CONTEXT.md")) {
			t.Fatalf("context path=%v", path)
		}
		if filled, _ := ctx.Get("filled"); filled != false {
			t.Fatalf("context=%v", ctx)
		}
		if dirs := payloadList(payload, "top_level_dirs"); len(dirs) != 0 {
			t.Fatalf("dirs=%v", dirs)
		}
	})

	t.Run("needs context missing and template", func(t *testing.T) {
		base := setupPreflightTest(t)
		root := filepath.Join(base, "media")
		for _, name := range []string{"zeta", "Alpha", ".hidden"} {
			_ = os.MkdirAll(filepath.Join(root, name), 0o777)
		}
		writeBytes(t, filepath.Join(root, "note.txt"), []byte("file"))
		meta := filepath.Join(root, ".media-curator")
		_ = os.MkdirAll(meta, 0o777)
		contextPath := filepath.Join(meta, "CONTEXT.md")
		writePreflightConfig(t, base, map[string]any{"runtime_root": root})
		contextText := config.NormalizePath(contextPath)
		rootText := config.NormalizePath(root)
		wantMessage := "CONTEXT.md at " + contextText + " is missing or still has the STATUS: template line. " +
			"Ask the user about any names to add under Ignored and any notes to add under Notes; " +
			"remove the STATUS: template line only after the user approves. Missing file: " +
			"run init --runtime-root " + rootText + " first. Start no task before this is done." +
			setupSuffix(allSetupItems...)
		for _, prepare := range []func(){
			func() {},
			func() {
				writeBytes(t, contextPath, []byte("# context\nSTATUS: template — fill this in\n"))
			},
		} {
			prepare()
			code, payload := runPreflight(t)
			if code != 1 {
				t.Fatalf("code=%d", code)
			}
			if state, _ := payloadString(payload, "state"); state != "needs_context" {
				t.Fatalf("state=%s", state)
			}
			ctx := getObj(payload, "context")
			if path, _ := ctx.Get("path"); path != contextText {
				t.Fatalf("ctx=%v", ctx)
			}
			if filled, _ := ctx.Get("filled"); filled != false {
				t.Fatalf("ctx=%v", ctx)
			}
			dirs := payloadList(payload, "top_level_dirs")
			if len(dirs) != 2 || dirs[0] != "Alpha" || dirs[1] != "zeta" {
				t.Fatalf("dirs=%v", dirs)
			}
			if message, _ := payloadString(payload, "message"); message != wantMessage {
				t.Fatalf("message=%q", message)
			}
		}
	})

	t.Run("ready with missing items is ask blocking", func(t *testing.T) {
		base := setupPreflightTest(t)
		root := readyRoot(t, base)
		qbitMount := filepath.Join(base, "downloads")
		_ = os.MkdirAll(qbitMount, 0o777)
		writePreflightConfig(t, base, map[string]any{
			"runtime_root": root, "qbit_mount": qbitMount, "qbit_root": "/downloads",
		})
		writeBytes(t, filepath.Join(root, ".media-curator", ".env"),
			[]byte("MC_NOTION_TOKEN=t\nMC_QBIT_URL=http://qb:8080\n"))
		code, payload := runPreflight(t)
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
		if state, _ := payloadString(payload, "state"); state != "ready" {
			t.Fatalf("state=%s", state)
		}
		cfg := getObj(payload, "config")
		missing := payloadList(cfg, "missing")
		if len(missing) != 1 || missing[0] != "MC_NOTION_DATA_SOURCE_ID (real env or share env)" {
			t.Fatalf("missing=%v", missing)
		}
		want := "Host is ready. Report the observed state and suggest one next step. Write " +
			"nothing before the user approves." + setupSuffix("MC_NOTION_DATA_SOURCE_ID (real env or share env)")
		if message, _ := payloadString(payload, "message"); message != want {
			t.Fatalf("message=%q", message)
		}
	})

	t.Run("ready payload and probe fields", func(t *testing.T) {
		base := setupPreflightTest(t)
		root := readyRoot(t, base)
		completeReadySetup(t, base, root)
		code, payload := runPreflight(t)
		if code != 0 {
			t.Fatalf("code=%d payload=%v", code, payload)
		}
		source, _ := payloadString(payload, "runtime_root_source")
		if source != "config" {
			t.Fatalf("source=%s", source)
		}
		ctx := getObj(payload, "context")
		if filled, _ := ctx.Get("filled"); filled != true {
			t.Fatalf("ctx=%v", ctx)
		}
		cfg := getObj(payload, "config")
		if ok, _ := cfg.Get("ok"); ok != true {
			t.Fatalf("cfg=%v", cfg)
		}
		if missing := payloadList(cfg, "missing"); len(missing) != 0 {
			t.Fatalf("missing=%v", missing)
		}
		swapValue(t, &preflightpkg.LookPath, func(name string) (string, error) {
			return "/usr/bin/" + name, nil
		})
		code, payload = runPreflight(t)
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		caps := getObj(payload, "capabilities")
		ffmpeg := getObj(caps, "ffmpeg")
		if ok, _ := ffmpeg.Get("ok"); ok != true || len(ffmpeg) != 1 {
			t.Fatalf("ffmpeg=%v", ffmpeg)
		}
		if state, _ := payloadString(payload, "state"); state != "ready" {
			t.Fatalf("state=%s", state)
		}
		if message, _ := payloadString(payload, "message"); message != "Host is ready. Report the observed state and suggest one next step. Write nothing before the user approves." {
			t.Fatalf("message=%q", message)
		}
	})

	t.Run("preflight is read only", func(t *testing.T) {
		base := setupPreflightTest(t)
		root := filepath.Join(base, "empty")
		_ = os.MkdirAll(root, 0o777)
		writePreflightConfig(t, base, map[string]any{"runtime_root": root})
		code, payload := runPreflight(t)
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
		if state, _ := payloadString(payload, "state"); state != "needs_init" {
			t.Fatalf("state=%s", state)
		}
		if _, err := os.Stat(filepath.Join(root, ".media-curator")); !os.IsNotExist(err) {
			t.Fatalf("preflight mutated root: err=%v", err)
		}
	})

	t.Run("env precedence and missing items", func(t *testing.T) {
		base := setupPreflightTest(t)
		root := readyRoot(t, base)
		qbitMount := filepath.Join(base, "downloads")
		_ = os.MkdirAll(qbitMount, 0o777)
		writePreflightConfig(t, base, map[string]any{
			"runtime_root": root, "qbit_mount": qbitMount, "qbit_root": "/downloads",
		})
		t.Setenv("MC_NOTION_TOKEN", "real")
		writeBytes(t, filepath.Join(root, ".media-curator", ".env"),
			[]byte("MC_NOTION_TOKEN=share\nMC_NOTION_DATA_SOURCE_ID=d\nMC_QBIT_URL=http://qb:8080\n"))
		code, payload := runPreflight(t)
		if code != 0 {
				t.Fatalf("code=%d message=%v", code, getVal(payload, "message"))
		}
		// missing config items only, mount directory check
		writePreflightConfig(t, base, map[string]any{"runtime_root": root})
		_, payload = runPreflight(t)
		caps := getObj(payload, "config")
		if missing := payloadList(caps, "missing"); len(missing) != 2 {
			t.Fatalf("missing=%v", missing)
		}
		missingDir := filepath.Join(base, "not-a-dir")
		writePreflightConfig(t, base, map[string]any{"runtime_root": root, "qbit_mount": missingDir})
		_, payload = runPreflight(t)
		missing := payloadList(getObj(payload, "config"), "missing")
		found := false
		want := "qbit_mount (config.json): not a directory: " + config.NormalizePath(missingDir)
		for _, item := range missing {
			if item == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing=%v want %s", missing, want)
		}
	})

	t.Run("share env unreadable detail", func(t *testing.T) {
		base := setupPreflightTest(t)
		root := readyRoot(t, base)
		if err := os.MkdirAll(filepath.Join(root, ".media-curator", ".env"), 0o777); err != nil {
			t.Fatal(err)
		}
		writePreflightConfig(t, base, map[string]any{"runtime_root": root})
		_, payload := runPreflight(t)
		missing := payloadList(getObj(payload, "config"), "missing")
		wantFirst := "MC_NOTION_TOKEN (real env or share env): share env unreadable"
		if len(missing) != 5 || missing[0] != wantFirst {
			t.Fatalf("missing=%v", missing)
		}
	})

	t.Run("ffmpeg requires both binaries", func(t *testing.T) {
		for _, tc := range []struct{ present, missing string }{{"ffprobe", "ffmpeg"}, {"ffmpeg", "ffprobe"}} {
			base := setupPreflightTest(t)
			root := filepath.Join(base, "media")
			_ = os.MkdirAll(root, 0o777)
			writePreflightConfig(t, base, map[string]any{"runtime_root": root})
			swapValue(t, &preflightpkg.LookPath, func(name string) (string, error) {
				if name == tc.present {
					return "/usr/bin/" + name, nil
				}
				return "", errors.New("missing")
			})
			_, payload := runPreflight(t)
			caps := getObj(payload, "capabilities")
			ffmpeg := getObj(caps, "ffmpeg")
			if detail, _ := ffmpeg.Get("detail"); detail != "missing: "+tc.missing {
				t.Fatalf("ffmpeg=%v", ffmpeg)
			}
		}
	})

	t.Run("live adds capabilities and pings share env secrets", func(t *testing.T) {
		base := setupPreflightTest(t)
		root := readyRoot(t, base)
		completeReadySetup(t, base, root)
		seen := map[string]any{}
		swapValue(t, &preflightpkg.NewNotionClient, func(cfg notion.NotionConfig) preflightpkg.NotionPingClient {
			seen["notion_token"] = cfg.Token
			return &preflightNotionFake{seen: seen}
		})
		swapValue(t, &preflightpkg.NewQBitClient, func(cfg qbittorrent.QBitConfig) (preflightpkg.QBitPingClient, error) {
			seen["qbit_url"] = cfg.BaseURL
			return &preflightQBitFake{}, nil
		})
		code, payload := runPreflight(t, "--live")
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		caps := getObj(payload, "capabilities")
		if len(caps) != 3 {
			t.Fatalf("caps=%v", caps)
		}
		if ok, _ := getObj(caps, "notion").Get("ok"); ok != true {
			t.Fatalf("notion=%v", getVal(caps, "notion"))
		}
		if ok, _ := getObj(caps, "qbittorrent").Get("ok"); ok != true {
			t.Fatalf("qbittorrent=%v", getVal(caps, "qbittorrent"))
		}
		if seen["notion_token"] != "t" || seen["notion_ds"] != "ds" || seen["qbit_url"] != "http://qb:8080" {
			t.Fatalf("seen=%v", seen)
		}
		_, plain := runPreflight(t)
		if len(getObj(plain, "capabilities")) != 1 {
			t.Fatalf("plain caps=%v", getVal(plain, "capabilities"))
		}
	})

	t.Run("live reports ping failure detail", func(t *testing.T) {
		base := setupPreflightTest(t)
		root := readyRoot(t, base)
		completeReadySetup(t, base, root)
		swapValue(t, &preflightpkg.NewNotionClient, func(cfg notion.NotionConfig) preflightpkg.NotionPingClient {
			return &preflightNotionFake{err: errors.New("401 Unauthorized")}
		})
		swapValue(t, &preflightpkg.NewQBitClient, func(cfg qbittorrent.QBitConfig) (preflightpkg.QBitPingClient, error) {
			return &preflightQBitFake{err: errors.New("connection refused")}, nil
		})
		code, payload := runPreflight(t, "--live")
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		caps := getObj(payload, "capabilities")
		notionCap := getObj(caps, "notion")
		if ok, _ := notionCap.Get("ok"); ok != false {
			t.Fatalf("notion=%v", notionCap)
		}
		if detail, _ := notionCap.Get("detail"); detail != "401 Unauthorized" {
			t.Fatalf("detail=%v", detail)
		}
		qbitCap := getObj(caps, "qbittorrent")
		if detail, _ := qbitCap.Get("detail"); detail != "connection refused" {
			t.Fatalf("detail=%v", detail)
		}
	})
}

type preflightNotionFake struct {
	seen map[string]any
	err  error
}

func (f *preflightNotionFake) QueryDataSource(dataSourceID string, opts notion.QueryOptions) (map[string]any, error) {
	if f.seen != nil {
		f.seen["notion_ds"] = dataSourceID
	}
	if f.err != nil {
		return nil, f.err
	}
	return map[string]any{}, nil
}

type preflightQBitFake struct{ err error }

func (f *preflightQBitFake) Torrents(hashes []string) ([]qbittorrent.TorrentStatus, error) {
	if f.err != nil {
		return nil, f.err
	}
	return []qbittorrent.TorrentStatus{}, nil
}
