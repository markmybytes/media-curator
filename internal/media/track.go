package media

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// SubtitleState mirrors features/inspect.py SubtitleState.
type SubtitleState struct {
	State  string
	Reason string
}

var embeddedTags = []string{
	"SRTx2", "ASSx2", "SRT", "ASS", "内嵌", "内封", "Sub(", "CHS&CHT", "簡日",
}

var externalTags = []string{"外挂", "外掛"}

// SubtitleTrackStateFor ports inspect.subtitle_track_state: a successful
// ffprobe is authoritative, otherwise filename tags infer the state.
func SubtitleTrackStateFor(path string) (SubtitleState, error) {
	if ffprobe, err := exec.LookPath("ffprobe"); err == nil && ffprobe != "" {
		if count, ok := probeSubtitleCount(path); ok {
			return SubtitleState{State: "verified", Reason: fmt.Sprintf("embedded streams: %d", count)}, nil
		}
	}
	base := filepath.Base(path)
	lowered := strings.ToLower(base)
	for _, token := range embeddedTags {
		if strings.Contains(lowered, strings.ToLower(token)) {
			return SubtitleState{State: "inferred", Reason: "filename tag: " + token}, nil
		}
	}
	for _, tag := range externalTags {
		if strings.Contains(base, tag) {
			return SubtitleState{State: "uninferable", Reason: "external-sidecar marker"}, nil
		}
	}
	return SubtitleState{State: "uninferable", Reason: "no tag evidence"}, nil
}

func probeSubtitleCount(path string) (int, bool) {
	cmd := exec.Command("ffprobe", "-v", "error", "-print_format", "json", "-show_format", "-show_streams", path)
	out, err := cmd.Output()
	if err != nil {
		return 0, false
	}
	// Minimal JSON scan for codec_type == "subtitle"; avoids pulling in full
	// probe normalization for the count-only label path.
	var count int
	text := string(out)
	idx := 0
	for {
		i := strings.Index(text[idx:], `"codec_type"`)
		if i < 0 {
			break
		}
		i += idx
		rest := text[i+len(`"codec_type"`):]
		rest = strings.TrimLeft(rest, " \t\r\n:")
		if strings.HasPrefix(rest, `"subtitle"`) {
			count++
		}
		idx = i + len(`"codec_type"`)
	}
	return count, true
}
