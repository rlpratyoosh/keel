package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/rlpratyoosh/keel/internal/fsx"
	"github.com/rlpratyoosh/keel/internal/model"
)

func (o *orchestrator) runFinalize(ctx context.Context) error {
	manifest, err := o.loadVerifiedMilestones()
	if err != nil {
		return model.NewExitError(6, err.Error(), nil)
	}

	fullRes, err := o.runShellCommand(ctx, manifest.FullTestCmd, o.logFilePath("finalize-full-test.log"))
	if err != nil {
		return model.NewExitError(1, "failed to run full_test_cmd", err)
	}
	if fullRes.TimedOut {
		return model.NewExitError(7, "full_test_cmd timed out", nil)
	}
	if fullRes.ExitCode != 0 {
		return model.NewExitError(6, formatCmdFailure("full_test_cmd", fullRes), nil)
	}

	if manifest.LintCmd != "" {
		if err := o.verifyMilestonesSHA256(); err != nil {
			return model.NewExitError(6, err.Error(), nil)
		}
		lintRes, err := o.runShellCommand(ctx, manifest.LintCmd, o.logFilePath("finalize-lint.log"))
		if err != nil {
			return model.NewExitError(1, "failed to run lint_cmd", err)
		}
		if lintRes.TimedOut {
			return model.NewExitError(7, "lint_cmd timed out", nil)
		}
		if lintRes.ExitCode != 0 {
			return model.NewExitError(6, formatCmdFailure("lint_cmd", lintRes), nil)
		}
	}

	testsDir := filepath.Join(o.cfg.ProjectDir, "tests")
	if err := fsx.UnlockDirTopDown(testsDir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return model.NewExitError(1, "failed to unlock tests/ directory", err)
	}

	o.state.TestsLocked = false
	o.state.Status = model.StatusCompleted
	o.state.NextStage = model.StageDone
	o.state.NextMilestone = 0
	o.state.NextSubstep = model.SubstepNone
	o.state.ExitCode = 0
	o.state.LastError = ""
	if err := o.persistState(); err != nil {
		return model.NewExitError(1, "failed to persist state.json", err)
	}

	fmt.Fprintf(o.stdout, "pipeline completed successfully at commit %s\n", o.state.LastCommitSHA)
	return nil
}
