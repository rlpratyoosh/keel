package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/rlpratyoosh/keel/internal/agy"
	"github.com/rlpratyoosh/keel/internal/integrity"
	"github.com/rlpratyoosh/keel/internal/logs"
	"github.com/rlpratyoosh/keel/internal/model"
	"github.com/rlpratyoosh/keel/internal/prompts"
	"github.com/rlpratyoosh/keel/internal/schema"
)

var m0HeadingTitleRE = regexp.MustCompile(`^## m0:\s*(.+)$`)

func (o *orchestrator) runMilestone0(ctx context.Context) error {
	manifest, err := o.loadVerifiedMilestones()
	if err != nil {
		return model.NewExitError(6, err.Error(), nil)
	}

	err = o.runWithRetries(ctx, "", func(ctx context.Context, attempt int, diag, lastLogPath string, snap *integrity.ControlSnapshot) attemptResult {
		logPath := o.logFilePath("milestone-0.log")
		req := agy.CallRequest{
			StepName:   "milestone-0",
			Mode:       agy.ModeAuto,
			Effort:     o.cfg.EffortBuild,
			Model:      o.cfg.ModelBuild,
			SchemaPath: o.schemaFilePath("milestone_report.schema.json"),
			LogPath:    logPath,
			AgyLogPath: o.logFilePath("milestone-0.agy.log"),
		}
		pctx := prompts.Context{
			Stage: string(model.StageMilestone0),
		}

		outcome, res, ok := o.invokeAgy(ctx, req, "milestone_0.tmpl", pctx, attempt, diag, lastLogPath)
		if !ok {
			return res
		}

		if err := o.verifyRepoAndSnapshot(ctx, snap); err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: err.Error(), logPath: logPath}
		}

		entriesBefore, err := o.repo.StatusPorcelain(ctx)
		if err != nil {
			return attemptResult{kind: retryFatal, exitCode: 1, err: model.NewExitError(1, "failed to inspect git status", err)}
		}
		if err := integrity.CheckMilestone0Paths(entriesBefore); err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		if err := integrity.CheckGitignoreEntries(o.cfg.ProjectDir); err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		if len(entriesBefore) == 0 {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: "milestone_0 produced an empty diff", logPath: logPath}
		}

		report, err := schema.ValidateMilestoneReport(outcome.RawJSON)
		if err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 5, diag: err.Error(), logPath: logPath}
		}
		if err := scanMilestoneReportForLongDashes(report); err != nil {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}

		buildLogPath := o.logFilePath("milestone-0-build.log")
		if err := o.verifyMilestonesSHA256(); err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		buildRes, err := o.runShellCommand(ctx, manifest.BuildCmd, buildLogPath)
		if err != nil {
			return attemptResult{kind: retryFatal, exitCode: 1, err: model.NewExitError(1, "failed to run build_cmd", err)}
		}
		if snapErr := o.verifyRepoAndSnapshot(ctx, snap); snapErr != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: snapErr.Error(), logPath: buildLogPath}
		}
		if buildRes.TimedOut {
			return attemptResult{kind: retryIncremental, exitCode: 7, diag: "build_cmd timed out", logPath: buildLogPath}
		}
		if buildRes.ExitCode != 0 {
			return attemptResult{
				kind:     retryIncremental,
				exitCode: 6,
				diag:     formatCmdFailure("build_cmd", buildRes),
				logPath:  buildLogPath,
			}
		}

		if manifest.LintCmd != "" {
			lintLogPath := o.logFilePath("milestone-0-lint.log")
			if err := o.verifyMilestonesSHA256(); err != nil {
				return attemptResult{kind: retryFullReset, exitCode: 6, diag: err.Error(), logPath: lintLogPath}
			}
			lintRes, err := o.runShellCommand(ctx, manifest.LintCmd, lintLogPath)
			if err != nil {
				return attemptResult{kind: retryFatal, exitCode: 1, err: model.NewExitError(1, "failed to run lint_cmd", err)}
			}
			if snapErr := o.verifyRepoAndSnapshot(ctx, snap); snapErr != nil {
				return attemptResult{kind: retryFullReset, exitCode: 6, diag: snapErr.Error(), logPath: lintLogPath}
			}
			if lintRes.TimedOut {
				return attemptResult{kind: retryIncremental, exitCode: 7, diag: "lint_cmd timed out", logPath: lintLogPath}
			}
			if lintRes.ExitCode != 0 {
				return attemptResult{
					kind:     retryIncremental,
					exitCode: 6,
					diag:     formatCmdFailure("lint_cmd", lintRes),
					logPath:  lintLogPath,
				}
			}
		}

		if err := o.verifyRepoAndSnapshot(ctx, snap); err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		entriesAfter, err := o.repo.StatusPorcelain(ctx)
		if err != nil {
			return attemptResult{kind: retryFatal, exitCode: 1, err: model.NewExitError(1, "failed to inspect post-command git status", err)}
		}
		if err := integrity.CheckMilestone0Paths(entriesAfter); err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		if err := integrity.CheckGitignoreEntries(o.cfg.ProjectDir); err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		if !statusEntriesEqual(entriesBefore, entriesAfter) {
			return attemptResult{
				kind:     retryIncremental,
				exitCode: 6,
				diag:     fmt.Sprintf("post-command git status changed: %s", formatStatusDiff(entriesBefore, entriesAfter)),
				logPath:  logPath,
			}
		}

		authorized := authorizedPathsFromStatus(entriesAfter)
		if err := o.scanPathsForLongDashes(authorized); err != nil {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}

		devLogPath := filepath.Join(o.cfg.ProjectDir, "dev-log.md")
		priorLog, hadLog, err := readOptionalFile(devLogPath)
		if err != nil {
			return attemptResult{kind: retryFatal, exitCode: 1, err: model.NewExitError(1, "failed to snapshot dev-log.md", err)}
		}
		m0Title := o.readMilestone0Title()
		if err := logs.AppendLogEntry(devLogPath, "m0", m0Title, "dev", report); err != nil {
			return attemptResult{kind: retryFatal, exitCode: 1, err: model.NewExitError(1, "failed to append dev-log.md", err)}
		}

		commitPaths := append(append([]string(nil), authorized...), "dev-log.md")
		sha, err := o.commitAuthorized(ctx, commitPaths, "chore(m0): initialize project setup and stubs")
		if err != nil {
			_ = restoreOptionalFile(devLogPath, priorLog, hadLog)
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}

		o.state.LastCommitSHA = sha
		return attemptResult{kind: retryNone, logPath: logPath}
	})
	if err != nil {
		return err
	}

	o.state.NextStage = model.StageTestMilestones
	o.state.NextMilestone = 1
	o.state.NextSubstep = model.SubstepNone
	if err := o.persistState(); err != nil {
		return model.NewExitError(1, "failed to persist state.json", err)
	}
	return nil
}

func (o *orchestrator) readMilestone0Title() string {
	data, err := os.ReadFile(filepath.Join(o.cfg.ProjectDir, "plan.md"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "Project Setup and Stubs"
	}
	normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		if match := m0HeadingTitleRE.FindStringSubmatch(line); len(match) == 2 {
			title := strings.TrimSpace(match[1])
			if title != "" {
				return title
			}
		}
	}
	return "Project Setup and Stubs"
}
