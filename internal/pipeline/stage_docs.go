package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

func (o *orchestrator) runArchitecture(ctx context.Context) error {
	allowed := map[string]bool{"architecture.md": true}

	err := o.runWithRetries(ctx, "", func(ctx context.Context, attempt int, diag, lastLogPath string, snap *integrity.ControlSnapshot) attemptResult {
		logPath := o.logFilePath("architecture.log")
		req := agy.CallRequest{
			StepName:   "architecture",
			Mode:       agy.ModeAuto,
			Effort:     o.cfg.EffortAudit,
			Model:      o.cfg.ModelAudit,
			LogPath:    logPath,
			AgyLogPath: o.logFilePath("architecture.agy.log"),
		}
		pctx := prompts.Context{
			Stage: string(model.StageArchitecture),
		}

		_, res, ok := o.invokeAgy(ctx, req, "architecture.tmpl", pctx, attempt, diag, lastLogPath)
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
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: "architecture stage produced an empty diff", logPath: logPath}
		}

		if _, err := requireRegularNonEmptyFile(filepath.Join(o.cfg.ProjectDir, "architecture.md"), "architecture.md"); err != nil {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		if err := o.scanPathsForLongDashes([]string{"architecture.md"}); err != nil {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}

		sha, err := o.commitAuthorized(ctx, []string{"architecture.md"}, "docs(arch): add system architecture")
		if err != nil {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		o.state.LastCommitSHA = sha
		return attemptResult{kind: retryNone, logPath: logPath}
	})
	if err != nil {
		return err
	}

	o.state.NextStage = model.StagePlanning
	o.state.NextSpecIter = 0
	o.state.NextSubstep = model.SubstepNone
	if err := o.persistState(); err != nil {
		return model.NewExitError(1, "failed to persist state.json", err)
	}
	return nil
}

func (o *orchestrator) runPlanning(ctx context.Context) error {
	allowedList := []string{"plan.md", "tests-plan.md", "milestones.json"}
	allowed := map[string]bool{
		"plan.md":         true,
		"tests-plan.md":   true,
		"milestones.json": true,
	}

	var milestonesSHA string

	err := o.runWithRetries(ctx, "", func(ctx context.Context, attempt int, diag, lastLogPath string, snap *integrity.ControlSnapshot) attemptResult {
		logPath := o.logFilePath("planning.log")
		req := agy.CallRequest{
			StepName:   "planning",
			Mode:       agy.ModeAuto,
			Effort:     o.cfg.EffortAudit,
			Model:      o.cfg.ModelAudit,
			LogPath:    logPath,
			AgyLogPath: o.logFilePath("planning.agy.log"),
		}
		pctx := prompts.Context{
			Stage: string(model.StagePlanning),
		}

		_, res, ok := o.invokeAgy(ctx, req, "planning.tmpl", pctx, attempt, diag, lastLogPath)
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
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: "planning stage produced an empty diff", logPath: logPath}
		}

		planBytes, err := requireRegularNonEmptyFile(filepath.Join(o.cfg.ProjectDir, "plan.md"), "plan.md")
		if err != nil {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		testsPlanBytes, err := requireRegularNonEmptyFile(filepath.Join(o.cfg.ProjectDir, "tests-plan.md"), "tests-plan.md")
		if err != nil {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		milestonesBytes, err := requireRegularNonEmptyFile(filepath.Join(o.cfg.ProjectDir, "milestones.json"), "milestones.json")
		if err != nil {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}

		manifest, err := schema.ValidateMilestones(milestonesBytes)
		if err != nil {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		if err := integrity.CheckHeadingParity(string(planBytes), string(testsPlanBytes), manifest); err != nil {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		if err := o.scanPathsForLongDashes(allowedList); err != nil {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}

		sha, err := o.commitAuthorized(ctx, allowedList, "docs(plan): add build and test plans")
		if err != nil {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		sum := sha256.Sum256(milestonesBytes)
		milestonesSHA = hex.EncodeToString(sum[:])
		o.state.LastCommitSHA = sha
		return attemptResult{kind: retryNone, logPath: logPath}
	})
	if err != nil {
		return err
	}

	o.state.MilestonesSHA256 = milestonesSHA
	o.state.NextStage = model.StageRules
	o.state.NextSpecIter = 0
	o.state.NextSubstep = model.SubstepNone
	if err := o.persistState(); err != nil {
		return model.NewExitError(1, "failed to persist state.json", err)
	}
	return nil
}

func (o *orchestrator) runRules(ctx context.Context) error {
	var rulesDoc model.RulesDoc

	err := o.runWithRetries(ctx, "", func(ctx context.Context, attempt int, diag, lastLogPath string, snap *integrity.ControlSnapshot) attemptResult {
		logPath := o.logFilePath("rules.log")
		req := agy.CallRequest{
			StepName:   "rules",
			Mode:       agy.ModePlan,
			Effort:     o.cfg.EffortAudit,
			Model:      o.cfg.ModelAudit,
			SchemaPath: o.schemaFilePath("rules_doc.schema.json"),
			LogPath:    logPath,
			AgyLogPath: o.logFilePath("rules.agy.log"),
		}
		pctx := prompts.Context{
			Stage: string(model.StageRules),
		}

		outcome, res, ok := o.invokeAgy(ctx, req, "rules.tmpl", pctx, attempt, diag, lastLogPath)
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

		parsed, err := schema.ValidateRulesDoc(outcome.RawJSON)
		if err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 5, diag: err.Error(), logPath: logPath}
		}

		for i, rule := range parsed.ProjectRules {
			if found, r := integrity.ScanLongDashesString(rule); found {
				return attemptResult{
					kind:     retryIncremental,
					exitCode: 6,
					diag:     fmt.Sprintf("rules_doc.project_rules[%d] contains forbidden dash U+%04X", i, r),
					logPath:  logPath,
				}
			}
		}

		rulesDoc = parsed
		return attemptResult{kind: retryNone, logPath: logPath}
	})
	if err != nil {
		return err
	}

	rendered := logs.RenderRulesMD(rulesDoc)
	if err := fsx.AtomicWriteFile(filepath.Join(o.cfg.ProjectDir, "RULES.md"), []byte(rendered), 0o644); err != nil {
		return model.NewExitError(1, "failed to write RULES.md", err)
	}

	sha, err := o.commitAuthorized(ctx, []string{"RULES.md"}, "docs(rules): add project llm rules")
	if err != nil {
		return model.NewExitError(6, err.Error(), nil)
	}

	o.state.LastCommitSHA = sha
	o.state.NextStage = model.StageMilestone0
	o.state.NextSpecIter = 0
	o.state.NextSubstep = model.SubstepNone
	if err := o.persistState(); err != nil {
		return model.NewExitError(1, "failed to persist state.json", err)
	}
	return nil
}
