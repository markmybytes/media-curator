package cli

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/markmybytes/media-curator/internal/inspect"
)

func probeJSON(t *testing.T, subtitleStreams int, duration *string) string {
	t.Helper()
	streams := []any{
		map[string]any{"codec_type": "video", "codec_name": "h264", "width": 1920, "height": 1080},
		map[string]any{"codec_type": "audio", "codec_name": "aac", "channels": 2, "language": "jpn"},
	}
	for i := 0; i < subtitleStreams; i++ {
		streams = append(streams, map[string]any{"codec_type": "subtitle", "codec_name": "sub" + string(rune('0'+i))})
	}
	format := map[string]any{"format_name": "matroska"}
	if duration != nil {
		format["duration"] = *duration
	}
	raw, err := json.Marshal(map[string]any{"streams": streams, "format": format})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestProbeAvailableReflectsWhich(t *testing.T) {
	swapValue(t, &inspect.LookPath, func(string) (string, error) { return "", errors.New("missing") })
	if inspect.ProbeAvailable() {
		t.Fatal("expected probe unavailable")
	}
	swapValue(t, &inspect.LookPath, func(string) (string, error) { return "/usr/bin/ffprobe", nil })
	if !inspect.ProbeAvailable() {
		t.Fatal("expected probe available")
	}
}

func TestProbeParsesMetadata(t *testing.T) {
	var calls [][]string
	swapValue(t, &inspect.LookPath, func(string) (string, error) { return "ffprobe", nil })
	swapValue(t, &inspect.RunCommand, func(argv []string, timeout time.Duration) (string, string, int, error) {
		calls = append(calls, argv)
		return probeJSON(t, 2, strPtrForTest("1425.5")), "", 0, nil
	})
	facts, err := inspect.Probe("episode.mkv")
	if err != nil {
		t.Fatal(err)
	}
	result := facts.ToObject().ToMap()
	want := map[string]any{
		"runtime_seconds": 1425.5,
		"width":           int64(1920),
		"height":          int64(1080),
		"video_codec":     "h264",
		"audio_streams": []any{
			map[string]any{"codec": "aac", "channels": int64(2), "language": "jpn"},
		},
		"subtitle_stream_count": int64(2),
	}
	if result["runtime_seconds"] != 1425.5 || result["width"] != int64(1920) || result["height"] != int64(1080) ||
		result["video_codec"] != "h264" || result["subtitle_stream_count"] != int64(2) {
		t.Fatalf("facts mismatch: %#v", result)
	}
	streams := result["audio_streams"].([]any)
	if len(streams) != 1 {
		t.Fatalf("audio streams: %#v", streams)
	}
	audio := streams[0].(map[string]any)
	if audio["codec"] != "aac" || audio["channels"] != int64(2) || audio["language"] != "jpn" {
		t.Fatalf("audio mismatch: %#v", audio)
	}
	if len(calls) == 0 || calls[0][0] != "ffprobe" {
		t.Fatalf("calls: %#v", calls)
	}
	joined := strings.Join(calls[0], " ")
	for _, wantFlag := range []string{"-print_format", "-show_format", "-show_streams"} {
		if !strings.Contains(joined, wantFlag) {
			t.Fatalf("missing %s in %v", wantFlag, calls[0])
		}
	}
	_ = want
}

func strPtrForTest(s string) *string { return &s }

func TestProbeMissingBinaryRaises(t *testing.T) {
	swapValue(t, &inspect.LookPath, func(string) (string, error) { return "", errors.New("missing") })
	if _, err := inspect.Probe("episode.mkv"); err == nil || !strings.Contains(err.Error(), "ffprobe") {
		t.Fatalf("expected ffprobe error, got %v", err)
	}
}

func TestProbeFailureRaises(t *testing.T) {
	swapValue(t, &inspect.LookPath, func(string) (string, error) { return "ffprobe", nil })
	swapValue(t, &inspect.RunCommand, func(argv []string, timeout time.Duration) (string, string, int, error) {
		return "", "boom", 1, nil
	})
	if _, err := inspect.Probe("episode.mkv"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected boom error, got %v", err)
	}
}

func TestProbeInvalidJSONRaises(t *testing.T) {
	swapValue(t, &inspect.LookPath, func(string) (string, error) { return "ffprobe", nil })
	swapValue(t, &inspect.RunCommand, func(argv []string, timeout time.Duration) (string, string, int, error) {
		return "not json", "", 0, nil
	})
	if _, err := inspect.Probe("episode.mkv"); err == nil || !strings.Contains(err.Error(), "invalid JSON") {
		t.Fatalf("expected invalid JSON error, got %v", err)
	}
}

func TestFramesUsesFractionalPositionsAndSeeksBeforeInput(t *testing.T) {
	var calls [][]string
	swapValue(t, &inspect.LookPath, func(string) (string, error) { return "ffmpeg", nil })
	swapValue(t, &inspect.RunCommand, func(argv []string, timeout time.Duration) (string, string, int, error) {
		calls = append(calls, argv)
		return "", "", 0, nil
	})
	outDir := t.TempDir()
	runtime := 100.0
	outputs, err := inspect.Frames("episode.mkv", []float64{0.0, 0.5, 1.0}, outDir, &runtime)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(outDir, "frame_0.jpg"),
		filepath.Join(outDir, "frame_50.jpg"),
		filepath.Join(outDir, "frame_100.jpg"),
	}
	if len(outputs) != len(want) {
		t.Fatalf("outputs: %v", outputs)
	}
	for i := range want {
		if outputs[i] != want[i] {
			t.Fatalf("outputs[%d] = %s, want %s", i, outputs[i], want[i])
		}
	}
	seekValues := make([]string, 0, len(calls))
	for _, cmd := range calls {
		seekIndex := indexOf(cmd, "-ss")
		inputIndex := indexOf(cmd, "-i")
		if seekIndex < 0 || inputIndex < 0 || seekIndex >= inputIndex {
			t.Fatalf("-ss must precede -i: %v", cmd)
		}
		seekValues = append(seekValues, cmd[seekIndex+1])
		if cmd[indexOf(cmd, "-frames:v")+1] != "1" {
			t.Fatalf("-frames:v must be 1: %v", cmd)
		}
		if !strings.Contains(cmd[indexOf(cmd, "-vf")+1], "640") {
			t.Fatalf("-vf must mention 640: %v", cmd)
		}
	}
	if strings.Join(seekValues, ",") != "0.000,50.000,100.000" {
		t.Fatalf("seek values: %v", seekValues)
	}
}

func indexOf(items []string, target string) int {
	for i, item := range items {
		if item == target {
			return i
		}
	}
	return -1
}

func TestFramesUsesProbeRuntimeWhenNotGiven(t *testing.T) {
	var calls [][]string
	swapValue(t, &inspect.LookPath, func(name string) (string, error) { return name, nil })
	swapValue(t, &inspect.RunCommand, func(argv []string, timeout time.Duration) (string, string, int, error) {
		calls = append(calls, argv)
		if argv[0] == "ffprobe" {
			return probeJSON(t, 0, strPtrForTest("60")), "", 0, nil
		}
		return "", "", 0, nil
	})
	if _, err := inspect.Frames("episode.mkv", []float64{0.25}, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	var ffmpegCmd []string
	for _, cmd := range calls {
		if cmd[0] == "ffmpeg" {
			ffmpegCmd = cmd
		}
	}
	if ffmpegCmd == nil || ffmpegCmd[indexOf(ffmpegCmd, "-ss")+1] != "15.000" {
		t.Fatalf("ffmpeg cmd: %v", ffmpegCmd)
	}
}

func TestFramesMissingFfmpegRaises(t *testing.T) {
	swapValue(t, &inspect.LookPath, func(name string) (string, error) {
		if name == "ffmpeg" {
			return "", errors.New("missing")
		}
		return "ffprobe", nil
	})
	runtime := 10.0
	if _, err := inspect.Frames("episode.mkv", []float64{0.5}, t.TempDir(), &runtime); err == nil || !strings.Contains(err.Error(), "ffmpeg") {
		t.Fatalf("expected ffmpeg error, got %v", err)
	}
}

func TestFramesMissingRuntimeRaises(t *testing.T) {
	swapValue(t, &inspect.LookPath, func(name string) (string, error) { return name, nil })
	swapValue(t, &inspect.RunCommand, func(argv []string, timeout time.Duration) (string, string, int, error) {
		return probeJSON(t, 0, nil), "", 0, nil
	})
	if _, err := inspect.Frames("episode.mkv", []float64{0.5}, t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "runtime unknown") {
		t.Fatalf("expected runtime unknown error, got %v", err)
	}
}

func TestFramesMissingFfprobeWithoutRuntimeRaises(t *testing.T) {
	swapValue(t, &inspect.LookPath, func(name string) (string, error) {
		if name == "ffmpeg" {
			return "ffmpeg", nil
		}
		return "", errors.New("missing")
	})
	if _, err := inspect.Frames("episode.mkv", []float64{0.5}, t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "ffprobe") {
		t.Fatalf("expected ffprobe error, got %v", err)
	}
}

func TestFramesRejectsOutOfRangePosition(t *testing.T) {
	swapValue(t, &inspect.LookPath, func(name string) (string, error) { return name, nil })
	runtime := 10.0
	if _, err := inspect.Frames("episode.mkv", []float64{1.5}, t.TempDir(), &runtime); err == nil || !strings.Contains(err.Error(), "between 0 and 1") {
		t.Fatalf("expected range error, got %v", err)
	}
}

func TestFramesFfmpegFailureRaises(t *testing.T) {
	swapValue(t, &inspect.LookPath, func(name string) (string, error) { return name, nil })
	swapValue(t, &inspect.RunCommand, func(argv []string, timeout time.Duration) (string, string, int, error) {
		if argv[0] == "ffmpeg" {
			return "", "bad seek", 1, nil
		}
		return "", "", 0, nil
	})
	runtime := 10.0
	if _, err := inspect.Frames("episode.mkv", []float64{0.5}, t.TempDir(), &runtime); err == nil || !strings.Contains(err.Error(), "bad seek") {
		t.Fatalf("expected bad seek error, got %v", err)
	}
}

func TestSubtitleStateVerifiedFromProbe(t *testing.T) {
	swapValue(t, &inspect.LookPath, func(string) (string, error) { return "ffprobe", nil })
	swapValue(t, &inspect.RunCommand, func(argv []string, timeout time.Duration) (string, string, int, error) {
		return probeJSON(t, 2, strPtrForTest("10")), "", 0, nil
	})
	state := inspect.SubtitleTrackState("Show S01E01.mkv")
	if state.State != "verified" || state.Reason != "embedded streams: 2" {
		t.Fatalf("state: %#v", state)
	}
}

func TestSubtitleStateProbeZeroStreams(t *testing.T) {
	swapValue(t, &inspect.LookPath, func(string) (string, error) { return "ffprobe", nil })
	swapValue(t, &inspect.RunCommand, func(argv []string, timeout time.Duration) (string, string, int, error) {
		return probeJSON(t, 0, strPtrForTest("10")), "", 0, nil
	})
	state := inspect.SubtitleTrackState("Show [内嵌] S01E01.mkv")
	if state.State != "verified" || state.Reason != "embedded streams: 0" {
		t.Fatalf("state: %#v", state)
	}
}

func TestSubtitleStateInferredFromFilenameTokens(t *testing.T) {
	swapValue(t, &inspect.LookPath, func(string) (string, error) { return "", errors.New("missing") })
	cases := map[string]string{
		"Show SRTx2 S01E01.mkv":    "SRTx2",
		"Show ASSx2 S01E01.mkv":    "ASSx2",
		"Show SRT S01E01.mkv":      "SRT",
		"Show ASS S01E01.mkv":      "ASS",
		"Show 内嵌 S01E01.mkv":        "内嵌",
		"Show 内封 S01E01.mkv":        "内封",
		"Show Sub(EN) S01E01.mkv":  "Sub(",
		"Show CHS&CHT S01E01.mkv":  "CHS&CHT",
		"Show 簡日 S01E01.mkv":        "簡日",
	}
	for name, token := range cases {
		state := inspect.SubtitleTrackState(name)
		if state.State != "inferred" || state.Reason != "filename tag: "+token {
			t.Errorf("%s => %#v, want token %s", name, state, token)
		}
	}
}

func TestSubtitleStateExternalMarkers(t *testing.T) {
	swapValue(t, &inspect.LookPath, func(string) (string, error) { return "", errors.New("missing") })
	for _, name := range []string{"Show 外挂 S01E01.mkv", "Show 外掛 S01E01.mkv"} {
		state := inspect.SubtitleTrackState(name)
		if state.State != "uninferable" || state.Reason != "external-sidecar marker" {
			t.Errorf("%s => %#v", name, state)
		}
	}
}

func TestSubtitleStateNoTag(t *testing.T) {
	swapValue(t, &inspect.LookPath, func(string) (string, error) { return "", errors.New("missing") })
	state := inspect.SubtitleTrackState("Show S01E01.mkv")
	if state.State != "uninferable" || state.Reason != "no tag evidence" {
		t.Fatalf("state: %#v", state)
	}
}

func TestSubtitleStateProbeFailureFallsBack(t *testing.T) {
	swapValue(t, &inspect.LookPath, func(string) (string, error) { return "ffprobe", nil })
	swapValue(t, &inspect.RunCommand, func(argv []string, timeout time.Duration) (string, string, int, error) {
		return "", "probe failed", 1, nil
	})
	state := inspect.SubtitleTrackState("Show [内嵌] S01E01.mkv")
	if state.State != "inferred" || state.Reason != "filename tag: 内嵌" {
		t.Fatalf("state: %#v", state)
	}
}
