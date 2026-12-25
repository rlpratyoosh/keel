package pipeline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/rlpratyoosh/keel/internal/fsx"
	"github.com/rlpratyoosh/keel/internal/gitx"
	"github.com/rlpratyoosh/keel/internal/model"
	"github.com/rlpratyoosh/keel/internal/schema"
)

func runResume(ctx context.Context, absDir string, workflowDir string, opts InitOptions) (model.WorkflowState, bool, error) {
	statePath := filepath.Join(workflowDir, "state.json")
	state, err := readStrictWorkflowState(statePath)
	if err != nil {
		return model.WorkflowState{}, false, err
	}

	if state.Status == model.StatusCompleted || state.NextStage == model.StageDone {
		return state, true, nil
	}

	if opts.LevelExplicit && opts.Level != state.Level {
		return model.WorkflowState{}, false, model.NewExitError(
			2,
			fmt.Sprintf("cannot resume: explicit level %d mismatches persisted level %d", opts.Level, state.Level),
			nil,
		)
	}
	if opts.SpecItersExplicit && state.NextStage == model.StageSpecLoop && opts.SpecIters != state.SpecIters {
		return model.WorkflowState{}, false, model.NewExitError(
			2,
			fmt.Sprintf("cannot resume: explicit spec_iters %d mismatches persisted spec_iters %d", opts.SpecIters, state.SpecIters),
			nil,
		)
	}

	promoteFromExit4 := false
	if state.ExitCode == 4 && state.NextStage == model.StageSpecLoop && state.NextSubstep == model.SubstepFinalAudit {
		finalReportPath := filepath.Join(workflowDir, "reports", "spec-audit-final.json")
		report, err := loadAndValidateAuditReport(finalReportPath)
		if err != nil {
			return model.WorkflowState{}, false, model.NewExitError(
				2,
				"cannot resume from exit 4: missing or invalid spec-audit-final.json",
				err,
			)
		}
		if !opts.AllowDirtySpec {
			stderr := opts.Stderr
			if stderr == nil {
				stderr = io.Discard
			}
			writeBlockerSummary(stderr, report.Blockers)
			return model.WorkflowState{}, false, model.NewExitError(
				4,
				fmt.Sprintf("spec audit failed with %d remaining blocker(s)", len(report.Blockers)),
				nil,
			)
		}
		promoteFromExit4 = true
	}

	gitExists, err := pathExists(filepath.Join(absDir, ".git"))
	if err != nil {
		return model.WorkflowState{}, false, model.NewExitError(1, "failed to inspect .git", err)
	}
	if !gitExists {
		return model.WorkflowState{}, false, model.NewExitError(2, "cannot resume: .git directory not found", nil)
	}
	if state.GitHeadRef == "" || state.LastCommitSHA == "" {
		return model.WorkflowState{}, false, model.NewExitError(2, "cannot resume: missing git_head_ref or last_commit_sha in state.json", nil)
	}

	repo := gitx.NewRepo(absDir, opts.Now)
	headRef, err := repo.SymbolicRefHead(ctx)
	if err != nil {
		return model.WorkflowState{}, false, model.NewExitError(2, "cannot resume: repository HEAD is detached or unreadable", err)
	}
	if headRef != state.GitHeadRef {
		return model.WorkflowState{}, false, model.NewExitError(
			2,
			fmt.Sprintf("cannot resume: HEAD branch %q mismatches persisted %q", headRef, state.GitHeadRef),
			nil,
		)
	}
	headSHA, err := repo.RevParseHead(ctx)
	if err != nil {
		return model.WorkflowState{}, false, model.NewExitError(2, "cannot resume: failed to read HEAD commit SHA", err)
	}
	if headSHA != state.LastCommitSHA {
		return model.WorkflowState{}, false, model.NewExitError(
			2,
			fmt.Sprintf("cannot resume: HEAD %s mismatches persisted last_commit_sha %s", headSHA, state.LastCommitSHA),
			nil,
		)
	}

	if state.MilestonesSHA256 != "" {
		data, err := os.ReadFile(filepath.Join(absDir, "milestones.json"))
		if err != nil {
			return model.WorkflowState{}, false, model.NewExitError(2, "cannot resume: milestones.json is missing or unreadable", err)
		}
		sum := sha256.Sum256(data)
		got := hex.EncodeToString(sum[:])
		if got != state.MilestonesSHA256 {
			return model.WorkflowState{}, false, model.NewExitError(
				2,
				fmt.Sprintf("milestones.json sha256 mismatch: got %s, want %s", got, state.MilestonesSHA256),
				nil,
			)
		}
		if _, err := schema.ValidateMilestones(data); err != nil {
			return model.WorkflowState{}, false, model.NewExitError(2, "cannot resume: milestones.json is invalid", err)
		}
	}

	if err := validateRequiredFixReport(workflowDir, state); err != nil {
		return model.WorkflowState{}, false, err
	}

	for _, sub := range []string{"reports", "logs", "schemas"} {
		if err := os.MkdirAll(filepath.Join(workflowDir, sub), 0o755); err != nil {
			return model.WorkflowState{}, false, model.NewExitError(1, "failed to ensure .workflow directories", err)
		}
	}
	if err := materializeEmbeddedSchemas(filepath.Join(workflowDir, "schemas")); err != nil {
		return model.WorkflowState{}, false, model.NewExitError(1, "failed to materialize schemas", err)
	}
	if err := ensureLinesPresent(filepath.Join(absDir, ".git", "info", "exclude"), []string{".workflow/", ".keel.json"}); err != nil {
		return model.WorkflowState{}, false, model.NewExitError(1, "failed to update .git/info/exclude", err)
	}

	testsDir := filepath.Join(absDir, "tests")
	if err := fsx.UnlockDirTopDown(testsDir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return model.WorkflowState{}, false, model.NewExitError(1, "failed to unlock tests/ before resume reset", err)
	}
	if err := repo.RestoreBranchAndResetHard(ctx, state.GitHeadRef, state.LastCommitSHA); err != nil {
		return model.WorkflowState{}, false, model.NewExitError(1, "failed to reset repository state on resume", err)
	}
	if err := repo.CleanUntracked(ctx, []string{".workflow/", ".keel.json"}); err != nil {
		return model.WorkflowState{}, false, model.NewExitError(1, "failed to clean untracked files on resume", err)
	}

	if promoteFromExit4 {
		state.NextStage = model.StageArchitecture
		state.NextSubstep = model.SubstepNone
		state.NextSpecIter = 0
	}

	if state.NextStage == model.StageImplementationLoop {
		if err := fsx.LockDir(testsDir); err != nil && !errors.Is(err, os.ErrNotExist) {
			return model.WorkflowState{}, false, model.NewExitError(1, "failed to re-lock tests/ on resume", err)
		}
		state.TestsLocked = true
	} else {
		state.TestsLocked = false
	}

	updatedAt := opts.Now
	if updatedAt == "" {
		updatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	state.Status = model.StatusRunning
	state.ExitCode = 0
	state.LastError = ""
	state.UpdatedAt = updatedAt

	encoded, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return model.WorkflowState{}, false, model.NewExitError(1, "failed to marshal state.json", err)
	}
	encoded = append(encoded, '\n')
	if err := atomicWriteFile(statePath, encoded, 0o644); err != nil {
		return model.WorkflowState{}, false, model.NewExitError(1, "failed to persist state.json on resume", err)
	}

	return state, false, nil
}

func readStrictWorkflowState(path string) (model.WorkflowState, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return model.WorkflowState{}, model.NewExitError(2, "cannot resume: .workflow/state.json not found", err)
		}
		return model.WorkflowState{}, model.NewExitError(1, "failed to read .workflow/state.json", err)
	}
	var state model.WorkflowState
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&state); err != nil {
		return model.WorkflowState{}, model.NewExitError(1, "malformed .workflow/state.json", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return model.WorkflowState{}, model.NewExitError(1, "malformed .workflow/state.json: unexpected trailing content", nil)
	}
	return state, nil
}

func validateRequiredFixReport(workflowDir string, state model.WorkflowState) error {
	var reportName string
	switch {
	case state.NextStage == model.StageSpecLoop && state.NextSubstep == model.SubstepFix:
		reportName = fmt.Sprintf("spec-audit-%d.json", state.NextSpecIter)
	case state.NextStage == model.StageImplementationLoop && state.NextSubstep == model.SubstepFix:
		reportName = fmt.Sprintf("verify-m%d.json", state.NextMilestone)
	default:
		return nil
	}

	reportPath := filepath.Join(workflowDir, "reports", reportName)
	if _, err := loadAndValidateAuditReport(reportPath); err != nil {
		return model.NewExitError(2, fmt.Sprintf("cannot resume fix substep: missing or invalid %s", reportName), err)
	}
	return nil
}

func loadAndValidateAuditReport(path string) (model.AuditReport, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return model.AuditReport{}, err
	}
	return schema.ValidateAuditReport(data)
}

func writeBlockerSummary(w io.Writer, blockers []model.Blocker) {
	fmt.Fprintf(w, "spec audit found %d remaining blocker(s):\n", len(blockers))
	for _, b := range blockers {
		fmt.Fprintf(w, "- [%s] (%s) %s: %s | fix: %s\n", b.ID, b.Category, b.Location, b.Issue, b.RequiredFix)
	}
}
