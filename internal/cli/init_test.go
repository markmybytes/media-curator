package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/markmybytes/media-curator/internal/config"
	ctxpkg "github.com/markmybytes/media-curator/internal/context"
	initpkg "github.com/markmybytes/media-curator/internal/init"
	"github.com/markmybytes/media-curator/internal/inspect"
	"github.com/markmybytes/media-curator/internal/notion"
	"github.com/markmybytes/media-curator/internal/output"
	"github.com/markmybytes/media-curator/internal/qbittorrent"
	"github.com/markmybytes/media-curator/internal/templates"
)

func setupInitTest(t *testing.T) (string, string) {
	t.Helper()
	base := t.TempDir()
	isolateMediaEnvIn(t, base)
	configFile := filepath.Join(base, "home", "media-curator", "config.json")
	readAt := func() (config.Config, error) {
		raw, err := os.ReadFile(configFile)
		if err != nil {
			if os.IsNotExist(err) {
				return config.Config{}, nil
			}
			return config.Config{}, err
		}
		decoded, err := output.Decode(raw)
		if err != nil {
			return config.Config{}, err
		}
		cfg, ok := decoded.(output.Object)
		if !ok {
			return config.Config{}, errors.New("not a JSON object")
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
		return cfg, nil
	}
	swapValue(t, &initpkg.ConfigPath, func() (string, bool) { return configFile, true })
	swapValue(t, &runtimeRootFrom, func(flag *string) (string, string) {
		if flag != nil {
			return config.NormalizePath(*flag), "flag"
		}
		cfg, err := readAt()
		if err == nil {
			if value, ok := cfg.Get("runtime_root"); ok {
				if s, isStr := value.(string); isStr && s != "" {
					return config.NormalizePath(s), "config"
				}
			}
		}
		return "", ""
	})
	swapValue(t, &initpkg.ReadConfig, readAt)
	swapValue(t, &initpkg.WriteConfig, func(path string, data config.Config) error {
		raw, err := output.Marshal(data)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			return err
		}
		return os.WriteFile(path, raw, 0o666)
	})
	oldWd, _ := os.Getwd()
	chdir := filepath.Join(base, "cwd")
	_ = os.MkdirAll(chdir, 0o777)
	if err := os.Chdir(chdir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	return base, configFile
}

func setInitSyncEnv(t *testing.T) {
	t.Helper()
	t.Setenv("MC_NOTION_TOKEN", "token")
	t.Setenv("MC_NOTION_DATA_SOURCE_ID", "data-source-1")
	t.Setenv("MC_QBIT_URL", "http://localhost:8080")
}

func makeRoot(t *testing.T, base string) string {
	t.Helper()
	root := filepath.Join(base, "media")
	if err := os.MkdirAll(root, 0o777); err != nil {
		t.Fatal(err)
	}
	return root
}

func checksByName(payload output.Object) map[string]output.Object {
	out := map[string]output.Object{}
	list := payloadList(payload, "checks")
	for _, item := range list {
		check := item.(output.Object)
		name, _ := check.Get("name")
		out[name.(string)] = check
	}
	return out
}

func runInitCLI(t *testing.T, args ...string) (int, output.Object) {
	t.Helper()
	return runCLIPayloadMap(t, append([]string{"init"}, args...))
}

func TestInitCommandSemantics(t *testing.T) {
	t.Run("missing runtime root exits one", func(t *testing.T) {
		base, _ := setupInitTest(t)
		setInitSyncEnv(t)
		missing := filepath.Join(base, "absent")
		code, payload := runInitCLI(t, "--runtime-root", missing)
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
		normalizedMissing := config.NormalizePath(missing)
		errorsList := payloadList(payload, "errors")
		if len(errorsList) == 0 || !strings.Contains(errorsList[0].(string), "runtime_root") || !strings.Contains(errorsList[0].(string), normalizedMissing) {
			t.Fatalf("errors=%v", errorsList)
		}
		checks := checksByName(payload)
		if ok, _ := checks["runtime_root"].Get("ok"); ok != false {
			t.Fatalf("check=%v", checks["runtime_root"])
		}
		layout := getObj(payload, "layout")
		if dirs := payloadList(layout, "top_level_dirs"); len(dirs) != 0 {
			t.Fatalf("dirs=%v", dirs)
		}
	})

	t.Run("creates dirs idempotently and context", func(t *testing.T) {
		base, _ := setupInitTest(t)
		setInitSyncEnv(t)
		root := makeRoot(t, base)
		code, first := runInitCLI(t, "--runtime-root", root)
		if code != 0 {
			t.Fatalf("code=%d errors=%v", code, payloadList(first, "errors"))
		}
		checks := checksByName(first)
		if detail, _ := checks["jobs_dir"].Get("detail"); !strings.HasPrefix(detail.(string), "created") {
			t.Fatalf("jobs detail=%v", detail)
		}
		if detail, _ := checks["staging_dir"].Get("detail"); !strings.HasPrefix(detail.(string), "created") {
			t.Fatalf("staging detail=%v", detail)
		}
		if !filepathIsDir(filepath.Join(root, ".media-curator", "jobs")) ||
			!filepathIsDir(filepath.Join(root, ".media-curator", "staging")) {
			t.Fatal("jobs/staging dirs missing")
		}
		ctxPath := filepath.Join(root, ".media-curator", "CONTEXT.md")
		content, err := os.ReadFile(ctxPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(content) != templates.ContextTemplate() || !strings.Contains(string(content), "STATUS: template") ||
			!strings.Contains(string(content), "## Ignored") || !strings.Contains(string(content), "## Notes") ||
			strings.Contains(string(content), "## Environment") {
			t.Fatalf("template content mismatch")
		}
		code, second := runInitCLI(t, "--runtime-root", root)
		if code != 0 {
			t.Fatalf("second code=%d", code)
		}
		checks = checksByName(second)
		if detail, _ := checks["jobs_dir"].Get("detail"); !strings.HasPrefix(detail.(string), "already present") {
			t.Fatalf("jobs detail=%v", detail)
		}
		if detail, _ := checks["context_file"].Get("detail"); !strings.HasPrefix(detail.(string), "already present") {
			t.Fatalf("context detail=%v", detail)
		}
		writeBytes(t, ctxPath, []byte("user-written entry\n"))
		runInitCLI(t, "--runtime-root", root)
		content, _ = os.ReadFile(ctxPath)
		if string(content) != "user-written entry\n" {
			t.Fatalf("context overwritten: %q", content)
		}
	})

	t.Run("layout reports resolved paths and top level dirs", func(t *testing.T) {
		base, _ := setupInitTest(t)
		setInitSyncEnv(t)
		root := makeRoot(t, base)
		for _, name := range []string{"zeta", "Alpha", ".secret"} {
			_ = os.MkdirAll(filepath.Join(root, name), 0o777)
		}
		writeBytes(t, filepath.Join(root, "file.txt"), []byte("x"))
		code, payload := runInitCLI(t, "--runtime-root", root)
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		layout := getObj(payload, "layout")
		if jobFiles, _ := layout.Get("job_files"); jobFiles != config.NormalizePath(filepath.Join(root, ".media-curator", "jobs")) {
			t.Fatalf("job_files=%v", jobFiles)
		}
		if pattern, _ := layout.Get("staging_pattern"); pattern != config.NormalizePath(filepath.Join(root, ".media-curator", "staging"))+"/<job_id>/" {
			t.Fatalf("pattern=%v", pattern)
		}
		dirs := payloadList(layout, "top_level_dirs")
		if len(dirs) != 2 || dirs[0] != "Alpha" || dirs[1] != "zeta" {
			t.Fatalf("dirs=%v", dirs)
		}
		if _, has := layout.Get("library_roots"); has {
			t.Fatal("library_roots not expected")
		}
	})

	t.Run("missing env lists all names", func(t *testing.T) {
		base, _ := setupInitTest(t)
		root := makeRoot(t, base)
		code, payload := runInitCLI(t, "--runtime-root", root)
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
		errorsList := payloadList(payload, "errors")
		checks := checksByName(payload)
		for _, name := range []string{"MC_NOTION_TOKEN", "MC_NOTION_DATA_SOURCE_ID", "MC_QBIT_URL"} {
			found := false
			for _, errItem := range errorsList {
				if strings.Contains(errItem.(string), name) {
					found = true
				}
			}
			if !found {
				t.Fatalf("missing error for %s: %v", name, errorsList)
			}
			if ok, _ := checks["env:"+name].Get("ok"); ok != false {
				t.Fatalf("check %s=%v", name, checks["env:"+name])
			}
		}
	})

	t.Run("live ping with fakes", func(t *testing.T) {
		base, _ := setupInitTest(t)
		setInitSyncEnv(t)
		root := makeRoot(t, base)
		fn := newFakeNotion()
		qb := &fakeQBit{}
		swapValue(t, &newNotionClient, func() (notionAPI, error) { return fn, nil })
		swapValue(t, &newQBitClient, func() (qbitAPI, error) { return qb, nil })
		swapValue(t, &inspect.LookPath, func(string) (string, error) { return "/usr/bin/ffprobe", nil })
		code, payload := runInitCLI(t, "--runtime-root", root, "--live")
		if code != 0 {
			t.Fatalf("code=%d errors=%v", code, payloadList(payload, "errors"))
		}
		checks := checksByName(payload)
		for _, name := range []string{"notion_ping", "qbit_ping", "ffmpeg"} {
			if ok, _ := checks[name].Get("ok"); ok != true {
				t.Fatalf("check %s=%v", name, checks[name])
			}
		}
		if len(fn.queryCalls) == 0 || fn.queryCalls[0].Opts.PageSize != 1 || fn.queryCalls[0].DataSourceID != "data-source-1" {
			t.Fatalf("notion calls=%#v", fn.queryCalls)
		}
	})

	t.Run("live ping failure and missing env", func(t *testing.T) {
		base, _ := setupInitTest(t)
		setInitSyncEnv(t)
		root := makeRoot(t, base)
		swapValue(t, &newNotionClient, func() (notionAPI, error) {
			return &failingNotion{err: errors.New("notion unreachable")}, nil
		})
		swapValue(t, &newQBitClient, func() (qbitAPI, error) {
			return &failingQBit{err: errors.New("qbit refused")}, nil
		})
		code, payload := runInitCLI(t, "--runtime-root", root, "--live")
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
		errorText := ""
		for _, item := range payloadList(payload, "errors") {
			errorText += item.(string) + "\n"
		}
		if !strings.Contains(errorText, "notion unreachable") || !strings.Contains(errorText, "qbit refused") {
			t.Fatalf("errors=%v", payloadList(payload, "errors"))
		}
		checks := checksByName(payload)
		for _, name := range []string{"notion_ping", "qbit_ping"} {
			if ok, _ := checks[name].Get("ok"); ok != false {
				t.Fatalf("check %s=%v", name, checks[name])
			}
		}
	})

	t.Run("live with missing env does not call clients", func(t *testing.T) {
		base, _ := setupInitTest(t)
		root := makeRoot(t, base)
		swapValue(t, &newNotionClient, func() (notionAPI, error) {
			t.Fatal("client requested")
			return nil, nil
		})
		swapValue(t, &newQBitClient, func() (qbitAPI, error) {
			t.Fatal("client requested")
			return nil, nil
		})
		code, payload := runInitCLI(t, "--runtime-root", root, "--live")
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
		errorText := ""
		for _, item := range payloadList(payload, "errors") {
			errorText += item.(string) + "\n"
		}
		for _, name := range []string{"MC_NOTION_TOKEN", "MC_NOTION_DATA_SOURCE_ID", "MC_QBIT_URL"} {
			if !strings.Contains(errorText, name) {
				t.Fatalf("missing %s in errors=%v", name, payloadList(payload, "errors"))
			}
		}
	})

	t.Run("ffmpeg absent report only and skip option", func(t *testing.T) {
		base, _ := setupInitTest(t)
		setInitSyncEnv(t)
		root := makeRoot(t, base)
		swapValue(t, &inspect.LookPath, func(string) (string, error) { return "", errors.New("missing") })
		code, payload := runInitCLI(t, "--runtime-root", root)
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		checks := checksByName(payload)
		if ok, _ := checks["ffmpeg"].Get("ok"); ok != false {
			t.Fatalf("ffmpeg=%v", checks["ffmpeg"])
		}
		report := initpkg.RunInit(root, initpkg.Options{Live: false, SkipFFmpegCheck: true})
		for _, item := range report.Checks {
			if name, _ := item.Get("name"); name == "ffmpeg" {
				t.Fatal("ffmpeg check should be skipped")
			}
		}
	})

	t.Run("live client build failure reports config error", func(t *testing.T) {
		base, _ := setupInitTest(t)
		setInitSyncEnv(t)
		t.Setenv("MC_QBIT_AUTH", "bearer")
		t.Setenv("MC_QBIT_PROXY_USER", "proxy")
		t.Setenv("MC_QBIT_PROXY_PASSWORD", "secret")
		root := makeRoot(t, base)
		code, payload := runInitCLI(t, "--runtime-root", root, "--live")
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
		found := false
		for _, item := range payloadList(payload, "errors") {
			if strings.Contains(item.(string), "qBittorrent client not built") {
				found = true
			}
		}
		if !found {
			t.Fatalf("errors=%v", payloadList(payload, "errors"))
		}
	})

	t.Run("seeds config and share env files", func(t *testing.T) {
		base, configFile := setupInitTest(t)
		setInitSyncEnv(t)
		root := makeRoot(t, base)
		code, payload := runInitCLI(t, "--runtime-root", root)
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		cfg := readJSONMap(t, configFile)
		if cfg["runtime_root"] != config.NormalizePath(root) {
			t.Fatalf("config=%v", cfg)
		}
		share, err := os.ReadFile(filepath.Join(root, ".media-curator", ".env"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(share), "MC_NOTION_TOKEN=") || strings.Contains(string(share), "MC_RUNTIME_ROOT=") {
			t.Fatalf("share env: %s", share)
		}
		checks := checksByName(payload)
		if ok, _ := checks["runtime_root"].Get("ok"); ok != true {
			t.Fatalf("runtime_root=%v", checks["runtime_root"])
		}
		if detail, _ := checks["qbit_root"].Get("detail"); detail != "qbit_root missing" {
			t.Fatalf("qbit_root=%v", checks["qbit_root"])
		}
		if _, has := checks["env_runtime_root_in_share"]; has {
			t.Fatal("unexpected env_runtime_root_in_share check")
		}
	})

	t.Run("config existing mismatch and merge preserve unknown keys", func(t *testing.T) {
		base, configFile := setupInitTest(t)
		setInitSyncEnv(t)
		root := makeRoot(t, base)
		writeBytes(t, configFile, []byte(`{"runtime_root":"/elsewhere","custom":"keep"}`))
		code, payload := runInitCLI(t, "--runtime-root", root)
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		checks := checksByName(payload)
		if detail, _ := checks["runtime_root"].Get("detail"); detail != "differs: /elsewhere" {
			t.Fatalf("detail=%v", detail)
		}
		raw, _ := os.ReadFile(configFile)
		if string(raw) != `{"runtime_root":"/elsewhere","custom":"keep"}` {
			t.Fatalf("config rewritten: %s", raw)
		}
		base2, configFile2 := setupInitTest(t)
		_ = base
		setInitSyncEnv(t)
		root2 := makeRoot(t, base2)
		mount := filepath.Join(base2, "downloads")
		writeBytes(t, configFile2, []byte(`{"custom":"keep"}`))
		code, payload = runInitCLI(t, "--runtime-root", root2, "--qbit-mount", mount, "--qbit-root", "/downloads/")
		if code != 0 {
			t.Fatalf("code=%d errors=%v", code, payloadList(payload, "errors"))
		}
		cfg := readJSONMap(t, configFile2)
		if cfg["custom"] != "keep" || cfg["runtime_root"] != config.NormalizePath(root2) ||
			cfg["qbit_mount"] != config.NormalizePath(mount) || cfg["qbit_root"] != "/downloads" {
			t.Fatalf("cfg=%v", cfg)
		}
	})

	t.Run("share env runtime root report only and qbit options", func(t *testing.T) {
		base, configFile := setupInitTest(t)
		setInitSyncEnv(t)
		root := makeRoot(t, base)
		sharePath := filepath.Join(root, ".media-curator", ".env")
		content := "MC_NOTION_TOKEN=keep\nMC_RUNTIME_ROOT=/elsewhere\n"
		writeBytes(t, sharePath, []byte(content))
		code, payload := runInitCLI(t, "--runtime-root", root)
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		checks := checksByName(payload)
		check := checks["env_runtime_root_in_share"]
		if ok, _ := check.Get("ok"); ok != false {
			t.Fatalf("check=%v", check)
		}
		if detail, _ := check.Get("detail"); detail != "runtime_root belongs in config.json, not the share env" {
			t.Fatalf("detail=%v", detail)
		}
		raw, _ := os.ReadFile(sharePath)
		if string(raw) != content {
			t.Fatalf("share rewritten: %s", raw)
		}

		// qbit mount mismatch never overwrites
		configFile2base, configFile2 := setupInitTest(t)
		setInitSyncEnv(t)
		root2 := makeRoot(t, configFile2base)
		writeBytes(t, configFile2, []byte(`{"runtime_root":"`+config.NormalizePath(root2)+`","qbit_mount":"/elsewhere"}`))
		code, payload = runInitCLI(t, "--runtime-root", root2, "--qbit-mount", filepath.Join(configFile2base, "qb"))
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		checks = checksByName(payload)
		if detail, _ := checks["qbit_mount"].Get("detail"); detail != "differs: /elsewhere" {
			t.Fatalf("qbit_mount=%v", checks["qbit_mount"])
		}
		raw, _ = os.ReadFile(configFile2)
		if !strings.Contains(string(raw), `/elsewhere`) {
			t.Fatalf("config rewritten: %s", raw)
		}
		_ = configFile
	})

	t.Run("init without home skips config seed", func(t *testing.T) {
		base, _ := setupInitTest(t)
		setInitSyncEnv(t)
		root := makeRoot(t, base)
		swapValue(t, &initpkg.ConfigPath, func() (string, bool) { return "", false })
		code, payload := runInitCLI(t, "--runtime-root", root)
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		checks := checksByName(payload)
		if ok, _ := checks["runtime_root"].Get("ok"); ok != false {
			t.Fatalf("runtime_root=%v", checks["runtime_root"])
		}
		if !fileExists(filepath.Join(root, ".media-curator", ".env")) {
			t.Fatal("share env missing")
		}
	})

	t.Run("no flag uses config and errors without config", func(t *testing.T) {
		base, configFile := setupInitTest(t)
		setInitSyncEnv(t)
		code, payload := runInitCLI(t)
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
		found := false
		for _, item := range payloadList(payload, "errors") {
			if strings.Contains(item.(string), "runtime_root") {
				found = true
			}
		}
		if !found {
			t.Fatalf("errors=%v", payloadList(payload, "errors"))
		}
		root := makeRoot(t, base)
		writeJSONFile(t, configFile, map[string]any{"runtime_root": root})
		code, payload = runInitCLI(t)
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if runtimeRoot, _ := payload.Get("runtime_root"); runtimeRoot != config.NormalizePath(root) {
			t.Fatalf("runtime_root=%v", runtimeRoot)
		}
		configured := filepath.Join(base, "configured")
		_ = os.MkdirAll(configured, 0o777)
		flagged := makeRoot(t, t.TempDir())
		writeJSONFile(t, configFile, map[string]any{"runtime_root": configured})
		code, payload = runInitCLI(t, "--runtime-root", flagged)
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if runtimeRoot, _ := payload.Get("runtime_root"); runtimeRoot != config.NormalizePath(flagged) {
			t.Fatalf("runtime_root=%v", runtimeRoot)
		}
	})

	t.Run("help recommends library root runtime", func(t *testing.T) {
		isolateMediaEnv(t)
		var out, errOut strings.Builder
		code := runHelp(t, &out, &errOut, []string{"init", "--help"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		joined := strings.Join(strings.Fields(out.String()), " ")
		if !strings.Contains(joined, "recommended: the library root") || !strings.Contains(joined, ".media-curator/") {
			t.Fatalf("help=%s", joined)
		}
	})
}

func filepathIsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

type failingNotion struct{ err error }

func (f *failingNotion) QueryDataSource(dataSourceID string, opts notion.QueryOptions) (map[string]any, error) {
	return nil, f.err
}
func (f *failingNotion) GetPage(pageID string) (map[string]any, error)          { return nil, f.err }
func (f *failingNotion) UpdatePageProperties(pageID string, p map[string]any) (map[string]any, error) {
	return nil, f.err
}
func (f *failingNotion) CreatePage(id string, p map[string]any) (map[string]any, error) {
	return nil, f.err
}
func (f *failingNotion) ListRows(id string, filter any, limit *int) (output.Object, error) {
	return nil, f.err
}

type failingQBit struct{ err error }

func (f *failingQBit) Torrents(hashes []string) ([]qbittorrent.TorrentStatus, error) {
	return nil, f.err
}
func (f *failingQBit) TorrentFiles(hash string) ([]qbittorrent.TorrentFile, error) {
	return nil, f.err
}
func (f *failingQBit) ExportTorrent(hash, destination string) error { return f.err }

func runHelp(t *testing.T, out, errOut *strings.Builder, args []string) int {
	t.Helper()
	return RunCLI(args, out, errOut, "test-version")
}

func TestContextInitCommand(t *testing.T) {
	t.Run("dry run prints planned content without writing", func(t *testing.T) {
		isolateMediaEnv(t)
		target := filepath.Join(t.TempDir(), "CONTEXT.md")
		code, payload := runCLIPayloadMap(t, []string{"context", "init", "--file", target, "--note", "NAS mount is Z:", "--dry-run"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		dryRun, _ := payload.Get("dry_run")
		written, _ := payload.Get("written")
		content, _ := payload.Get("content")
		if dryRun != true || written != false {
			t.Fatalf("payload=%v", payload)
		}
		text := content.(string)
		for _, want := range []string{"STATUS: template", "## Ignored", "## Notes", "- " + ctxpkg.Today() + ": NAS mount is Z:"} {
			if !strings.Contains(text, want) {
				t.Fatalf("content missing %q: %s", want, text)
			}
		}
		for _, forbidden := range []string{"library_root", "Environment"} {
			if strings.Contains(text, forbidden) {
				t.Fatalf("content has %q", forbidden)
			}
		}
		if strings.Index(text, "## Notes") >= strings.Index(text, "NAS mount is Z:") {
			t.Fatal("note should follow ## Notes")
		}
		planned := getObj(payload, "planned")
		if plannedContent, _ := planned.Get("content"); plannedContent != text {
			t.Fatal("planned content mismatch")
		}
		if fileExists(target) {
			t.Fatal("dry run wrote file")
		}
	})

	t.Run("fills missing file and packaged template", func(t *testing.T) {
		isolateMediaEnv(t)
		dir := t.TempDir()
		target := filepath.Join(dir, "meta", "CONTEXT.md")
		code, payload := runCLIPayloadMap(t, []string{"context", "init", "--file", target, "--note", "line one", "--note", "line two"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		if written, _ := payload.Get("written"); written != true {
			t.Fatalf("payload=%v", payload)
		}
		raw, _ := os.ReadFile(target)
		text := string(raw)
		today := ctxpkg.Today()
		noteLines := 0
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, "line one") || strings.Contains(line, "line two") {
				if !strings.Contains(line, today) {
					t.Fatalf("note missing date: %s", line)
				}
				noteLines++
			}
		}
		if noteLines != 2 || strings.Index(text, "## Notes") >= strings.Index(text, "line one") {
			t.Fatalf("notes placement wrong:\n%s", text)
		}
		target2 := filepath.Join(dir, "CONTEXT2.md")
		writeBytes(t, target2, []byte(templates.ContextTemplate()))
		code, _ = runCLIPayloadMap(t, []string{"context", "init", "--file", target2})
		if code != 0 {
			t.Fatalf("template copy code=%d", code)
		}
		raw2, _ := os.ReadFile(target2)
		if !strings.Contains(string(raw2), "STATUS: template") {
			t.Fatal("template marker missing")
		}
	})

	t.Run("refuses filled file and appends notes", func(t *testing.T) {
		isolateMediaEnv(t)
		dir := t.TempDir()
		target := filepath.Join(dir, "CONTEXT.md")
		original := "# media-curator context\n\n## Notes\n\n- old note\n"
		writeBytes(t, target, []byte(original))
		code, decoded, _, _ := runCLI(t, []string{"context", "init", "--file", target})
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
		payload := decoded.(output.Object)
		errorsList := payloadList(payload, "errors")
		if len(errorsList) == 0 {
			t.Fatal("expected errors")
		}
		errorText := errorsList[0].(string)
		for _, want := range []string{"CONTEXT.md is filled", "append via dated entries instead", "never overwrite"} {
			if !strings.Contains(errorText, want) {
				t.Fatalf("error missing %q: %s", want, errorText)
			}
		}
		raw, _ := os.ReadFile(target)
		if string(raw) != original {
			t.Fatal("filled file modified")
		}
		writeBytes(t, target, []byte("# media-curator context\n\n## Notes\n\n- old note\n\n## Ignored\n\n- Some Release\n"))
		code, payload = runCLIPayloadMap(t, []string{"context", "init", "--file", target, "--note", "new fact"})
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		raw, _ = os.ReadFile(target)
		text := string(raw)
		if !strings.Contains(text, "- "+ctxpkg.Today()+": new fact") || !strings.Contains(text, "- old note") {
			t.Fatalf("text=%s", text)
		}
		if strings.Index(text, "- old note") >= strings.Index(text, "new fact") ||
			strings.Index(text, "new fact") >= strings.Index(text, "## Ignored") {
			t.Fatalf("note appended at wrong position:\n%s", text)
		}
	})
}

func TestUTF8StdioOutput(t *testing.T) {
	isolateMediaEnv(t)
	dir := t.TempDir()
	root := filepath.Join(dir, "media")
	writeBytes(t, filepath.Join(root, "劇集", "ep.mkv"), []byte("video"))
	code, decoded, stdout, _ := runCLI(t, []string{"inventory", root})
	if code != 0 {
		t.Fatalf("code=%d", code)
	}
	if !strings.Contains(stdout, "劇集") {
		t.Fatalf("stdout should contain raw UTF-8, got %q", stdout)
	}
	_ = decoded
}
