package config

import (
	"os"
	"path/filepath"
	"testing"
)

func withConfigPath(t *testing.T, path string) {
	t.Helper()
	original := configPathFunc
	configPathFunc = func() (string, bool) { return path, true }
	t.Cleanup(func() { configPathFunc = original })
}

func TestNormalizePathCases(t *testing.T) {
	cases := []struct{ raw, expected string }{
		{`\\192.168.5.6\media`, "//192.168.5.6/media"},
		{`\192.168.5.6\media`, "//192.168.5.6/media"},
		{`\\192.168.5.6\media\`, "//192.168.5.6/media"},
		{"//192.168.5.6/media", "//192.168.5.6/media"},
		{"/home/user/media/", "/home/user/media"},
		{"/home/user/media", "/home/user/media"},
		{`C:\Users\me\media\`, "C:/Users/me/media"},
		{"電影/4K/", "電影/4K"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := NormalizePath(tc.raw); got != tc.expected {
			t.Errorf("NormalizePath(%q) = %q, want %q", tc.raw, got, tc.expected)
		}
	}
}

func TestNormalizePathPosixNoopAndRoots(t *testing.T) {
	if got := NormalizePath("/srv/media/Movies"); got != "/srv/media/Movies" {
		t.Fatalf("posix path changed: %q", got)
	}
	if got := NormalizePath(`C:\`); got != "C:/" {
		t.Fatalf("C:\\ = %q", got)
	}
	if got := NormalizePath("/"); got != "/" {
		t.Fatalf("/ = %q", got)
	}
}

func TestConfigLoadNormalizesPathValues(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.json")
	content := `{"runtime_root":"\\\\192.168.5.6\\media\\","qbit_mount":"\\192.168.5.6\\downloads\\","custom":"keep"}`
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	withConfigPath(t, file)
	cfg, err := ReadConfig()
	if err != nil {
		t.Fatalf("ReadConfig: %v", err)
	}
	want := []struct{ key, value string }{
		{"runtime_root", "//192.168.5.6/media"},
		{"qbit_mount", "//192.168.5.6/downloads"},
		{"custom", "keep"},
	}
	if len(cfg) != len(want) {
		t.Fatalf("config = %+v", cfg)
	}
	for i, w := range want {
		if cfg[i].Key != w.key || cfg[i].Value != w.value {
			t.Errorf("field %d = %+v, want %s=%q", i, cfg[i], w.key, w.value)
		}
	}
	root, source := RuntimeRootFrom(nil)
	if root != "//192.168.5.6/media" || source != "config" {
		t.Fatalf("RuntimeRootFrom = (%q, %q)", root, source)
	}
}

func TestConfigQbitRootOnlyStripsTrailingSeparators(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.json")
	withConfigPath(t, file)
	cases := []struct{ json, want string }{
		{`{"qbit_root": "/downloads/"}`, "/downloads"},
		{`{"qbit_root": "\\qbit\\downloads\\"}`, `\qbit\downloads`},
		{`{"qbit_root": "/"}`, "/"},
	}
	for _, tc := range cases {
		if err := os.WriteFile(file, []byte(tc.json), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg := LoadConfig()
		v, _ := cfg.Get("qbit_root")
		if v != tc.want {
			t.Errorf("%s -> %v, want %q", tc.json, v, tc.want)
		}
	}
}

func TestRuntimeRootFromFlagNormalizes(t *testing.T) {
	withConfigPath(t, filepath.Join(t.TempDir(), "absent.json"))
	flag := `\192.168.5.6\media`
	root, source := RuntimeRootFrom(&flag)
	if root != "//192.168.5.6/media" || source != "flag" {
		t.Fatalf("RuntimeRootFrom = (%q, %q)", root, source)
	}
	root, source = RuntimeRootFrom(nil)
	if root != "" || source != "" {
		t.Fatalf("missing config root = (%q, %q)", root, source)
	}
}

func TestReadConfigMissingAndInvalid(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "absent.json")
	withConfigPath(t, missing)
	cfg, err := ReadConfig()
	if err != nil || len(cfg) != 0 {
		t.Fatalf("missing config = (%v, %v)", cfg, err)
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	withConfigPath(t, bad)
	if _, err := ReadConfig(); err == nil {
		t.Fatal("expected error for non-object config")
	}
}
