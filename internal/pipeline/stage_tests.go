package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/rlpratyoosh/keel/internal/agy"
	"github.com/rlpratyoosh/keel/internal/fsx"
	"github.com/rlpratyoosh/keel/internal/integrity"
	"github.com/rlpratyoosh/keel/internal/logs"
	"github.com/rlpratyoosh/keel/internal/model"
	"github.com/rlpratyoosh/keel/internal/prompts"
	"github.com/rlpratyoosh/keel/internal/schema"
)

var pytestCmdRE = regexp.MustCompile(`(?i)\bpytest\b`)

func (o *orchestrator) runTestMilestones(ctx context.Context) error {
	manifest, err := o.loadVerifiedMilestones()
	if err != nil {
		return model.NewExitError(6, err.Error(), nil)
	}

	if o.state.NextMilestone < 1 {
		o.state.NextMilestone = 1
	}

	for o.state.NextStage == model.StageTestMilestones && o.state.NextMilestone <= len(manifest.Milestones) {
		k := o.state.NextMilestone
		m := manifest.Milestones[k-1]
		if err := o.runSingleTestMilestone(ctx, manifest, m); err != nil {
			return err
		}

		if k < len(manifest.Milestones) {
			o.state.NextStage = model.StageTestMilestones
			o.state.NextMilestone = k + 1
			o.state.NextSubstep = model.SubstepNone
		} else {
			o.state.NextStage = model.StageLockTests
			o.state.NextMilestone = 0
			o.state.NextSubstep = model.SubstepNone
		}
		if err := o.persistState(); err != nil {
			return model.NewExitError(1, "failed to persist state.json", err)
		}
	}

	if o.state.NextStage == model.StageTestMilestones {
		o.state.NextStage = model.StageLockTests
		o.state.NextMilestone = 0
		o.state.NextSubstep = model.SubstepNone
		if err := o.persistState(); err != nil {
			return model.NewExitError(1, "failed to persist state.json", err)
		}
	}
	return nil
}

func (o *orchestrator) runSingleTestMilestone(ctx context.Context, manifest model.MilestonesManifest, m model.Milestone) error {
	stepName := fmt.Sprintf("test-%s", m.Tag)

	return o.runWithRetries(ctx, "", func(ctx context.Context, attempt int, diag, lastLogPath string, snap *integrity.ControlSnapshot) attemptResult {
		logPath := o.logFilePath(stepName + ".log")
		req := agy.CallRequest{
			StepName:   stepName,
			Mode:       agy.ModeAuto,
			Effort:     o.cfg.EffortBuild,
			Model:      o.cfg.ModelBuild,
			SchemaPath: o.schemaFilePath("milestone_report.schema.json"),
			LogPath:    logPath,
			AgyLogPath: o.logFilePath(stepName + ".agy.log"),
		}
		pctx := prompts.Context{
			Stage:     string(model.StageTestMilestones),
			Milestone: m,
		}

		outcome, res, ok := o.invokeAgy(ctx, req, "test_milestone.tmpl", pctx, attempt, diag, lastLogPath)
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
		newTestFiles, err := integrity.CheckTestMilestonePaths(entriesBefore)
		if err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: err.Error(), logPath: logPath}
		}
		if len(newTestFiles) == 0 {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: "test milestone must add at least one new file under tests/", logPath: logPath}
		}
		for _, rel := range newTestFiles {
			if _, err := requireRegularNonEmptyFile(filepath.Join(o.cfg.ProjectDir, rel), rel); err != nil {
				return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
			}
		}

		report, err := schema.ValidateMilestoneReport(outcome.RawJSON)
		if err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 5, diag: err.Error(), logPath: logPath}
		}
		if err := scanMilestoneReportForLongDashes(report); err != nil {
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}

		compileLogPath := o.logFilePath(stepName + "-compile.log")
		if err := o.verifyMilestonesSHA256(); err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: err.Error(), logPath: compileLogPath}
		}
		compileRes, err := o.runShellCommand(ctx, manifest.TestCompileCmd, compileLogPath)
		if err != nil {
			return attemptResult{kind: retryFatal, exitCode: 1, err: model.NewExitError(1, "failed to run test_compile_cmd", err)}
		}
		if postErr := o.verifyTestPostCommand(ctx, snap); postErr != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: postErr.Error(), logPath: compileLogPath}
		}
		if compileRes.TimedOut {
			_ = o.cleanUntrackedExcept(ctx, newTestFiles)
			return attemptResult{kind: retryIncremental, exitCode: 7, diag: "test_compile_cmd timed out", logPath: compileLogPath}
		}
		if compileRes.ExitCode != 0 {
			_ = o.cleanUntrackedExcept(ctx, newTestFiles)
			return attemptResult{
				kind:     retryIncremental,
				exitCode: 6,
				diag:     formatCmdFailure("test_compile_cmd", compileRes),
				logPath:  compileLogPath,
			}
		}

		runLogPath := o.logFilePath(stepName + "-run.log")
		if err := o.verifyMilestonesSHA256(); err != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: err.Error(), logPath: runLogPath}
		}
		runRes, err := o.runShellCommand(ctx, m.TestCmd, runLogPath)
		if err != nil {
			return attemptResult{kind: retryFatal, exitCode: 1, err: model.NewExitError(1, "failed to run milestone test_cmd", err)}
		}
		if postErr := o.verifyTestPostCommand(ctx, snap); postErr != nil {
			return attemptResult{kind: retryFullReset, exitCode: 6, diag: postErr.Error(), logPath: runLogPath}
		}
		if runRes.TimedOut {
			_ = o.cleanUntrackedExcept(ctx, newTestFiles)
			return attemptResult{kind: retryIncremental, exitCode: 7, diag: fmt.Sprintf("%s test_cmd timed out", m.Tag), logPath: runLogPath}
		}
		if !isValidRedTestExit(m.TestCmd, runRes.ExitCode) {
			_ = o.cleanUntrackedExcept(ctx, newTestFiles)
			return attemptResult{
				kind:     retryIncremental,
				exitCode: 6,
				diag:     formatRedTestFailure(m.Tag, m.TestCmd, runRes.ExitCode),
				logPath:  runLogPath,
			}
		}

		for _, rel := range newTestFiles {
			if _, err := requireRegularNonEmptyFile(filepath.Join(o.cfg.ProjectDir, rel), rel); err != nil {
				_ = o.cleanUntrackedExcept(ctx, newTestFiles)
				return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
			}
		}
		if err := o.scanPathsForLongDashes(newTestFiles); err != nil {
			_ = o.cleanUntrackedExcept(ctx, newTestFiles)
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}

		testsLogPath := filepath.Join(o.cfg.ProjectDir, "tests-log.md")
		priorLog, hadLog, err := readOptionalFile(testsLogPath)
		if err != nil {
			return attemptResult{kind: retryFatal, exitCode: 1, err: model.NewExitError(1, "failed to snapshot tests-log.md", err)}
		}
		if err := logs.AppendLogEntry(testsLogPath, m.Tag, m.Title, "test", report); err != nil {
			return attemptResult{kind: retryFatal, exitCode: 1, err: model.NewExitError(1, "failed to append tests-log.md", err)}
		}

		commitPaths := append(append([]string(nil), newTestFiles...), "tests-log.md")
		commitMsg := fmt.Sprintf("test(%s): add tests for %s", m.Tag, m.CommitSummary)
		sha, err := o.commitAuthorized(ctx, commitPaths, commitMsg)
		if err != nil {
			_ = restoreOptionalFile(testsLogPath, priorLog, hadLog)
			_ = o.cleanUntrackedExcept(ctx, newTestFiles)
			return attemptResult{kind: retryIncremental, exitCode: 6, diag: err.Error(), logPath: logPath}
		}

		o.state.LastCommitSHA = sha
		if err := o.repo.CleanUntracked(ctx, []string{".workflow/", ".keel.json"}); err != nil {
			return attemptResult{kind: retryFatal, exitCode: 1, err: model.NewExitError(1, "failed to clean runner artifacts after test milestone commit", err)}
		}
		return attemptResult{kind: retryNone, logPath: logPath}
	})
}

func (o *orchestrator) runLockTests(ctx context.Context) error {
	headSHA, err := o.repo.RevParseHead(ctx)
	if err != nil {
		return model.NewExitError(1, "failed to read HEAD SHA before lock_tests", err)
	}
	if headSHA != o.state.LastCommitSHA {
		return model.NewExitError(6, fmt.Sprintf("HEAD mismatch before lock_tests: got %s, want %s", headSHA, o.state.LastCommitSHA), nil)
	}

	testsDir := filepath.Join(o.cfg.ProjectDir, "tests")
	if info, err := os.Stat(testsDir); err != nil || !info.IsDir() {
		return model.NewExitError(6, "tests/ directory missing before lock_tests", err)
	}

	o.state.TestsLockSHA = headSHA
	o.state.PrevMilestoneSHA = headSHA
	o.state.TestsLocked = true
	o.state.NextStage = model.StageImplementationLoop
	o.state.NextMilestone = 1
	o.state.NextSubstep = model.SubstepDev
	if err := o.persistState(); err != nil {
		return model.NewExitError(1, "failed to persist state.json for lock_tests", err)
	}

	if err := fsx.LockDir(testsDir); err != nil {
		return model.NewExitError(1, "failed to lock tests/ directory", err)
	}
	return nil
}

func (o *orchestrator) verifyTestPostCommand(ctx context.Context, snap *integrity.ControlSnapshot) error {
	if err := o.verifyRepoAndSnapshot(ctx, snap); err != nil {
		return err
	}
	entries, err := o.repo.StatusPorcelain(ctx)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.XY != "??" {
			return fmt.Errorf("test command mutated tracked path %q (%s)", entry.Path, entry.XY)
		}
	}
	return nil
}

func (o *orchestrator) cleanUntrackedExcept(ctx context.Context, keep []string) error {
	entries, err := o.repo.StatusPorcelain(ctx)
	if err != nil {
		return err
	}
	keepSet := make(map[string]bool, len(keep))
	for _, rel := range keep {
		keepSet[rel] = true
	}

	var dirsToPrune []string
	for _, entry := range entries {
		if entry.XY != "??" || keepSet[entry.Path] {
			continue
		}
		if entry.Path == ".keel.json" || entry.Path == ".workflow" || len(entry.Path) >= 10 && entry.Path[:10] == ".workflow/" {
			continue
		}
		full := filepath.Join(o.cfg.ProjectDir, entry.Path)
		if err := os.RemoveAll(full); err != nil && !os.IsNotExist(err) {
			return err
		}
		dirsToPrune = append(dirsToPrune, filepath.Dir(full))
	}

	testsDir := filepath.Join(o.cfg.ProjectDir, "tests")
	for _, dir := range dirsToPrune {
		for dir != o.cfg.ProjectDir && dir != testsDir && dir != string(os.PathSeparator) && dir != "." {
			if err := os.Remove(dir); err != nil {
				break
			}
			dir = filepath.Dir(dir)
		}
	}
	return nil
}

func isValidRedTestExit(testCmd string, exitCode int) bool {
	if pytestCmdRE.MatchString(testCmd) {
		return exitCode == 1
	}
	return exitCode >= 1 && exitCode <= 125
}

func formatRedTestFailure(tag, testCmd string, exitCode int) string {
	if pytestCmdRE.MatchString(testCmd) {
		return fmt.Sprintf("%s pytest red-test check failed: got exit code %d, want 1", tag, exitCode)
	}
	return fmt.Sprintf("%s red-test check failed: got exit code %d, want 1..125", tag, exitCode)
}
