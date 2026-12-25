package pipeline

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/rlpratyoosh/keel/internal/agy"
	"github.com/rlpratyoosh/keel/internal/fsx"
	"github.com/rlpratyoosh/keel/internal/integrity"
	"github.com/rlpratyoosh/keel/internal/logs"
	"github.com/rlpratyoosh/keel/internal/model"
	"github.com/rlpratyoosh/keel/internal/prompts"
	"github.com/rlpratyoosh/keel/internal/schema"
)

func (o *orchestrator) runImplementationLoop(ctx context.Context) error {
	manifest, err := o.loadVerifiedMilestones()
	if err != nil {
		return model.NewExitError(6, err.Error(), nil)
	}

	if o.state.NextMilestone < 1 {
		o.state.NextMilestone = 1
	}

	for o.state.NextStage == model.StageImplementationLoop && o.state.NextMilestone <= len(manifest.Milestones) {
		k := o.state.NextMilestone
		m := manifest.Milestones[k-1]

		switch o.state.NextSubstep {
		case model.SubstepNone, model.SubstepDev:
			if err := o.runImplDevOrFix(ctx, manifest, m, false); err != nil {
				return err
			}
			if o.state.Level == 1 {
				o.state.NextStage = model.StageImplementationLoop
				o.state.NextMilestone = k
				o.state.NextSubstep = model.SubstepVerify
			} else {
				o.state.PrevMilestoneSHA = o.state.LastCommitSHA
				o.advanceAfterMilestone(k, len(manifest.Milestones))
			}
			if err := o.persistState(); err != nil {
				return model.NewExitError(1, "failed to persist state.json", err)
			}

		case model.SubstepVerify:
			report, err := o.runLevel1Verify(ctx, m)
			if err != nil {
				return err
			}
			if len(report.Blockers) == 0 {
				o.state.PrevMilestoneSHA = o.state.LastCommitSHA
				o.advanceAfterMilestone(k, len(manifest.Milestones))
			} else {
				o.state.NextStage = model.StageImplementationLoop
				o.state.NextMilestone = k
				o.state.NextSubstep = model.SubstepFix
			}
			if err := o.persistState(); err != nil {
				return model.NewExitError(1, "failed to persist state.json", err)
			}

		case model.SubstepFix:
			if err := o.runImplDevOrFix(ctx, manifest, m, true); err != nil {
				return err
			}
			o.state.PrevMilestoneSHA = o.state.LastCommitSHA
			o.advanceAfterMilestone(k, len(manifest.Milestones))
			if err := o.persistState(); err != nil {
				return model.NewExitError(1, "failed to persist state.json", err)
			}

		default:
			return model.NewExitError(1, fmt.Sprintf("invalid implementation_loop substep %q", o.state.NextSubstep), nil)
		}
	}

	if o.state.NextStage == model.StageImplementationLoop {
		o.state.NextStage = model.StageFinalize
		o.state.NextMilestone = 0
		o.state.NextSubstep = model.SubstepNone
		if err := o.persistState(); err != nil {
			return model.NewExitError(1, "failed to persist state.json", err)
		}
	}
	return nil
}

func (o *orchestrator) advanceAfterMilestone(k, total int) {
	if k < total {
		o.state.NextStage = model.StageImplementationLoop
		o.state.NextMilestone = k + 1
		o.state.NextSubstep = model.SubstepDev
		return
	}
	o.state.NextStage = model.StageFinalize
	o.state.NextMilestone = 0
	o.state.NextSubstep = model.SubstepNone
}

func (o *orchestrator) runImplDevOrFix(ctx context.Context, manifest model.MilestonesManifest, m model.Milestone, isFix bool) error {
	stepName := fmt.Sprintf("dev-%s", m.Tag)
	templateName := "dev_milestone.tmpl"
	role := "dev"
	commitMsg := fmt.Sprintf("feat(%s): %s", m.Tag, m.CommitSummary)
	reportRel := ""
	if isFix {
		stepName = fmt.Sprintf("fix-%s", m.Tag)
		templateName = "level1_fix.tmpl"
		role = "level1-fix"
		commitMsg = fmt.Sprintf("fix(%s): resolve verification findings", m.Tag)
		reportRel = fmt.Sprintf(".workflow/reports/verify-%s.json", m.Tag)
	}

	return o.runWithRetries(ctx, "", func(ctx context.Context, attempt int, diag, lastLogPath string, snap *integrity.ControlSnapshot) attemptResult {
		attemptStep := stepName
		if attempt > 0 {
			attemptStep = fmt.Sprintf("%s-retry%d", stepName, attempt)
		}
		logPath := o.logFilePath(attemptStep + ".log")
		req := agy.CallRequest{
			StepName:   stepName,
			Mode:       agy.ModeAuto,
			Effort:     o.cfg.EffortBuild,
			Model:      o.cfg.ModelBuild,
			SchemaPath: o.schemaFilePath("milestone_report.schema.json"),
			LogPath:    logPath,
			AgyLogPath: o.logFilePath(attemptStep + ".agy.log"),
		}
		pctx := prompts.Context{
			Stage:      string(model.StageImplementationLoop),
			Milestone:  m,
			ReportPath: reportRel,
		}

		outcome, res, ok := o.invokeAgy(ctx, req, templateName, pctx, attempt, diag, lastLogPath)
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
		if err := integrity.CheckDualBaselineImmutability(ctx, o.repo, o.state.TestsLockSHA, o.state.LastCommitSHA, entriesBefore); err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		if err := integrity.CheckGitignoreEntries(o.cfg.ProjectDir); err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		if len(entriesBefore) == 0 {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: fmt.Sprintf("%s produced an empty diff", stepName), logPath: logPath}
		}

		report, err := schema.ValidateMilestoneReport(outcome.RawJSON)
		if err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 5, diag: err.Error(), logPath: logPath}
		}
		if err := scanMilestoneReportForLongDashes(report); err != nil {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}

		if res, ok := o.runGateCommand(ctx, snap, "build_cmd", manifest.BuildCmd, o.logFilePath(attemptStep+"-build.log")); !ok {
			return res
		}
		if manifest.LintCmd != "" {
			if res, ok := o.runGateCommand(ctx, snap, "lint_cmd", manifest.LintCmd, o.logFilePath(attemptStep+"-lint.log")); !ok {
				return res
			}
		}
		for i := 0; i < m.ID && i < len(manifest.Milestones); i++ {
			cm := manifest.Milestones[i]
			label := fmt.Sprintf("%s test_cmd", cm.Tag)
			testLogPath := o.logFilePath(fmt.Sprintf("%s-test-%s.log", attemptStep, cm.Tag))
			if res, ok := o.runGateCommand(ctx, snap, label, cm.TestCmd, testLogPath); !ok {
				return res
			}
		}

		if err := o.verifyRepoAndSnapshot(ctx, snap); err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		entriesAfter, err := o.repo.StatusPorcelain(ctx)
		if err != nil {
			return attemptResult{kind: retryFatal, exitCode: 1, err: model.NewExitError(1, "failed to inspect post-command git status", err)}
		}
		if err := integrity.CheckDualBaselineImmutability(ctx, o.repo, o.state.TestsLockSHA, o.state.LastCommitSHA, entriesAfter); err != nil {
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
		if err := logs.AppendLogEntry(devLogPath, m.Tag, m.Title, role, report); err != nil {
			return attemptResult{kind: retryFatal, exitCode: 1, err: model.NewExitError(1, "failed to append dev-log.md", err)}
		}

		commitPaths := append(append([]string(nil), authorized...), "dev-log.md")
		sha, err := o.commitAuthorized(ctx, commitPaths, commitMsg)
		if err != nil {
			_ = restoreOptionalFile(devLogPath, priorLog, hadLog)
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}

		o.state.LastCommitSHA = sha
		return attemptResult{kind: retryNone, logPath: logPath}
	})
}

func (o *orchestrator) runGateCommand(ctx context.Context, snap *integrity.ControlSnapshot, label, command, logPath string) (attemptResult, bool) {
	if err := o.verifyMilestonesSHA256(); err != nil {
		return attemptResult{kind: retryFullReset, exitCode: 6, diag: err.Error(), logPath: logPath}, false
	}
	res, err := o.runShellCommand(ctx, command, logPath)
	if err != nil {
		return attemptResult{kind: retryFatal, exitCode: 1, err: model.NewExitError(1, "failed to run "+label, err)}, false
	}
	if snapErr := o.verifyRepoAndSnapshot(ctx, snap); snapErr != nil {
		return attemptResult{kind: retryFullReset, exitCode: 6, diag: snapErr.Error(), logPath: logPath}, false
	}
	if res.TimedOut {
		return attemptResult{kind: retryIncremental, exitCode: 7, diag: label + " timed out", logPath: logPath}, false
	}
	if res.ExitCode != 0 {
		return attemptResult{
			kind:     retryIncremental,
			exitCode: 6,
			diag:     formatCmdFailure(label, res),
			logPath:  logPath,
		}, false
	}
	return attemptResult{}, true
}

func (o *orchestrator) runLevel1Verify(ctx context.Context, m model.Milestone) (model.AuditReport, error) {
	stepName := fmt.Sprintf("verify-%s", m.Tag)
	diffRel := fmt.Sprintf(".workflow/reports/diff-%s.patch", m.Tag)
	reportRel := fmt.Sprintf(".workflow/reports/verify-%s.json", m.Tag)

	if err := o.writeMilestoneDiffPatch(ctx, m.Tag); err != nil {
		return model.AuditReport{}, model.NewExitError(1, fmt.Sprintf("failed to write %s", diffRel), err)
	}

	var (
		report  model.AuditReport
		rawJSON []byte
	)

	err := o.runWithRetries(ctx, diffRel, func(ctx context.Context, attempt int, diag, lastLogPath string, snap *integrity.ControlSnapshot) attemptResult {
		logPath := o.logFilePath(stepName + ".log")
		req := agy.CallRequest{
			StepName:   stepName,
			Mode:       agy.ModePlan,
			Effort:     o.cfg.EffortAudit,
			Model:      o.cfg.ModelAudit,
			SchemaPath: o.schemaFilePath("audit_report.schema.json"),
			LogPath:    logPath,
			AgyLogPath: o.logFilePath(stepName + ".agy.log"),
		}
		pctx := prompts.Context{
			Stage:         string(model.StageImplementationLoop),
			Milestone:     m,
			PrevCommitSHA: o.state.PrevMilestoneSHA,
			DiffPath:      diffRel,
			ReportPath:    reportRel,
		}

		outcome, res, ok := o.invokeAgy(ctx, req, "level1_verify.tmpl", pctx, attempt, diag, lastLogPath)
		if !ok {
			return res
		}

		if err := o.verifyRepoAndSnapshot(ctx, snap); err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: err.Error(), logPath: logPath}
		}

		entries, err := o.repo.StatusPorcelain(ctx)
		if err != nil {
			return attemptResult{kind: retryFatal, exitCode: 1, err: model.NewExitError(1, "failed to inspect git status", err)}
		}
		if err := integrity.CheckReadOnlyClean(entries); err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: err.Error(), logPath: logPath}
		}

		parsed, err := schema.ValidateAuditReport(outcome.RawJSON)
		if err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 5, diag: err.Error(), logPath: logPath}
		}

		report = parsed
		rawJSON = outcome.RawJSON
		return attemptResult{kind: retryNone, logPath: logPath}
	})
	if err != nil {
		return model.AuditReport{}, err
	}

	reportPath := filepath.Join(o.cfg.ProjectDir, reportRel)
	if err := fsx.AtomicWriteFile(reportPath, ensureTrailingNewline(rawJSON), 0o644); err != nil {
		return model.AuditReport{}, model.NewExitError(1, fmt.Sprintf("failed to write %s", reportRel), err)
	}
	return report, nil
}

func (o *orchestrator) writeMilestoneDiffPatch(ctx context.Context, tag string) error {
	patch, err := o.repo.DiffPatch(ctx, o.state.PrevMilestoneSHA, o.state.LastCommitSHA)
	if err != nil {
		return err
	}
	diffPath := filepath.Join(o.cfg.ProjectDir, ".workflow", "reports", fmt.Sprintf("diff-%s.patch", tag))
	return fsx.AtomicWriteFile(diffPath, patch, 0o644)
}
