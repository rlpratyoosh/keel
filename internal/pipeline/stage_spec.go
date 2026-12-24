package pipeline

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/keel-cli/keel/internal/agy"
	"github.com/keel-cli/keel/internal/fsx"
	"github.com/keel-cli/keel/internal/integrity"
	"github.com/keel-cli/keel/internal/model"
	"github.com/keel-cli/keel/internal/prompts"
	"github.com/keel-cli/keel/internal/schema"
)

func (o *orchestrator) runSpecLoop(ctx context.Context) error {
	if o.state.NextSpecIter < 1 {
		o.state.NextSpecIter = 1
	}

	for o.state.NextStage == model.StageSpecLoop {
		switch o.state.NextSubstep {
		case model.SubstepNone, model.SubstepAudit:
			iter := o.state.NextSpecIter
			stepName := fmt.Sprintf("spec-audit-%d", iter)
			reportRel := fmt.Sprintf(".workflow/reports/spec-audit-%d.json", iter)

			report, err := o.runSpecAudit(ctx, stepName, iter, reportRel)
			if err != nil {
				return err
			}

			if len(report.Blockers) == 0 {
				o.state.NextStage = model.StageArchitecture
				o.state.NextSpecIter = 0
				o.state.NextSubstep = model.SubstepNone
				if err := o.persistState(); err != nil {
					return model.NewExitError(1, "failed to persist state.json", err)
				}
				return nil
			}

			o.state.NextStage = model.StageSpecLoop
			o.state.NextSpecIter = iter
			o.state.NextSubstep = model.SubstepFix
			if err := o.persistState(); err != nil {
				return model.NewExitError(1, "failed to persist state.json", err)
			}

		case model.SubstepFix:
			iter := o.state.NextSpecIter
			if err := o.runSpecFix(ctx, iter); err != nil {
				return err
			}

			if iter < o.state.SpecIters {
				o.state.NextStage = model.StageSpecLoop
				o.state.NextSpecIter = iter + 1
				o.state.NextSubstep = model.SubstepAudit
			} else {
				o.state.NextStage = model.StageSpecLoop
				o.state.NextSpecIter = o.state.SpecIters
				o.state.NextSubstep = model.SubstepFinalAudit
			}
			if err := o.persistState(); err != nil {
				return model.NewExitError(1, "failed to persist state.json", err)
			}

		case model.SubstepFinalAudit:
			iter := o.state.SpecIters
			reportRel := ".workflow/reports/spec-audit-final.json"
			report, err := o.runSpecAudit(ctx, "spec-audit-final", iter, reportRel)
			if err != nil {
				return err
			}

			if len(report.Blockers) == 0 || o.cfg.AllowDirtySpec {
				o.state.NextStage = model.StageArchitecture
				o.state.NextSpecIter = 0
				o.state.NextSubstep = model.SubstepNone
				if err := o.persistState(); err != nil {
					return model.NewExitError(1, "failed to persist state.json", err)
				}
				return nil
			}

			o.printBlockerSummary(report.Blockers)
			return model.NewExitError(4, fmt.Sprintf("spec audit failed with %d remaining blocker(s)", len(report.Blockers)), nil)

		default:
			return model.NewExitError(1, fmt.Sprintf("invalid spec_loop substep %q", o.state.NextSubstep), nil)
		}
	}

	return nil
}

func (o *orchestrator) runSpecAudit(ctx context.Context, stepName string, iter int, reportRel string) (model.AuditReport, error) {
	var (
		report  model.AuditReport
		rawJSON []byte
	)

	err := o.runWithRetries(ctx, "", func(ctx context.Context, attempt int, diag, lastLogPath string, snap *integrity.ControlSnapshot) attemptResult {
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
			Stage:      string(model.StageSpecLoop),
			Iteration:  iter,
			ReportPath: reportRel,
		}

		outcome, res, ok := o.invokeAgy(ctx, req, "spec_audit.tmpl", pctx, attempt, diag, lastLogPath)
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

func (o *orchestrator) runSpecFix(ctx context.Context, iter int) error {
	stepName := fmt.Sprintf("spec-fix-%d", iter)
	reportRel := fmt.Sprintf(".workflow/reports/spec-audit-%d.json", iter)
	allowed := map[string]bool{"spec.md": true}

	return o.runWithRetries(ctx, "", func(ctx context.Context, attempt int, diag, lastLogPath string, snap *integrity.ControlSnapshot) attemptResult {
		logPath := o.logFilePath(stepName + ".log")
		req := agy.CallRequest{
			StepName:   stepName,
			Mode:       agy.ModeAuto,
			Effort:     o.cfg.EffortAudit,
			Model:      o.cfg.ModelAudit,
			LogPath:    logPath,
			AgyLogPath: o.logFilePath(stepName + ".agy.log"),
		}
		pctx := prompts.Context{
			Stage:      string(model.StageSpecLoop),
			Iteration:  iter,
			ReportPath: reportRel,
		}

		_, res, ok := o.invokeAgy(ctx, req, "spec_fix.tmpl", pctx, attempt, diag, lastLogPath)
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
		if err := integrity.CheckAllowedPaths(entries, allowed); err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		if len(entries) == 0 {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: "spec fix produced an empty diff", logPath: logPath}
		}

		if _, err := requireRegularNonEmptyFile(filepath.Join(o.cfg.ProjectDir, "spec.md"), "spec.md"); err != nil {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		if err := o.scanPathsForLongDashes([]string{"spec.md"}); err != nil {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}

		commitMsg := fmt.Sprintf("docs(spec): apply audit iteration %d", iter)
		sha, err := o.commitAuthorized(ctx, []string{"spec.md"}, commitMsg)
		if err != nil {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		o.state.LastCommitSHA = sha
		return attemptResult{kind: retryNone, logPath: logPath}
	})
}

func (o *orchestrator) printBlockerSummary(blockers []model.Blocker) {
	fmt.Fprintf(o.stderr, "spec audit found %d remaining blocker(s):\n", len(blockers))
	for _, b := range blockers {
		fmt.Fprintf(o.stderr, "- [%s] (%s) %s: %s | fix: %s\n", b.ID, b.Category, b.Location, b.Issue, b.RequiredFix)
	}
}
