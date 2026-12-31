package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/markmybytes/media-curator/internal/classification"
	ctxpkg "github.com/markmybytes/media-curator/internal/context"
	"github.com/markmybytes/media-curator/internal/diff"
	"github.com/markmybytes/media-curator/internal/fileops"
	initpkg "github.com/markmybytes/media-curator/internal/init"
	"github.com/markmybytes/media-curator/internal/inspect"
	"github.com/markmybytes/media-curator/internal/notion"
	"github.com/markmybytes/media-curator/internal/output"
	"github.com/markmybytes/media-curator/internal/preflight"
	"github.com/markmybytes/media-curator/internal/qbittorrent"
	statuspkg "github.com/markmybytes/media-curator/internal/status"
)

var (
	probeFunc   = inspect.Probe
	framesFunc  = inspect.Frames
	tempDirFunc = os.TempDir
)

func (a *app) addCommands(root *cobra.Command) {
	root.AddCommand(
		a.preflightCmd(),
		a.statusCmd(),
		a.initCmd(),
		a.contextCmd(),
		a.inventoryCmd(),
		a.diffCmd(),
		a.probeCmd(),
		a.framesCmd(),
		a.qbittorrentCmd(),
		a.notionCmd(),
		a.taskCmd(),
	)
}

func (a *app) preflightCmd() *cobra.Command {
	rt := &pathFlag{}
	var live bool
	cmd := &cobra.Command{
		Use:   "preflight",
		Short: "Check this host's runtime data root setup (read-only)",
		Long:  "Check this host's runtime data root setup (read-only)",
		Args:  cobra.NoArgs,
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			payload := preflight.Run(preflight.Options{
				RuntimeRootFlag: pathFlagPtr(cmd, "runtime-root"),
				Live:            live,
			})
			a.emit(payload)
			config_missing := false
			if contractVal, ok := payload.Get("config"); ok {
				if contract, isObj := contractVal.(output.Object); isObj {
					if missingVal, exists := contract.Get("missing"); exists {
						if list, isList := missingVal.([]any); isList && len(list) > 0 {
							config_missing = true
						}
					}
				}
			}
			stateVal, _ := payload.Get("state")
			state, _ := stateVal.(string)
			if state == "ready" && !config_missing {
				return 0, nil
			}
			return 1, nil
		}),
	}
	cmd.Flags().Var(rt, "runtime-root", "Runtime data root directory (optional)")
	cmd.Flags().BoolVar(&live, "live", false, "Run live Notion and qBittorrent pings (optional)")
	return cmd
}

func optStrChanged(cmd *cobra.Command, name string) *string {
	f := lookupFlag(cmd, name)
	if f == nil || !f.Changed {
		return nil
	}
	v := f.Value.String()
	return &v
}

func nullableString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func (a *app) statusCmd() *cobra.Command {
	rt := &pathFlag{}
	source := newChoiceFlag("all", "all", "notion", "qbittorrent", "job")
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show job and source status",
		Long:  "Show job and source status",
		Args:  cobra.NoArgs,
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			selected := source.value
			var notionClient statuspkg.NotionClient
			dataSourceID := ""
			var qbitClient statuspkg.QBitClient
			sourceErrors := make([]string, 0)
			if selected == "all" || selected == "notion" {
				client, err := newNotionClient()
				if err != nil {
					sourceErrors = append(sourceErrors, err.Error())
				} else {
					ds, dsErr := notionDataSourceID()
					if dsErr != nil {
						sourceErrors = append(sourceErrors, dsErr.Error())
					} else {
						notionClient = client
						dataSourceID = ds
					}
				}
			}
			if selected == "all" || selected == "qbittorrent" {
				client, err := newQBitClient()
				if err != nil {
					sourceErrors = append(sourceErrors, err.Error())
				} else {
					qbitClient = client
				}
			}
			runtimeRoot, _ := configRuntimeRoot(cmd)
			jobFlag := optStrChanged(cmd, "job")
			if (selected == "all" || selected == "job") && jobFlag == nil && runtimeRoot == nil {
				sourceErrors = append(sourceErrors, "job source requires --job, --runtime-root or runtime_root in config.json")
			}
			opts := statuspkg.Options{
				RuntimeRoot:   runtimeRoot,
				JobPath:       jobFlag,
				Stage:         optStrChanged(cmd, "stage"),
				NotionStatus:  optStrChanged(cmd, "notion-status"),
				QbitState:     optStrChanged(cmd, "qbit-state"),
				NotionClient:  notionClient,
				QbitClient:    qbitClient,
				DataSourceID:  dataSourceID,
				IncludeNotion: selected == "all" || selected == "notion",
				IncludeQbit:   selected == "all" || selected == "qbittorrent",
				IncludeJobs:   selected == "all" || selected == "job",
			}
			report := collectStatusFunc(opts)
			payload := report.ToDict()
			existing := make([]any, 0, len(report.Errors)+len(sourceErrors))
			for _, item := range report.Errors {
				existing = append(existing, item)
			}
			for _, item := range sourceErrors {
				existing = append(existing, item)
			}
			payload.Set("errors", existing)
			a.emit(payload)
			if len(existing) > 0 {
				return 1, nil
			}
			return 0, nil
		}),
	}
	cmd.Flags().String("job", "", "Job JSON file (optional)")
	cmd.Flags().Var(rt, "runtime-root", "Runtime data root directory (optional)")
	cmd.Flags().String("stage", "", "Filter jobs by stage (optional)")
	cmd.Flags().String("notion-status", "", "Filter Notion rows by Status value (optional)")
	cmd.Flags().String("qbit-state", "", "Filter torrents by qBittorrent state (optional)")
	cmd.Flags().Var(source, "source", "Sources to query: all, notion, qbittorrent, or job (default: all, optional)")
	return cmd
}

func (a *app) initCmd() *cobra.Command {
	rt := &pathFlag{}
	qbitMount := &pathFlag{}
	qbitRoot := &qbitRootFlag{}
	var live bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Set up and verify the workspace environment",
		Long:  "Set up and verify the workspace environment",
		Args:  cobra.NoArgs,
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			var notionClient initpkg.NotionPingClient
			var qbitClient initpkg.QBitPingClient
			buildErrors := make([]string, 0)
			if live {
				if os.Getenv("MC_NOTION_TOKEN") != "" {
					client, err := newNotionClient()
					if err != nil {
						buildErrors = append(buildErrors, "Notion client not built: "+err.Error())
					} else {
						notionClient = client
					}
				}
				if os.Getenv("MC_QBIT_URL") != "" {
					client, err := newQBitClient()
					if err != nil {
						buildErrors = append(buildErrors, "qBittorrent client not built: "+err.Error())
					} else {
						qbitClient = client
					}
				}
			}
			runtimeRoot, _ := configRuntimeRoot(cmd)
			if runtimeRoot == nil {
				return 0, errors.New("runtime_root is not set: pass --runtime-root <path> or set runtime_root in config.json")
			}
			var qbitMountPtr, qbitRootPtr *string
			if qbitMount.present {
				value := qbitMount.value
				qbitMountPtr = &value
			}
			if qbitRoot.present {
				value := qbitRoot.value
				qbitRootPtr = &value
			}
			report := initpkg.RunInit(*runtimeRoot, initpkg.Options{
				Live:         live,
				NotionClient: notionClient,
				QBitClient:   qbitClient,
				QbitMount:    qbitMountPtr,
				QbitRoot:     qbitRootPtr,
			})
			report.Errors = append(report.Errors, buildErrors...)
			a.emit(report.ToDict())
			if len(report.Errors) > 0 {
				return 1, nil
			}
			return 0, nil
		}),
	}
	cmd.Flags().Var(rt, "runtime-root", "Runtime data root directory (optional; defaults to config.json runtime_root; recommended: the library root, holding .media-curator/)")
	cmd.Flags().BoolVar(&live, "live", false, "Run live Notion and qBittorrent pings (optional)")
	cmd.Flags().Var(qbitMount, "qbit-mount", "This host's mount path of the qBittorrent download root (optional)")
	cmd.Flags().Var(qbitRoot, "qbit-root", "qBittorrent-side download root path, e.g. /downloads (optional)")
	return cmd
}

func (a *app) contextCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "context",
		Short: "Initialize or fill CONTEXT.md",
		Long:  "Initialize or fill CONTEXT.md",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return usageError{message: "the following arguments are required: action"}
		},
	}
	file := &pathFlag{}
	var notes stringListFlag
	var dryRun bool
	initCmd := &cobra.Command{
		Use:   "init",
		Short: "Fill a missing or template CONTEXT.md",
		Long:  "Fill a missing or template CONTEXT.md",
		Args:  cobra.NoArgs,
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			if err := requireFlags(cmd, "file"); err != nil {
				return 0, err
			}
			result, err := ctxpkg.FillContextFile(file.value, notes.values, dryRun)
			if err != nil {
				return 0, err
			}
			if dryRun {
				fileVal, _ := result.Get("file")
				contentVal, _ := result.Get("content")
				result.Set("planned", output.Obj("file", fileVal, "content", contentVal))
			}
			a.emit(result)
			return 0, nil
		}),
	}
	initCmd.Flags().Var(file, "file", "CONTEXT.md file path (required)")
	initCmd.Flags().Var(&notes, "note", "Dated note line to append, repeatable (optional)")
	initCmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the planned content without writing (optional)")
	group.AddCommand(initCmd)
	return group
}

func (a *app) inventoryCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "inventory <path>",
		Short: "List files and detected roles",
		Long:  "List files and detected roles",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			root := fileops.Resolve(args[0])
			if !fileops.IsDir(root) {
				return 0, errors.New("Not a directory: " + root)
			}
			files := make([]any, 0)
			for _, path := range sortedRglob(root) {
				if !fileops.IsFile(path) || fileops.IsSymlink(path) {
					continue
				}
				classificationValue := classification.ClassifyExtension(path)
				rel, err := filepath.Rel(root, path)
				if err != nil {
					continue
				}
				info, statErr := os.Stat(path)
				if statErr != nil {
					continue
				}
				files = append(files, output.Obj(
					"path", filepath.ToSlash(rel),
					"size", info.Size(),
					"role", string(classificationValue.Role),
					"method", classificationValue.Method,
				))
			}
			a.emit(output.Obj("root", root, "files", files))
			return 0, nil
		}),
	}
	return cmd
}

func diffPayload(result diff.Result) output.Object {
	files := make([]any, 0, len(result.Files))
	for _, entry := range result.Files {
		var aSize, bSize any
		if entry.ASize != nil {
			aSize = *entry.ASize
		}
		if entry.BSize != nil {
			bSize = *entry.BSize
		}
		files = append(files, output.Obj(
			"path", entry.Path,
			"a_size", aSize,
			"b_size", bSize,
			"role", entry.Role,
			"status", entry.Status,
		))
	}
	summary := output.Obj(
		"only_a", result.Summary.OnlyA,
		"only_b", result.Summary.OnlyB,
		"same", result.Summary.Same,
		"diff", result.Summary.Diff,
		"total", result.Summary.Total,
		"main_video_a", result.Summary.MainVideoA,
		"main_video_b", result.Summary.MainVideoB,
	)
	return output.Obj(
		"a_root", result.ARoot,
		"b_root", result.BRoot,
		"files", files,
		"summary", summary,
		"verdict", result.Verdict,
	)
}

func (a *app) diffCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "diff <a_root> <b_root>",
		Short: "Diff two directory trees as JSON",
		Long:  "Diff two directory trees as JSON",
		Args:  cobra.ExactArgs(2),
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			for _, root := range args {
				if !fileops.IsDir(root) {
					return 0, errors.New("Not a directory: " + root)
				}
			}
			a.emit(diffPayload(diff.DiffTrees(args[0], args[1])))
			return 0, nil
		}),
	}
	return cmd
}

func (a *app) probeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "probe <file>",
		Short: "Probe a media file",
		Long:  "Probe a media file",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			facts, err := probeFunc(args[0])
			if err != nil {
				return 0, err
			}
			a.emit(facts.ToObject())
			return 0, nil
		}),
	}
	return cmd
}

func (a *app) framesCmd() *cobra.Command {
	at := &framePositionsFlag{values: []float64{0.25, 0.5, 0.75}}
	var out string
	var runtime float64
	cmd := &cobra.Command{
		Use:   "frames <file>",
		Short: "Extract JPEG frames from a video",
		Long:  "Extract JPEG frames from a video",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			path := args[0]
			outDir := out
			if !lookupFlag(cmd, "out").Changed {
				outDir = filepath.Join(tempDirFunc(), "media-curator-frames", fileops.Stem(path))
			}
			var runtimePtr *float64
			if lookupFlag(cmd, "runtime").Changed {
				value := runtime
				runtimePtr = &value
			} else {
				facts, err := probeFunc(path)
				if err != nil {
					return 0, err
				}
				if facts.RuntimeSeconds != nil {
					value := *facts.RuntimeSeconds
					runtimePtr = &value
				}
			}
			outputs, err := framesFunc(path, at.values, outDir, runtimePtr)
			if err != nil {
				return 0, err
			}
			a.emit(output.Obj("frames", stringsPayload(outputs)))
			return 0, nil
		}),
	}
	cmd.Flags().Var(at, "at", "Comma-separated frame percentages, 1-100 (default: 25,50,75, optional)")
	cmd.Flags().StringVar(&out, "out", "", "JPEG output directory (optional; defaults to a temp dir)")
	cmd.Flags().Float64Var(&runtime, "runtime", 0, "Runtime in seconds to override probe (optional)")
	return cmd
}

// ---- qbittorrent ----

func (a *app) qbittorrentCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "qbittorrent",
		Short: "qBittorrent source commands",
		Long:  "qBittorrent source commands",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return usageError{message: "the following arguments are required: action"}
		},
	}
	group.AddCommand(a.qbittorrentListCmd(), a.qbittorrentExportCmd(), a.qbittorrentFilesCmd())
	return group
}

func firstRunes(value string, count int) string {
	runes := []rune(value)
	if len(runes) > count {
		runes = runes[:count]
	}
	return string(runes)
}

func (a *app) qbittorrentListCmd() *cobra.Command {
	var hashes stringListFlag
	var complete bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List torrents as JSON",
		Long:  "List torrents as JSON",
		Args:  cobra.NoArgs,
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			client, err := newQBitClient()
			if err != nil {
				return 0, err
			}
			var query []string
			if len(hashes.values) > 0 {
				query = hashes.values
			}
			torrents, err := client.Torrents(query)
			if err != nil {
				return 0, err
			}
			if complete {
				filtered := make([]qbittorrent.TorrentStatus, 0, len(torrents))
				for _, torrent := range torrents {
					if torrent.IsComplete() {
						filtered = append(filtered, torrent)
					}
				}
				torrents = filtered
			}
			a.emit(qbittorrent.TorrentListPayload(torrents))
			return 0, nil
		}),
	}
	cmd.Flags().Var(&hashes, "hash", "Torrent info hash to match, repeatable (optional)")
	cmd.Flags().BoolVar(&complete, "complete", false, "Only complete torrents (optional)")
	return cmd
}

func (a *app) qbittorrentExportCmd() *cobra.Command {
	var archiveDir string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "export <hash> <destination>",
		Short: "Export a .torrent file",
		Long:  "Export a .torrent file",
		Args:  cobra.ExactArgs(2),
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			torrentHash, destination := args[0], args[1]
			archivePath := ""
			if lookupFlag(cmd, "archive-dir").Changed {
				archivePath = filepath.Join(archiveDir, firstRunes(torrentHash, 12)+".torrent")
			}
			if dryRun {
				a.emit(qbittorrent.ExportDryRunPayload(torrentHash, destination, archivePath))
				return 0, nil
			}
			client, err := newQBitClient()
			if err != nil {
				return 0, err
			}
			if err := client.ExportTorrent(torrentHash, destination); err != nil {
				return 0, err
			}
			if archivePath != "" {
				if err := os.MkdirAll(filepath.Dir(archivePath), 0o777); err != nil {
					return 0, err
				}
				data, readErr := os.ReadFile(destination)
				if readErr != nil {
					return 0, readErr
				}
				if writeErr := os.WriteFile(archivePath, data, 0o666); writeErr != nil {
					return 0, writeErr
				}
			}
			a.emit(qbittorrent.ExportPayload(torrentHash, destination, archivePath))
			return 0, nil
		}),
	}
	cmd.Flags().StringVar(&archiveDir, "archive-dir", "", "Also archive identical bytes to <dir>/<hash12>.torrent (optional)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the plan without writing (optional)")
	return cmd
}

func (a *app) qbittorrentFilesCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "files <hash>",
		Short: "List a torrent's files as JSON",
		Long:  "List a torrent's files as JSON",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			client, err := newQBitClient()
			if err != nil {
				return 0, err
			}
			files, err := client.TorrentFiles(args[0])
			if err != nil {
				return 0, err
			}
			a.emit(qbittorrent.FilesPayload(args[0], files))
			return 0, nil
		}),
	}
	return cmd
}

// ---- notion ----

var notionStatusChoices = []string{"Downloading", "Organizing", "Blocked"}

func (a *app) notionCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "notion",
		Short: "Notion source commands",
		Long:  "Notion source commands",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return usageError{message: "the following arguments are required: action"}
		},
	}
	group.AddCommand(a.notionListCmd(), a.notionSetStatusCmd(), a.notionRowCreateCmd())
	return group
}

func (a *app) notionListCmd() *cobra.Command {
	var status string
	destination := &nonEmptyFlag{}
	limit := &positiveIntFlag{}
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List Notion rows as JSON",
		Long:  "List Notion rows as JSON",
		Args:  cobra.NoArgs,
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			client, err := newNotionClient()
			if err != nil {
				return 0, err
			}
			dataSourceID, err := notionDataSourceID()
			if err != nil {
				return 0, err
			}
			filterValue := notion.ListFilter(status, destination.value)
			var limitPtr *int
			if limit.present {
				value := limit.value
				limitPtr = &value
			}
			result, err := client.ListRows(dataSourceID, filterValue, limitPtr)
			if err != nil {
				return 0, err
			}
			a.emit(result)
			return 0, nil
		}),
	}
	cmd.Flags().StringVar(&status, "status", "", "Filter rows by Status value (optional)")
	cmd.Flags().Var(destination, "destination", "Filter rows by Destination value (optional)")
	cmd.Flags().Var(limit, "limit", "Maximum rows to return (default: all, optional)")
	return cmd
}

func (a *app) notionSetStatusCmd() *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "set-status <page_id> <status>",
		Short: "Set the Status select property",
		Long:  "Set the Status select property",
		Args:  cobra.ExactArgs(2),
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			pageID, status := args[0], args[1]
			valid := false
			for _, choice := range notionStatusChoices {
				if choice == status {
					valid = true
					break
				}
			}
			if !valid {
				return 0, invalidChoice("status", status, notionStatusChoices)
			}
			if dryRun {
				a.emit(notion.SetStatusDryRunPayload(pageID, status))
				return 0, nil
			}
			client, err := newNotionClient()
			if err != nil {
				return 0, err
			}
			page, err := client.UpdatePageProperties(pageID, notion.SetStatusProperties(status).ToMap())
			if err != nil {
				return 0, err
			}
			a.emit(notion.SetStatusPayload(pageID, status, page["id"]))
			return 0, nil
		}),
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the plan without writing (optional)")
	return cmd
}

func (a *app) notionRowCreateCmd() *cobra.Command {
	var title string
	destination := &nonEmptyFlag{}
	var season, year, tmdbID int64
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "row-create",
		Short: "Create a row in the data source (Status defaults to Todo)",
		Long:  "Create a row in the data source (Status defaults to Todo)",
		Args:  cobra.NoArgs,
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			if err := requireFlags(cmd, "title", "destination"); err != nil {
				return 0, err
			}
			var seasonPtr, yearPtr, tmdbPtr *int64
			if lookupFlag(cmd, "season").Changed {
				value := season
				seasonPtr = &value
			}
			if lookupFlag(cmd, "year").Changed {
				value := year
				yearPtr = &value
			}
			if lookupFlag(cmd, "tmdb-id").Changed {
				value := tmdbID
				tmdbPtr = &value
			}
			properties := notion.RowCreateProperties(title, destination.value, seasonPtr, yearPtr, tmdbPtr)
			if dryRun {
				a.emit(notion.RowCreateDryRunPayload(properties))
				return 0, nil
			}
			client, err := newNotionClient()
			if err != nil {
				return 0, err
			}
			dataSourceID, err := notionDataSourceID()
			if err != nil {
				return 0, err
			}
			page, err := client.CreatePage(dataSourceID, properties.ToMap())
			if err != nil {
				return 0, err
			}
			a.emit(notion.RowCreatePayload(page["id"], page["url"]))
			return 0, nil
		}),
	}
	cmd.Flags().StringVar(&title, "title", "", "Row title (required)")
	cmd.Flags().Var(destination, "destination", "Destination select value (required)")
	cmd.Flags().Int64Var(&season, "season", 0, "Season number (optional)")
	cmd.Flags().Int64Var(&year, "year", 0, "Release year (optional)")
	cmd.Flags().Int64Var(&tmdbID, "tmdb-id", 0, "TMDB id (optional)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the plan without writing (optional)")
	return cmd
}

var _ = strings.TrimSpace
