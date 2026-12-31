// Package cli is the cobra command tree for the media-curator executable.
package cli

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/notion"
	"github.com/markmybytes/media-curator/internal/output"
	"github.com/markmybytes/media-curator/internal/qbittorrent"
	"github.com/markmybytes/media-curator/internal/workspace"
)

// Execute runs the CLI and returns the process exit code.
func Execute(version string) int {
	return RunCLI(os.Args[1:], os.Stdout, os.Stderr, version)
}

type usageError struct{ message string }

func (e usageError) Error() string { return e.message }

var errAborted = errors.New("aborted")

var knownCommands = map[string]bool{
	"status": true, "inventory": true, "qbittorrent": true, "notion": true, "task": true,
	"diff": true, "probe": true, "frames": true, "preflight": true, "init": true, "context": true,
}

// app carries output streams, the exit code and the version string.
type app struct {
	out     io.Writer
	err     io.Writer
	exit    int
	version string
}

// RunCLI executes one argument vector against explicit streams.
func RunCLI(args []string, out, errOut io.Writer, version string) int {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") && args[0] != "help" && !knownCommands[args[0]] {
		fmt.Fprintf(errOut, "mc: error: argument command: invalid choice: '%s' (choose from 'status', 'inventory', 'qbittorrent', 'notion', 'task', 'diff', 'probe', 'frames', 'preflight', 'init', 'context')\n", args[0])
		return 2
	}
	a := &app{out: out, err: errOut, version: version}
	root := a.newRoot()
	root.SetArgs(args)
	root.SetOut(out)
	root.SetErr(errOut)
	err := root.Execute()
	if err == nil {
		return a.exit
	}
	var usage usageError
	if errors.As(err, &usage) {
		fmt.Fprintln(errOut, usage.message)
		if a.exit != 0 {
			return a.exit
		}
		return 2
	}
	if errors.Is(err, errAborted) {
		return 1
	}
	message := err.Error()
	if strings.HasPrefix(message, "unknown command \"") {
		parts := strings.SplitN(message, "\"", 3)
		if len(parts) >= 2 {
			message = "argument command: invalid choice: '" + parts[1] + "'"
		}
	}
	fmt.Fprintln(errOut, message)
	if a.exit != 0 {
		return a.exit
	}
	return 2
}

func (a *app) emit(payload output.Object) {
	if err := output.Emit(a.out, payload); err != nil {
		fmt.Fprintln(a.err, err.Error())
	}
}

func (a *app) emitError(err error) {
	a.emit(output.Obj("errors", []any{err.Error()}))
}

func (a *app) emitJob(payload output.Object, jobPath *string) {
	if jobPath != nil {
		payload.Set("job", *jobPath)
	}
	a.emit(payload)
}

// failEmits emits {"errors":[msg]} and returns exit 1.
func (a *app) failEmits(err error) int {
	a.emitError(err)
	return 1
}

// run wraps a handler: usage errors propagate (exit 2), other errors emit.
func (a *app) run(fn func(cmd *cobra.Command, args []string) (int, error)) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		code, err := fn(cmd, args)
		if err != nil {
			var usage usageError
			if errors.As(err, &usage) {
				return err
			}
			a.emitError(err)
			a.exit = 1
			return nil
		}
		a.exit = code
		return nil
	}
}

func (a *app) newRoot() *cobra.Command {
	var showVersion bool
	var root *cobra.Command
	root = &cobra.Command{
		Use:           "mc",
		Short:         "Deterministic media organization worker",
		Long:          "Deterministic media organization worker",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if showVersion {
				fmt.Fprintln(a.out, a.version)
				a.exit = 0
				return nil
			}
			if err := a.loadShareEnv(cmd); err != nil {
				a.emitError(fmt.Errorf("Failed to read .env: %s", err))
				a.exit = 1
				return errAborted
			}
			_ = cmd.Help()
			a.exit = 0
			return nil
		},
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			if cmd == root {
				return nil
			}
			if cmd.Name() == "preflight" && cmd.Parent() == root {
				return nil
			}
			if err := a.loadShareEnv(cmd); err != nil {
				a.emitError(fmt.Errorf("Failed to read .env: %s", err))
				a.exit = 1
				return errAborted
			}
			return nil
		},
	}
	root.Flags().BoolVar(&showVersion, "version", false, "Show the version and exit")
	a.addCommands(root)
	root.CompletionOptions.DisableDefaultCmd = true
	return root
}

func lookupFlag(cmd *cobra.Command, name string) *pflag.Flag {
	if f := cmd.Flags().Lookup(name); f != nil {
		return f
	}
	if f := cmd.InheritedFlags().Lookup(name); f != nil {
		return f
	}
	return cmd.PersistentFlags().Lookup(name)
}

func pathFlagPtr(cmd *cobra.Command, name string) *string {
	f := lookupFlag(cmd, name)
	if f == nil {
		return nil
	}
	pf, ok := f.Value.(*pathFlag)
	if !ok || !pf.present {
		return nil
	}
	value := pf.value
	return &value
}

// loadShareEnv loads <runtime_root>/.media-curator/.env without overriding real env.
func (a *app) loadShareEnv(cmd *cobra.Command) error {
	runtimeRoot, _ := workspace.RuntimeRootFrom(pathFlagPtr(cmd, "runtime-root"))
	if runtimeRoot == "" {
		return nil
	}
	info, err := os.Stat(runtimeRoot)
	if err != nil || !info.IsDir() {
		return nil
	}
	path := filepath.Join(runtimeRoot, ".media-curator", ".env")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, rawLine := range splitEnvLines(string(data)) {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(line[len("export "):])
		}
		key, value, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if len(value) >= 2 && value[0] == value[len(value)-1] && (value[0] == '\'' || value[0] == '"') {
			value = value[1 : len(value)-1]
		}
		if key != "" && os.Getenv(key) == "" {
			_ = os.Setenv(key, value)
		}
	}
	return nil
}

func splitEnvLines(text string) []string {
	if text == "" {
		return nil
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

var runtimeRootFrom = workspace.RuntimeRootFrom

func configRuntimeRoot(cmd *cobra.Command) (*string, string) {
	root, source := runtimeRootFrom(pathFlagPtr(cmd, "runtime-root"))
	if root == "" {
		return nil, source
	}
	value := root
	return &value, source
}

func requireFlags(cmd *cobra.Command, names ...string) error {
	missing := make([]string, 0)
	for _, name := range names {
		f := lookupFlag(cmd, name)
		if f == nil || !f.Changed {
			missing = append(missing, "--"+name)
		}
	}
	if len(missing) > 0 {
		return usageError{message: "the following arguments are required: " + strings.Join(missing, ", ")}
	}
	return nil
}

// ---- flag value types ----

type pathFlag struct {
	value   string
	present bool
}

func (f *pathFlag) String() string { return f.value }
func (f *pathFlag) Type() string   { return "path" }
func (f *pathFlag) Set(v string) error {
	f.value = workspace.NormalizePath(v)
	f.present = true
	return nil
}

type nonEmptyFlag struct {
	value   string
	present bool
}

func (f *nonEmptyFlag) String() string { return f.value }
func (f *nonEmptyFlag) Type() string   { return "string" }
func (f *nonEmptyFlag) Set(v string) error {
	if strings.TrimSpace(v) == "" {
		return errors.New("must not be empty")
	}
	f.value = v
	f.present = true
	return nil
}

type qbitRootFlag struct {
	value   string
	present bool
}

func (f *qbitRootFlag) String() string { return f.value }
func (f *qbitRootFlag) Type() string   { return "string" }
func (f *qbitRootFlag) Set(v string) error {
	if strings.TrimSpace(v) == "" {
		return errors.New("must not be empty")
	}
	f.value = workspace.StripTrailingSeparators(v)
	f.present = true
	return nil
}

type positiveIntFlag struct {
	value   int
	present bool
}

func (f *positiveIntFlag) String() string {
	if !f.present {
		return ""
	}
	return strconv.Itoa(f.value)
}
func (f *positiveIntFlag) Type() string { return "int" }
func (f *positiveIntFlag) Set(v string) error {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 1 {
		return fmt.Errorf("must be a positive integer: %s", v)
	}
	f.value = n
	f.present = true
	return nil
}

var jobSuffixPattern = regexp.MustCompile(`^[a-z0-9]{1,8}(-[a-z0-9]{1,8})*$`)

const jobSuffixMaxLength = 16

type jobSuffixFlag struct {
	value   string
	present bool
}

func (f *jobSuffixFlag) String() string { return f.value }
func (f *jobSuffixFlag) Type() string   { return "string" }
func (f *jobSuffixFlag) Set(v string) error {
	if len(v) > jobSuffixMaxLength || !jobSuffixPattern.MatchString(v) {
		return errors.New("job suffix must be lowercase letters/digits separated by hyphens, max 16 characters")
	}
	f.value = v
	f.present = true
	return nil
}

type framePositionsFlag struct {
	values  []float64
	present bool
}

func (f *framePositionsFlag) String() string { return "25,50,75" }
func (f *framePositionsFlag) Type() string   { return "positions" }
func (f *framePositionsFlag) Set(raw string) error {
	parts := strings.Split(raw, ",")
	out := make([]float64, 0, len(parts))
	for _, part := range parts {
		if strings.TrimSpace(part) == "" {
			continue
		}
		n, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
		if err != nil {
			return fmt.Errorf("invalid frame positions: %s", raw)
		}
		out = append(out, n)
	}
	if len(out) == 0 {
		return fmt.Errorf("frame percentages must be positive and <= 100: %s", raw)
	}
	for _, n := range out {
		if math.IsNaN(n) || !(n > 0 && n <= 100) {
			return fmt.Errorf("frame percentages must be positive and <= 100: %s", raw)
		}
	}
	positions := make([]float64, 0, len(out))
	for _, n := range out {
		positions = append(positions, n/100.0)
	}
	f.values = positions
	f.present = true
	return nil
}

type choiceFlag struct {
	value   string
	choices []string
	present bool
}

func newChoiceFlag(defaultValue string, choices ...string) *choiceFlag {
	return &choiceFlag{value: defaultValue, choices: choices}
}

func (f *choiceFlag) String() string { return f.value }
func (f *choiceFlag) Type() string   { return "string" }
func (f *choiceFlag) Set(v string) error {
	for _, choice := range f.choices {
		if choice == v {
			f.value = v
			f.present = true
			return nil
		}
	}
	quoted := make([]string, 0, len(f.choices))
	for _, choice := range f.choices {
		quoted = append(quoted, output.Repr(choice))
	}
	return fmt.Errorf("invalid choice: %s (choose from %s)", output.Repr(v), strings.Join(quoted, ", "))
}

func invalidChoice(argName, value string, choices []string) error {
	quoted := make([]string, 0, len(choices))
	for _, choice := range choices {
		quoted = append(quoted, "'"+choice+"'")
	}
	return usageError{message: fmt.Sprintf(
		"argument %s: invalid choice: '%s' (choose from %s)", argName, value, strings.Join(quoted, ", "))}
}

// ---- client boundary ----

type notionAPI interface {
	QueryDataSource(dataSourceID string, opts notion.QueryOptions) (map[string]any, error)
	GetPage(pageID string) (map[string]any, error)
	UpdatePageProperties(pageID string, properties map[string]any) (map[string]any, error)
	CreatePage(dataSourceID string, properties map[string]any) (map[string]any, error)
	ListRows(dataSourceID string, filter any, limit *int) (output.Object, error)
}

type qbitAPI interface {
	Torrents(hashes []string) ([]qbittorrent.TorrentStatus, error)
	TorrentFiles(torrentHash string) ([]qbittorrent.TorrentFile, error)
	ExportTorrent(torrentHash, destination string) error
}

var (
	newNotionClient = func() (notionAPI, error) {
		token := os.Getenv("MC_NOTION_TOKEN")
		if token == "" {
			return nil, errors.New("MC_NOTION_TOKEN is required")
		}
		return notion.NewNotionClient(notion.NotionConfig{Token: token}), nil
	}
	newQBitClient = func() (qbitAPI, error) {
		cfg, err := qbitConfigFromEnv()
		if err != nil {
			return nil, err
		}
		return qbittorrent.NewQBitClient(cfg)
	}
)

func envOrEmpty(name string) string { return os.Getenv(name) }

func qbitConfigFromEnv() (qbittorrent.QBitConfig, error) {
	baseURL := envOrEmpty("MC_QBIT_URL")
	if baseURL == "" {
		return qbittorrent.QBitConfig{}, errors.New("MC_QBIT_URL is required")
	}
	appAuth := envOrEmpty("MC_QBIT_AUTH")
	if appAuth == "" {
		appAuth = "auto"
	}
	return qbittorrent.QBitConfig{
		BaseURL:       baseURL,
		AppAuth:       appAuth,
		APIKey:        envOrEmpty("MC_QBIT_API_KEY"),
		Username:      envOrEmpty("MC_QBIT_USER"),
		Password:      envOrEmpty("MC_QBIT_PASSWORD"),
		ProxyUser:     envOrEmpty("MC_QBIT_PROXY_USER"),
		ProxyPassword: envOrEmpty("MC_QBIT_PROXY_PASSWORD"),
	}, nil
}

func notionDataSourceID() (string, error) {
	value := envOrEmpty("MC_NOTION_DATA_SOURCE_ID")
	if value == "" {
		return "", errors.New("MC_NOTION_DATA_SOURCE_ID is required")
	}
	return value, nil
}

// stringSliceAppend collects repeatable flags preserving order.
type stringListFlag struct{ values []string }

func (f *stringListFlag) String() string { return strings.Join(f.values, ",") }
func (f *stringListFlag) Type() string   { return "strings" }
func (f *stringListFlag) Set(v string) error {
	f.values = append(f.values, v)
	return nil
}

func pairsPayload(pairs []fileops.Pair) []any {
	out := make([]any, 0, len(pairs))
	for _, pair := range pairs {
		out = append(out, output.Obj("source", pair.Source, "destination", pair.Destination))
	}
	return out
}

func stringsPayload(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}
