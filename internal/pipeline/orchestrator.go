package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/rlpratyoosh/keel/internal/agy"
	"github.com/rlpratyoosh/keel/internal/execx"
	"github.com/rlpratyoosh/keel/internal/fsx"
	"github.com/rlpratyoosh/keel/internal/gitx"
	"github.com/rlpratyoosh/keel/internal/integrity"
	"github.com/rlpratyoosh/keel/internal/model"
	"github.com/rlpratyoosh/keel/internal/prompts"
	"github.com/rlpratyoosh/keel/internal/schema"
)

const maxCommitSubjectLen = 72

type retryKind int

const (
	retryNone retryKind = iota
	retryIncremental
	retryFullReset
	retryFatal
)

type attemptResult struct {
	kind     retryKind
	exitCode int
	diag     string
	logPath  string
	err      error
}

type orchestrator struct {
	cfg       model.Config
	state     model.WorkflowState
	repo      *gitx.Repo
	agyClient *agy.Client
	loader    *prompts.Loader
	stdout    io.Writer
	stderr    io.Writer
	sigMu     sync.Mutex
	caughtSig os.Signal
}

func Run(ctx context.Context, cfg model.Config, initRes *InitResult, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	absDir, err := filepath.Abs(cfg.ProjectDir)
	if err != nil {
		fmt.Fprintf(stderr, "failed to resolve project directory: %v\n", err)
		return 1
	}
	cfg.ProjectDir = absDir

	loader, err := prompts.NewLoader(cfg.PromptsDir)
	if err != nil {
		var exitErr *model.ExitError
		if errors.As(err, &exitErr) {
			fmt.Fprintln(stderr, exitErr.Error())
			return exitErr.Code
		}
		fmt.Fprintln(stderr, err.Error())
		return 1
	}

	o := &orchestrator{
		cfg:       cfg,
		state:     initRes.State,
		repo:      gitx.NewRepo(absDir, cfg.Now),
		agyClient: agy.NewClient(cfg),
		loader:    loader,
		stdout:    stdout,
		stderr:    stderr,
	}

	if initRes.AlreadyCompleted || (o.state.Status == model.StatusCompleted && o.state.NextStage == model.StageDone) {
		fmt.Fprintf(o.stdout, "pipeline already completed at commit %s\n", o.state.LastCommitSHA)
		return 0
	}

	runCtx, cancel := context.WithCancel(ctx)
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	doneCh := make(chan struct{})
	defer func() {
		signal.Stop(sigCh)
		close(doneCh)
		cancel()
	}()
	go func() {
		select {
		case sig := <-sigCh:
			o.recordSignal(sig)
			cancel()
		case <-doneCh:
		}
	}()

	exitCode := 1
	defer func() {
		if exitCode != 0 && o.state.TestsLocked {
			testsDir := filepath.Join(o.cfg.ProjectDir, "tests")
			if unlockErr := fsx.UnlockDirTopDown(testsDir); unlockErr != nil && !errors.Is(unlockErr, os.ErrNotExist) {
				fmt.Fprintf(o.stderr, "warning: failed to unlock tests/: %v\n", unlockErr)
			} else {
				o.state.TestsLocked = false
				_ = o.persistState()
			}
		}
	}()

	for {
		if sig := o.caughtSignal(); sig != nil {
			exitCode = o.fail(signalExitError(sig))
			return exitCode
		}
		switch o.state.NextStage {
		case model.StageSpecLoop:
			if err := o.runSpecLoop(runCtx); err != nil {
				exitCode = o.fail(err)
				return exitCode
			}
		case model.StageArchitecture:
			if err := o.runArchitecture(runCtx); err != nil {
				exitCode = o.fail(err)
				return exitCode
			}
		case model.StagePlanning:
			if err := o.runPlanning(runCtx); err != nil {
				exitCode = o.fail(err)
				return exitCode
			}
		case model.StageRules:
			if err := o.runRules(runCtx); err != nil {
				exitCode = o.fail(err)
				return exitCode
			}
		case model.StageMilestone0:
			if err := o.runMilestone0(runCtx); err != nil {
				exitCode = o.fail(err)
				return exitCode
			}
		case model.StageTestMilestones:
			if err := o.runTestMilestones(runCtx); err != nil {
				exitCode = o.fail(err)
				return exitCode
			}
		case model.StageLockTests:
			if err := o.runLockTests(runCtx); err != nil {
				exitCode = o.fail(err)
				return exitCode
			}
		case model.StageImplementationLoop:
			if err := o.runImplementationLoop(runCtx); err != nil {
				exitCode = o.fail(err)
				return exitCode
			}
		case model.StageFinalize:
			if err := o.runFinalize(runCtx); err != nil {
				exitCode = o.fail(err)
				return exitCode
			}
		case model.StageDone:
			exitCode = 0
			return exitCode
		default:
			exitCode = o.fail(model.NewExitError(1, fmt.Sprintf("stage %q is not yet implemented", o.state.NextStage), nil))
			return exitCode
		}
	}
}

func (o *orchestrator) runWithRetries(
	ctx context.Context,
	diffPatchPath string,
	attemptFn func(ctx context.Context, attempt int, diag, lastLogPath string, snap *integrity.ControlSnapshot) attemptResult,
) error {
	var (
		diag        string
		lastLogPath string
	)
	for attempt := 0; attempt <= o.cfg.MaxRetries; attempt++ {
		if sig := o.caughtSignal(); sig != nil {
			return signalExitError(sig)
		}
		snap, err := integrity.TakeControlSnapshot(o.cfg.ProjectDir, diffPatchPath)
		if err != nil {
			return model.NewExitError(1, "failed to snapshot control files", err)
		}

		res := attemptFn(ctx, attempt, diag, lastLogPath, snap)
		if sig := o.caughtSignal(); sig != nil {
			return signalExitError(sig)
		}
		switch res.kind {
		case retryNone:
			return nil
		case retryFatal:
			if res.err != nil {
				return res.err
			}
			return model.NewExitError(res.exitCode, res.diag, nil)
		case retryFullReset:
			if resetErr := o.fullReset(ctx, snap); resetErr != nil {
				return model.NewExitError(1, "failed to reset repository state", resetErr)
			}
			diag = res.diag
			lastLogPath = res.logPath
			if attempt == o.cfg.MaxRetries {
				return model.NewExitError(res.exitCode, res.diag, res.err)
			}
		case retryIncremental:
			diag = res.diag
			lastLogPath = res.logPath
			if attempt == o.cfg.MaxRetries {
				return model.NewExitError(res.exitCode, res.diag, res.err)
			}
		default:
			return model.NewExitError(1, fmt.Sprintf("unknown retry kind %d", res.kind), nil)
		}
	}
	return model.NewExitError(1, "retry loop exited unexpectedly", nil)
}

func (o *orchestrator) invokeAgy(
	ctx context.Context,
	req agy.CallRequest,
	templateName string,
	pctx prompts.Context,
	attempt int,
	diag string,
	lastLogPath string,
) (agy.CallOutcome, attemptResult, bool) {
	pctx.ProjectName = filepath.Base(o.cfg.ProjectDir)
	pctx.RetryAttempt = attempt
	pctx.RetryDiagnostics = diag
	pctx.FullLogPath = lastLogPath

	rendered, err := o.loader.Render(templateName, pctx)
	if err != nil {
		return agy.CallOutcome{}, attemptResult{
			kind:     retryFatal,
			exitCode: 1,
			err:      err,
		}, false
	}
	req.Prompt = rendered

	outcome, err := o.agyClient.Invoke(ctx, req)
	if err != nil {
		return agy.CallOutcome{}, attemptResult{
			kind:     retryFatal,
			exitCode: 1,
			err:      err,
		}, false
	}

	switch outcome.ExitClass {
	case "ok":
		return outcome, attemptResult{}, true
	case "timeout":
		return outcome, attemptResult{
			kind:     retryFullReset,
			exitCode: 7,
			diag:     outcome.Diagnostic,
			logPath:  req.LogPath,
		}, false
	case "auth":
		return outcome, attemptResult{
			kind:     retryFatal,
			exitCode: 3,
			diag:     outcome.Diagnostic,
			logPath:  req.LogPath,
			err:      model.NewExitError(3, outcome.Diagnostic, nil),
		}, false
	case "crash":
		return outcome, attemptResult{
			kind:     retryFullReset,
			exitCode: 8,
			diag:     outcome.Diagnostic,
			logPath:  req.LogPath,
		}, false
	case "schema":
		return outcome, attemptResult{
			kind:     retryFullReset,
			exitCode: 5,
			diag:     outcome.Diagnostic,
			logPath:  req.LogPath,
		}, false
	default:
		return outcome, attemptResult{
			kind:     retryFatal,
			exitCode: 1,
			err:      model.NewExitError(1, fmt.Sprintf("unexpected agy exit class %q", outcome.ExitClass), nil),
		}, false
	}
}

func (o *orchestrator) verifyRepoAndSnapshot(ctx context.Context, snap *integrity.ControlSnapshot) error {
	headSHA, err := o.repo.RevParseHead(ctx)
	if err != nil {
		return fmt.Errorf("failed to read HEAD SHA: %w", err)
	}
	if headSHA != o.state.LastCommitSHA {
		return fmt.Errorf("HEAD tampered: got %s, want %s", headSHA, o.state.LastCommitSHA)
	}

	headRef, err := o.repo.SymbolicRefHead(ctx)
	if err != nil {
		return fmt.Errorf("HEAD branch ref tampered or detached: %w", err)
	}
	if headRef != o.state.GitHeadRef {
		return fmt.Errorf("branch ref tampered: got %s, want %s", headRef, o.state.GitHeadRef)
	}

	if err := integrity.VerifyControlSnapshot(o.cfg.ProjectDir, snap); err != nil {
		return err
	}
	return nil
}

func (o *orchestrator) fullReset(ctx context.Context, snap *integrity.ControlSnapshot) error {
	testsDir := filepath.Join(o.cfg.ProjectDir, "tests")
	unlockedForReset := false
	if o.state.TestsLocked {
		if err := fsx.UnlockDirTopDown(testsDir); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		unlockedForReset = true
	}

	resetErr := o.repo.RestoreBranchAndResetHard(ctx, o.state.GitHeadRef, o.state.LastCommitSHA)
	cleanErr := o.repo.CleanUntracked(ctx, []string{".workflow/", ".keel.json"})
	var restoreErr error
	if snap != nil {
		restoreErr = integrity.RestoreControlSnapshot(o.cfg.ProjectDir, snap)
	}
	if o.state.NextStage == model.StageImplementationLoop && o.state.NextSubstep == model.SubstepVerify && o.state.NextMilestone > 0 {
		if diffErr := o.writeMilestoneDiffPatch(ctx, fmt.Sprintf("m%d", o.state.NextMilestone)); diffErr != nil {
			restoreErr = errors.Join(restoreErr, diffErr)
		}
	}

	var relockErr error
	if unlockedForReset && o.state.NextStage == model.StageImplementationLoop {
		if err := fsx.LockDir(testsDir); err != nil && !errors.Is(err, os.ErrNotExist) {
			relockErr = err
		}
	}

	return errors.Join(resetErr, cleanErr, restoreErr, relockErr)
}

func (o *orchestrator) scanPathsForLongDashes(paths []string) error {
	for _, rel := range paths {
		full := filepath.Join(o.cfg.ProjectDir, rel)
		info, err := os.Stat(full)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("stat %s: %w", rel, err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		line, r, err := integrity.ScanLongDashesFile(full)
		if err != nil {
			return fmt.Errorf("scan %s: %w", rel, err)
		}
		if line > 0 {
			return fmt.Errorf("%s:%d contains forbidden dash U+%04X", rel, line, r)
		}
	}
	return nil
}

func (o *orchestrator) commitAuthorized(ctx context.Context, paths []string, message string) (string, error) {
	if len(message) > maxCommitSubjectLen {
		return "", fmt.Errorf("commit message exceeds %d chars: %q", maxCommitSubjectLen, message)
	}
	if found, r := integrity.ScanLongDashesString(message); found {
		return "", fmt.Errorf("commit message contains forbidden dash U+%04X", r)
	}
	if err := o.repo.ResetIndex(ctx); err != nil {
		return "", fmt.Errorf("reset index: %w", err)
	}
	if err := o.repo.StagePaths(ctx, paths); err != nil {
		return "", fmt.Errorf("stage authorized paths: %w", err)
	}
	if err := o.scanPathsForLongDashes(paths); err != nil {
		return "", err
	}
	sha, err := o.repo.Commit(ctx, message)
	if err != nil {
		return "", err
	}
	return sha, nil
}

func (o *orchestrator) persistState() error {
	o.state.UpdatedAt = o.nowUTC()
	data, err := json.MarshalIndent(o.state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return fsx.AtomicWriteFile(filepath.Join(o.cfg.ProjectDir, ".workflow", "state.json"), data, 0o644)
}

func (o *orchestrator) fail(err error) int {
	if sig := o.caughtSignal(); sig != nil {
		err = signalExitError(sig)
	}
	code := 1
	msg := err.Error()
	var exitErr *model.ExitError
	if errors.As(err, &exitErr) {
		code = exitErr.Code
		msg = exitErr.Error()
	}

	if o.state.TestsLocked {
		testsDir := filepath.Join(o.cfg.ProjectDir, "tests")
		if unlockErr := fsx.UnlockDirTopDown(testsDir); unlockErr != nil && !errors.Is(unlockErr, os.ErrNotExist) {
			fmt.Fprintf(o.stderr, "warning: failed to unlock tests/: %v\n", unlockErr)
		} else {
			o.state.TestsLocked = false
		}
	}

	if code == 3 || code == 130 || code == 143 {
		o.state.Status = model.StatusInterrupted
	} else {
		o.state.Status = model.StatusFailed
	}
	o.state.ExitCode = code
	o.state.LastError = msg
	if persistErr := o.persistState(); persistErr != nil {
		fmt.Fprintf(o.stderr, "warning: failed to persist state.json: %v\n", persistErr)
	}
	fmt.Fprintln(o.stderr, msg)
	return code
}

func (o *orchestrator) recordSignal(sig os.Signal) {
	o.sigMu.Lock()
	if o.caughtSig == nil {
		o.caughtSig = sig
	}
	o.sigMu.Unlock()
}

func (o *orchestrator) caughtSignal() os.Signal {
	o.sigMu.Lock()
	defer o.sigMu.Unlock()
	return o.caughtSig
}

func signalExitError(sig os.Signal) *model.ExitError {
	if sig == syscall.SIGINT {
		return model.NewExitError(130, "interrupted by SIGINT", nil)
	}
	return model.NewExitError(143, "interrupted by SIGTERM", nil)
}

func (o *orchestrator) nowUTC() string {
	if o.cfg.Now != "" {
		return o.cfg.Now
	}
	return time.Now().UTC().Format(time.RFC3339)
}

func (o *orchestrator) schemaFilePath(name string) string {
	return filepath.Join(o.cfg.ProjectDir, ".workflow", "schemas", name)
}

func (o *orchestrator) logFilePath(name string) string {
	return filepath.Join(o.cfg.ProjectDir, ".workflow", "logs", name)
}

func ensureTrailingNewline(data []byte) []byte {
	if len(data) == 0 || data[len(data)-1] == '\n' {
		return data
	}
	out := make([]byte, len(data)+1)
	copy(out, data)
	out[len(data)] = '\n'
	return out
}

func requireRegularNonEmptyFile(path, label string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("%s is missing or unreadable: %w", label, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a regular file", label)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read %s: %w", label, err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("%s must not be empty", label)
	}
	return data, nil
}

func (o *orchestrator) loadVerifiedMilestones() (model.MilestonesManifest, error) {
	data, err := o.readVerifiedMilestonesBytes()
	if err != nil {
		return model.MilestonesManifest{}, err
	}
	return schema.ValidateMilestones(data)
}

func (o *orchestrator) verifyMilestonesSHA256() error {
	_, err := o.readVerifiedMilestonesBytes()
	return err
}

func (o *orchestrator) readVerifiedMilestonesBytes() ([]byte, error) {
	if o.state.MilestonesSHA256 == "" {
		return nil, errors.New("state.milestones_sha256 is empty")
	}
	path := filepath.Join(o.cfg.ProjectDir, "milestones.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read milestones.json: %w", err)
	}
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	if got != o.state.MilestonesSHA256 {
		return nil, fmt.Errorf("milestones.json sha256 mismatch: got %s, want %s", got, o.state.MilestonesSHA256)
	}
	return data, nil
}

func (o *orchestrator) runShellCommand(ctx context.Context, command, logPath string) (execx.CmdResult, error) {
	return execx.RunCommand(ctx, execx.CmdSpec{
		Dir:     o.cfg.ProjectDir,
		Name:    "/bin/sh",
		Args:    []string{"-c", command},
		Timeout: o.cfg.StepTimeout,
		LogPath: logPath,
	})
}

func scanMilestoneReportForLongDashes(report model.MilestoneReport) error {
	if found, r := integrity.ScanLongDashesString(report.Summary); found {
		return fmt.Errorf("milestone_report.summary contains forbidden dash U+%04X", r)
	}
	for i, kf := range report.KeyFiles {
		if found, r := integrity.ScanLongDashesString(kf.Path); found {
			return fmt.Errorf("milestone_report.key_files[%d].path contains forbidden dash U+%04X", i, r)
		}
		if found, r := integrity.ScanLongDashesString(kf.Responsibility); found {
			return fmt.Errorf("milestone_report.key_files[%d].responsibility contains forbidden dash U+%04X", i, r)
		}
	}
	for i, decision := range report.ContractsAndDecisions {
		if found, r := integrity.ScanLongDashesString(decision); found {
			return fmt.Errorf("milestone_report.contracts_and_decisions[%d] contains forbidden dash U+%04X", i, r)
		}
	}
	return nil
}

func formatCmdFailure(label string, res execx.CmdResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s failed with exit code %d", label, res.ExitCode)
	stderr := strings.TrimSpace(string(res.StderrTail))
	stdout := strings.TrimSpace(string(res.StdoutTail))
	if stderr != "" {
		fmt.Fprintf(&b, "\nstderr:\n%s", stderr)
	}
	if stdout != "" {
		fmt.Fprintf(&b, "\nstdout:\n%s", stdout)
	}
	return b.String()
}

func authorizedPathsFromStatus(entries []gitx.StatusEntry) []string {
	seen := make(map[string]bool, len(entries))
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Path != "" && !seen[entry.Path] {
			seen[entry.Path] = true
			paths = append(paths, entry.Path)
		}
		if entry.OrigPath != "" && !seen[entry.OrigPath] {
			seen[entry.OrigPath] = true
			paths = append(paths, entry.OrigPath)
		}
	}
	slices.Sort(paths)
	return paths
}

func sortStatusEntries(entries []gitx.StatusEntry) []gitx.StatusEntry {
	out := make([]gitx.StatusEntry, len(entries))
	copy(out, entries)
	slices.SortFunc(out, func(a, b gitx.StatusEntry) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		if c := strings.Compare(a.OrigPath, b.OrigPath); c != 0 {
			return c
		}
		return strings.Compare(a.XY, b.XY)
	})
	return out
}

func statusEntriesEqual(a, b []gitx.StatusEntry) bool {
	return slices.Equal(sortStatusEntries(a), sortStatusEntries(b))
}

func formatStatusDiff(before, after []gitx.StatusEntry) string {
	beforeSet := make(map[string]bool, len(before))
	for _, e := range before {
		beforeSet[e.XY+" "+e.Path+" "+e.OrigPath] = true
	}
	afterSet := make(map[string]bool, len(after))
	for _, e := range after {
		afterSet[e.XY+" "+e.Path+" "+e.OrigPath] = true
	}
	var added, removed []string
	for _, e := range sortStatusEntries(after) {
		k := e.XY + " " + e.Path + " " + e.OrigPath
		if !beforeSet[k] {
			added = append(added, fmt.Sprintf("+%s %s", e.XY, e.Path))
		}
	}
	for _, e := range sortStatusEntries(before) {
		k := e.XY + " " + e.Path + " " + e.OrigPath
		if !afterSet[k] {
			removed = append(removed, fmt.Sprintf("-%s %s", e.XY, e.Path))
		}
	}
	return strings.Join(append(added, removed...), ", ")
}

func readOptionalFile(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return data, true, nil
}

func restoreOptionalFile(path string, data []byte, existed bool) error {
	if !existed {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return fsx.AtomicWriteFile(path, data, 0o644)
}
