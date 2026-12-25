package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/rlpratyoosh/keel/internal/model"
	"github.com/rlpratyoosh/keel/internal/pipeline"
)

type statusOutput struct {
	Status           model.Status  `json:"status"`
	ExitCode         int           `json:"exit_code"`
	Level            int           `json:"level"`
	NextStage        model.Stage   `json:"next_stage"`
	NextSpecIter     int           `json:"next_spec_iter"`
	NextMilestone    int           `json:"next_milestone"`
	NextSubstep      model.Substep `json:"next_substep"`
	LastCommitSHA    string        `json:"last_commit_sha"`
	TestsLockedState bool          `json:"tests_locked_state"`
	TestsLockedFS    bool          `json:"tests_locked_fs"`
	UpdatedAt        string        `json:"updated_at"`
	LastError        string        `json:"last_error"`
}

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: keel <run|status|unlock> [flags] <project-dir>")
		return 2
	}

	switch args[0] {
	case "run":
		return runSubcommand(ctx, args[1:], stdout, stderr)
	case "status":
		return statusSubcommand(args[1:], stdout, stderr)
	case "unlock":
		return unlockSubcommand(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown subcommand %q (expected run, status, or unlock)\n", args[0])
		return 2
	}
}

func runSubcommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	cfg, err := LoadConfig(args, os.Getenv)
	if err != nil {
		return writeError(stderr, err, 2)
	}

	res, err := pipeline.RunPreflightAndInit(ctx, pipeline.InitOptions{
		ProjectDir:        cfg.ProjectDir,
		Level:             cfg.Level,
		LevelExplicit:     cfg.LevelExplicit,
		SpecIters:         cfg.SpecIters,
		SpecItersExplicit: cfg.SpecItersExplicit,
		AllowDirtySpec:    cfg.AllowDirtySpec,
		Resume:            cfg.Resume,
		AgyBin:            cfg.AgyBin,
		PromptsDir:        cfg.PromptsDir,
		Now:               cfg.Now,
		Stderr:            stderr,
	})
	if err != nil {
		return writeError(stderr, err, 1)
	}
	defer func() {
		if relErr := res.Release(); relErr != nil {
			fmt.Fprintf(stderr, "warning: failed to release run.lock: %v\n", relErr)
		}
	}()

	if cfg.Resume {
		cfg.Level = res.State.Level
		cfg.SpecIters = res.State.SpecIters
	}
	return pipeline.Run(ctx, cfg, res, stdout, stderr)
}

func statusSubcommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")

	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(stderr, "invalid status flags: %v\n", err)
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: keel status [--json] <project-dir>")
		return 2
	}

	projectDir := fs.Arg(0)
	info, err := os.Stat(projectDir)
	if err != nil || !info.IsDir() {
		fmt.Fprintf(stderr, "project directory %q does not exist or is not a directory\n", projectDir)
		return 2
	}

	statePath := filepath.Join(projectDir, ".workflow", "state.json")
	data, err := os.ReadFile(statePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			fmt.Fprintf(stderr, "state file %q not found\n", statePath)
			return 2
		}
		fmt.Fprintf(stderr, "failed to read %q: %v\n", statePath, err)
		return 1
	}

	var state model.WorkflowState
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&state); err != nil {
		fmt.Fprintf(stderr, "malformed state.json: %v\n", err)
		return 1
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		fmt.Fprintln(stderr, "malformed state.json: unexpected trailing content")
		return 1
	}

	out := statusOutput{
		Status:           state.Status,
		ExitCode:         state.ExitCode,
		Level:            state.Level,
		NextStage:        state.NextStage,
		NextSpecIter:     state.NextSpecIter,
		NextMilestone:    state.NextMilestone,
		NextSubstep:      state.NextSubstep,
		LastCommitSHA:    state.LastCommitSHA,
		TestsLockedState: state.TestsLocked,
		TestsLockedFS:    isTestsDirLocked(filepath.Join(projectDir, "tests")),
		UpdatedAt:        state.UpdatedAt,
		LastError:        state.LastError,
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		if err := enc.Encode(out); err != nil {
			fmt.Fprintf(stderr, "failed to write status JSON: %v\n", err)
			return 1
		}
		return 0
	}

	fmt.Fprintf(stdout, "status: %s\n", out.Status)
	fmt.Fprintf(stdout, "exit_code: %d\n", out.ExitCode)
	fmt.Fprintf(stdout, "level: %d\n", out.Level)
	fmt.Fprintf(stdout, "next_stage: %s\n", out.NextStage)
	fmt.Fprintf(stdout, "next_spec_iter: %d\n", out.NextSpecIter)
	fmt.Fprintf(stdout, "next_milestone: %d\n", out.NextMilestone)
	fmt.Fprintf(stdout, "next_substep: %s\n", out.NextSubstep)
	fmt.Fprintf(stdout, "last_commit_sha: %s\n", out.LastCommitSHA)
	fmt.Fprintf(stdout, "tests_locked_state: %t\n", out.TestsLockedState)
	fmt.Fprintf(stdout, "tests_locked_fs: %t\n", out.TestsLockedFS)
	fmt.Fprintf(stdout, "updated_at: %s\n", out.UpdatedAt)
	fmt.Fprintf(stdout, "last_error: %s\n", out.LastError)
	return 0
}

func unlockSubcommand(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage: keel unlock <project-dir>")
		return 2
	}

	projectDir := args[0]
	info, err := os.Stat(projectDir)
	if err != nil || !info.IsDir() {
		fmt.Fprintf(stderr, "project directory %q does not exist or is not a directory\n", projectDir)
		return 2
	}

	testsDir := filepath.Join(projectDir, "tests")
	if _, err := os.Stat(testsDir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintln(stdout, "tests/ directory does not exist; nothing to unlock")
			return 0
		}
		fmt.Fprintf(stderr, "failed to inspect %q: %v\n", testsDir, err)
		return 1
	}

	if err := unlockDirTopDown(testsDir); err != nil {
		fmt.Fprintf(stderr, "failed to unlock %q: %v\n", testsDir, err)
		return 1
	}
	return 0
}

func isTestsDirLocked(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return errors.Is(err, os.ErrPermission)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	if info.Mode().Perm()&0o200 == 0 {
		return true
	}
	if !info.IsDir() {
		return false
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return errors.Is(err, os.ErrPermission)
	}
	for _, entry := range entries {
		if isTestsDirLocked(filepath.Join(path, entry.Name())) {
			return true
		}
	}
	return false
}

func unlockDirTopDown(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	perm := info.Mode().Perm()
	if perm&0o200 == 0 {
		if err := os.Chmod(path, perm|0o200); err != nil {
			return err
		}
	}
	if !info.IsDir() {
		return nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := unlockDirTopDown(filepath.Join(path, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func writeError(stderr io.Writer, err error, fallbackCode int) int {
	var exitErr *model.ExitError
	if errors.As(err, &exitErr) {
		fmt.Fprintln(stderr, exitErr.Error())
		return exitErr.Code
	}
	fmt.Fprintln(stderr, err.Error())
	return fallbackCode
}
