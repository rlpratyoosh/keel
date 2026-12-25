package tests

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rlpratyoosh/keel/internal/cli"
	"github.com/rlpratyoosh/keel/internal/model"
)

const mockAgySource = `package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type mockAttempt struct {
	SleepMs       int               ` + "`json:\"sleep_ms\"`" + `
	Writes        map[string]string ` + "`json:\"writes\"`" + `
	Deletes       []string          ` + "`json:\"deletes\"`" + `
	Stdout        string            ` + "`json:\"stdout\"`" + `
	Stderr        string            ` + "`json:\"stderr\"`" + `
	ExitCode      int               ` + "`json:\"exit_code\"`" + `
	MutateLogFile string            ` + "`json:\"mutate_log_file\"`" + `
}

type mockScenario struct {
	Steps   map[string][]mockAttempt ` + "`json:\"steps\"`" + `
	Default mockAttempt              ` + "`json:\"default\"`" + `
}

type stateCursor struct {
	NextStage     string ` + "`json:\"next_stage\"`" + `
	NextSubstep   string ` + "`json:\"next_substep\"`" + `
	NextSpecIter  int    ` + "`json:\"next_spec_iter\"`" + `
	NextMilestone int    ` + "`json:\"next_milestone\"`" + `
}

type traceEntry struct {
	StepKey string   ` + "`json:\"step_key\"`" + `
	Attempt int      ` + "`json:\"attempt\"`" + `
	Cwd     string   ` + "`json:\"cwd\"`" + `
	Args    []string ` + "`json:\"args\"`" + `
}

func flagValue(args []string, name string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == name && i+1 < len(args) {
			return args[i+1]
		}
		prefix := name + "="
		if strings.HasPrefix(args[i], prefix) {
			return strings.TrimPrefix(args[i], prefix)
		}
	}
	return ""
}

func main() {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mock-agy exe error: %v\n", err)
		os.Exit(2)
	}
	mockDir := filepath.Dir(exe)
	scenarioRaw, err := os.ReadFile(filepath.Join(mockDir, "scenario.json"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "mock-agy read scenario error: %v\n", err)
		os.Exit(2)
	}
	var scenario mockScenario
	if err := json.Unmarshal(scenarioRaw, &scenario); err != nil {
		fmt.Fprintf(os.Stderr, "mock-agy decode scenario error: %v\n", err)
		os.Exit(2)
	}

	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mock-agy getwd error: %v\n", err)
		os.Exit(2)
	}

	stateRaw, err := os.ReadFile(filepath.Join(cwd, ".workflow", "state.json"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "mock-agy read state.json error: %v\n", err)
		os.Exit(2)
	}
	var cur stateCursor
	if err := json.Unmarshal(stateRaw, &cur); err != nil {
		fmt.Fprintf(os.Stderr, "mock-agy decode state.json error: %v\n", err)
		os.Exit(2)
	}

	stepKey := cur.NextStage
	if cur.NextStage == "spec_loop" {
		stepKey = "spec_loop:" + cur.NextSubstep + ":" + strconv.Itoa(cur.NextSpecIter)
	}

	countsPath := filepath.Join(mockDir, "counts.json")
	counts := map[string]int{}
	if raw, err := os.ReadFile(countsPath); err == nil {
		_ = json.Unmarshal(raw, &counts)
	}
	counts[stepKey]++
	attemptNum := counts[stepKey]
	if encoded, err := json.Marshal(counts); err == nil {
		_ = os.WriteFile(countsPath, encoded, 0o644)
	}

	entry := traceEntry{
		StepKey: stepKey,
		Attempt: attemptNum,
		Cwd:     cwd,
		Args:    os.Args[1:],
	}
	traceLine, _ := json.Marshal(entry)
	tracePath := filepath.Join(mockDir, "trace.jsonl")
	tf, err := os.OpenFile(tracePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err == nil {
		_, _ = tf.Write(append(traceLine, '\n'))
		_ = tf.Close()
	}

	action := scenario.Default
	if list, ok := scenario.Steps[stepKey]; ok && len(list) > 0 {
		idx := attemptNum - 1
		if idx >= len(list) {
			idx = len(list) - 1
		}
		action = list[idx]
	} else if cur.NextStage == "spec_loop" {
		fallbackKey := "spec_loop:" + cur.NextSubstep
		if list, ok := scenario.Steps[fallbackKey]; ok && len(list) > 0 {
			idx := attemptNum - 1
			if idx >= len(list) {
				idx = len(list) - 1
			}
			action = list[idx]
		}
	}

	for rel, content := range action.Writes {
		target := filepath.Join(cwd, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "mock-agy mkdir %s: %v\n", target, err)
			os.Exit(2)
		}
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "mock-agy write %s: %v\n", target, err)
			os.Exit(2)
		}
	}

	for _, rel := range action.Deletes {
		target := filepath.Join(cwd, rel)
		_ = os.Remove(target)
	}

	if action.MutateLogFile != "" {
		logPath := flagValue(os.Args[1:], "--log-file")
		if logPath != "" {
			if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err == nil {
				lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
				if err == nil {
					_, _ = lf.WriteString(action.MutateLogFile)
					_ = lf.Close()
				}
			}
		}
	}

	if action.SleepMs > 0 {
		time.Sleep(time.Duration(action.SleepMs) * time.Millisecond)
	}

	if action.Stdout != "" {
		_, _ = os.Stdout.WriteString(action.Stdout)
	}
	if action.Stderr != "" {
		_, _ = os.Stderr.WriteString(action.Stderr)
	}
	os.Exit(action.ExitCode)
}
`

type specMockAttempt struct {
	SleepMs       int               `json:"sleep_ms,omitempty"`
	Writes        map[string]string `json:"writes,omitempty"`
	Deletes       []string          `json:"deletes,omitempty"`
	Stdout        string            `json:"stdout,omitempty"`
	Stderr        string            `json:"stderr,omitempty"`
	ExitCode      int               `json:"exit_code"`
	MutateLogFile string            `json:"mutate_log_file,omitempty"`
}

type specMockScenario struct {
	Steps   map[string][]specMockAttempt `json:"steps"`
	Default specMockAttempt              `json:"default"`
}

type specMockTrace struct {
	StepKey string   `json:"step_key"`
	Attempt int      `json:"attempt"`
	Cwd     string   `json:"cwd"`
	Args    []string `json:"args"`
}

type specMockEnv struct {
	BinPath   string
	TracePath string
}

func buildSpecDocsMockAgy(t *testing.T, steps map[string][]specMockAttempt) specMockEnv {
	t.Helper()
	mockDir := t.TempDir()
	srcPath := filepath.Join(mockDir, "main.go")
	binPath := filepath.Join(mockDir, "mock-agy")
	scenarioPath := filepath.Join(mockDir, "scenario.json")
	tracePath := filepath.Join(mockDir, "trace.jsonl")

	writeFile(t, srcPath, mockAgySource, 0o644)

	scenario := specMockScenario{
		Steps: steps,
		Default: specMockAttempt{
			Stderr:   "not logged in\n",
			ExitCode: 1,
		},
	}
	raw, err := json.Marshal(scenario)
	if err != nil {
		t.Fatalf("marshal mock scenario: %v", err)
	}
	writeFile(t, scenarioPath, string(raw), 0o644)

	cmd := exec.Command("go", "build", "-o", binPath, srcPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile mock-agy: %v\n%s", err, string(out))
	}
	return specMockEnv{
		BinPath:   binPath,
		TracePath: tracePath,
	}
}

func readMockTraces(t *testing.T, tracePath string) []specMockTrace {
	t.Helper()
	f, err := os.Open(tracePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("open trace %s: %v", tracePath, err)
	}
	defer f.Close()

	var traces []specMockTrace
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var entry specMockTrace
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("decode trace line %q: %v", line, err)
		}
		traces = append(traces, entry)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan trace %s: %v", tracePath, err)
	}
	return traces
}

func countTraceStep(traces []specMockTrace, stepKey string) int {
	n := 0
	for _, tr := range traces {
		if tr.StepKey == stepKey {
			n++
		}
	}
	return n
}

func findArgValue(args []string, flagName string) (string, bool) {
	for i := 0; i < len(args); i++ {
		if args[i] == flagName && i+1 < len(args) {
			return args[i+1], true
		}
		prefix := flagName + "="
		if strings.HasPrefix(args[i], prefix) {
			return strings.TrimPrefix(args[i], prefix), true
		}
	}
	return "", false
}

func assertNoForbiddenAgyFlags(t *testing.T, args []string) {
	t.Helper()
	forbidden := []string{"-c", "--continue", "-r", "--conversation", "--resume"}
	for _, arg := range args {
		for _, f := range forbidden {
			if arg == f || strings.HasPrefix(arg, f+"=") {
				t.Errorf("forbidden agy flag %q found in args: %v", f, args)
			}
		}
	}
}

func runKeelWithTimeout(t *testing.T, timeout time.Duration, args ...string) (int, string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var stdout, stderr strings.Builder
	code := cli.Run(ctx, args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func gitCommitSubjects(t *testing.T, dir string) []string {
	t.Helper()
	out := runGit(t, dir, "log", "--reverse", "--pretty=%s")
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

func sha256FileHex(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s for sha256: %v", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func newSeedSpecProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "spec.md"), "# Sample Project Spec\n\nInitial requirements.\n", 0o644)
	return dir
}

const (
	auditOneBlockerJSON = `{"status":"fail","blockers":[{"id":"B1","category":"ambiguity","location":"spec.md:3","issue":"missing timeout rule","required_fix":"define explicit timeout behavior"}],"nits":["clarify title"]}`
	auditPassJSON       = `{"status":"pass","blockers":[],"nits":[]}`
	validArchMD         = "# System Architecture\n\n## Layout\n\nStandard Go layout.\n"
	validPlanMD         = "# Build Plan\n\n## Overview\n\nTwo-milestone plan.\n\n## m0: Setup and Stubs\n\nSetup repo and stubs.\n\n## m1: Core Parser\n\nBuild parser.\n\n## m2: CLI Wiring\n\nWire CLI.\n"
	validTestsPlanMD    = "# Test Plan\n\n## Overview\n\nTwo-milestone test plan.\n\n## m1: Core Parser\n\nParser tests.\n\n## m2: CLI Wiring\n\nCLI tests.\n"
	validMilestonesJSON = `{
  "build_cmd": "go build ./...",
  "lint_cmd": "go vet ./...",
  "test_compile_cmd": "go test -run=^$ ./tests/...",
  "full_test_cmd": "go test ./tests/...",
  "milestones": [
    {
      "id": 1,
      "tag": "m1",
      "title": "Core Parser",
      "test_cmd": "go test -run TestM1 ./tests/...",
      "commit_summary": "implement core parser"
    },
    {
      "id": 2,
      "tag": "m2",
      "title": "CLI Wiring",
      "test_cmd": "go test -run TestM2 ./tests/...",
      "commit_summary": "implement cli wiring"
    }
  ]
}`
	validRulesDocJSON = `{"project_rules":["Use Go standard library packages only.","Validate all inputs before mutating state."]}`
)

func TestSpecDocsStagesSpecLoopEarlyExit(t *testing.T) {
	isolateGitEnv(t, true)
	dir := newSeedSpecProject(t)

	mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
		"spec_loop:audit:1": {
			{Stdout: auditOneBlockerJSON},
		},
		"spec_loop:fix:1": {
			{Writes: map[string]string{
				"spec.md": "# Sample Project Spec\n\nInitial requirements.\nTimeout is 15m.\n",
			}},
		},
		"spec_loop:audit:2": {
			{Stdout: auditPassJSON},
		},
		"architecture": {
			{Writes: map[string]string{
				"architecture.md": validArchMD,
			}},
		},
	})

	code, _, stderr := runKeel(t, "run",
		"--level", "0",
		"--spec-iters", "3",
		"--max-retries", "1",
		"--agy-bin", mock.BinPath,
		"--now", testNowRFC3339,
		dir,
	)
	if code != 3 {
		t.Fatalf("exit code = %d, want 3 (halt at planning auth stub); stderr=%s", code, stderr)
	}

	if !fileExists(filepath.Join(dir, ".workflow", "reports", "spec-audit-1.json")) {
		t.Errorf("expected spec-audit-1.json to exist")
	}
	if !fileExists(filepath.Join(dir, ".workflow", "reports", "spec-audit-2.json")) {
		t.Errorf("expected spec-audit-2.json to exist")
	}
	if fileExists(filepath.Join(dir, ".workflow", "reports", "spec-audit-3.json")) {
		t.Errorf("spec-audit-3.json must not exist after early exit")
	}
	if fileExists(filepath.Join(dir, ".workflow", "reports", "spec-audit-final.json")) {
		t.Errorf("spec-audit-final.json must not exist after early exit")
	}

	traces := readMockTraces(t, mock.TracePath)
	if got := countTraceStep(traces, "spec_loop:audit:1"); got != 1 {
		t.Errorf("spec_loop:audit:1 calls = %d, want 1", got)
	}
	if got := countTraceStep(traces, "spec_loop:fix:1"); got != 1 {
		t.Errorf("spec_loop:fix:1 calls = %d, want 1", got)
	}
	if got := countTraceStep(traces, "spec_loop:audit:2"); got != 1 {
		t.Errorf("spec_loop:audit:2 calls = %d, want 1", got)
	}
	if got := countTraceStep(traces, "spec_loop:audit:3"); got != 0 {
		t.Errorf("spec_loop:audit:3 calls = %d, want 0", got)
	}
	if got := countTraceStep(traces, "spec_loop:fix:2"); got != 0 {
		t.Errorf("spec_loop:fix:2 calls = %d, want 0", got)
	}
	if got := countTraceStep(traces, "architecture"); got != 1 {
		t.Errorf("architecture calls = %d, want 1", got)
	}

	for _, tr := range traces {
		assertNoForbiddenAgyFlags(t, tr.Args)
		if !slices.Contains(tr.Args, "--disable-slash-commands") {
			t.Errorf("%s missing --disable-slash-commands: %v", tr.StepKey, tr.Args)
		}
		if !slices.Contains(tr.Args, "--no-server") {
			t.Errorf("%s missing --no-server: %v", tr.StepKey, tr.Args)
		}
		if _, ok := findArgValue(tr.Args, "--print-timeout"); !ok {
			t.Errorf("%s missing --print-timeout: %v", tr.StepKey, tr.Args)
		}
		if _, ok := findArgValue(tr.Args, "--log-file"); !ok {
			t.Errorf("%s missing --log-file: %v", tr.StepKey, tr.Args)
		}
		if strings.HasPrefix(tr.StepKey, "spec_loop:audit:") {
			mode, _ := findArgValue(tr.Args, "--mode")
			if mode != "plan" {
				t.Errorf("%s mode = %q, want plan", tr.StepKey, mode)
			}
			effort, _ := findArgValue(tr.Args, "--effort")
			if effort != "high" {
				t.Errorf("%s effort = %q, want high", tr.StepKey, effort)
			}
			schemaPath, ok := findArgValue(tr.Args, "--json-schema")
			if !ok || !strings.HasSuffix(schemaPath, filepath.Join(".workflow", "schemas", "audit_report.schema.json")) {
				t.Errorf("%s json-schema = %q, want .workflow/schemas/audit_report.schema.json", tr.StepKey, schemaPath)
			}
		}
		if tr.StepKey == "spec_loop:fix:1" || tr.StepKey == "architecture" {
			mode, _ := findArgValue(tr.Args, "--mode")
			if mode != "auto" {
				t.Errorf("%s mode = %q, want auto", tr.StepKey, mode)
			}
			if !slices.Contains(tr.Args, "--dangerously-skip-permissions") {
				t.Errorf("%s missing --dangerously-skip-permissions: %v", tr.StepKey, tr.Args)
			}
			if !slices.Contains(tr.Args, "--sandbox") {
				t.Errorf("%s missing --sandbox: %v", tr.StepKey, tr.Args)
			}
		}
	}

	subjects := gitCommitSubjects(t, dir)
	wantSubjects := []string{
		"chore(init): add initial spec",
		"docs(spec): apply audit iteration 1",
		"docs(arch): add system architecture",
	}
	if !slices.Equal(subjects, wantSubjects) {
		t.Errorf("commit subjects = %v, want %v", subjects, wantSubjects)
	}
	for _, s := range subjects {
		if len(s) > 72 {
			t.Errorf("commit subject exceeds 72 chars: %q (%d)", s, len(s))
		}
	}

	state := readWorkflowState(t, dir)
	if state.Status != model.StatusInterrupted || state.ExitCode != 3 {
		t.Errorf("state status/exit = (%q, %d), want (interrupted, 3)", state.Status, state.ExitCode)
	}
	if state.NextStage != model.StagePlanning {
		t.Errorf("state.NextStage = %q, want %q", state.NextStage, model.StagePlanning)
	}
}

func TestSpecDocsStagesSpecLoopZeroBlockersIgnoresStatusField(t *testing.T) {
	isolateGitEnv(t, true)
	dir := newSeedSpecProject(t)

	mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
		"spec_loop:audit:1": {
			{Stdout: `{"status":"fail","blockers":[],"nits":["minor note"]}`},
		},
	})

	code, _, stderr := runKeel(t, "run",
		"--level", "0",
		"--spec-iters", "3",
		"--agy-bin", mock.BinPath,
		"--now", testNowRFC3339,
		dir,
	)
	if code != 3 {
		t.Fatalf("exit code = %d, want 3 (halt at architecture auth stub); stderr=%s", code, stderr)
	}

	traces := readMockTraces(t, mock.TracePath)
	if got := countTraceStep(traces, "spec_loop:fix:1"); got != 0 {
		t.Errorf("spec_loop:fix:1 calls = %d, want 0 when blockers is empty", got)
	}
	state := readWorkflowState(t, dir)
	if state.NextStage != model.StageArchitecture {
		t.Errorf("state.NextStage = %q, want %q", state.NextStage, model.StageArchitecture)
	}
}

func TestSpecDocsStagesSpecLoopDirtySpec(t *testing.T) {
	t.Run("halts_exit_4_without_allow_dirty_spec", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1":     {{Stdout: auditOneBlockerJSON}},
			"spec_loop:fix:1":       {{Writes: map[string]string{"spec.md": "# Spec\n\nIter 1.\n"}}},
			"spec_loop:audit:2":     {{Stdout: auditOneBlockerJSON}},
			"spec_loop:fix:2":       {{Writes: map[string]string{"spec.md": "# Spec\n\nIter 2.\n"}}},
			"spec_loop:audit:3":     {{Stdout: auditOneBlockerJSON}},
			"spec_loop:fix:3":       {{Writes: map[string]string{"spec.md": "# Spec\n\nIter 3.\n"}}},
			"spec_loop:final_audit": {{Stdout: auditOneBlockerJSON}},
		})

		code, stdout, stderr := runKeel(t, "run",
			"--spec-iters", "3",
			"--allow-dirty-spec=false",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 4 {
			t.Fatalf("exit code = %d, want 4; stdout=%s stderr=%s", code, stdout, stderr)
		}

		if fileExists(filepath.Join(dir, "architecture.md")) {
			t.Errorf("architecture.md must not exist when halting with exit 4")
		}
		for _, report := range []string{
			"spec-audit-1.json",
			"spec-audit-2.json",
			"spec-audit-3.json",
			"spec-audit-final.json",
		} {
			p := filepath.Join(dir, ".workflow", "reports", report)
			if !fileExists(p) {
				t.Errorf("expected report %s to exist", report)
			}
		}

		combined := stdout + "\n" + stderr
		if !strings.Contains(combined, "B1") && !strings.Contains(combined, "missing timeout rule") {
			t.Errorf("expected blocker summary in output, got:\n%s", combined)
		}

		subjects := gitCommitSubjects(t, dir)
		wantSubjects := []string{
			"chore(init): add initial spec",
			"docs(spec): apply audit iteration 1",
			"docs(spec): apply audit iteration 2",
			"docs(spec): apply audit iteration 3",
		}
		if !slices.Equal(subjects, wantSubjects) {
			t.Errorf("commit subjects = %v, want %v", subjects, wantSubjects)
		}

		state := readWorkflowState(t, dir)
		if state.Status != model.StatusFailed || state.ExitCode != 4 {
			t.Errorf("state status/exit = (%q, %d), want (failed, 4)", state.Status, state.ExitCode)
		}
		if state.NextStage != model.StageSpecLoop || state.NextSpecIter != 3 || state.NextSubstep != model.SubstepFinalAudit {
			t.Errorf("unexpected cursor: stage=%q iter=%d substep=%q", state.NextStage, state.NextSpecIter, state.NextSubstep)
		}
	})

	t.Run("advances_when_allow_dirty_spec_true", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1":     {{Stdout: auditOneBlockerJSON}},
			"spec_loop:fix:1":       {{Writes: map[string]string{"spec.md": "# Spec\n\nIter 1.\n"}}},
			"spec_loop:audit:2":     {{Stdout: auditOneBlockerJSON}},
			"spec_loop:fix:2":       {{Writes: map[string]string{"spec.md": "# Spec\n\nIter 2.\n"}}},
			"spec_loop:final_audit": {{Stdout: auditOneBlockerJSON}},
			"architecture":          {{Writes: map[string]string{"architecture.md": validArchMD}}},
		})

		code, _, stderr := runKeel(t, "run",
			"--spec-iters", "2",
			"--allow-dirty-spec=true",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3 (halt at planning auth stub); stderr=%s", code, stderr)
		}

		if !fileExists(filepath.Join(dir, ".workflow", "reports", "spec-audit-final.json")) {
			t.Errorf("expected spec-audit-final.json to exist")
		}
		if !fileExists(filepath.Join(dir, "architecture.md")) {
			t.Errorf("expected architecture.md to exist with --allow-dirty-spec=true")
		}
		subjects := gitCommitSubjects(t, dir)
		if !slices.Contains(subjects, "docs(arch): add system architecture") {
			t.Errorf("expected docs(arch) commit in %v", subjects)
		}
		state := readWorkflowState(t, dir)
		if state.NextStage != model.StagePlanning {
			t.Errorf("state.NextStage = %q, want %q", state.NextStage, model.StagePlanning)
		}
	})
}

func TestSpecDocsStagesSpecLoopGatesAndTampering(t *testing.T) {
	t.Run("audit_rejects_file_mutation_and_retries", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		origSpec, err := os.ReadFile(filepath.Join(dir, "spec.md"))
		if err != nil {
			t.Fatalf("read seed spec: %v", err)
		}

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {
				{
					Writes: map[string]string{"spec.md": "# Mutated During Audit\n"},
					Stdout: auditPassJSON,
				},
				{
					Stdout: auditPassJSON,
				},
			},
		})

		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3 (halt at architecture); stderr=%s", code, stderr)
		}

		traces := readMockTraces(t, mock.TracePath)
		if got := countTraceStep(traces, "spec_loop:audit:1"); got != 2 {
			t.Errorf("spec_loop:audit:1 calls = %d, want 2", got)
		}
		gotSpec, err := os.ReadFile(filepath.Join(dir, "spec.md"))
		if err != nil {
			t.Fatalf("read spec.md: %v", err)
		}
		if string(gotSpec) != string(origSpec) {
			t.Errorf("spec.md was not restored after read-only audit mutation: got %q", string(gotSpec))
		}
	})

	t.Run("fix_rejects_unauthorized_path_and_retries", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {{Stdout: auditOneBlockerJSON}},
			"spec_loop:fix:1": {
				{Writes: map[string]string{
					"spec.md":   "# Spec\n\nUpdated once.\n",
					"other.txt": "forbidden",
				}},
				{Writes: map[string]string{
					"spec.md": "# Spec\n\nUpdated cleanly.\n",
				}},
			},
			"spec_loop:audit:2": {{Stdout: auditPassJSON}},
		})

		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3 (halt at architecture); stderr=%s", code, stderr)
		}

		traces := readMockTraces(t, mock.TracePath)
		if got := countTraceStep(traces, "spec_loop:fix:1"); got != 2 {
			t.Errorf("spec_loop:fix:1 calls = %d, want 2", got)
		}
		if fileExists(filepath.Join(dir, "other.txt")) {
			t.Errorf("unauthorized file other.txt must be removed")
		}
		if !slices.Contains(gitCommitSubjects(t, dir), "docs(spec): apply audit iteration 1") {
			t.Errorf("expected docs(spec) commit")
		}
	})

	t.Run("fix_rejects_long_dash_and_empty_diff", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {{Stdout: auditOneBlockerJSON}},
			"spec_loop:fix:1": {
				{},
				{Writes: map[string]string{"spec.md": "# Spec\n\nBad \u2014 dash.\n"}},
				{Writes: map[string]string{"spec.md": "# Spec\n\nClean - dash.\n"}},
			},
			"spec_loop:audit:2": {{Stdout: auditPassJSON}},
		})

		code, _, stderr := runKeel(t, "run",
			"--max-retries", "2",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3 (halt at architecture); stderr=%s", code, stderr)
		}

		traces := readMockTraces(t, mock.TracePath)
		if got := countTraceStep(traces, "spec_loop:fix:1"); got != 3 {
			t.Errorf("spec_loop:fix:1 calls = %d, want 3 (empty diff + long dash + clean)", got)
		}
		gotSpec, err := os.ReadFile(filepath.Join(dir, "spec.md"))
		if err != nil {
			t.Fatalf("read spec.md: %v", err)
		}
		if strings.ContainsRune(string(gotSpec), '\u2014') {
			t.Errorf("spec.md must not contain em-dash")
		}
	})

	t.Run("fix_restores_tampered_control_report", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {{Stdout: auditOneBlockerJSON}},
			"spec_loop:fix:1": {
				{Writes: map[string]string{
					"spec.md":                           "# Spec\n\nTamper try.\n",
					".workflow/reports/spec-audit-1.json": `{"tampered":true}`,
				}},
				{Writes: map[string]string{
					"spec.md": "# Spec\n\nClean fix.\n",
				}},
			},
			"spec_loop:audit:2": {{Stdout: auditPassJSON}},
		})

		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3 (halt at architecture); stderr=%s", code, stderr)
		}

		traces := readMockTraces(t, mock.TracePath)
		if got := countTraceStep(traces, "spec_loop:fix:1"); got != 2 {
			t.Errorf("spec_loop:fix:1 calls = %d, want 2", got)
		}
		reportBytes, err := os.ReadFile(filepath.Join(dir, ".workflow", "reports", "spec-audit-1.json"))
		if err != nil {
			t.Fatalf("read spec-audit-1.json: %v", err)
		}
		if strings.Contains(string(reportBytes), "tampered") {
			t.Errorf("spec-audit-1.json was not restored from snapshot: %s", string(reportBytes))
		}
	})
}

func TestSpecDocsStagesArchitectureStage(t *testing.T) {
	isolateGitEnv(t, true)
	dir := newSeedSpecProject(t)
	origSpec, err := os.ReadFile(filepath.Join(dir, "spec.md"))
	if err != nil {
		t.Fatalf("read seed spec: %v", err)
	}

	mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
		"spec_loop:audit:1": {{Stdout: auditPassJSON}},
		"architecture": {
			{Writes: map[string]string{
				"architecture.md": "# Draft Arch\n",
				"spec.md":         "# Unauthorized Edit\n",
			}},
			{Writes: map[string]string{
				"architecture.md": validArchMD,
			}},
		},
	})

	code, _, stderr := runKeel(t, "run",
		"--max-retries", "1",
		"--agy-bin", mock.BinPath,
		"--now", testNowRFC3339,
		dir,
	)
	if code != 3 {
		t.Fatalf("exit code = %d, want 3 (halt at planning); stderr=%s", code, stderr)
	}

	traces := readMockTraces(t, mock.TracePath)
	if got := countTraceStep(traces, "architecture"); got != 2 {
		t.Errorf("architecture calls = %d, want 2", got)
	}
	gotSpec, err := os.ReadFile(filepath.Join(dir, "spec.md"))
	if err != nil {
		t.Fatalf("read spec.md: %v", err)
	}
	if string(gotSpec) != string(origSpec) {
		t.Errorf("spec.md mutated across architecture retry: got %q", string(gotSpec))
	}
	assertFileBytes(t, filepath.Join(dir, "architecture.md"), []byte(validArchMD))

	subjects := gitCommitSubjects(t, dir)
	wantSubjects := []string{
		"chore(init): add initial spec",
		"docs(arch): add system architecture",
	}
	if !slices.Equal(subjects, wantSubjects) {
		t.Errorf("commit subjects = %v, want %v", subjects, wantSubjects)
	}
	state := readWorkflowState(t, dir)
	if state.NextStage != model.StagePlanning {
		t.Errorf("state.NextStage = %q, want %q", state.NextStage, model.StagePlanning)
	}
}

func TestSpecDocsStagesPlanningStage(t *testing.T) {
	t.Run("valid_planning_commits_and_records_sha256", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {{Stdout: auditPassJSON}},
			"architecture":      {{Writes: map[string]string{"architecture.md": validArchMD}}},
			"planning": {{Writes: map[string]string{
				"plan.md":         validPlanMD,
				"tests-plan.md":   validTestsPlanMD,
				"milestones.json": validMilestonesJSON,
			}}},
		})

		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3 (halt at rules); stderr=%s", code, stderr)
		}

		subjects := gitCommitSubjects(t, dir)
		wantSubjects := []string{
			"chore(init): add initial spec",
			"docs(arch): add system architecture",
			"docs(plan): add build and test plans",
		}
		if !slices.Equal(subjects, wantSubjects) {
			t.Errorf("commit subjects = %v, want %v", subjects, wantSubjects)
		}

		wantSHA := sha256FileHex(t, filepath.Join(dir, "milestones.json"))
		state := readWorkflowState(t, dir)
		if state.MilestonesSHA256 != wantSHA {
			t.Errorf("state.MilestonesSHA256 = %q, want %q", state.MilestonesSHA256, wantSHA)
		}
		if state.NextStage != model.StageRules {
			t.Errorf("state.NextStage = %q, want %q", state.NextStage, model.StageRules)
		}
	})

	t.Run("rejects_path_violation_and_retries", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {{Stdout: auditPassJSON}},
			"architecture":      {{Writes: map[string]string{"architecture.md": validArchMD}}},
			"planning": {
				{Writes: map[string]string{
					"plan.md":         validPlanMD,
					"tests-plan.md":   validTestsPlanMD,
					"milestones.json": validMilestonesJSON,
					"extra.md":        "disallowed file",
				}},
				{Writes: map[string]string{
					"plan.md":         validPlanMD,
					"tests-plan.md":   validTestsPlanMD,
					"milestones.json": validMilestonesJSON,
				}},
			},
		})

		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3 (halt at rules); stderr=%s", code, stderr)
		}

		traces := readMockTraces(t, mock.TracePath)
		if got := countTraceStep(traces, "planning"); got != 2 {
			t.Errorf("planning calls = %d, want 2", got)
		}
		if fileExists(filepath.Join(dir, "extra.md")) {
			t.Errorf("disallowed extra.md must not remain after retry")
		}
		if !slices.Contains(gitCommitSubjects(t, dir), "docs(plan): add build and test plans") {
			t.Errorf("expected docs(plan) commit")
		}
	})

	t.Run("rejects_heading_mismatch_and_retries", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		mismatchedTestsPlan := "# Test Plan\n\n## m1: Core Parser\n\nParser tests only.\n"

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {{Stdout: auditPassJSON}},
			"architecture":      {{Writes: map[string]string{"architecture.md": validArchMD}}},
			"planning": {
				{Writes: map[string]string{
					"plan.md":         validPlanMD,
					"tests-plan.md":   mismatchedTestsPlan,
					"milestones.json": validMilestonesJSON,
				}},
				{Writes: map[string]string{
					"plan.md":         validPlanMD,
					"tests-plan.md":   validTestsPlanMD,
					"milestones.json": validMilestonesJSON,
				}},
			},
		})

		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3 (halt at rules); stderr=%s", code, stderr)
		}

		traces := readMockTraces(t, mock.TracePath)
		if got := countTraceStep(traces, "planning"); got != 2 {
			t.Errorf("planning calls = %d, want 2", got)
		}
		wantSHA := sha256FileHex(t, filepath.Join(dir, "milestones.json"))
		state := readWorkflowState(t, dir)
		if state.MilestonesSHA256 != wantSHA {
			t.Errorf("state.MilestonesSHA256 = %q, want %q", state.MilestonesSHA256, wantSHA)
		}
	})

	t.Run("rejects_invalid_milestones_json_and_retries", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		invalidMilestones := strings.Replace(validMilestonesJSON, `"id": 2`, `"id": 3`, 1)

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {{Stdout: auditPassJSON}},
			"architecture":      {{Writes: map[string]string{"architecture.md": validArchMD}}},
			"planning": {
				{Writes: map[string]string{
					"plan.md":         validPlanMD,
					"tests-plan.md":   validTestsPlanMD,
					"milestones.json": invalidMilestones,
				}},
				{Writes: map[string]string{
					"plan.md":         validPlanMD,
					"tests-plan.md":   validTestsPlanMD,
					"milestones.json": validMilestonesJSON,
				}},
			},
		})

		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3 (halt at rules); stderr=%s", code, stderr)
		}

		traces := readMockTraces(t, mock.TracePath)
		if got := countTraceStep(traces, "planning"); got != 2 {
			t.Errorf("planning calls = %d, want 2", got)
		}
	})
}

func TestSpecDocsStagesRulesStage(t *testing.T) {
	t.Run("writes_canonical_rules_md_and_commits", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {{Stdout: auditPassJSON}},
			"architecture":      {{Writes: map[string]string{"architecture.md": validArchMD}}},
			"planning": {{Writes: map[string]string{
				"plan.md":         validPlanMD,
				"tests-plan.md":   validTestsPlanMD,
				"milestones.json": validMilestonesJSON,
			}}},
			"rules": {{Stdout: validRulesDocJSON}},
		})

		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3 (halt at milestone_0); stderr=%s", code, stderr)
		}

		rulesRaw, err := os.ReadFile(filepath.Join(dir, "RULES.md"))
		if err != nil {
			t.Fatalf("read RULES.md: %v", err)
		}
		rulesText := string(rulesRaw)
		if !strings.HasPrefix(rulesText, canonicalRulesHeader) {
			t.Errorf("RULES.md does not start with canonical header:\ngot:\n%s\nwant prefix:\n%s", rulesText, canonicalRulesHeader)
		}
		if !strings.Contains(rulesText, "## Project-Specific Rules") {
			t.Errorf("RULES.md missing ## Project-Specific Rules section:\n%s", rulesText)
		}
		if !strings.Contains(rulesText, "Use Go standard library packages only.") {
			t.Errorf("RULES.md missing rendered project rule:\n%s", rulesText)
		}

		traces := readMockTraces(t, mock.TracePath)
		foundRules := false
		for _, tr := range traces {
			if tr.StepKey == "rules" {
				foundRules = true
				mode, _ := findArgValue(tr.Args, "--mode")
				if mode != "plan" {
					t.Errorf("rules mode = %q, want plan", mode)
				}
				schemaPath, ok := findArgValue(tr.Args, "--json-schema")
				if !ok || !strings.HasSuffix(schemaPath, filepath.Join(".workflow", "schemas", "rules_doc.schema.json")) {
					t.Errorf("rules json-schema = %q, want .workflow/schemas/rules_doc.schema.json", schemaPath)
				}
			}
		}
		if !foundRules {
			t.Errorf("expected rules stage invocation in trace")
		}

		subjects := gitCommitSubjects(t, dir)
		wantSubjects := []string{
			"chore(init): add initial spec",
			"docs(arch): add system architecture",
			"docs(plan): add build and test plans",
			"docs(rules): add project llm rules",
		}
		if !slices.Equal(subjects, wantSubjects) {
			t.Errorf("commit subjects = %v, want %v", subjects, wantSubjects)
		}
		state := readWorkflowState(t, dir)
		if state.NextStage != model.StageMilestone0 {
			t.Errorf("state.NextStage = %q, want %q", state.NextStage, model.StageMilestone0)
		}
	})

	t.Run("rejects_long_dash_in_memory_and_retries", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {{Stdout: auditPassJSON}},
			"architecture":      {{Writes: map[string]string{"architecture.md": validArchMD}}},
			"planning": {{Writes: map[string]string{
				"plan.md":         validPlanMD,
				"tests-plan.md":   validTestsPlanMD,
				"milestones.json": validMilestonesJSON,
			}}},
			"rules": {
				{Stdout: `{"project_rules":["Avoid long \u2013 dash rules."]}`},
				{Stdout: validRulesDocJSON},
			},
		})

		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3 (halt at milestone_0); stderr=%s", code, stderr)
		}

		traces := readMockTraces(t, mock.TracePath)
		if got := countTraceStep(traces, "rules"); got != 2 {
			t.Errorf("rules calls = %d, want 2", got)
		}
		rulesRaw, err := os.ReadFile(filepath.Join(dir, "RULES.md"))
		if err != nil {
			t.Fatalf("read RULES.md: %v", err)
		}
		if strings.ContainsRune(string(rulesRaw), '\u2013') || strings.ContainsRune(string(rulesRaw), '\u2014') {
			t.Errorf("RULES.md contains forbidden long dash")
		}
	})

	t.Run("long_dash_exhausted_never_writes_rules_md", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {{Stdout: auditPassJSON}},
			"architecture":      {{Writes: map[string]string{"architecture.md": validArchMD}}},
			"planning": {{Writes: map[string]string{
				"plan.md":         validPlanMD,
				"tests-plan.md":   validTestsPlanMD,
				"milestones.json": validMilestonesJSON,
			}}},
			"rules": {
				{Stdout: `{"project_rules":["Contains em \u2014 dash."]}`},
			},
		})

		code, _, stderr := runKeel(t, "run",
			"--max-retries", "0",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 6 {
			t.Fatalf("exit code = %d, want 6; stderr=%s", code, stderr)
		}
		if fileExists(filepath.Join(dir, "RULES.md")) {
			t.Errorf("RULES.md must not be written when rules_doc fails in-memory long-dash check")
		}
	})

	t.Run("rejects_direct_disk_write_in_rules_stage", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {{Stdout: auditPassJSON}},
			"architecture":      {{Writes: map[string]string{"architecture.md": validArchMD}}},
			"planning": {{Writes: map[string]string{
				"plan.md":         validPlanMD,
				"tests-plan.md":   validTestsPlanMD,
				"milestones.json": validMilestonesJSON,
			}}},
			"rules": {
				{
					Writes: map[string]string{"RULES.md": "# Hijacked Rules\n"},
					Stdout: validRulesDocJSON,
				},
				{
					Stdout: validRulesDocJSON,
				},
			},
		})

		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3 (halt at milestone_0); stderr=%s", code, stderr)
		}

		traces := readMockTraces(t, mock.TracePath)
		if got := countTraceStep(traces, "rules"); got != 2 {
			t.Errorf("rules calls = %d, want 2", got)
		}
		rulesRaw, err := os.ReadFile(filepath.Join(dir, "RULES.md"))
		if err != nil {
			t.Fatalf("read RULES.md: %v", err)
		}
		if !strings.HasPrefix(string(rulesRaw), canonicalRulesHeader) {
			t.Errorf("RULES.md was not deterministically generated after rejecting LLM write")
		}
	})
}

func TestSpecDocsStagesRetryAndExitClassification(t *testing.T) {
	t.Run("schema_failure_exhausts_retries_exits_5", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {{Stdout: "{invalid-json"}},
		})

		code, _, stderr := runKeel(t, "run",
			"--max-retries", "2",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 5 {
			t.Fatalf("exit code = %d, want 5; stderr=%s", code, stderr)
		}

		traces := readMockTraces(t, mock.TracePath)
		if got := countTraceStep(traces, "spec_loop:audit:1"); got != 3 {
			t.Errorf("spec_loop:audit:1 calls = %d, want 3", got)
		}
		if fileExists(filepath.Join(dir, ".workflow", "reports", "spec-audit-1.json")) {
			t.Errorf("invalid schema response must not be saved as spec-audit-1.json")
		}
		state := readWorkflowState(t, dir)
		if state.Status != model.StatusFailed || state.ExitCode != 5 {
			t.Errorf("state status/exit = (%q, %d), want (failed, 5)", state.Status, state.ExitCode)
		}
	})

	t.Run("schema_unknown_field_in_wrapper_exits_5", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {{
				Stdout: `{"structured_output":{"status":"pass","blockers":[],"nits":[],"unexpected":1}}`,
			}},
		})

		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 5 {
			t.Fatalf("exit code = %d, want 5; stderr=%s", code, stderr)
		}

		traces := readMockTraces(t, mock.TracePath)
		if got := countTraceStep(traces, "spec_loop:audit:1"); got != 2 {
			t.Errorf("spec_loop:audit:1 calls = %d, want 2", got)
		}
	})

	t.Run("auth_failure_halts_immediately_exits_3", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {{
				Stderr:   "HTTP 401 unauthorized\n",
				ExitCode: 1,
			}},
		})

		code, _, stderr := runKeel(t, "run",
			"--max-retries", "3",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stderr=%s", code, stderr)
		}

		traces := readMockTraces(t, mock.TracePath)
		if got := countTraceStep(traces, "spec_loop:audit:1"); got != 1 {
			t.Errorf("spec_loop:audit:1 calls = %d, want 1 (zero retries on auth failure)", got)
		}
		state := readWorkflowState(t, dir)
		if state.Status != model.StatusInterrupted || state.ExitCode != 3 {
			t.Errorf("state status/exit = (%q, %d), want (interrupted, 3)", state.Status, state.ExitCode)
		}
	})

	t.Run("auth_failure_via_agy_log_halts_immediately_exits_3", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {{
				MutateLogFile: "fatal: quota exceeded for account\n",
				ExitCode:      1,
			}},
		})

		code, _, stderr := runKeel(t, "run",
			"--max-retries", "3",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stderr=%s", code, stderr)
		}

		traces := readMockTraces(t, mock.TracePath)
		if got := countTraceStep(traces, "spec_loop:audit:1"); got != 1 {
			t.Errorf("spec_loop:audit:1 calls = %d, want 1", got)
		}
	})

	t.Run("non_auth_crash_exhausts_retries_exits_8", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {{
				Stderr:   "HTTP 502 bad gateway\n",
				ExitCode: 1,
			}},
		})

		code, _, stderr := runKeel(t, "run",
			"--max-retries", "2",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 8 {
			t.Fatalf("exit code = %d, want 8; stderr=%s", code, stderr)
		}

		traces := readMockTraces(t, mock.TracePath)
		if got := countTraceStep(traces, "spec_loop:audit:1"); got != 3 {
			t.Errorf("spec_loop:audit:1 calls = %d, want 3", got)
		}
		state := readWorkflowState(t, dir)
		if state.Status != model.StatusFailed || state.ExitCode != 8 {
			t.Errorf("state status/exit = (%q, %d), want (failed, 8)", state.Status, state.ExitCode)
		}
	})

	t.Run("non_auth_crash_recovers_on_retry", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {
				{Stderr: "connection reset by peer\n", ExitCode: 1},
				{Stdout: auditPassJSON},
			},
		})

		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3 (halt at architecture); stderr=%s", code, stderr)
		}

		traces := readMockTraces(t, mock.TracePath)
		if got := countTraceStep(traces, "spec_loop:audit:1"); got != 2 {
			t.Errorf("spec_loop:audit:1 calls = %d, want 2", got)
		}
		state := readWorkflowState(t, dir)
		if state.NextStage != model.StageArchitecture {
			t.Errorf("state.NextStage = %q, want %q", state.NextStage, model.StageArchitecture)
		}
	})

	t.Run("timeout_exhausts_retries_exits_7_and_resets_dirty_state", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		origSpec, err := os.ReadFile(filepath.Join(dir, "spec.md"))
		if err != nil {
			t.Fatalf("read seed spec: %v", err)
		}

		mock := buildSpecDocsMockAgy(t, map[string][]specMockAttempt{
			"spec_loop:audit:1": {{Stdout: auditOneBlockerJSON}},
			"spec_loop:fix:1": {{
				Writes: map[string]string{
					"spec.md":   "# Partially Written\n",
					"stray.txt": "leftover before timeout",
				},
				SleepMs: 30000,
			}},
		})

		code, _, stderr := runKeelWithTimeout(t, 60*time.Second, "run",
			"--step-timeout", "100ms",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 7 {
			t.Fatalf("exit code = %d, want 7; stderr=%s", code, stderr)
		}

		traces := readMockTraces(t, mock.TracePath)
		if got := countTraceStep(traces, "spec_loop:fix:1"); got != 2 {
			t.Errorf("spec_loop:fix:1 calls = %d, want 2", got)
		}
		for _, tr := range traces {
			if tr.StepKey == "spec_loop:fix:1" {
				timeoutArg, ok := findArgValue(tr.Args, "--print-timeout")
				if !ok || timeoutArg != "100ms" {
					t.Errorf("spec_loop:fix:1 --print-timeout = %q (ok=%v), want 100ms", timeoutArg, ok)
				}
			}
		}

		gotSpec, err := os.ReadFile(filepath.Join(dir, "spec.md"))
		if err != nil {
			t.Fatalf("read spec.md: %v", err)
		}
		if string(gotSpec) != string(origSpec) {
			t.Errorf("spec.md not reset after timeout: got %q", string(gotSpec))
		}
		if fileExists(filepath.Join(dir, "stray.txt")) {
			t.Errorf("stray.txt must be cleaned after timeout")
		}
		state := readWorkflowState(t, dir)
		if state.Status != model.StatusFailed || state.ExitCode != 7 {
			t.Errorf("state status/exit = (%q, %d), want (failed, 7)", state.Status, state.ExitCode)
		}
	})
}
