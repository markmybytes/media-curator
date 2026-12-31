// Package inspect ports media_curator/features/inspect.py: ffprobe facts,
// ffmpeg frame extraction and the three-state subtitle assessment.
package inspect

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/markmybytes/media-curator/internal/output"
)

const (
	ProbeTimeout  = 30 * time.Second
	FFmpegTimeout = 60 * time.Second
)

// InspectError is raised when ffprobe/ffmpeg is missing or fails.
type InspectError struct{ Message string }

func (e *InspectError) Error() string { return e.Message }

func inspectErr(format string, args ...any) error {
	return &InspectError{Message: fmt.Sprintf(format, args...)}
}

// Embedded-subtitle filename tag vocabulary lives here only.
var embeddedTags = []string{
	"SRTx2", "ASSx2", "SRT", "ASS", "内嵌", "内封", "Sub(", "CHS&CHT", "簡日",
}

var externalTags = []string{"外挂", "外掛"}

// LookPath is a test hook for shutil.which.
var LookPath = exec.LookPath

// RunCommand is a test hook for subprocess.run: returns stdout, stderr, exit code.
var RunCommand = func(argv []string, timeout time.Duration) (string, string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return stdout.String(), stderr.String(), -1, fmt.Errorf("timed out after %s", timeout)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return stdout.String(), stderr.String(), exitErr.ExitCode(), nil
		}
		return stdout.String(), stderr.String(), -1, err
	}
	return stdout.String(), stderr.String(), 0, nil
}

// AudioStream is one audio stream fact.
type AudioStream struct {
	Codec    *string
	Channels *int64
	Language *string
}

func (a AudioStream) toObject() output.Object {
	var codec, channels, language any
	if a.Codec != nil {
		codec = *a.Codec
	}
	if a.Channels != nil {
		channels = *a.Channels
	}
	if a.Language != nil {
		language = *a.Language
	}
	return output.Obj("codec", codec, "channels", channels, "language", language)
}

// Facts is the normalized probe result.
type Facts struct {
	RuntimeSeconds      *float64
	Width               *int64
	Height              *int64
	VideoCodec          *string
	AudioStreams        []AudioStream
	SubtitleStreamCount int64
}

// ToObject renders Facts in the Python key order.
func (f Facts) ToObject() output.Object {
	var runtime, width, height, codec any
	if f.RuntimeSeconds != nil {
		runtime = *f.RuntimeSeconds
	}
	if f.Width != nil {
		width = *f.Width
	}
	if f.Height != nil {
		height = *f.Height
	}
	if f.VideoCodec != nil {
		codec = *f.VideoCodec
	}
	streams := make([]any, 0, len(f.AudioStreams))
	for _, item := range f.AudioStreams {
		streams = append(streams, item.toObject())
	}
	return output.Obj(
		"runtime_seconds", runtime,
		"width", width,
		"height", height,
		"video_codec", codec,
		"audio_streams", streams,
		"subtitle_stream_count", f.SubtitleStreamCount,
	)
}

// SubtitleState is the three-state embedded-subtitle assessment.
type SubtitleState struct {
	State  string
	Reason string
}

// ProbeAvailable reports whether ffprobe is on PATH.
func ProbeAvailable() bool {
	_, err := LookPath("ffprobe")
	return err == nil
}

func asMap(value any) (map[string]any, bool) {
	switch t := value.(type) {
	case map[string]any:
		return t, true
	case output.Object:
		return t.ToMap(), true
	}
	return nil, false
}

func floatOrNone(value any) *float64 {
	switch t := value.(type) {
	case bool:
		return nil
	case int64:
		f := float64(t)
		return &f
	case float64:
		return &t
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		if err != nil {
			return nil
		}
		return &parsed
	}
	return nil
}

func intOrNone(value any) *int64 {
	switch t := value.(type) {
	case int64:
		v := t
		return &v
	case int:
		v := int64(t)
		return &v
	}
	return nil
}

func stringOrNone(value any) *string {
	if s, ok := value.(string); ok {
		return &s
	}
	return nil
}

// Probe extracts normalized metadata for path using ffprobe.
func Probe(path string) (Facts, error) {
	ffprobe, err := LookPath("ffprobe")
	if err != nil || ffprobe == "" {
		return Facts{}, inspectErr("ffprobe is not available on PATH")
	}
	argv := []string{
		ffprobe, "-v", "error", "-print_format", "json",
		"-show_format", "-show_streams", path,
	}
	stdout, stderr, code, runErr := RunCommand(argv, ProbeTimeout)
	if runErr != nil {
		return Facts{}, inspectErr("ffprobe failed for %s: %s", path, runErr.Error())
	}
	if code != 0 {
		return Facts{}, inspectErr("ffprobe failed for %s: %s", path, strings.TrimSpace(stderr))
	}
	decoded, decodeErr := output.Decode([]byte(stdout))
	if decodeErr != nil {
		return Facts{}, inspectErr("ffprobe returned invalid JSON for %s", path)
	}
	root, ok := asMap(decoded)
	if !ok {
		return Facts{}, inspectErr("ffprobe returned no data for %s", path)
	}
	var streams []map[string]any
	if rawStreams, ok := root["streams"].([]any); ok {
		for _, item := range rawStreams {
			if stream, ok := asMap(item); ok {
				streams = append(streams, stream)
			}
		}
	}
	fmtMap := map[string]any{}
	if rawFormat, ok := asMap(root["format"]); ok {
		fmtMap = rawFormat
	}
	var video map[string]any
	audioStreams := make([]AudioStream, 0)
	var subtitleCount int64
	for _, stream := range streams {
		codecType, _ := stream["codec_type"].(string)
		switch codecType {
		case "video":
			if video == nil {
				video = stream
			}
		case "audio":
			audioStreams = append(audioStreams, AudioStream{
				Codec:    stringOrNone(stream["codec_name"]),
				Channels: intOrNone(stream["channels"]),
				Language: stringOrNone(stream["language"]),
			})
		case "subtitle":
			subtitleCount++
		}
	}
	facts := Facts{
		RuntimeSeconds:      floatOrNone(fmtMap["duration"]),
		AudioStreams:        audioStreams,
		SubtitleStreamCount: subtitleCount,
	}
	if video != nil {
		facts.Width = intOrNone(video["width"])
		facts.Height = intOrNone(video["height"])
		facts.VideoCodec = stringOrNone(video["codec_name"])
	}
	return facts, nil
}

// pyRound mirrors Python round() for positive values (banker's rounding).
func pyRound(value float64) int64 {
	floor := int64(value)
	frac := value - float64(floor)
	switch {
	case frac > 0.5:
		return floor + 1
	case frac < 0.5:
		return floor
	default:
		if floor%2 == 0 {
			return floor
		}
		return floor + 1
	}
}

// Frames extracts JPEG frames at fractional runtime positions (0.0-1.0).
func Frames(path string, positions []float64, outDir string, runtimeSeconds *float64) ([]string, error) {
	ffmpeg, err := LookPath("ffmpeg")
	if err != nil || ffmpeg == "" {
		return nil, inspectErr("ffmpeg is not available on PATH")
	}
	runtime := runtimeSeconds
	if runtime == nil {
		facts, probeErr := Probe(path)
		if probeErr != nil {
			return nil, probeErr
		}
		runtime = facts.RuntimeSeconds
	}
	if runtime == nil || *runtime <= 0 {
		return nil, inspectErr("runtime unknown for %s", path)
	}
	for _, position := range positions {
		if position < 0 || position > 1 {
			return nil, fmt.Errorf("frame position must be between 0 and 1: %v", position)
		}
	}
	if err := os.MkdirAll(outDir, 0o777); err != nil {
		return nil, err
	}
	outputs := make([]string, 0, len(positions))
	for _, position := range positions {
		seconds := *runtime * position
		outPath := filepath.Join(outDir, fmt.Sprintf("frame_%d.jpg", pyRound(position*100)))
		argv := []string{
			ffmpeg, "-y", "-v", "error", "-ss", fmt.Sprintf("%.3f", seconds),
			"-i", path, "-frames:v", "1", "-vf", "scale=w='min(640,iw)':h=-2", outPath,
		}
		_, stderr, code, runErr := RunCommand(argv, FFmpegTimeout)
		if runErr != nil {
			return nil, inspectErr("ffmpeg failed for %s: %s", path, runErr.Error())
		}
		if code != 0 {
			return nil, inspectErr("ffmpeg failed for %s: %s", path, strings.TrimSpace(stderr))
		}
		outputs = append(outputs, outPath)
	}
	return outputs, nil
}

// SubtitleTrackState assesses embedded subtitles from ffprobe, falling back to
// filename tags. Never raises on a missing ffprobe binary.
func SubtitleTrackState(path string) SubtitleState {
	if ProbeAvailable() {
		if facts, err := Probe(path); err == nil {
			return SubtitleState{State: "verified", Reason: fmt.Sprintf("embedded streams: %d", facts.SubtitleStreamCount)}
		}
	}
	name := filepath.Base(path)
	lowered := strings.ToLower(name)
	for _, token := range embeddedTags {
		if strings.Contains(lowered, strings.ToLower(token)) {
			return SubtitleState{State: "inferred", Reason: "filename tag: " + token}
		}
	}
	for _, tag := range externalTags {
		if strings.Contains(name, tag) {
			return SubtitleState{State: "uninferable", Reason: "external-sidecar marker"}
		}
	}
	return SubtitleState{State: "uninferable", Reason: "no tag evidence"}
}
