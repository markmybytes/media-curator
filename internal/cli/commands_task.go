package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/job"
	"github.com/markmybytes/media-curator/internal/mapping"
	"github.com/markmybytes/media-curator/internal/media"
	"github.com/markmybytes/media-curator/internal/nfo"
	"github.com/markmybytes/media-curator/internal/organize"
	"github.com/markmybytes/media-curator/internal/output"
	"github.com/markmybytes/media-curator/internal/split"
	"github.com/markmybytes/media-curator/internal/staging"
	statuspkg "github.com/markmybytes/media-curator/internal/status"
	"github.com/markmybytes/media-curator/internal/subtitles"
	syncpkg "github.com/markmybytes/media-curator/internal/sync"
	"github.com/markmybytes/media-curator/internal/verify"
)

var (
	collectStatusFunc           = statuspkg.CollectStatus
	syncStatusFunc              = syncpkg.SyncStatus
	guardHostFunc               = job.GuardHost
	loadMappingFunc             = mapping.Load
	loadSplitPlanFunc           = split.LoadSplitPlan
	splitStagingFunc            = split.SplitStaging
	stageCopyFunc               = staging.StageCopy
	placeStagedSubtitlesFunc    = subtitles.PlaceStagedSubtitles
	placeMovieSubtitlesFunc     = subtitles.PlaceMovieSubtitles
	applySubtitleRenamesFunc    = subtitles.ApplySubtitleRenames
	generateMappedEpisodeNFOSFn = nfo.GenerateMappedEpisodeNFOS
	organizeMappedSeriesFunc    = organize.OrganizeMappedSeries
	organizeMovieFunc           = organize.OrganizeMovie
	verifyMappedLibraryFunc     = verify.VerifyMappedLibrary
	promoteCandidateFunc        = promoteCandidate
	replaceCandidateFunc        = replaceCandidate
	mergeCandidateFunc          = mergeCandidate
	inspectDeployStateFunc      = inspectDeployState
)

func stageAtLeast(current, target string) string {
	if job.StageRanks[target] > job.StageRanks[current] {
		return target
	}
	return current
}

func requireVerified(state job.State) error {
	verifyStatus, _ := state.Get("verify_status")
	if s, _ := verifyStatus.(string); s != "passed" {
		return fmt.Errorf("Job verify_status must be 'passed' before deploy, found %s", output.Repr(verifyStatus))
	}
	return nil
}

func recordHistory(jobPath, task, detail string) error {
	if err := job.AppendHistory(jobPath, task, detail, "ok"); err != nil {
		return err
	}
	_, err := job.StampHost(jobPath)
	return err
}

func collisionPayload(entries []subtitles.Collision) []any {
	out := make([]any, 0, len(entries))
	for _, entry := range entries {
		out = append(out, output.Obj(
			"video", entry.Video,
			"sources", stringsPayload(entry.Sources),
			"normalized", entry.Normalized,
		))
	}
	return out
}

func localeNotePayload(entries []subtitles.LocaleNote) []any {
	out := make([]any, 0, len(entries))
	for _, entry := range entries {
		out = append(out, output.Obj("video", entry.Video, "note", entry.Note))
	}
	return out
}

func stateEntriesPayload(entries []organize.SubtitleStateEntry) []any {
	out := make([]any, 0, len(entries))
	for _, entry := range entries {
		out = append(out, output.Obj("path", entry.Path, "state", entry.Label))
	}
	return out
}

func subtitlesCommandPayload(result subtitles.MappedSubtitleResult) output.Object {
	return output.Obj(
		"placed", pairsPayload(result.Placed),
		"skipped", stringsPayload(result.Skipped),
		"unpaired", stringsPayload(result.Unpaired),
		"subtitle_collisions", collisionPayload(result.SubtitleCollisions),
		"subtitle_locale_notes", localeNotePayload(result.SubtitleLocaleNotes),
		"errors", stringsPayload(result.Errors),
	)
}

func (a *app) taskCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "task",
		Short: "Curation task steps",
		Long:  "Curation task steps",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return usageError{message: "the following arguments are required: action"}
		},
	}
	group.AddCommand(
		a.taskSyncCmd(),
		a.taskStageCmd(),
		a.taskBindCmd(),
		a.taskNFOCmd(),
		a.taskSplitCmd(),
		a.taskOrganizeCmd(),
		a.taskSubtitlesCmd(),
		a.taskVerifyCmd(),
		a.taskDeployCmd(),
	)
	return group
}

func (a *app) taskSyncCmd() *cobra.Command {
	rt := &pathFlag{}
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Sync Notion status from jobs",
		Long:  "Sync Notion status from jobs",
		Args:  cobra.NoArgs,
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			sourceErrors := make([]string, 0)
			for _, name := range []string{"MC_NOTION_TOKEN", "MC_NOTION_DATA_SOURCE_ID", "MC_QBIT_URL"} {
				if os.Getenv(name) == "" {
					sourceErrors = append(sourceErrors, name+" is required")
				}
			}
			runtimeRoot, _ := configRuntimeRoot(cmd)
			jobFlag := optStrChanged(cmd, "job")
			if jobFlag == nil && runtimeRoot == nil {
				sourceErrors = append(sourceErrors, "job source requires --job, --runtime-root or runtime_root in config.json")
			}
			if len(sourceErrors) > 0 {
				a.emit(output.Obj("errors", stringsPayload(sourceErrors)))
				return 1, nil
			}
			jobPaths := make([]string, 0)
			if jobFlag != nil {
				if fileops.IsFile(*jobFlag) {
					jobPaths = append(jobPaths, *jobFlag)
				}
			} else if runtimeRoot != nil {
				directory := job.JobsDir(*runtimeRoot)
				if fileops.IsDir(directory) {
					entries, err := os.ReadDir(directory)
					if err == nil {
						for _, entry := range entries {
							if !strings.HasSuffix(entry.Name(), ".json") {
								continue
							}
							full := filepath.Join(directory, entry.Name())
							if info, infoErr := os.Stat(full); infoErr == nil && info.Mode().IsRegular() {
								jobPaths = append(jobPaths, full)
							}
						}
					}
				}
			}
			for _, path := range jobPaths {
				if _, err := guardHostFunc(path); err != nil {
					if strings.Contains(err.Error(), "was last mutated") {
						a.emit(output.Obj("errors", stringsPayload([]string{err.Error()})))
						return 1, nil
					}
				}
			}
			notionClient, err := newNotionClient()
			if err != nil {
				return 0, err
			}
			dataSourceID, err := notionDataSourceID()
			if err != nil {
				return 0, err
			}
			qbitClient, err := newQBitClient()
			if err != nil {
				return 0, err
			}
			report := collectStatusFunc(statuspkg.Options{
				RuntimeRoot:   runtimeRoot,
				JobPath:       jobFlag,
				NotionClient:  notionClient,
				QbitClient:    qbitClient,
				DataSourceID:  dataSourceID,
				IncludeNotion: true,
				IncludeQbit:   true,
				IncludeJobs:   true,
			})
			if len(report.Errors) > 0 {
				a.emit(report.ToDict())
				return 1, nil
			}
			result := syncStatusFunc(report, notionClient, dryRun)
			if !dryRun {
				for _, path := range jobPaths {
					if fileops.IsFile(path) {
						_, _ = job.StampHost(path)
					}
				}
			}
			a.emit(result.ToDict())
			if len(result.Errors) > 0 {
				return 1, nil
			}
			return 0, nil
		}),
	}
	cmd.Flags().String("job", "", "Job JSON file (optional)")
	cmd.Flags().Var(rt, "runtime-root", "Runtime data root directory (optional)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the plan without writing (optional)")
	return cmd
}

func (a *app) taskStageCmd() *cobra.Command {
	var sourcePath, stagingRoot, jobPath string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "stage",
		Short: "Copy qBit content to media staging",
		Long:  "Copy qBit content to media staging",
		Args:  cobra.NoArgs,
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			if err := requireFlags(cmd, "source-path", "staging-root", "job"); err != nil {
				return 0, err
			}
			state, err := guardHostFunc(jobPath)
			if err != nil {
				return 0, err
			}
			if _, err := job.EnsureRoot(state, "staging_root", stagingRoot); err != nil {
				return 0, err
			}
			result := stageCopyFunc(sourcePath, stagingRoot, staging.StageOptions{DryRun: dryRun, JobPath: jobPath})
			payload := output.Obj(
				"placed", pairsPayload(result.Placed),
				"skipped", pairsPayload(result.Skipped),
				"errors", stringsPayload(result.Errors),
			)
			a.emitJob(payload, &jobPath)
			if !dryRun && len(result.Errors) == 0 {
				if err := recordHistory(jobPath, "stage", sourcePath+" -> "+stagingRoot); err != nil {
					return 0, err
				}
			}
			if len(result.Errors) > 0 {
				return 1, nil
			}
			return 0, nil
		}),
	}
	cmd.Flags().StringVar(&sourcePath, "source-path", "", "CLI-readable source path to stage from (required)")
	cmd.Flags().StringVar(&stagingRoot, "staging-root", "", "Media-side staging root (required)")
	cmd.Flags().StringVar(&jobPath, "job", "", "Job JSON file (required)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the plan without writing (optional)")
	return cmd
}

func validateBindArgs(rt *pathFlag, libraryRoot, sourcePath string, sourceChanged bool) error {
	type pathArg struct {
		flag  string
		set   bool
		value string
	}
	values := []pathArg{
		{"--runtime-root", rt.present, rt.value},
		{"--library-root", true, libraryRoot},
		{"--source-path", sourceChanged, sourcePath},
	}
	for _, item := range values {
		if item.set && strings.Contains(item.value, "=") {
			return fmt.Errorf("%s must be a plain path for task bind (got %s)", item.flag, output.Repr(item.value))
		}
	}
	if strings.TrimSpace(libraryRoot) == "" {
		return errors.New("library_root must not be empty")
	}
	if !fileops.IsDir(expandUserHome(libraryRoot)) {
		return fmt.Errorf("--library-root does not exist or is not a directory: %s", libraryRoot)
	}
	if sourceChanged {
		if strings.TrimSpace(sourcePath) == "" {
			return errors.New("source_path must not be empty")
		}
		if !fileops.Exists(expandUserHome(sourcePath)) {
			return fmt.Errorf("--source-path does not exist on this host: %s", sourcePath)
		}
	}
	return nil
}

func (a *app) taskBindCmd() *cobra.Command {
	rt := &pathFlag{}
	var notionPage, qbitHash, stagingRoot, libraryRoot, qbitName, sourcePath, jobPath string
	var tmdbID int64
	suffix := &jobSuffixFlag{}
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "bind",
		Short: "Bind a job to its sources and roots",
		Long:  "Bind a job to its sources and roots",
		Args:  cobra.NoArgs,
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			if err := requireFlags(cmd, "notion-page", "qbit-hash", "runtime-root", "library-root"); err != nil {
				return 0, err
			}
			sourceChanged := lookupFlag(cmd, "source-path").Changed
			if err := validateBindArgs(rt, libraryRoot, sourcePath, sourceChanged); err != nil {
				return 0, err
			}
			jobID := job.JobIDFor(qbitHash, suffix.value)
			resolvedRuntimeRoot := fileops.Resolve(expandUserHome(rt.value))
			var resolvedJobPath string
			if lookupFlag(cmd, "job").Changed {
				resolvedJobPath = jobPath
			} else {
				resolvedJobPath = job.JobPath(resolvedRuntimeRoot, jobID)
			}
			var resolvedStaging string
			if lookupFlag(cmd, "staging-root").Changed {
				resolvedStaging = stagingRoot
			} else {
				resolvedStaging = job.StagingDir(resolvedRuntimeRoot, jobID)
			}
			if pathExists(resolvedJobPath) {
				if _, err := guardHostFunc(resolvedJobPath); err != nil {
					return 0, err
				}
			}
			opts := job.BindOptions{
				NotionPageID: notionPage,
				QbitHash:     qbitHash,
				RuntimeRoot:  rt.value,
				StagingRoot:  resolvedStaging,
				LibraryRoot:  libraryRoot,
				JobID:        &jobID,
			}
			if lookupFlag(cmd, "qbit-name").Changed {
				value := qbitName
				opts.QbitName = &value
			}
			if sourceChanged {
				value := sourcePath
				opts.SourcePath = &value
			}
			if lookupFlag(cmd, "tmdb-id").Changed {
				value := tmdbID
				opts.TmdbID = &value
			}
			var state job.State
			var err error
			if dryRun {
				state, err = job.Merge(resolvedJobPath, opts)
			} else {
				state, err = job.Bind(resolvedJobPath, opts)
				if err == nil {
					err = recordHistory(resolvedJobPath, "bind", fmt.Sprintf("qbit_hash=%s job_id=%s", qbitHash, jobID))
				}
			}
			if err != nil {
				return 0, err
			}
			payload := state.Clone()
			payload.Set("job_path", resolvedJobPath)
			payload.Set("dry_run", dryRun)
			a.emit(payload)
			return 0, nil
		}),
	}
	cmd.Flags().StringVar(&notionPage, "notion-page", "", "Notion page id (required)")
	cmd.Flags().StringVar(&qbitHash, "qbit-hash", "", "qBittorrent info hash (required)")
	cmd.Flags().Var(rt, "runtime-root", "Runtime data root directory (required)")
	cmd.Flags().StringVar(&stagingRoot, "staging-root", "", "Media-side staging root (optional; derives under the runtime root)")
	cmd.Flags().StringVar(&libraryRoot, "library-root", "", "Library parent directory (required)")
	cmd.Flags().StringVar(&qbitName, "qbit-name", "", "Torrent name (optional)")
	cmd.Flags().StringVar(&sourcePath, "source-path", "", "CLI-readable source path for staging (optional)")
	cmd.Flags().Int64Var(&tmdbID, "tmdb-id", 0, "TMDB id (optional)")
	cmd.Flags().Var(suffix, "job-suffix", "Job id suffix, lowercase letters/digits with hyphens, max 16 chars (optional)")
	cmd.Flags().StringVar(&jobPath, "job", "", "Job JSON file (optional; defaults under the runtime root)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the plan without writing (optional)")
	return cmd
}

func (a *app) taskSplitCmd() *cobra.Command {
	var plan string
	var copyMode, dryRun bool
	cmd := &cobra.Command{
		Use:   "split <staging_root>",
		Short: "Split a multi-item staging root into per-item directories",
		Long:  "Split a multi-item staging root into per-item directories",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			if err := requireFlags(cmd, "plan"); err != nil {
				return 0, err
			}
			loadedPlan, err := loadSplitPlanFunc(plan)
			if err != nil {
				a.emit(output.Obj("errors", stringsPayload([]string{err.Error()})))
				return 1, nil
			}
			result := splitStagingFunc(args[0], loadedPlan, dryRun, copyMode)
			payload := result.ToDict()
			items := make([]any, 0, len(payload.Items))
			for _, item := range payload.Items {
				items = append(items, output.Obj(
					"name", item.Name,
					"destination", item.Destination,
					"files_moved", stringsPayload(item.FilesMoved),
					"files_skipped", stringsPayload(item.FilesSkipped),
				))
			}
			a.emit(output.Obj(
				"items", items,
				"errors", stringsPayload(payload.Errors),
				"planned", payload.Planned,
			))
			if len(result.Errors) > 0 {
				return 1, nil
			}
			return 0, nil
		}),
	}
	cmd.Flags().StringVar(&plan, "plan", "", "Split plan JSON file (required)")
	cmd.Flags().BoolVar(&copyMode, "copy", false, "Copy files instead of moving them (optional)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the plan without writing (optional)")
	return cmd
}

func (a *app) taskOrganizeCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "organize",
		Short: "Place a release into a library",
		Long:  "Place a release into a library",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return usageError{message: "the following arguments are required: kind"}
		},
	}
	group.AddCommand(a.taskOrganizeSeriesCmd(), a.taskOrganizeMovieCmd())
	return group
}

func (a *app) taskOrganizeSeriesCmd() *cobra.Command {
	var mappingPath, jobPath string
	transfer := newChoiceFlag("move", "move", "copy")
	var dryRun, forceNFO, noNFO bool
	cmd := &cobra.Command{
		Use:   "series <staging_root> <organize_root>",
		Short: "Place mapped episodes",
		Long:  "Place mapped episodes",
		Args:  cobra.ExactArgs(2),
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			if err := requireFlags(cmd, "mapping", "job"); err != nil {
				return 0, err
			}
			stagingRoot, organizeRoot := args[0], args[1]
			state, err := guardHostFunc(jobPath)
			if err != nil {
				return 0, err
			}
			episodeMap, err := loadMappingFunc(mappingPath)
			if err != nil {
				return 0, err
			}
			opts := organize.NewMappedSeriesOptions()
			opts.DryRun = dryRun
			opts.TransferMode = transfer.value
			opts.ForceNFO = forceNFO
			opts.GenerateNFO = !noNFO
			result := organizeMappedSeriesFunc(stagingRoot, organizeRoot, episodeMap, opts)
			payload := output.Obj(
				"files_placed", pairsPayload(result.FilesPlaced),
				"already_placed", pairsPayload(result.AlreadyPlaced),
				"subtitles", output.Obj(
					"placed", pairsPayload(result.Subtitles.Placed),
					"errors", stringsPayload(result.Subtitles.Errors),
				),
				"subtitle_states", stateEntriesPayload(result.SubtitleStates),
				"subtitle_collisions", collisionPayload(result.SubtitleCollisions),
				"subtitle_locale_notes", localeNotePayload(result.SubtitleLocaleNotes),
				"extras", pairsPayload(result.Extras),
				"nfos", output.Obj(
					"created", stringsPayload(result.NFOs.Created),
					"updated", stringsPayload(result.NFOs.Updated),
					"skipped", stringsPayload(result.NFOs.Skipped),
					"errors", stringsPayload(result.NFOs.Errors),
				),
				"errors", stringsPayload(result.Errors),
			)
			a.emitJob(payload, &jobPath)
			if len(result.Errors) > 0 || len(result.NFOs.Errors) > 0 {
				return 1, nil
			}
			if !dryRun {
				fields := []job.Field{
					{Key: "media_type", Value: "劇集"},
					{Key: "episode_map_path", Value: fileops.Resolve(mappingPath)},
					{Key: "organize_output_root", Value: fileops.Resolve(organizeRoot)},
					{Key: "verify_status", Value: nil},
					{Key: "stage", Value: stageAtLeast(mustStringField(state, "stage"), "organize")},
				}
				if result.SeriesRoot != nil {
					fields = append(fields, job.Field{Key: "candidate_root", Value: *result.SeriesRoot})
				}
				if _, err := job.Update(jobPath, fields...); err != nil {
					return 0, err
				}
				target := organizeRoot
				if result.SeriesRoot != nil {
					target = *result.SeriesRoot
				}
				if err := recordHistory(jobPath, "organize", fmt.Sprintf("%s -> %s", stagingRoot, target)); err != nil {
					return 0, err
				}
			}
			return 0, nil
		}),
	}
	cmd.Flags().StringVar(&mappingPath, "mapping", "", "Episode map JSON file (required)")
	cmd.Flags().StringVar(&jobPath, "job", "", "Job JSON file (required)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the plan without writing (optional)")
	cmd.Flags().BoolVar(&forceNFO, "force-nfo", false, "Regenerate existing NFO files (optional)")
	cmd.Flags().BoolVar(&noNFO, "no-nfo", false, "Skip NFO generation (optional)")
	cmd.Flags().Var(transfer, "transfer", "Transfer mode: move or copy (default: move, optional)")
	return cmd
}

func mustStringField(state job.State, key string) string {
	value, _ := state.Get(key)
	s, _ := value.(string)
	return s
}

func (a *app) taskOrganizeMovieCmd() *cobra.Command {
	var folderName, jobPath, mainVideo string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "movie <staging_root> <candidate_root>",
		Short: "Place one movie release",
		Long:  "Place one movie release",
		Args:  cobra.ExactArgs(2),
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			if err := requireFlags(cmd, "folder-name", "job"); err != nil {
				return 0, err
			}
			stagingRoot, candidateRoot := args[0], args[1]
			state, err := guardHostFunc(jobPath)
			if err != nil {
				return 0, err
			}
			opts := organize.NewMovieOptions()
			opts.DryRun = dryRun
			opts.MainVideo = mainVideo
			result := organizeMovieFunc(stagingRoot, candidateRoot, folderName, opts)
			payload := output.Obj(
				"files_placed", pairsPayload(result.FilesPlaced),
				"extras", pairsPayload(result.Extras),
				"subtitles", output.Obj(
					"placed", pairsPayload(result.SubtitlesPlaced),
					"unpaired", stringsPayload(result.SubtitlesUnpaired),
					"errors", stringsPayload(result.SubtitleErrors),
				),
				"subtitle_states", stateEntriesPayload(result.SubtitleStates),
				"subtitle_collisions", collisionPayload(result.SubtitleCollisions),
				"subtitle_locale_notes", localeNotePayload(result.SubtitleLocaleNotes),
				"extra_videos", stringsPayload(result.ExtraVideos),
				"skipped", stringsPayload(result.Skipped),
				"errors", stringsPayload(result.Errors),
			)
			a.emitJob(payload, &jobPath)
			subtitleFailure := len(result.SubtitleErrors) > 0 || len(result.SubtitlesUnpaired) > 0
			if len(result.Errors) > 0 || subtitleFailure {
				return 1, nil
			}
			if !dryRun {
				fields := []job.Field{
					{Key: "media_type", Value: "電影"},
					{Key: "folder_name", Value: folderName},
					{Key: "verify_status", Value: nil},
					{Key: "stage", Value: stageAtLeast(mustStringField(state, "stage"), "organize")},
				}
				if result.MovieRoot != nil {
					fields = append(fields, job.Field{Key: "candidate_root", Value: *result.MovieRoot})
				}
				if _, err := job.Update(jobPath, fields...); err != nil {
					return 0, err
				}
				target := candidateRoot
				if result.MovieRoot != nil {
					target = *result.MovieRoot
				}
				if err := recordHistory(jobPath, "organize", fmt.Sprintf("%s -> %s", stagingRoot, target)); err != nil {
					return 0, err
				}
			}
			return 0, nil
		}),
	}
	cmd.Flags().StringVar(&folderName, "folder-name", "", "Movie folder name (required)")
	cmd.Flags().StringVar(&jobPath, "job", "", "Job JSON file (required)")
	cmd.Flags().StringVar(&mainVideo, "main-video", "", "exact filename of the main video; required when the staging tree holds several videos, ignored with a single video (optional)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the plan without writing (optional)")
	return cmd
}

func (a *app) taskSubtitlesCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "subtitles",
		Short: "Place staged subtitle sidecars",
		Long:  "Place staged subtitle sidecars",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return usageError{message: "the following arguments are required: kind"}
		},
	}
	group.AddCommand(a.taskSubtitlesSeriesCmd(), a.taskSubtitlesMovieCmd(), a.taskSubtitlesResolveCmd())
	return group
}

func (a *app) taskSubtitlesSeriesCmd() *cobra.Command {
	var mappingPath, jobPath string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "series <staging_root> <candidate_root>",
		Short: "Place staged subtitle sidecars",
		Long:  "Place staged subtitle sidecars",
		Args:  cobra.ExactArgs(2),
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			if err := requireFlags(cmd, "mapping", "job"); err != nil {
				return 0, err
			}
			stagingRoot, candidateRoot := args[0], args[1]
			if _, err := guardHostFunc(jobPath); err != nil {
				return 0, err
			}
			episodeMap, err := loadMappingFunc(mappingPath)
			if err != nil {
				return 0, err
			}
			result := placeStagedSubtitlesFunc(stagingRoot, candidateRoot, episodeMap, dryRun)
			payload := subtitlesCommandPayload(result)
			a.emitJob(payload, &jobPath)
			if len(result.Errors) > 0 || len(result.Unpaired) > 0 {
				return 1, nil
			}
			if !dryRun {
				if _, err := job.Update(jobPath,
					job.Field{Key: "subtitle_status", Value: "complete"},
					job.Field{Key: "episode_map_path", Value: fileops.Resolve(mappingPath)},
				); err != nil {
					return 0, err
				}
				if err := recordHistory(jobPath, "subtitles", fmt.Sprintf("%s -> %s", stagingRoot, candidateRoot)); err != nil {
					return 0, err
				}
			}
			return 0, nil
		}),
	}
	cmd.Flags().StringVar(&mappingPath, "mapping", "", "Episode map JSON file (required)")
	cmd.Flags().StringVar(&jobPath, "job", "", "Job JSON file (required)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the plan without writing (optional)")
	return cmd
}

func (a *app) taskSubtitlesMovieCmd() *cobra.Command {
	var folderName, jobPath string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "movie <staging_root> <candidate_root>",
		Short: "Place staged movie subtitle sidecars",
		Long:  "Place staged movie subtitle sidecars",
		Args:  cobra.ExactArgs(2),
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			if err := requireFlags(cmd, "folder-name", "job"); err != nil {
				return 0, err
			}
			stagingRoot, candidateRoot := args[0], args[1]
			if _, err := guardHostFunc(jobPath); err != nil {
				return 0, err
			}
			result := placeMovieSubtitlesFunc(stagingRoot, candidateRoot, folderName, dryRun)
			payload := subtitlesCommandPayload(result)
			a.emitJob(payload, &jobPath)
			if len(result.Errors) > 0 || len(result.Unpaired) > 0 {
				return 1, nil
			}
			if !dryRun {
				if _, err := job.Update(jobPath, job.Field{Key: "subtitle_status", Value: "complete"}); err != nil {
					return 0, err
				}
				if err := recordHistory(jobPath, "subtitles", fmt.Sprintf("%s -> %s", stagingRoot, candidateRoot)); err != nil {
					return 0, err
				}
			}
			return 0, nil
		}),
	}
	cmd.Flags().StringVar(&folderName, "folder-name", "", "Movie folder name (required)")
	cmd.Flags().StringVar(&jobPath, "job", "", "Job JSON file (required)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the plan without writing (optional)")
	return cmd
}

func (a *app) taskSubtitlesResolveCmd() *cobra.Command {
	var planPath string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "resolve <staging_root>",
		Short: "Apply a subtitle rename plan under staging",
		Long:  "Apply a subtitle rename plan under staging",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			if err := requireFlags(cmd, "plan"); err != nil {
				return 0, err
			}
			raw, err := os.ReadFile(planPath)
			if err != nil {
				a.emit(output.Obj("errors", stringsPayload([]string{fmt.Sprintf("cannot read rename plan %s: %s", planPath, err)})))
				return 1, nil
			}
			decoded, err := output.Decode(raw)
			if err != nil {
				a.emit(output.Obj("errors", stringsPayload([]string{fmt.Sprintf("cannot read rename plan %s: %s", planPath, err)})))
				return 1, nil
			}
			var renames []any
			var renamesValue any
			var found bool
			switch value := decoded.(type) {
			case output.Object:
				renamesValue, found = value.Get("renames")
				if list, ok := renamesValue.([]any); ok {
					renames = list
				}
			case map[string]any:
				renamesValue, found = value["renames"]
				if list, ok := renamesValue.([]any); ok {
					renames = list
				}
			}
			if !found || renames == nil {
				a.emit(output.Obj("errors", stringsPayload([]string{"rename plan must be an object with a renames array"})))
				return 1, nil
			}
			result := applySubtitleRenamesFunc(args[0], renames, dryRun)
			renamed := make([]any, 0, len(result.Renamed))
			for _, entry := range result.Renamed {
				renamed = append(renamed, output.Obj("source", entry.Source, "destination", entry.Destination))
			}
			a.emit(output.Obj(
				"renamed", renamed,
				"errors", stringsPayload(result.Errors),
				"planned", result.Planned,
			))
			if len(result.Errors) > 0 {
				return 1, nil
			}
			return 0, nil
		}),
	}
	cmd.Flags().StringVar(&planPath, "plan", "", "Rename plan JSON file (required)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the plan without writing (optional)")
	return cmd
}

func (a *app) taskNFOCmd() *cobra.Command {
	var mappingPath, jobPath string
	var dryRun, force bool
	cmd := &cobra.Command{
		Use:   "nfo <candidate_root>",
		Short: "Generate NFO files from an episode map",
		Long:  "Generate NFO files from an episode map",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			if err := requireFlags(cmd, "mapping", "job"); err != nil {
				return 0, err
			}
			candidateRoot := args[0]
			state, err := guardHostFunc(jobPath)
			if err != nil {
				return 0, err
			}
			episodeMap, err := loadMappingFunc(mappingPath)
			if err != nil {
				return 0, err
			}
			result := generateMappedEpisodeNFOSFn(candidateRoot, episodeMap, dryRun, force)
			rewritten := len(result.Created) > 0 || len(result.Updated) > 0
			verifyStatus, _ := state.Get("verify_status")
			staleVerify := rewritten && verifyStatus == "passed"
			payload := output.Obj(
				"created", stringsPayload(result.Created),
				"updated", stringsPayload(result.Updated),
				"skipped", stringsPayload(result.Skipped),
				"errors", stringsPayload(result.Errors),
			)
			if staleVerify {
				payload.Set("messages", stringsPayload([]string{"NFO rewritten — re-verify required before deploy"}))
				if dryRun {
					payload.Set("planned", output.Obj("clear_verify_status", true))
				}
			}
			a.emitJob(payload, &jobPath)
			if len(result.Errors) > 0 {
				return 1, nil
			}
			if !dryRun {
				fields := []job.Field{
					{Key: "nfo_status", Value: "complete"},
					{Key: "episode_map_path", Value: fileops.Resolve(mappingPath)},
				}
				if staleVerify {
					fields = append(fields, job.Field{Key: "verify_status", Value: nil})
				}
				if _, err := job.Update(jobPath, fields...); err != nil {
					return 0, err
				}
				if err := recordHistory(jobPath, "nfo", fmt.Sprintf("%s created=%d updated=%d", candidateRoot, len(result.Created), len(result.Updated))); err != nil {
					return 0, err
				}
			}
			return 0, nil
		}),
	}
	cmd.Flags().StringVar(&mappingPath, "mapping", "", "Episode map JSON file (required)")
	cmd.Flags().StringVar(&jobPath, "job", "", "Job JSON file (required)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the plan without writing (optional)")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite existing NFO files (optional)")
	return cmd
}

func (a *app) taskVerifyCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "verify",
		Short: "Verify library contents",
		Long:  "Verify library contents",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return usageError{message: "the following arguments are required: kind"}
		},
	}
	group.AddCommand(a.taskVerifySeriesCmd(), a.taskVerifyMovieCmd())
	return group
}

func (a *app) taskVerifySeriesCmd() *cobra.Command {
	var mappingPath, jobPath string
	cmd := &cobra.Command{
		Use:   "series <candidate_root>",
		Short: "Verify mapped paths and NFO contents",
		Long:  "Verify mapped paths and NFO contents",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			if err := requireFlags(cmd, "mapping", "job"); err != nil {
				return 0, err
			}
			candidateRoot := args[0]
			state, err := guardHostFunc(jobPath)
			if err != nil {
				return 0, err
			}
			episodeMap, err := loadMappingFunc(mappingPath)
			if err != nil {
				return 0, err
			}
			result := verifyMappedLibraryFunc(candidateRoot, episodeMap)
			payload := output.Obj(
				"checked", stringsPayload(result.Checked),
				"errors", stringsPayload(result.Errors),
			)
			a.emitJob(payload, &jobPath)
			if len(result.Errors) > 0 {
				return 1, nil
			}
			if _, err := job.Update(jobPath,
				job.Field{Key: "verify_status", Value: "passed"},
				job.Field{Key: "stage", Value: stageAtLeast(mustStringField(state, "stage"), "verify")},
			); err != nil {
				return 0, err
			}
			if err := recordHistory(jobPath, "verify", fmt.Sprintf("%s checked=%d", candidateRoot, len(result.Checked))); err != nil {
				return 0, err
			}
			return 0, nil
		}),
	}
	cmd.Flags().StringVar(&mappingPath, "mapping", "", "Episode map JSON file (required)")
	cmd.Flags().StringVar(&jobPath, "job", "", "Job JSON file (required)")
	return cmd
}

func (a *app) taskVerifyMovieCmd() *cobra.Command {
	var folderName, jobPath string
	cmd := &cobra.Command{
		Use:   "movie <candidate_root>",
		Short: "Verify one organized movie",
		Long:  "Verify one organized movie",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			if err := requireFlags(cmd, "folder-name", "job"); err != nil {
				return 0, err
			}
			candidateRoot := args[0]
			state, err := guardHostFunc(jobPath)
			if err != nil {
				return 0, err
			}
			if folderError := fileops.FolderNameError(folderName); folderError != "" {
				a.emitJob(output.Obj("checked", []any{}, "errors", stringsPayload([]string{folderError})), &jobPath)
				return 1, nil
			}
			movieDir := filepath.Join(fileops.Resolve(candidateRoot), folderName)
			videos := make([]string, 0)
			errorsList := make([]string, 0)
			if !fileops.IsDir(movieDir) {
				errorsList = append(errorsList, "Missing movie folder: "+movieDir)
			} else {
				for _, entry := range fileops.ListDir(movieDir) {
					if fileops.IsFile(entry) && media.IsVideo(entry) {
						videos = append(videos, entry)
					}
				}
				if len(videos) != 1 {
					errorsList = append(errorsList, fmt.Sprintf("Expected exactly one movie video, found %d", len(videos)))
				}
			}
			a.emitJob(output.Obj("checked", stringsPayload(videos), "errors", stringsPayload(errorsList)), &jobPath)
			if len(errorsList) > 0 {
				return 1, nil
			}
			if _, err := job.Update(jobPath,
				job.Field{Key: "verify_status", Value: "passed"},
				job.Field{Key: "stage", Value: stageAtLeast(mustStringField(state, "stage"), "verify")},
			); err != nil {
				return 0, err
			}
			if err := recordHistory(jobPath, "verify", movieDir); err != nil {
				return 0, err
			}
			return 0, nil
		}),
	}
	cmd.Flags().StringVar(&folderName, "folder-name", "", "Movie folder name (required)")
	cmd.Flags().StringVar(&jobPath, "job", "", "Job JSON file (required)")
	return cmd
}

func (a *app) taskDeployCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "deploy",
		Short: "Publish a candidate",
		Long:  "Publish a candidate",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return usageError{message: "the following arguments are required: kind"}
		},
	}
	group.AddCommand(
		a.taskDeployNewCmd(),
		a.taskDeployReplaceCmd(),
		a.taskDeployMergeCmd(),
		a.taskDeployFinalizeCmd(),
	)
	return group
}

func (a *app) taskDeployNewCmd() *cobra.Command {
	var candidateRoot, destinationRoot, jobPath string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "new",
		Short: "Move a new candidate into a library",
		Long:  "Move a new candidate into a library",
		Args:  cobra.NoArgs,
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			if err := requireFlags(cmd, "candidate-root", "destination-root", "job"); err != nil {
				return 0, err
			}
			state, err := guardHostFunc(jobPath)
			if err != nil {
				return 0, err
			}
			if err := requireVerified(state); err != nil {
				return 0, err
			}
			result, err := promoteCandidateFunc(candidateRoot, destinationRoot, dryRun)
			if err != nil {
				return 0, err
			}
			payload := output.Obj(
				"destination", result.Destination,
				"errors", stringsPayload(result.Errors),
			)
			a.emitJob(payload, &jobPath)
			if len(result.Errors) > 0 {
				return 1, nil
			}
			if !dryRun {
				if _, err := job.Update(jobPath,
					job.Field{Key: "destination_root", Value: result.Destination},
					job.Field{Key: "stage", Value: stageAtLeast(mustStringField(state, "stage"), "done")},
				); err != nil {
					return 0, err
				}
				if err := recordHistory(jobPath, "deploy_new", "promoted into "+result.Destination); err != nil {
					return 0, err
				}
			}
			return 0, nil
		}),
	}
	cmd.Flags().StringVar(&candidateRoot, "candidate-root", "", "Candidate directory (required)")
	cmd.Flags().StringVar(&destinationRoot, "destination-root", "", "Library destination (required)")
	cmd.Flags().StringVar(&jobPath, "job", "", "Job JSON file (required)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the plan without writing (optional)")
	return cmd
}

func (a *app) taskDeployReplaceCmd() *cobra.Command {
	var candidateRoot, targetRoot, jobPath string
	scope := newChoiceFlag("", "series", "season")
	var season int64
	var deleteFlag, dryRun bool
	cmd := &cobra.Command{
		Use:   "replace",
		Short: "Replace an existing show or season",
		Long:  "Replace an existing show or season",
		Args:  cobra.NoArgs,
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			if err := requireFlags(cmd, "candidate-root", "target-root", "scope", "job"); err != nil {
				return 0, err
			}
			state, err := guardHostFunc(jobPath)
			if err != nil {
				return 0, err
			}
			if err := requireVerified(state); err != nil {
				return 0, err
			}
			var seasonPtr *int64
			if lookupFlag(cmd, "season").Changed {
				value := season
				seasonPtr = &value
			}
			result, err := replaceCandidateFunc(candidateRoot, targetRoot, scope.value, seasonPtr, dryRun, deleteFlag)
			if err != nil {
				return 0, err
			}
			var backupValue any
			if result.Backup != nil {
				backupValue = *result.Backup
			}
			payload := output.Obj(
				"inherited", pairsPayload(result.Inherited),
				"backup", backupValue,
				"destination", result.Destination,
				"missing_files", stringsPayload(result.MissingFiles),
				"notes", stringsPayload(result.Notes),
				"stays_in_place", stringsPayload(result.StaysInPlace),
				"errors", stringsPayload(result.Errors),
			)
			a.emitJob(payload, &jobPath)
			if len(result.Errors) > 0 {
				return 1, nil
			}
			if !dryRun {
				if _, err := job.Update(jobPath,
					job.Field{Key: "target_root", Value: targetRoot},
					job.Field{Key: "stage", Value: stageAtLeast(mustStringField(state, "stage"), "done")},
				); err != nil {
					return 0, err
				}
				pureAdd := scope.value == "season" && notesContain(result.Notes, PURE_ADD_NOTE)
				taskName := "deploy_replace"
				if pureAdd {
					taskName = "deploy_replace_pure_add"
				}
				if err := recordHistory(jobPath, taskName, "promoted into "+result.Destination); err != nil {
					return 0, err
				}
			}
			return 0, nil
		}),
	}
	cmd.Flags().StringVar(&candidateRoot, "candidate-root", "", "Candidate directory (required)")
	cmd.Flags().StringVar(&targetRoot, "target-root", "", "Existing show directory (required)")
	cmd.Flags().Var(scope, "scope", "Replacement scope (required)")
	cmd.Flags().Int64Var(&season, "season", 0, "Season number for season scope (optional)")
	cmd.Flags().BoolVar(&deleteFlag, "delete", false, "--delete deletes nothing; target-unique files are moved into the backup (optional)")
	cmd.Flags().StringVar(&jobPath, "job", "", "Job JSON file (required)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the plan without writing (optional)")
	return cmd
}

func notesContain(notes []string, target string) bool {
	for _, note := range notes {
		if note == target {
			return true
		}
	}
	return false
}

func (a *app) taskDeployMergeCmd() *cobra.Command {
	var candidateRoot, targetRoot, jobPath string
	var season int64
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "merge",
		Short: "Merge missing season files into an existing show",
		Long:  "Merge missing season files into an existing show",
		Args:  cobra.NoArgs,
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			if err := requireFlags(cmd, "candidate-root", "target-root", "season", "job"); err != nil {
				return 0, err
			}
			state, err := guardHostFunc(jobPath)
			if err != nil {
				return 0, err
			}
			if err := requireVerified(state); err != nil {
				return 0, err
			}
			result, err := mergeCandidateFunc(candidateRoot, targetRoot, season, dryRun)
			if err != nil {
				return 0, err
			}
			preview := result.Collisions
			if len(preview) > MERGE_COLLISION_PREVIEW {
				preview = preview[:MERGE_COLLISION_PREVIEW]
			}
			payload := output.Obj(
				"destination", result.Destination,
				"counts", output.Obj(
					"move", len(result.Moves),
					"skip_same_size", len(result.Skipped),
					"collision", len(result.Collisions),
				),
				"moves", pairsPayload(result.Moves),
				"skipped_same_size", stringsPayload(result.Skipped),
				"collision_paths", stringsPayload(preview),
				"notes", stringsPayload(result.Notes),
				"errors", stringsPayload(result.Errors),
			)
			a.emitJob(payload, &jobPath)
			if len(result.Errors) > 0 {
				return 1, nil
			}
			if !dryRun {
				if _, err := job.Update(jobPath,
					job.Field{Key: "target_root", Value: targetRoot},
					job.Field{Key: "stage", Value: stageAtLeast(mustStringField(state, "stage"), "done")},
				); err != nil {
					return 0, err
				}
				if err := recordHistory(jobPath, "deploy_merge", "merged into "+result.Destination); err != nil {
					return 0, err
				}
			}
			return 0, nil
		}),
	}
	cmd.Flags().StringVar(&candidateRoot, "candidate-root", "", "Candidate item directory (required)")
	cmd.Flags().StringVar(&targetRoot, "target-root", "", "Existing show directory (required)")
	cmd.Flags().Int64Var(&season, "season", 0, "Season number (required)")
	cmd.Flags().StringVar(&jobPath, "job", "", "Job JSON file (required)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the plan without writing (optional)")
	return cmd
}

func (a *app) taskDeployFinalizeCmd() *cobra.Command {
	var candidateRoot, destinationRoot, jobPath string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "finalize",
		Short: "Finalize a completed deploy",
		Long:  "Finalize a completed deploy",
		Args:  cobra.NoArgs,
		RunE: a.run(func(cmd *cobra.Command, args []string) (int, error) {
			if err := requireFlags(cmd, "job", "candidate-root", "destination-root"); err != nil {
				return 0, err
			}
			state, err := guardHostFunc(jobPath)
			if err != nil {
				return 0, err
			}
			evidence := inspectDeployStateFunc(candidateRoot, destinationRoot, state)
			stateValue, _ := evidence.Get("state")
			stateName, _ := stateValue.(string)
			verifyStatus, _ := state.Get("verify_status")
			gatePassed := (stateName == "promoted" || stateName == "promoted_pure_add" || stateName == "promoted_unrecorded") &&
				stageRank(mustGet(state, "stage")) >= job.StageRanks["verify"] &&
				verifyStatus == "passed"
			payload := evidence.Clone()
			payload.Set("gate_passed", gatePassed)
			payload.Set("dry_run", dryRun)
			if gatePassed {
				payload.Set("planned", output.Obj("stage", "done"))
			}
			if dryRun || !gatePassed {
				a.emitJob(payload, &jobPath)
				if gatePassed {
					return 0, nil
				}
				return 1, nil
			}
			if stateName == "promoted_unrecorded" {
				if _, err := job.Update(jobPath,
					job.Field{Key: "destination_root", Value: destinationRoot},
					job.Field{Key: "stage", Value: stageAtLeast(mustStringField(state, "stage"), "done")},
				); err != nil {
					return 0, err
				}
				if err := recordHistory(jobPath, "deploy_new", "promoted into "+destinationRoot); err != nil {
					return 0, err
				}
			} else {
				if _, err := job.SetStage(jobPath, "done"); err != nil {
					return 0, err
				}
			}
			payload.Set("stage", "done")
			if err := recordHistory(jobPath, "deploy_finalize", "finalized "+destinationRoot); err != nil {
				return 0, err
			}
			a.emitJob(payload, &jobPath)
			return 0, nil
		}),
	}
	cmd.Flags().StringVar(&jobPath, "job", "", "Job JSON file (required)")
	cmd.Flags().StringVar(&candidateRoot, "candidate-root", "", "Candidate directory (required)")
	cmd.Flags().StringVar(&destinationRoot, "destination-root", "", "Library destination (required)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the state without writing (optional)")
	return cmd
}
