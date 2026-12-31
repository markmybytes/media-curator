package classification

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKnownExtensionFastPath(t *testing.T) {
	dir := t.TempDir()
	video := filepath.Join(dir, "episode.mkv")
	if err := os.WriteFile(video, nil, 0o666); err != nil {
		t.Fatal(err)
	}
	c := ClassifyExtension(video)
	if c.Role != RoleVideo || c.Method != "extension" {
		t.Fatalf("got %+v", c)
	}
	if err := ValidateClassification(video, c); err != nil {
		t.Fatal(err)
	}
}

func TestUnknownExtensionStaysUnknown(t *testing.T) {
	dir := t.TempDir()
	candidate := filepath.Join(dir, "episode.bin")
	if err := os.WriteFile(candidate, nil, 0o666); err != nil {
		t.Fatal(err)
	}
	if role := ClassifyExtension(candidate).Role; role != RoleUnknown {
		t.Fatalf("role = %s", role)
	}
}

func TestAgentClassificationProbe(t *testing.T) {
	dir := t.TempDir()
	candidate := filepath.Join(dir, "episode.bin")
	if err := os.WriteFile(candidate, nil, 0o666); err != nil {
		t.Fatal(err)
	}
	conf := 0.8
	c, err := AgentClassification(candidate, RoleVideo, &conf, nil)
	if err != nil {
		t.Fatal(err)
	}
	orig := ProbeRoleFunc
	defer func() { ProbeRoleFunc = orig }()
	ProbeRoleFunc = func(string) (MediaRole, error) { return RoleVideo, nil }
	if err := ValidateClassification(candidate, c); err != nil {
		t.Fatal(err)
	}

	ProbeRoleFunc = func(string) (MediaRole, error) { return RoleAudio, nil }
	err = ValidateClassification(candidate, c)
	if err == nil || !strings.Contains(err.Error(), "ffprobe detected audio") {
		t.Fatalf("err = %v", err)
	}
}

func TestInvalidConfidenceRejected(t *testing.T) {
	conf := 2.0
	_, err := AgentClassification(filepath.Join("file.bin"), RoleVideo, &conf, nil)
	if err == nil || !strings.Contains(err.Error(), "confidence") {
		t.Fatalf("err = %v", err)
	}
}

func TestAgentUnknownRoleRejected(t *testing.T) {
	_, err := AgentClassification("x.bin", RoleUnknown, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "concrete role") {
		t.Fatalf("err = %v", err)
	}
}

func TestTimeoutErrorMatchesSubprocessTimeoutExpired(t *testing.T) {
	argv := []string{"ffprobe", "-v", "error", "-show_entries", "stream=codec_type", "-of", "json", `C:\media\clip.bin`}
	got := formatPopenTimeout(argv, 30)
	want := `Command '['ffprobe', '-v', 'error', '-show_entries', 'stream=codec_type', '-of', 'json', 'C:\\media\\clip.bin']' timed out after 30 seconds`
	if got != want {
		t.Fatalf("timeout text = %q, want %q", got, want)
	}
	err := newErr("ffprobe failed for %s: %s", "clip.bin", got)
	if !strings.HasPrefix(err.Error(), "ffprobe failed for clip.bin: Command '['ffprobe', '-v', 'error'") {
		t.Fatalf("wrapped err = %q", err.Error())
	}
}
