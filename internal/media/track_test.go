package media

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// fakeFFprobe puts a fake ffprobe on PATH. output is printed to stdout;
// exit nonzero when fail is true.
func fakeFFprobe(t *testing.T, output string, fail bool) {
	t.Helper()
	dir := t.TempDir()
	if runtime.GOOS == "windows" {
		body := "@echo off\r\n" + "echo " + output + "\r\n"
		if fail {
			body += "exit /b 1\r\n"
		}
		if err := os.WriteFile(filepath.Join(dir, "ffprobe.cmd"), []byte(body), 0o666); err != nil {
			t.Fatal(err)
		}
	} else {
		body := "#!/bin/sh\n" + "echo '" + output + "'\n"
		if fail {
			body += "exit 1\n"
		}
		path := filepath.Join(dir, "ffprobe")
		if err := os.WriteFile(path, []byte(body), 0o777); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
}

// noFFprobe sets PATH to an empty dir so LookPath fails.
func noFFprobe(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
}

func TestSubtitleStateVerifiedFromProbe(t *testing.T) {
	fakeFFprobe(t, `{"streams":[{"codec_type":"subtitle"},{"codec_type":"subtitle"}],"format":{}}`, false)
	state, err := SubtitleTrackStateFor("Show S01E01.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if state.State != "verified" || state.Reason != "embedded streams: 2" {
		t.Fatalf("state: %#v", state)
	}
}

func TestSubtitleStateProbeZeroStreams(t *testing.T) {
	fakeFFprobe(t, `{"streams":[],"format":{}}`, false)
	state, err := SubtitleTrackStateFor("Show [内嵌] S01E01.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if state.State != "verified" || state.Reason != "embedded streams: 0" {
		t.Fatalf("state: %#v", state)
	}
}

func TestSubtitleStateInferredFromFilenameTokens(t *testing.T) {
	noFFprobe(t)
	cases := map[string]string{
		"Show SRTx2 S01E01.mkv":   "SRTx2",
		"Show ASSx2 S01E01.mkv":   "ASSx2",
		"Show SRT S01E01.mkv":     "SRT",
		"Show ASS S01E01.mkv":     "ASS",
		"Show 内嵌 S01E01.mkv":      "内嵌",
		"Show 内封 S01E01.mkv":      "内封",
		"Show Sub(EN) S01E01.mkv": "Sub(",
		"Show CHS&CHT S01E01.mkv": "CHS&CHT",
		"Show 簡日 S01E01.mkv":      "簡日",
	}
	for name, token := range cases {
		state, err := SubtitleTrackStateFor(name)
		if err != nil {
			t.Fatal(err)
		}
		if state.State != "inferred" || state.Reason != "filename tag: "+token {
			t.Errorf("%s => %#v, want token %s", name, state, token)
		}
	}
}

func TestSubtitleStateExternalMarkers(t *testing.T) {
	noFFprobe(t)
	for _, name := range []string{"Show 外挂 S01E01.mkv", "Show 外掛 S01E01.mkv"} {
		state, err := SubtitleTrackStateFor(name)
		if err != nil {
			t.Fatal(err)
		}
		if state.State != "uninferable" || state.Reason != "external-sidecar marker" {
			t.Errorf("%s => %#v", name, state)
		}
	}
}

func TestSubtitleStateNoTag(t *testing.T) {
	noFFprobe(t)
	state, err := SubtitleTrackStateFor("Show S01E01.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if state.State != "uninferable" || state.Reason != "no tag evidence" {
		t.Fatalf("state: %#v", state)
	}
}

func TestSubtitleStateProbeFailureFallsBack(t *testing.T) {
	fakeFFprobe(t, "probe failed", true)
	state, err := SubtitleTrackStateFor("Show [内嵌] S01E01.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if state.State != "inferred" || state.Reason != "filename tag: 内嵌" {
		t.Fatalf("state: %#v", state)
	}
}
