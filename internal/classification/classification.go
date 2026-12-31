// Package classification ports media_curator/classification.py.
package classification

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/markmybytes/media-curator/internal/media"
)

// MediaRole mirrors MediaRole StrEnum.
type MediaRole string

const (
	RoleVideo    MediaRole = "video"
	RoleAudio    MediaRole = "audio"
	RoleSubtitle MediaRole = "subtitle"
	RoleExtra    MediaRole = "extra"
	RoleIgnore   MediaRole = "ignore"
	RoleUnknown  MediaRole = "unknown"
)

// ClassificationError mirrors classification.ClassificationError.
type ClassificationError struct{ Message string }

func (e *ClassificationError) Error() string { return e.Message }

func newErr(format string, args ...any) error {
	return &ClassificationError{Message: fmt.Sprintf(format, args...)}
}

// FileClassification mirrors the frozen dataclass.
type FileClassification struct {
	Path       string
	Role       MediaRole
	Method     string
	Confidence *float64
	Reason     *string
}

// ClassifyExtension classifies a known extension without inspecting contents.
func ClassifyExtension(path string) FileClassification {
	role := RoleUnknown
	switch {
	case media.IsVideo(path):
		role = RoleVideo
	case media.IsAudio(path):
		role = RoleAudio
	case media.IsSubtitle(path):
		role = RoleSubtitle
	}
	return FileClassification{Path: path, Role: role, Method: "extension"}
}

// AgentClassification records an agent-proposed role for validation.
func AgentClassification(path string, role MediaRole, confidence *float64, reason *string) (FileClassification, error) {
	if role == RoleUnknown {
		return FileClassification{}, newErr("agent classification must propose a concrete role")
	}
	if confidence != nil && (*confidence < 0 || *confidence > 1) {
		return FileClassification{}, newErr("confidence must be between 0 and 1")
	}
	return FileClassification{Path: path, Role: role, Method: "agent", Confidence: confidence, Reason: reason}, nil
}

// ProbeRole detects media role with ffprobe when available.
func ProbeRole(path string) (MediaRole, error) {
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil || ffprobe == "" {
		return "", newErr("ffprobe is required to validate unknown file types")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	argv := []string{ffprobe, "-v", "error", "-show_entries", "stream=codec_type", "-of", "json", path}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, runErr := cmd.Output()
	if runErr != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", newErr("ffprobe failed for %s: %s", path, formatPopenTimeout(argv, 30))
		}
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			return "", newErr("ffprobe failed for %s: %s", path, strings.TrimSpace(stderr.String()))
		}
		return "", newErr("ffprobe failed for %s: %s", path, runErr.Error())
	}
	var value any
	if err := json.Unmarshal(out, &value); err != nil {
		return "", newErr("ffprobe returned invalid JSON for %s", path)
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return "", newErr("ffprobe returned no streams for %s", path)
	}
	streams, ok := obj["streams"].([]any)
	if !ok {
		return "", newErr("ffprobe returned no streams for %s", path)
	}
	codecTypes := map[string]bool{}
	for _, raw := range streams {
		stream, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if ct, ok := stream["codec_type"].(string); ok {
			codecTypes[ct] = true
		}
	}
	if codecTypes["video"] {
		return RoleVideo, nil
	}
	if codecTypes["audio"] {
		return RoleAudio, nil
	}
	if codecTypes["subtitle"] {
		return RoleSubtitle, nil
	}
	return "", newErr("ffprobe found no supported media stream in %s", path)
}

// ProbeRoleFunc is a test hook for ProbeRole.
var ProbeRoleFunc = ProbeRole

func pythonStringRepr(value string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range value {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '\'':
			b.WriteString(`\'`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

func formatPopenTimeout(argv []string, seconds int) string {
	parts := make([]string, len(argv))
	for i, arg := range argv {
		parts[i] = pythonStringRepr(arg)
	}
	return fmt.Sprintf("Command '[%s]' timed out after %d seconds", strings.Join(parts, ", "), seconds)
}

// ValidateClassification validates a classification before any file operation.
func ValidateClassification(path string, classification FileClassification) error {
	if classification.Path != path {
		return newErr("classification path does not match the requested file")
	}
	if !isRegularFile(path) {
		return newErr("not a file: %s", path)
	}
	if classification.Role == RoleUnknown {
		return newErr("unknown file role: %s", path)
	}
	if classification.Method == "agent" &&
		(classification.Role == RoleVideo || classification.Role == RoleAudio || classification.Role == RoleSubtitle) {
		detected, err := ProbeRoleFunc(path)
		if err != nil {
			return err
		}
		if detected != classification.Role {
			return newErr("agent proposed %s, ffprobe detected %s", classification.Role, detected)
		}
	}
	return nil
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
