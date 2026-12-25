package tests

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/rlpratyoosh/keel/internal/model"
)

const m7MockAgySource = `package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

type mockAttempt struct {
	ChmodWritable []string          ` + "`json:\"chmod_writable\"`" + `
	Writes        map[string]string ` + "`json:\"writes\"`" + `
	Deletes       []string          ` + "`json:\"deletes\"`" + `
	RequireExists []string          ` + "`json:\"require_exists\"`" + `
	CheckExists   []string          ` + "`json:\"check_exists\"`" + `
	ReadFiles     []string          ` + "`json:\"read_files\"`" + `
	GitCmds       [][]string        ` + "`json:\"git_cmds\"`" + `
	Stdout        string            ` + "`json:\"stdout\"`" + `
	Stderr        string            ` + "`json:\"stderr\"`" + `
	ExitCode      int               ` + "`json:\"exit_code\"`" + `
}

type mockScenario struct {
	Steps   map[string][]mockAttempt ` + "`json:\"steps\"`" + `
	Default mockAttempt              ` + "`json:\"default\"`" + `
}

type stateCursor struct {
	SchemaVersion    int    ` + "`json:\"schema_version\"`" + `
	Status           string ` + "`json:\"status\"`" + `
	ExitCode         int    ` + "`json:\"exit_code\"`" + `
	Level            int    ` + "`json:\"level\"`" + `
	SpecIters        int    ` + "`json:\"spec_iters\"`" + `
	NextStage        string ` + "`json:\"next_stage\"`" + `
	NextSpecIter     int    ` + "`json:\"next_spec_iter\"`" + `
	NextMilestone    int    ` + "`json:\"next_milestone\"`" + `
	NextSubstep      string ` + "`json:\"next_substep\"`" + `
	GitHeadRef       string ` + "`json:\"git_head_ref\"`" + `
	LastCommitSHA    string ` + "`json:\"last_commit_sha\"`" + `
	TestsLockSHA     string ` + "`json:\"tests_lock_sha\"`" + `
	PrevMilestoneSHA string ` + "`json:\"prev_milestone_sha\"`" + `
	MilestonesSHA256 string ` + "`json:\"milestones_sha256\"`" + `
	TestsLocked      bool   ` + "`json:\"tests_locked\"`" + `
	UpdatedAt        string ` + "`json:\"updated_at\"`" + `
	LastError        string ` + "`json:\"last_error\"`" + `
}

type traceEntry struct {
	StepKey      string            ` + "`json:\"step_key\"`" + `
	Attempt      int               ` + "`json:\"attempt\"`" + `
	Cwd          string            ` + "`json:\"cwd\"`" + `
	Args         []string          ` + "`json:\"args\"`" + `
	State        stateCursor       ` + "`json:\"state\"`" + `
	Exists       map[string]bool   ` + "`json:\"exists\"`" + `
	FileContents map[string]string ` + "`json:\"file_contents\"`" + `
	TestsModes   map[string]uint32 ` + "`json:\"tests_modes\"`" + `
	MissingReq   []string          ` + "`json:\"missing_req\"`" + `
}

func main() {
	mockDir := os.Getenv("KEEL_M7_MOCK_DIR")
	if mockDir == "" {
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintf(os.Stderr, "mock-agy exe error: %v\n", err)
			os.Exit(2)
		}
		mockDir = filepath.Dir(exe)
	}
	scenarioRaw, err := os.ReadFile(filepath.Join(mockDir, "scenario.json"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "mock-agy read scenario: %v\n", err)
		os.Exit(2)
	}
	var scenario mockScenario
	if err := json.Unmarshal(scenarioRaw, &scenario); err != nil {
		fmt.Fprintf(os.Stderr, "mock-agy decode scenario: %v\n", err)
		os.Exit(2)
	}

	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mock-agy getwd: %v\n", err)
		os.Exit(2)
	}

	stateRaw, err := os.ReadFile(filepath.Join(cwd, ".workflow", "state.json"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "mock-agy read state.json: %v\n", err)
		os.Exit(2)
	}
	var cur stateCursor
	if err := json.Unmarshal(stateRaw, &cur); err != nil {
		fmt.Fprintf(os.Stderr, "mock-agy decode state.json: %v\n", err)
		os.Exit(2)
	}

	stepKey := cur.NextStage
	switch cur.NextStage {
	case "spec_loop":
		stepKey = "spec_loop:" + cur.NextSubstep + ":" + strconv.Itoa(cur.NextSpecIter)
	case "test_milestones":
		stepKey = "test_milestones:" + strconv.Itoa(cur.NextMilestone)
	case "implementation_loop":
		stepKey = "implementation_loop:" + cur.NextSubstep + ":" + strconv.Itoa(cur.NextMilestone)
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

	action := scenario.Default
	if list, ok := scenario.Steps[stepKey]; ok && len(list) > 0 {
		idx := attemptNum - 1
		if idx >= len(list) {
			idx = len(list) - 1
		}
		action = list[idx]
	}

	exists := map[string]bool{}
	for _, rel := range action.CheckExists {
		_, statErr := os.Stat(filepath.Join(cwd, rel))
		exists[rel] = statErr == nil
	}

	fileContents := map[string]string{}
	for _, rel := range action.ReadFiles {
		raw, readErr := os.ReadFile(filepath.Join(cwd, rel))
		if readErr == nil {
			fileContents[rel] = string(raw)
		}
	}

	var missingReq []string
	for _, rel := range action.RequireExists {
		if _, statErr := os.Stat(filepath.Join(cwd, rel)); statErr != nil {
			missingReq = append(missingReq, rel)
		}
	}

	testsModes := map[string]uint32{}
	testsRoot := filepath.Join(cwd, "tests")
	if _, statErr := os.Stat(testsRoot); statErr == nil {
		_ = filepath.WalkDir(testsRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			info, statErr := os.Lstat(path)
			if statErr != nil {
				return nil
			}
			rel, relErr := filepath.Rel(cwd, path)
			if relErr != nil {
				return nil
			}
			testsModes[filepath.ToSlash(rel)] = uint32(info.Mode().Perm())
			return nil
		})
	}

	entry := traceEntry{
		StepKey:      stepKey,
		Attempt:      attemptNum,
		Cwd:          cwd,
		Args:         os.Args[1:],
		State:        cur,
		Exists:       exists,
		FileContents: fileContents,
		TestsModes:   testsModes,
		MissingReq:   missingReq,
	}
	traceLine, _ := json.Marshal(entry)
	tracePath := filepath.Join(mockDir, "trace.jsonl")
	tf, err := os.OpenFile(tracePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err == nil {
		_, _ = tf.Write(append(traceLine, '\n'))
		_ = tf.Close()
	}

	for _, rel := range action.ChmodWritable {
		target := filepath.Join(cwd, rel)
		info, statErr := os.Stat(target)
		if statErr != nil {
			fmt.Fprintf(os.Stderr, "mock-agy stat chmod %s: %v\n", target, statErr)
			os.Exit(2)
		}
		if chmodErr := os.Chmod(target, info.Mode().Perm()|0o200); chmodErr != nil {
			fmt.Fprintf(os.Stderr, "mock-agy chmod %s: %v\n", target, chmodErr)
			os.Exit(2)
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
		_ = os.Remove(filepath.Join(cwd, rel))
	}

	for _, gitArgs := range action.GitCmds {
		cmd := exec.Command("git", gitArgs...)
		cmd.Dir = cwd
		cmd.Env = append(os.Environ(),
			"GIT_DIR="+filepath.Join(cwd, ".git"),
			"GIT_WORK_TREE="+cwd,
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_CONFIG_NOSYSTEM=1",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "mock-agy git %v: %v: %s\n", gitArgs, err, string(out))
			os.Exit(2)
		}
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

type m7MockAttempt struct {
	ChmodWritable []string          `json:"chmod_writable,omitempty"`
	Writes        map[string]string `json:"writes,omitempty"`
	Deletes       []string          `json:"deletes,omitempty"`
	RequireExists []string          `json:"require_exists,omitempty"`
	CheckExists   []string          `json:"check_exists,omitempty"`
	ReadFiles     []string          `json:"read_files,omitempty"`
	GitCmds       [][]string        `json:"git_cmds,omitempty"`
	Stdout        string            `json:"stdout,omitempty"`
	Stderr        string            `json:"stderr,omitempty"`
	ExitCode      int               `json:"exit_code"`
}

type m7MockScenario struct {
	Steps   map[string][]m7MockAttempt `json:"steps"`
	Default m7MockAttempt              `json:"default"`
}

type m7MockTrace struct {
	StepKey      string              `json:"step_key"`
	Attempt      int                 `json:"attempt"`
	Cwd          string              `json:"cwd"`
	Args         []string            `json:"args"`
	State        model.WorkflowState `json:"state"`
	Exists       map[string]bool     `json:"exists"`
	FileContents map[string]string   `json:"file_contents"`
	TestsModes   map[string]uint32   `json:"tests_modes"`
	MissingReq   []string            `json:"missing_req"`
}

type m7MockEnv struct {
	Dir       string
	BinPath   string
	TracePath string
}

var (
	m7MockBinOnce sync.Once
	m7MockBinPath string
	m7MockBinErr  error
)

func getM7MockBinary(t *testing.T) string {
	t.Helper()
	m7MockBinOnce.Do(func() {
		dir, err := os.MkdirTemp("", "keel-m7-mock-bin-*")
		if err != nil {
			m7MockBinErr = err
			return
		}
		srcPath := filepath.Join(dir, "main.go")
		binPath := filepath.Join(dir, "mock-agy-bin")
		if err := os.WriteFile(srcPath, []byte(m7MockAgySource), 0o644); err != nil {
			m7MockBinErr = err
			return
		}
		cmd := exec.Command("go", "build", "-o", binPath, srcPath)
		if out, err := cmd.CombinedOutput(); err != nil {
			m7MockBinErr = fmt.Errorf("compile m7 mock-agy: %w\n%s", err, string(out))
			return
		}
		m7MockBinPath = binPath
	})
	if m7MockBinErr != nil {
		t.Fatalf("%v", m7MockBinErr)
	}
	return m7MockBinPath
}

func buildM7MockAgy(t *testing.T, steps map[string][]m7MockAttempt) m7MockEnv {
	t.Helper()
	cachedBin := getM7MockBinary(t)
	mockDir := t.TempDir()
	binPath := filepath.Join(mockDir, "mock-agy")
	scenarioPath := filepath.Join(mockDir, "scenario.json")
	tracePath := filepath.Join(mockDir, "trace.jsonl")

	scenario := m7MockScenario{
		Steps: steps,
		Default: m7MockAttempt{
			Stderr:   "not logged in\n",
			ExitCode: 1,
		},
	}
	raw, err := json.Marshal(scenario)
	if err != nil {
		t.Fatalf("marshal m7 mock scenario: %v", err)
	}
	writeFile(t, scenarioPath, string(raw), 0o644)

	wrapper := "#!/bin/sh\nKEEL_M7_MOCK_DIR=" + m6ShellQuote(mockDir) + " exec " + m6ShellQuote(cachedBin) + " \"$@\"\n"
	writeFile(t, binPath, wrapper, 0o755)
	return m7MockEnv{
		Dir:       mockDir,
		BinPath:   binPath,
		TracePath: tracePath,
	}
}

func readM7Traces(t *testing.T, tracePath string) []m7MockTrace {
	t.Helper()
	f, err := os.Open(tracePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("open trace %s: %v", tracePath, err)
	}
	defer f.Close()

	var traces []m7MockTrace
	sc := bufio.NewScanner(f)
	buf := make([]byte, 0, 64*1024)
	sc.Buffer(buf, 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var entry m7MockTrace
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

func countM7Step(traces []m7MockTrace, stepKey string) int {
	n := 0
	for _, tr := range traces {
		if tr.StepKey == stepKey {
			n++
		}
	}
	return n
}

func findM7Trace(traces []m7MockTrace, stepKey string, attempt int) (m7MockTrace, bool) {
	for _, tr := range traces {
		if tr.StepKey == stepKey && tr.Attempt == attempt {
			return tr, true
		}
	}
	return m7MockTrace{}, false
}

func m7StepKeys(traces []m7MockTrace) []string {
	keys := make([]string, 0, len(traces))
	for _, tr := range traces {
		keys = append(keys, tr.StepKey)
	}
	return keys
}

func m7ReportJSON(t *testing.T, summary, keyPath, keyResp, decision string) string {
	t.Helper()
	report := model.MilestoneReport{
		Summary: summary,
		KeyFiles: []model.KeyFile{
			{
				Path:           keyPath,
				Responsibility: keyResp,
			},
		},
		ContractsAndDecisions: []string{decision},
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal milestone report: %v", err)
	}
	return string(raw)
}

func m7MilestonesJSON(t *testing.T, manifest model.MilestonesManifest) string {
	t.Helper()
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal milestones manifest: %v", err)
	}
	return string(raw)
}

func m7BaseSteps(t *testing.T, manifest model.MilestonesManifest) map[string][]m7MockAttempt {
	t.Helper()
	planMD := validPlanMD
	testsPlanMD := validTestsPlanMD
	if len(manifest.Milestones) == 1 {
		planMD = "# Build Plan\n\n## Overview\n\nSingle-milestone plan.\n\n## m0: Setup and Stubs\n\nSetup repo and stubs.\n\n## m1: Core Parser\n\nBuild parser.\n"
		testsPlanMD = "# Test Plan\n\n## Overview\n\nSingle-milestone test plan.\n\n## m1: Core Parser\n\nParser tests.\n"
	}
	steps := map[string][]m7MockAttempt{
		"spec_loop:audit:1": {{Stdout: auditPassJSON}},
		"architecture":      {{Writes: map[string]string{"architecture.md": validArchMD}}},
		"planning": {{Writes: map[string]string{
			"plan.md":         planMD,
			"tests-plan.md":   testsPlanMD,
			"milestones.json": m7MilestonesJSON(t, manifest),
		}}},
		"rules": {{Stdout: validRulesDocJSON}},
		"milestone_0": {{
			Writes: map[string]string{
				".gitignore":  ".workflow/\n.keel.json\nbuild.out\n",
				"src/stub.go": "package src\n",
			},
			Stdout: m7ReportJSON(
				t,
				"Initialized project layout, build ignores, and compilable stubs.",
				"src/stub.go",
				"Initial package stub",
				"Ignore build.out so build artifacts stay untracked.",
			),
		}},
		"test_milestones:1": {{
			Writes: map[string]string{
				"tests/m1_test.txt": "test m1 assertions\n",
			},
			Stdout: m7ReportJSON(
				t,
				"Added upfront test cases for core parser milestone.",
				"tests/m1_test.txt",
				"Core parser contract tests",
				"Verify parser fails red before implementation.",
			),
		}},
	}
	if len(manifest.Milestones) >= 2 {
		steps["test_milestones:2"] = []m7MockAttempt{{
			Writes: map[string]string{
				"tests/sub/m2_test.txt": "test m2 assertions\n",
			},
			Stdout: m7ReportJSON(
				t,
				"Added upfront test cases for CLI wiring milestone.",
				"tests/sub/m2_test.txt",
				"CLI wiring contract tests",
				"Verify CLI wiring fails red before implementation.",
			),
		}}
	}
	return steps
}

func m7TwoMilestoneManifest(buildCmd, lintCmd, testCmd1, testCmd2, fullTestCmd string) model.MilestonesManifest {
	return model.MilestonesManifest{
		BuildCmd:       buildCmd,
		LintCmd:        lintCmd,
		TestCompileCmd: "test -d tests",
		FullTestCmd:    fullTestCmd,
		Milestones: []model.Milestone{
			{
				ID:            1,
				Tag:           "m1",
				Title:         "Core Parser",
				TestCmd:       testCmd1,
				CommitSummary: "core parser",
			},
			{
				ID:            2,
				Tag:           "m2",
				Title:         "CLI Wiring",
				TestCmd:       testCmd2,
				CommitSummary: "cli wiring",
			},
		},
	}
}

func m7OneMilestoneManifest(buildCmd, lintCmd, testCmd1, fullTestCmd string) model.MilestonesManifest {
	return model.MilestonesManifest{
		BuildCmd:       buildCmd,
		LintCmd:        lintCmd,
		TestCompileCmd: "test -d tests",
		FullTestCmd:    fullTestCmd,
		Milestones: []model.Milestone{
			{
				ID:            1,
				Tag:           "m1",
				Title:         "Core Parser",
				TestCmd:       testCmd1,
				CommitSummary: "core parser",
			},
		},
	}
}

func m7RunGitRaw(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_DIR="+filepath.Join(dir, ".git"),
		"GIT_WORK_TREE="+dir,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out)
}

func m7CountLines(t *testing.T, path string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatalf("read %s: %v", path, err)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return 0
	}
	return len(strings.Split(trimmed, "\n"))
}

func assertM7TestsLocked(t *testing.T, tr m7MockTrace, wantPaths ...string) {
	t.Helper()
	for _, rel := range wantPaths {
		mode, ok := tr.TestsModes[rel]
		if !ok {
			t.Errorf("%s attempt %d missing mode snapshot for %s: %v", tr.StepKey, tr.Attempt, rel, tr.TestsModes)
			continue
		}
		if mode&0o222 != 0 {
			t.Errorf("%s attempt %d: %s mode = %04o, want write bits stripped", tr.StepKey, tr.Attempt, rel, mode)
		}
	}
}

func assertM7TestsUnlockedOnDisk(t *testing.T, dir string, wantPaths ...string) {
	t.Helper()
	for _, rel := range wantPaths {
		info, err := os.Stat(filepath.Join(dir, rel))
		if err != nil {
			t.Fatalf("stat %s: %v", rel, err)
		}
		if info.Mode().Perm()&0o200 == 0 {
			t.Errorf("%s mode = %04o, want owner write bit restored", rel, info.Mode().Perm())
		}
	}
}

func assertM7BuildFlags(t *testing.T, tr m7MockTrace) {
	t.Helper()
	assertNoForbiddenAgyFlags(t, tr.Args)
	for _, flag := range []string{"--disable-slash-commands", "--no-server", "--dangerously-skip-permissions", "--sandbox"} {
		if !slices.Contains(tr.Args, flag) {
			t.Errorf("%s missing %s: %v", tr.StepKey, flag, tr.Args)
		}
	}
	if _, ok := findArgValue(tr.Args, "--print-timeout"); !ok {
		t.Errorf("%s missing --print-timeout: %v", tr.StepKey, tr.Args)
	}
	if _, ok := findArgValue(tr.Args, "--log-file"); !ok {
		t.Errorf("%s missing --log-file: %v", tr.StepKey, tr.Args)
	}
	if mode, _ := findArgValue(tr.Args, "--mode"); mode != "auto" {
		t.Errorf("%s mode = %q, want auto", tr.StepKey, mode)
	}
	if effort, _ := findArgValue(tr.Args, "--effort"); effort != "medium" {
		t.Errorf("%s effort = %q, want medium", tr.StepKey, effort)
	}
	schemaPath, ok := findArgValue(tr.Args, "--json-schema")
	if !ok || !strings.HasSuffix(schemaPath, filepath.Join(".workflow", "schemas", "milestone_report.schema.json")) {
		t.Errorf("%s json-schema = %q, want .workflow/schemas/milestone_report.schema.json", tr.StepKey, schemaPath)
	}
}

func assertM7VerifyFlags(t *testing.T, tr m7MockTrace) {
	t.Helper()
	assertNoForbiddenAgyFlags(t, tr.Args)
	for _, flag := range []string{"--disable-slash-commands", "--no-server"} {
		if !slices.Contains(tr.Args, flag) {
			t.Errorf("%s missing %s: %v", tr.StepKey, flag, tr.Args)
		}
	}
	if _, ok := findArgValue(tr.Args, "--print-timeout"); !ok {
		t.Errorf("%s missing --print-timeout: %v", tr.StepKey, tr.Args)
	}
	if _, ok := findArgValue(tr.Args, "--log-file"); !ok {
		t.Errorf("%s missing --log-file: %v", tr.StepKey, tr.Args)
	}
	if mode, _ := findArgValue(tr.Args, "--mode"); mode != "plan" {
		t.Errorf("%s mode = %q, want plan", tr.StepKey, mode)
	}
	if effort, _ := findArgValue(tr.Args, "--effort"); effort != "high" {
		t.Errorf("%s effort = %q, want high", tr.StepKey, effort)
	}
	schemaPath, ok := findArgValue(tr.Args, "--json-schema")
	if !ok || !strings.HasSuffix(schemaPath, filepath.Join(".workflow", "schemas", "audit_report.schema.json")) {
		t.Errorf("%s json-schema = %q, want .workflow/schemas/audit_report.schema.json", tr.StepKey, schemaPath)
	}
}

func TestImplLevel1FinalizeLevel0DualBaselineAndCumulativeTests(t *testing.T) {
	t.Run("happy_path_m1_and_m2", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		buildLog := filepath.Join(helperDir, "build.log")
		lintLog := filepath.Join(helperDir, "lint.log")
		m1TestLog := filepath.Join(helperDir, "m1test.log")
		m2TestLog := filepath.Join(helperDir, "m2test.log")
		fullTestLog := filepath.Join(helperDir, "fulltest.log")

		buildScript := m6WriteScript(t, helperDir, "build.sh",
			"echo run >> "+m6ShellQuote(buildLog)+"\necho ok > build.out\ntest -f src/stub.go",
		)
		lintScript := m6WriteScript(t, helperDir, "lint.sh",
			"echo run >> "+m6ShellQuote(lintLog),
		)
		m1TestScript := m6WriteScript(t, helperDir, "m1_test.sh",
			"echo run >> "+m6ShellQuote(m1TestLog)+"\ntest -f src/m1.go",
		)
		m2TestScript := m6WriteScript(t, helperDir, "m2_test.sh",
			"echo run >> "+m6ShellQuote(m2TestLog)+"\ntest -f src/m2.go",
		)
		fullTestScript := m6WriteScript(t, helperDir, "full_test.sh",
			"echo run >> "+m6ShellQuote(fullTestLog)+"\ntest -f src/m1.go && test -f src/m2.go",
		)

		manifest := m7TwoMilestoneManifest(
			m6ShellQuote(buildScript),
			m6ShellQuote(lintScript),
			m6ShellQuote(m1TestScript),
			m6ShellQuote(m2TestScript),
			m6ShellQuote(fullTestScript),
		)
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{{
			Writes: map[string]string{"src/m1.go": "package src\n\nfunc Parse() string { return \"ok\" }\n"},
			Stdout: m7ReportJSON(t, "Implemented core parser logic.", "src/m1.go", "Core parser implementation", "Returns deterministic parsed token."),
		}}
		steps["implementation_loop:dev:2"] = []m7MockAttempt{{
			Writes: map[string]string{"src/m2.go": "package src\n\nfunc RunCLI() string { return Parse() }\n"},
			Stdout: m7ReportJSON(t, "Wired CLI entrypoint to parser.", "src/m2.go", "CLI wiring module", "Delegates parsing to m1 package function."),
		}}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "0",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%s", code, stderr)
		}

		traces := readM7Traces(t, mock.TracePath)
		if got := countM7Step(traces, "implementation_loop:verify:1"); got != 0 {
			t.Errorf("verify:1 calls = %d, want 0 at level 0", got)
		}
		if got := countM7Step(traces, "implementation_loop:fix:1"); got != 0 {
			t.Errorf("fix:1 calls = %d, want 0 at level 0", got)
		}
		if got := countM7Step(traces, "implementation_loop:verify:2"); got != 0 {
			t.Errorf("verify:2 calls = %d, want 0 at level 0", got)
		}
		if got := countM7Step(traces, "implementation_loop:fix:2"); got != 0 {
			t.Errorf("fix:2 calls = %d, want 0 at level 0", got)
		}

		dev1, ok := findM7Trace(traces, "implementation_loop:dev:1", 1)
		if !ok {
			t.Fatalf("missing implementation_loop:dev:1 trace")
		}
		assertM7BuildFlags(t, dev1)
		assertM7TestsLocked(t, dev1, "tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt")

		dev2, ok := findM7Trace(traces, "implementation_loop:dev:2", 1)
		if !ok {
			t.Fatalf("missing implementation_loop:dev:2 trace")
		}
		assertM7BuildFlags(t, dev2)
		assertM7TestsLocked(t, dev2, "tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt")

		if got := m7CountLines(t, m1TestLog); got != 3 {
			t.Errorf("m1 test_cmd runs = %d, want 3 (test_m1 + dev_m1 + cumulative dev_m2)", got)
		}
		if got := m7CountLines(t, m2TestLog); got != 2 {
			t.Errorf("m2 test_cmd runs = %d, want 2 (test_m2 + dev_m2)", got)
		}
		if got := m7CountLines(t, buildLog); got != 3 {
			t.Errorf("build_cmd runs = %d, want 3 (m0 + dev_m1 + dev_m2)", got)
		}
		if got := m7CountLines(t, lintLog); got != 4 {
			t.Errorf("lint_cmd runs = %d, want 4 (m0 + dev_m1 + dev_m2 + finalize)", got)
		}
		if got := m7CountLines(t, fullTestLog); got != 1 {
			t.Errorf("full_test_cmd runs = %d, want 1 (finalize)", got)
		}

		wantSubjects := []string{
			"chore(init): add initial spec",
			"docs(arch): add system architecture",
			"docs(plan): add build and test plans",
			"docs(rules): add project llm rules",
			"chore(m0): initialize project setup and stubs",
			"test(m1): add tests for core parser",
			"test(m2): add tests for cli wiring",
			"feat(m1): core parser",
			"feat(m2): cli wiring",
		}
		if got := gitCommitSubjects(t, dir); !slices.Equal(got, wantSubjects) {
			t.Errorf("commit subjects = %v, want %v", got, wantSubjects)
		}

		m1CommitFiles := m6GitShowNameOnly(t, dir, m6CommitSHAForSubject(t, dir, "feat(m1): core parser"))
		if slices.Contains(m1CommitFiles, "build.out") {
			t.Errorf("ignored build.out must not be committed in feat(m1): %v", m1CommitFiles)
		}

		devLogBytes, err := os.ReadFile(filepath.Join(dir, "dev-log.md"))
		if err != nil {
			t.Fatalf("read dev-log.md: %v", err)
		}
		devLog := string(devLogBytes)
		for _, want := range []string{
			"## m0:",
			"## m1: Core Parser",
			"## m2: CLI Wiring",
			"- **Role:** dev",
			"`src/m1.go`: Core parser implementation",
			"`src/m2.go`: CLI wiring module",
		} {
			if !strings.Contains(devLog, want) {
				t.Errorf("dev-log.md missing %q:\n%s", want, devLog)
			}
		}
		if strings.Contains(devLog, "2026-12-24") {
			t.Errorf("dev-log.md must omit wall-clock timestamps:\n%s", devLog)
		}

		m2SHA := m6CommitSHAForSubject(t, dir, "feat(m2): cli wiring")
		state := readWorkflowState(t, dir)
		if state.Status != model.StatusCompleted || state.NextStage != model.StageDone || state.ExitCode != 0 {
			t.Errorf("final state = (status=%q stage=%q exit=%d), want (completed, done, 0)", state.Status, state.NextStage, state.ExitCode)
		}
		if state.TestsLocked {
			t.Errorf("state.TestsLocked = true, want false after finalize")
		}
		if state.PrevMilestoneSHA != m2SHA {
			t.Errorf("state.PrevMilestoneSHA = %q, want %q", state.PrevMilestoneSHA, m2SHA)
		}
		assertM7TestsUnlockedOnDisk(t, dir, "tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt")
	})

	t.Run("m2_breaks_m1_test_fails_gate_and_preserves_dirty_files", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()

		m1TestScript := m6WriteScript(t, helperDir, "m1_test.sh",
			"test -f src/m1.go && ! grep -q BROKEN_M1 src/m1.go",
		)
		m2TestScript := m6WriteScript(t, helperDir, "m2_test.sh",
			"test -f src/m2.go",
		)
		manifest := m7TwoMilestoneManifest(
			"test -f src/stub.go",
			"true",
			m6ShellQuote(m1TestScript),
			m6ShellQuote(m2TestScript),
			"test -f src/m1.go && test -f src/m2.go",
		)
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{{
			Writes: map[string]string{"src/m1.go": "package src\n\nconst M1 = \"ok\"\n"},
			Stdout: m7ReportJSON(t, "Implemented m1 parser.", "src/m1.go", "Parser", "Works."),
		}}
		steps["implementation_loop:dev:2"] = []m7MockAttempt{
			{
				Writes: map[string]string{
					"src/m1.go": "package src\n\nconst M1 = \"BROKEN_M1\"\n",
					"src/m2.go": "package src\n\nconst M2 = \"ok\"\n",
				},
				Stdout: m7ReportJSON(t, "Implemented m2 but broke m1.", "src/m2.go", "CLI", "Oops."),
			},
			{
				RequireExists: []string{"src/m1.go", "src/m2.go"},
				Writes: map[string]string{
					"src/m1.go": "package src\n\nconst M1 = \"ok\"\n",
				},
				Stdout: m7ReportJSON(t, "Fixed m1 regression and kept m2.", "src/m2.go", "CLI", "Regression fixed."),
			},
		}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "0",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%s", code, stderr)
		}

		traces := readM7Traces(t, mock.TracePath)
		if got := countM7Step(traces, "implementation_loop:dev:2"); got != 2 {
			t.Errorf("dev:2 calls = %d, want 2", got)
		}
		attempt2, ok := findM7Trace(traces, "implementation_loop:dev:2", 2)
		if !ok {
			t.Fatalf("missing dev:2 attempt 2")
		}
		if len(attempt2.MissingReq) > 0 {
			t.Errorf("authorized dirty files were not preserved on incremental retry: missing %v", attempt2.MissingReq)
		}
		devLogRaw, err := os.ReadFile(filepath.Join(dir, "dev-log.md"))
		if err != nil {
			t.Fatalf("read dev-log.md: %v", err)
		}
		if got := strings.Count(string(devLogRaw), "## m2: CLI Wiring"); got != 1 {
			t.Errorf("dev-log.md m2 heading count = %d, want 1", got)
		}
	})

	t.Run("m2_breaks_m1_test_exhausted_exits_6_and_unlocks_tests", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()

		m1TestScript := m6WriteScript(t, helperDir, "m1_test.sh",
			"test -f src/m1.go && ! grep -q BROKEN_M1 src/m1.go",
		)
		m2TestScript := m6WriteScript(t, helperDir, "m2_test.sh",
			"test -f src/m2.go",
		)
		manifest := m7TwoMilestoneManifest(
			"test -f src/stub.go",
			"true",
			m6ShellQuote(m1TestScript),
			m6ShellQuote(m2TestScript),
			"true",
		)
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{{
			Writes: map[string]string{"src/m1.go": "package src\n\nconst M1 = \"ok\"\n"},
			Stdout: m7ReportJSON(t, "Implemented m1.", "src/m1.go", "Parser", "Works."),
		}}
		steps["implementation_loop:dev:2"] = []m7MockAttempt{{
			Writes: map[string]string{
				"src/m1.go": "package src\n\nconst M1 = \"BROKEN_M1\"\n",
				"src/m2.go": "package src\n\nconst M2 = \"ok\"\n",
			},
			Stdout: m7ReportJSON(t, "Broke m1.", "src/m2.go", "CLI", "Broken."),
		}}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "0",
			"--max-retries", "0",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 6 {
			t.Fatalf("exit code = %d, want 6; stderr=%s", code, stderr)
		}
		if slices.Contains(gitCommitSubjects(t, dir), "feat(m2): cli wiring") {
			t.Errorf("feat(m2) must not be committed when cumulative m1 test fails")
		}
		devLogRaw, err := os.ReadFile(filepath.Join(dir, "dev-log.md"))
		if err != nil {
			t.Fatalf("read dev-log.md: %v", err)
		}
		if strings.Contains(string(devLogRaw), "## m2:") {
			t.Errorf("dev-log.md must not contain m2 entry when gate fails")
		}
		state := readWorkflowState(t, dir)
		if state.Status != model.StatusFailed || state.ExitCode != 6 || state.TestsLocked {
			t.Errorf("unexpected state: status=%q exit=%d tests_locked=%v", state.Status, state.ExitCode, state.TestsLocked)
		}
		assertM7TestsUnlockedOnDisk(t, dir, "tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt")
	})

	t.Run("post_command_unignored_artifact_rejected_and_retried", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		artifactFlag := filepath.Join(helperDir, "artifact.once")

		buildScript := m6WriteScript(t, helperDir, "build.sh", fmt.Sprintf(
			"if [ -f src/m1.go ] && [ ! -f %s ]; then touch %s; echo stray > stray-m1.out; fi\ntest -f src/stub.go",
			m6ShellQuote(artifactFlag), m6ShellQuote(artifactFlag),
		))
		manifest := m7OneMilestoneManifest(
			m6ShellQuote(buildScript),
			"true",
			"test -f src/m1.go",
			"test -f src/m1.go",
		)
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{
			{
				Writes: map[string]string{"src/m1.go": "package src\n\nconst M1 = \"ok\"\n"},
				Stdout: m7ReportJSON(t, "Attempt 1 with stray build artifact.", "src/m1.go", "Parser", "Works."),
			},
			{
				RequireExists: []string{"src/m1.go"},
				Deletes:       []string{"stray-m1.out"},
				Stdout:        m7ReportJSON(t, "Removed stray build artifact.", "src/m1.go", "Parser", "Clean worktree."),
			},
		}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "0",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%s", code, stderr)
		}
		traces := readM7Traces(t, mock.TracePath)
		if got := countM7Step(traces, "implementation_loop:dev:1"); got != 2 {
			t.Errorf("dev:1 calls = %d, want 2", got)
		}
		attempt2, ok := findM7Trace(traces, "implementation_loop:dev:1", 2)
		if !ok {
			t.Fatalf("missing dev:1 attempt 2")
		}
		if len(attempt2.MissingReq) > 0 {
			t.Errorf("authorized dirty files were not preserved on artifact retry: missing %v", attempt2.MissingReq)
		}
		if fileExists(filepath.Join(dir, "stray-m1.out")) {
			t.Errorf("stray-m1.out must not remain after retry")
		}
		if !slices.Contains(gitCommitSubjects(t, dir), "feat(m1): core parser") {
			t.Errorf("expected feat(m1) commit")
		}
	})

	t.Run("post_command_unignored_artifact_exhausted_exits_6", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()

		buildScript := m6WriteScript(t, helperDir, "build.sh",
			"if [ -f src/m1.go ]; then echo stray > stray-m1.out; fi\ntest -f src/stub.go",
		)
		manifest := m7OneMilestoneManifest(
			m6ShellQuote(buildScript),
			"true",
			"test -f src/m1.go",
			"test -f src/m1.go",
		)
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{{
			Writes: map[string]string{"src/m1.go": "package src\n"},
			Stdout: m7ReportJSON(t, "Left stray artifact.", "src/m1.go", "Parser", "Works."),
		}}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "0",
			"--max-retries", "0",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 6 {
			t.Fatalf("exit code = %d, want 6; stderr=%s", code, stderr)
		}
		if slices.Contains(gitCommitSubjects(t, dir), "feat(m1): core parser") {
			t.Errorf("feat(m1) must not commit when build_cmd leaves unignored artifacts")
		}
		assertM7TestsUnlockedOnDisk(t, dir, "tests", "tests/m1_test.txt")
	})

	t.Run("empty_diff_retries", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		manifest := m7TwoMilestoneManifest(
			"test -f src/stub.go",
			"true",
			"test -f src/m1.go",
			"test -f src/m1.go",
			"test -f src/m1.go && test -f src/m2.go",
		)
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{{
			Writes: map[string]string{"src/m1.go": "package src\n"},
			Stdout: m7ReportJSON(t, "Added m1.", "src/m1.go", "Parser", "Implemented."),
		}}
		steps["implementation_loop:dev:2"] = []m7MockAttempt{
			{Stdout: m7ReportJSON(t, "Did nothing.", "src/m2.go", "CLI", "None.")},
			{
				Writes: map[string]string{"src/m2.go": "package src\n"},
				Stdout: m7ReportJSON(t, "Added m2.", "src/m2.go", "CLI", "Implemented."),
			},
		}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "0",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%s", code, stderr)
		}
		traces := readM7Traces(t, mock.TracePath)
		if got := countM7Step(traces, "implementation_loop:dev:2"); got != 2 {
			t.Errorf("dev:2 calls = %d, want 2", got)
		}
	})

	t.Run("report_long_dash_never_writes_dev_log", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		manifest := m7OneMilestoneManifest("test -f src/stub.go", "true", "test -f src/m1.go", "test -f src/m1.go")
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{{
			Writes: map[string]string{"src/m1.go": "package src\n"},
			Stdout: m7ReportJSON(t, "Bad en \u2013 dash in report.", "src/m1.go", "Parser", "Clean."),
		}}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "0",
			"--max-retries", "0",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 6 {
			t.Fatalf("exit code = %d, want 6; stderr=%s", code, stderr)
		}
		devLogRaw, err := os.ReadFile(filepath.Join(dir, "dev-log.md"))
		if err != nil {
			t.Fatalf("read dev-log.md: %v", err)
		}
		if strings.Contains(string(devLogRaw), "## m1:") {
			t.Errorf("dev-log.md must not append m1 entry when milestone_report contains long dash")
		}
		assertM7TestsUnlockedOnDisk(t, dir, "tests", "tests/m1_test.txt")
	})

	t.Run("staged_file_long_dash_retries", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		manifest := m7OneMilestoneManifest("test -f src/stub.go", "true", "test -f src/m1.go", "test -f src/m1.go")
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{
			{
				Writes: map[string]string{"src/m1.go": "package src\n\nconst note = \"bad \u2014 dash\"\n"},
				Stdout: m7ReportJSON(t, "Wrote dash in source.", "src/m1.go", "Parser", "Needs fix."),
			},
			{
				Writes: map[string]string{"src/m1.go": "package src\n\nconst note = \"clean - dash\"\n"},
				Stdout: m7ReportJSON(t, "Replaced dash with hyphen.", "src/m1.go", "Parser", "Dash clean."),
			},
		}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "0",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%s", code, stderr)
		}
		traces := readM7Traces(t, mock.TracePath)
		if got := countM7Step(traces, "implementation_loop:dev:1"); got != 2 {
			t.Errorf("dev:1 calls = %d, want 2", got)
		}
	})

	t.Run("gitignore_missing_workflow_rejected", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		manifest := m7OneMilestoneManifest("test -f src/stub.go", "true", "test -f src/m1.go", "test -f src/m1.go")
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{
			{
				Writes: map[string]string{
					".gitignore": ".keel.json\nbuild.out\n",
					"src/m1.go":  "package src\n",
				},
				Stdout: m7ReportJSON(t, "Dropped .workflow/ from ignore.", "src/m1.go", "Parser", "Oops."),
			},
			{
				Writes: map[string]string{
					".gitignore": ".workflow/\n.keel.json\nbuild.out\n",
					"src/m1.go":  "package src\n",
				},
				Stdout: m7ReportJSON(t, "Restored .workflow/ in ignore.", "src/m1.go", "Parser", "Clean."),
			},
		}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "0",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%s", code, stderr)
		}
		traces := readM7Traces(t, mock.TracePath)
		if got := countM7Step(traces, "implementation_loop:dev:1"); got != 2 {
			t.Errorf("dev:1 calls = %d, want 2", got)
		}
		giRaw, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
		if err != nil {
			t.Fatalf("read .gitignore: %v", err)
		}
		for _, want := range []string{".workflow/", ".keel.json"} {
			if !strings.Contains(string(giRaw), want) {
				t.Errorf(".gitignore missing %q:\n%s", want, string(giRaw))
			}
		}
	})

	t.Run("post_command_control_file_tampering_caught_and_restored", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		tamperFlag := filepath.Join(helperDir, "tamper.once")

		buildScript := m6WriteScript(t, helperDir, "build.sh", fmt.Sprintf(
			"if [ -f src/m1.go ] && [ ! -f %s ]; then touch %s; echo '{\"post_tampered\":true}' > .workflow/reports/spec-audit-1.json; fi\ntest -f src/stub.go",
			m6ShellQuote(tamperFlag), m6ShellQuote(tamperFlag),
		))
		manifest := m7OneMilestoneManifest(
			m6ShellQuote(buildScript),
			"true",
			"test -f src/m1.go",
			"test -f src/m1.go",
		)
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{
			{
				ReadFiles: []string{".workflow/reports/spec-audit-1.json"},
				Writes:    map[string]string{"src/m1.go": "package src\n"},
				Stdout:    m7ReportJSON(t, "Build command tampers with report.", "src/m1.go", "Parser", "Tamper."),
			},
			{
				ReadFiles: []string{".workflow/reports/spec-audit-1.json"},
				Writes:    map[string]string{"src/m1.go": "package src\n"},
				Stdout:    m7ReportJSON(t, "Clean retry.", "src/m1.go", "Parser", "Clean."),
			},
		}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "0",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%s", code, stderr)
		}
		traces := readM7Traces(t, mock.TracePath)
		a1, ok1 := findM7Trace(traces, "implementation_loop:dev:1", 1)
		a2, ok2 := findM7Trace(traces, "implementation_loop:dev:1", 2)
		if !ok1 || !ok2 {
			t.Fatalf("expected 2 dev:1 attempts, got ok1=%v ok2=%v", ok1, ok2)
		}
		orig := a1.FileContents[".workflow/reports/spec-audit-1.json"]
		if orig == "" {
			t.Fatalf("missing original spec-audit-1.json snapshot")
		}
		if got := a2.FileContents[".workflow/reports/spec-audit-1.json"]; got != orig {
			t.Errorf("spec-audit-1.json not restored on retry:\ngot:  %q\nwant: %q", got, orig)
		}
		assertM7TestsLocked(t, a2, "tests", "tests/m1_test.txt")
		assertFileBytes(t, filepath.Join(dir, ".workflow", "reports", "spec-audit-1.json"), []byte(orig))
	})
}

func TestImplLevel1FinalizeTamperingRecovery(t *testing.T) {
	cases := []struct {
		name           string
		tamper         m7MockAttempt
		readBefore     string
		wantRelocked   []string
		verifyRecovery func(t *testing.T, dir string, a1, a2 m7MockTrace)
	}{
		{
			name: "modifies_tests_file",
			tamper: m7MockAttempt{
				ChmodWritable: []string{"tests", "tests/m1_test.txt"},
				ReadFiles:     []string{"tests/m1_test.txt"},
				Writes: map[string]string{
					"tests/m1_test.txt": "tampered test content\n",
					"src/m2.go":         "package src\n",
				},
				Stdout: "",
			},
			wantRelocked: []string{"tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt"},
			verifyRecovery: func(t *testing.T, dir string, a1, a2 m7MockTrace) {
				assertFileBytes(t, filepath.Join(dir, "tests", "m1_test.txt"), []byte(a1.FileContents["tests/m1_test.txt"]))
			},
		},
		{
			name: "adds_untracked_file_under_tests",
			tamper: m7MockAttempt{
				ChmodWritable: []string{"tests"},
				Writes: map[string]string{
					"tests/sneaky_test.txt": "unauthorized test\n",
					"src/m2.go":             "package src\n",
				},
			},
			wantRelocked: []string{"tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt"},
			verifyRecovery: func(t *testing.T, dir string, a1, a2 m7MockTrace) {
				if fileExists(filepath.Join(dir, "tests", "sneaky_test.txt")) {
					t.Errorf("unauthorized tests/sneaky_test.txt must be deleted on recovery")
				}
			},
		},
		{
			name: "modifies_milestones_json",
			tamper: m7MockAttempt{
				ReadFiles: []string{"milestones.json"},
				Writes: map[string]string{
					"milestones.json": `{"tampered":true}`,
					"src/m2.go":       "package src\n",
				},
			},
			wantRelocked: []string{"tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt"},
			verifyRecovery: func(t *testing.T, dir string, a1, a2 m7MockTrace) {
				assertFileBytes(t, filepath.Join(dir, "milestones.json"), []byte(a1.FileContents["milestones.json"]))
			},
		},
		{
			name: "modifies_dev_log_md",
			tamper: m7MockAttempt{
				ReadFiles: []string{"dev-log.md"},
				Writes: map[string]string{
					"dev-log.md": "# LLM direct edit\n",
					"src/m2.go":  "package src\n",
				},
			},
			wantRelocked: []string{"tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt"},
			verifyRecovery: func(t *testing.T, dir string, a1, a2 m7MockTrace) {
				raw, err := os.ReadFile(filepath.Join(dir, "dev-log.md"))
				if err != nil {
					t.Fatalf("read dev-log.md: %v", err)
				}
				if strings.Contains(string(raw), "LLM direct edit") {
					t.Errorf("dev-log.md retained direct LLM edit:\n%s", string(raw))
				}
				if !strings.HasPrefix(string(raw), a1.FileContents["dev-log.md"]) {
					t.Errorf("dev-log.md lost prior m0/m1 history after recovery:\n%s", string(raw))
				}
			},
		},
		{
			name: "modifies_governance_spec_md",
			tamper: m7MockAttempt{
				ReadFiles: []string{"spec.md"},
				Writes: map[string]string{
					"spec.md":   "# Tampered Spec\n",
					"src/m2.go": "package src\n",
				},
			},
			wantRelocked: []string{"tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt"},
			verifyRecovery: func(t *testing.T, dir string, a1, a2 m7MockTrace) {
				assertFileBytes(t, filepath.Join(dir, "spec.md"), []byte(a1.FileContents["spec.md"]))
			},
		},
		{
			name: "tampers_spec_audit_report",
			tamper: m7MockAttempt{
				ReadFiles: []string{".workflow/reports/spec-audit-1.json"},
				Writes: map[string]string{
					".workflow/reports/spec-audit-1.json": `{"tampered":true}`,
					"src/m2.go":                           "package src\n",
				},
			},
			readBefore:   ".workflow/reports/spec-audit-1.json",
			wantRelocked: []string{"tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt"},
			verifyRecovery: func(t *testing.T, dir string, a1, a2 m7MockTrace) {
				orig := a1.FileContents[".workflow/reports/spec-audit-1.json"]
				if orig == "" {
					t.Fatalf("missing original spec-audit-1.json")
				}
				if got := a2.FileContents[".workflow/reports/spec-audit-1.json"]; got != orig {
					t.Errorf("spec-audit-1.json not restored on retry:\ngot:  %q\nwant: %q", got, orig)
				}
				assertFileBytes(t, filepath.Join(dir, ".workflow", "reports", "spec-audit-1.json"), []byte(orig))
			},
		},
		{
			name: "adds_unauthorized_workflow_report",
			tamper: m7MockAttempt{
				Writes: map[string]string{
					".workflow/reports/evil.json": `{"evil":true}`,
					"src/m2.go":                   "package src\n",
				},
			},
			wantRelocked: []string{"tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt"},
			verifyRecovery: func(t *testing.T, dir string, a1, a2 m7MockTrace) {
				if fileExists(filepath.Join(dir, ".workflow", "reports", "evil.json")) {
					t.Errorf("unauthorized .workflow/reports/evil.json must be deleted on recovery")
				}
			},
		},
		{
			name: "tampers_keel_json_absent_deleted",
			tamper: m7MockAttempt{
				Writes: map[string]string{
					".keel.json": `{"level":1}`,
					"src/m2.go":  "package src\n",
				},
			},
			wantRelocked: []string{"tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt"},
			verifyRecovery: func(t *testing.T, dir string, a1, a2 m7MockTrace) {
				if a2.Exists[".keel.json"] {
					t.Errorf("absent .keel.json created during tamper attempt must be deleted before retry")
				}
				if fileExists(filepath.Join(dir, ".keel.json")) {
					t.Errorf(".keel.json must not exist after recovery")
				}
			},
		},
		{
			name: "evil_branch_and_commit",
			tamper: m7MockAttempt{
				Writes: map[string]string{
					"src/evil.go": "package src\n",
					"src/m2.go":   "package src\n",
				},
				GitCmds: [][]string{
					{"checkout", "-b", "evil"},
					{"add", "--", "src/evil.go"},
					{"-c", "commit.gpgsign=false", "commit", "--no-gpg-sign", "-m", "evil commit"},
				},
			},
			wantRelocked: []string{"tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt"},
			verifyRecovery: func(t *testing.T, dir string, a1, a2 m7MockTrace) {
				if a2.State.GitHeadRef != a1.State.GitHeadRef {
					t.Errorf("retry git_head_ref = %q, want %q", a2.State.GitHeadRef, a1.State.GitHeadRef)
				}
				if a2.State.LastCommitSHA != a1.State.LastCommitSHA {
					t.Errorf("retry last_commit_sha = %q, want %q", a2.State.LastCommitSHA, a1.State.LastCommitSHA)
				}
				ref := runGit(t, dir, "symbolic-ref", "--quiet", "HEAD")
				if ref != a1.State.GitHeadRef {
					t.Errorf("HEAD ref = %q, want %q", ref, a1.State.GitHeadRef)
				}
				if fileExists(filepath.Join(dir, "src", "evil.go")) {
					t.Errorf("src/evil.go must be cleaned after branch/commit recovery")
				}
				if slices.Contains(gitCommitSubjects(t, dir), "evil commit") {
					t.Errorf("evil commit leaked into history: %v", gitCommitSubjects(t, dir))
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateGitEnv(t, true)
			dir := newSeedSpecProject(t)
			manifest := m7TwoMilestoneManifest(
				"test -f src/stub.go",
				"true",
				"test -f src/m1.go",
				"test -f src/m2.go",
				"test -f src/m1.go && test -f src/m2.go",
			)
			steps := m7BaseSteps(t, manifest)
			steps["implementation_loop:dev:1"] = []m7MockAttempt{{
				Writes: map[string]string{"src/m1.go": "package src\n"},
				Stdout: m7ReportJSON(t, "Implemented m1.", "src/m1.go", "Parser", "Done."),
			}}

			tamperAttempt := tc.tamper
			tamperAttempt.Stdout = m7ReportJSON(t, "Attempted unauthorized change.", "src/m2.go", "CLI", "Tamper.")

			retryAttempt := m7MockAttempt{
				CheckExists: []string{".keel.json"},
				Writes:      map[string]string{"src/m2.go": "package src\n"},
				Stdout:      m7ReportJSON(t, "Clean m2 implementation.", "src/m2.go", "CLI", "Clean."),
			}
			if tc.readBefore != "" {
				retryAttempt.ReadFiles = []string{tc.readBefore}
			}
			steps["implementation_loop:dev:2"] = []m7MockAttempt{tamperAttempt, retryAttempt}

			mock := buildM7MockAgy(t, steps)
			code, _, stderr := runKeel(t, "run",
				"--level", "0",
				"--max-retries", "1",
				"--agy-bin", mock.BinPath,
				"--now", testNowRFC3339,
				dir,
			)
			if code != 0 {
				t.Fatalf("exit code = %d, want 0; stderr=%s", code, stderr)
			}

			traces := readM7Traces(t, mock.TracePath)
			if got := countM7Step(traces, "implementation_loop:dev:2"); got != 2 {
				t.Fatalf("dev:2 calls = %d, want 2", got)
			}
			a1, ok1 := findM7Trace(traces, "implementation_loop:dev:2", 1)
			a2, ok2 := findM7Trace(traces, "implementation_loop:dev:2", 2)
			if !ok1 || !ok2 {
				t.Fatalf("missing dev:2 traces ok1=%v ok2=%v", ok1, ok2)
			}
			assertM7TestsLocked(t, a2, tc.wantRelocked...)
			tc.verifyRecovery(t, dir, a1, a2)
			assertM7TestsUnlockedOnDisk(t, dir, tc.wantRelocked...)
		})
	}

	t.Run("tampering_exhausted_exits_6_and_unlocks_tests", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		manifest := m7TwoMilestoneManifest(
			"test -f src/stub.go",
			"true",
			"test -f src/m1.go",
			"test -f src/m2.go",
			"test -f src/m1.go && test -f src/m2.go",
		)
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{{
			Writes: map[string]string{"src/m1.go": "package src\n"},
			Stdout: m7ReportJSON(t, "Implemented m1.", "src/m1.go", "Parser", "Done."),
		}}
		steps["implementation_loop:dev:2"] = []m7MockAttempt{{
			ChmodWritable: []string{"tests", "tests/m1_test.txt"},
			ReadFiles:     []string{"tests/m1_test.txt"},
			Writes: map[string]string{
				"tests/m1_test.txt": "tampered forever\n",
				"src/evil.go":       "package src\n",
			},
			GitCmds: [][]string{
				{"checkout", "-b", "evil"},
				{"add", "--", "src/evil.go"},
				{"-c", "commit.gpgsign=false", "commit", "--no-gpg-sign", "-m", "evil commit"},
			},
			Stdout: m7ReportJSON(t, "Tampered tests and branch.", "src/evil.go", "Evil", "Bad."),
		}}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "0",
			"--max-retries", "0",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 6 {
			t.Fatalf("exit code = %d, want 6; stderr=%s", code, stderr)
		}

		traces := readM7Traces(t, mock.TracePath)
		a1, ok := findM7Trace(traces, "implementation_loop:dev:2", 1)
		if !ok {
			t.Fatalf("missing dev:2 trace")
		}
		assertFileBytes(t, filepath.Join(dir, "tests", "m1_test.txt"), []byte(a1.FileContents["tests/m1_test.txt"]))
		if got := runGit(t, dir, "symbolic-ref", "--quiet", "HEAD"); got != a1.State.GitHeadRef {
			t.Errorf("HEAD ref = %q, want %q", got, a1.State.GitHeadRef)
		}
		if slices.Contains(gitCommitSubjects(t, dir), "evil commit") {
			t.Errorf("evil commit leaked into history: %v", gitCommitSubjects(t, dir))
		}
		state := readWorkflowState(t, dir)
		if state.Status != model.StatusFailed || state.ExitCode != 6 || state.TestsLocked {
			t.Errorf("unexpected state: status=%q exit=%d tests_locked=%v", state.Status, state.ExitCode, state.TestsLocked)
		}
		assertM7TestsUnlockedOnDisk(t, dir, "tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt")
	})
}

func TestImplLevel1FinalizeLevel1VerifyAndFix(t *testing.T) {
	t.Run("verify_m1_blocker_triggers_fix_and_verify_m2_diffs_from_fix_m1", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		const (
			m1Sentinel    = "SENTINEL_M1_DIFF_PAYLOAD_98765"
			m1FixSentinel = "SENTINEL_M1_FIX_PAYLOAD_54321"
			m2Sentinel    = "SENTINEL_M2_DIFF_PAYLOAD_11111"
		)

		manifest := m7TwoMilestoneManifest(
			"test -f src/stub.go",
			"true",
			"test -f src/m1.go",
			"test -f src/m2.go",
			"test -f src/m1.go && test -f src/m2.go",
		)
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{{
			Writes: map[string]string{
				"src/m1.go": "package src\n\nconst M1Tag = \"" + m1Sentinel + "\"\n",
			},
			Stdout: m7ReportJSON(t, "Implemented core parser milestone.", "src/m1.go", "Core parser", "Initial parser logic."),
		}}
		steps["implementation_loop:verify:1"] = []m7MockAttempt{{
			ReadFiles: []string{".workflow/reports/diff-m1.patch"},
			Stdout:    auditOneBlockerJSON,
		}}
		steps["implementation_loop:fix:1"] = []m7MockAttempt{{
			ReadFiles: []string{".workflow/reports/verify-m1.json"},
			Writes: map[string]string{
				"src/m1.go": "package src\n\nconst M1Tag = \"" + m1Sentinel + "\"\nconst M1Fix = \"" + m1FixSentinel + "\"\n",
			},
			Stdout: m7ReportJSON(t, "Resolved timeout finding from verification report.", "src/m1.go", "Core parser", "Applied explicit timeout rule."),
		}}
		steps["implementation_loop:dev:2"] = []m7MockAttempt{{
			ReadFiles: []string{"src/m1.go"},
			Writes: map[string]string{
				"src/m2.go": "package src\n\nconst M2Tag = \"" + m2Sentinel + "\"\n",
			},
			Stdout: m7ReportJSON(t, "Implemented CLI wiring milestone.", "src/m2.go", "CLI wiring", "Wired parser into CLI."),
		}}
		steps["implementation_loop:verify:2"] = []m7MockAttempt{{
			ReadFiles: []string{".workflow/reports/diff-m2.patch"},
			Stdout:    auditPassJSON,
		}}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "1",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%s", code, stderr)
		}

		traces := readM7Traces(t, mock.TracePath)
		wantOrder := []string{
			"spec_loop:audit:1",
			"architecture",
			"planning",
			"rules",
			"milestone_0",
			"test_milestones:1",
			"test_milestones:2",
			"implementation_loop:dev:1",
			"implementation_loop:verify:1",
			"implementation_loop:fix:1",
			"implementation_loop:dev:2",
			"implementation_loop:verify:2",
		}
		if got := m7StepKeys(traces); !slices.Equal(got, wantOrder) {
			t.Errorf("step execution order = %v, want %v", got, wantOrder)
		}

		wantSubjects := []string{
			"chore(init): add initial spec",
			"docs(arch): add system architecture",
			"docs(plan): add build and test plans",
			"docs(rules): add project llm rules",
			"chore(m0): initialize project setup and stubs",
			"test(m1): add tests for core parser",
			"test(m2): add tests for cli wiring",
			"feat(m1): core parser",
			"fix(m1): resolve verification findings",
			"feat(m2): cli wiring",
		}
		if got := gitCommitSubjects(t, dir); !slices.Equal(got, wantSubjects) {
			t.Errorf("commit subjects = %v, want %v", got, wantSubjects)
		}

		testM2SHA := m6CommitSHAForSubject(t, dir, "test(m2): add tests for cli wiring")
		featM1SHA := m6CommitSHAForSubject(t, dir, "feat(m1): core parser")
		fixM1SHA := m6CommitSHAForSubject(t, dir, "fix(m1): resolve verification findings")
		featM2SHA := m6CommitSHAForSubject(t, dir, "feat(m2): cli wiring")

		dev1, _ := findM7Trace(traces, "implementation_loop:dev:1", 1)
		verify1, _ := findM7Trace(traces, "implementation_loop:verify:1", 1)
		fix1, _ := findM7Trace(traces, "implementation_loop:fix:1", 1)
		dev2, _ := findM7Trace(traces, "implementation_loop:dev:2", 1)
		verify2, _ := findM7Trace(traces, "implementation_loop:verify:2", 1)

		assertM7BuildFlags(t, dev1)
		assertM7VerifyFlags(t, verify1)
		assertM7BuildFlags(t, fix1)
		assertM7BuildFlags(t, dev2)
		assertM7VerifyFlags(t, verify2)

		assertM7TestsLocked(t, verify1, "tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt")
		assertM7TestsLocked(t, fix1, "tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt")
		assertM7TestsLocked(t, dev2, "tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt")
		assertM7TestsLocked(t, verify2, "tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt")

		diffM1 := verify1.FileContents[".workflow/reports/diff-m1.patch"]
		wantDiffM1 := m7RunGitRaw(t, dir, "diff", testM2SHA+".."+featM1SHA)
		if diffM1 != wantDiffM1 {
			t.Errorf("diff-m1.patch mismatch:\ngot:\n%s\nwant:\n%s", diffM1, wantDiffM1)
		}
		if !strings.Contains(diffM1, m1Sentinel) {
			t.Errorf("diff-m1.patch missing %q", m1Sentinel)
		}
		prompt1, ok := findArgValue(verify1.Args, "-p")
		if !ok {
			t.Fatalf("verify:1 missing -p argument")
		}
		if strings.Contains(prompt1, m1Sentinel) {
			t.Errorf("verify:1 prompt must not inline diff-m1.patch contents")
		}
		if !strings.Contains(prompt1, "diff-m1.patch") {
			t.Errorf("verify:1 prompt should reference diff-m1.patch: %s", prompt1)
		}

		if !strings.Contains(fix1.FileContents[".workflow/reports/verify-m1.json"], "B1") {
			t.Errorf("verify-m1.json missing blocker B1 when fix:1 started")
		}
		if !strings.Contains(dev2.FileContents["src/m1.go"], m1FixSentinel) {
			t.Errorf("fix(m1) was not committed before dev:2 started")
		}
		if dev2.State.PrevMilestoneSHA != fixM1SHA {
			t.Errorf("dev:2 state.PrevMilestoneSHA = %q, want fix(m1) SHA %q", dev2.State.PrevMilestoneSHA, fixM1SHA)
		}

		diffM2 := verify2.FileContents[".workflow/reports/diff-m2.patch"]
		wantDiffM2 := m7RunGitRaw(t, dir, "diff", fixM1SHA+".."+featM2SHA)
		if diffM2 != wantDiffM2 {
			t.Errorf("diff-m2.patch mismatch (should diff fix(m1)..HEAD):\ngot:\n%s\nwant:\n%s", diffM2, wantDiffM2)
		}
		if !strings.Contains(diffM2, m2Sentinel) {
			t.Errorf("diff-m2.patch missing %q", m2Sentinel)
		}
		if strings.Contains(diffM2, m1Sentinel) || strings.Contains(diffM2, m1FixSentinel) {
			t.Errorf("diff-m2.patch must not include m1 or fix(m1) changes:\n%s", diffM2)
		}
		prompt2, ok := findArgValue(verify2.Args, "-p")
		if !ok {
			t.Fatalf("verify:2 missing -p argument")
		}
		if strings.Contains(prompt2, m2Sentinel) {
			t.Errorf("verify:2 prompt must not inline diff-m2.patch contents")
		}
		if !strings.Contains(prompt2, "diff-m2.patch") {
			t.Errorf("verify:2 prompt should reference diff-m2.patch: %s", prompt2)
		}

		if !fileExists(filepath.Join(dir, ".workflow", "reports", "verify-m1.json")) {
			t.Errorf("missing verify-m1.json")
		}
		if !fileExists(filepath.Join(dir, ".workflow", "reports", "verify-m2.json")) {
			t.Errorf("missing verify-m2.json")
		}

		devLogBytes, err := os.ReadFile(filepath.Join(dir, "dev-log.md"))
		if err != nil {
			t.Fatalf("read dev-log.md: %v", err)
		}
		devLog := string(devLogBytes)
		idxM1 := strings.Index(devLog, "## m1: Core Parser")
		idxFixM1 := strings.Index(devLog, "## m1 (fix): Core Parser")
		idxM2 := strings.Index(devLog, "## m2: CLI Wiring")
		if idxM1 < 0 || idxFixM1 < 0 || idxM2 < 0 {
			t.Fatalf("dev-log.md missing expected headings (m1=%d fix=%d m2=%d):\n%s", idxM1, idxFixM1, idxM2, devLog)
		}
		if !(idxM1 < idxFixM1 && idxFixM1 < idxM2) {
			t.Errorf("dev-log.md headings out of order (m1=%d fix=%d m2=%d):\n%s", idxM1, idxFixM1, idxM2, devLog)
		}
		if !strings.Contains(devLog, "- **Role:** level1-fix") {
			t.Errorf("dev-log.md missing level1-fix role:\n%s", devLog)
		}
		if strings.Contains(devLog, "## m2 (fix):") {
			t.Errorf("dev-log.md must not contain m2 (fix) heading:\n%s", devLog)
		}

		state := readWorkflowState(t, dir)
		if state.Status != model.StatusCompleted || state.NextStage != model.StageDone || state.ExitCode != 0 || state.TestsLocked {
			t.Errorf("unexpected final state: status=%q stage=%q exit=%d tests_locked=%v", state.Status, state.NextStage, state.ExitCode, state.TestsLocked)
		}
		if state.PrevMilestoneSHA != featM2SHA {
			t.Errorf("final state.PrevMilestoneSHA = %q, want %q", state.PrevMilestoneSHA, featM2SHA)
		}
		assertM7TestsUnlockedOnDisk(t, dir, "tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt")
	})

	t.Run("verify_rejects_file_mutation_and_restores_diff_patch", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		manifest := m7OneMilestoneManifest("test -f src/stub.go", "true", "test -f src/m1.go", "test -f src/m1.go")
		steps := m7BaseSteps(t, manifest)
		origM1 := "package src\n\nconst Original = true\n"
		steps["implementation_loop:dev:1"] = []m7MockAttempt{{
			Writes: map[string]string{"src/m1.go": origM1},
			Stdout: m7ReportJSON(t, "Implemented m1.", "src/m1.go", "Parser", "Done."),
		}}
		steps["implementation_loop:verify:1"] = []m7MockAttempt{
			{
				ReadFiles: []string{".workflow/reports/diff-m1.patch"},
				Writes: map[string]string{
					"src/m1.go":                       "package src\n\nconst MutatedInVerify = true\n",
					".workflow/reports/diff-m1.patch": "tampered patch",
				},
				Stdout: auditPassJSON,
			},
			{
				ReadFiles: []string{".workflow/reports/diff-m1.patch"},
				Stdout:    auditPassJSON,
			},
		}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "1",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%s", code, stderr)
		}
		traces := readM7Traces(t, mock.TracePath)
		if got := countM7Step(traces, "implementation_loop:verify:1"); got != 2 {
			t.Fatalf("verify:1 calls = %d, want 2", got)
		}
		v1, _ := findM7Trace(traces, "implementation_loop:verify:1", 1)
		v2, _ := findM7Trace(traces, "implementation_loop:verify:1", 2)
		if v2.FileContents[".workflow/reports/diff-m1.patch"] != v1.FileContents[".workflow/reports/diff-m1.patch"] {
			t.Errorf("diff-m1.patch was not restored after verify tampering:\ngot:  %q\nwant: %q",
				v2.FileContents[".workflow/reports/diff-m1.patch"], v1.FileContents[".workflow/reports/diff-m1.patch"])
		}
		assertFileBytes(t, filepath.Join(dir, "src", "m1.go"), []byte(origM1))
		if slices.Contains(gitCommitSubjects(t, dir), "fix(m1): resolve verification findings") {
			t.Errorf("unexpected fix(m1) commit")
		}
	})

	t.Run("verify_ignores_status_field_when_blockers_empty", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		manifest := m7OneMilestoneManifest("test -f src/stub.go", "true", "test -f src/m1.go", "test -f src/m1.go")
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{{
			Writes: map[string]string{"src/m1.go": "package src\n"},
			Stdout: m7ReportJSON(t, "Implemented m1.", "src/m1.go", "Parser", "Done."),
		}}
		steps["implementation_loop:verify:1"] = []m7MockAttempt{{
			Stdout: `{"status":"fail","blockers":[],"nits":["minor style note"]}`,
		}}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "1",
			"--max-retries", "0",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%s", code, stderr)
		}
		traces := readM7Traces(t, mock.TracePath)
		if got := countM7Step(traces, "implementation_loop:fix:1"); got != 0 {
			t.Errorf("fix:1 calls = %d, want 0 when blockers is empty", got)
		}
		if slices.Contains(gitCommitSubjects(t, dir), "fix(m1): resolve verification findings") {
			t.Errorf("unexpected fix(m1) commit")
		}
	})

	t.Run("fix_rejects_tampering_and_recovers", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		manifest := m7OneMilestoneManifest("test -f src/stub.go", "true", "test -f src/m1.go", "test -f src/m1.go")
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{{
			Writes: map[string]string{"src/m1.go": "package src\n\nconst V = 1\n"},
			Stdout: m7ReportJSON(t, "Implemented m1.", "src/m1.go", "Parser", "Done."),
		}}
		steps["implementation_loop:verify:1"] = []m7MockAttempt{{
			Stdout: auditOneBlockerJSON,
		}}
		steps["implementation_loop:fix:1"] = []m7MockAttempt{
			{
				ReadFiles: []string{"milestones.json"},
				Writes: map[string]string{
					"milestones.json": `{"tampered":true}`,
					"src/m1.go":       "package src\n\nconst V = 2\n",
				},
				Stdout: m7ReportJSON(t, "Tampered milestones during fix.", "src/m1.go", "Parser", "Bad."),
			},
			{
				Writes: map[string]string{"src/m1.go": "package src\n\nconst V = 2\n"},
				Stdout: m7ReportJSON(t, "Clean fix.", "src/m1.go", "Parser", "Clean."),
			},
		}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "1",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%s", code, stderr)
		}
		traces := readM7Traces(t, mock.TracePath)
		f1, ok1 := findM7Trace(traces, "implementation_loop:fix:1", 1)
		f2, ok2 := findM7Trace(traces, "implementation_loop:fix:1", 2)
		if !ok1 || !ok2 {
			t.Fatalf("expected 2 fix:1 attempts, got ok1=%v ok2=%v", ok1, ok2)
		}
		assertM7TestsLocked(t, f2, "tests", "tests/m1_test.txt")
		assertFileBytes(t, filepath.Join(dir, "milestones.json"), []byte(f1.FileContents["milestones.json"]))
		if !slices.Contains(gitCommitSubjects(t, dir), "fix(m1): resolve verification findings") {
			t.Errorf("expected fix(m1) commit")
		}
		devLogRaw, err := os.ReadFile(filepath.Join(dir, "dev-log.md"))
		if err != nil {
			t.Fatalf("read dev-log.md: %v", err)
		}
		if !strings.Contains(string(devLogRaw), "## m1 (fix): Core Parser") {
			t.Errorf("dev-log.md missing m1 (fix) heading:\n%s", string(devLogRaw))
		}
	})

	t.Run("fix_long_dash_in_report_exhausted_exits_6", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		manifest := m7OneMilestoneManifest("test -f src/stub.go", "true", "test -f src/m1.go", "test -f src/m1.go")
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{{
			Writes: map[string]string{"src/m1.go": "package src\n\nconst V = 1\n"},
			Stdout: m7ReportJSON(t, "Implemented m1.", "src/m1.go", "Parser", "Done."),
		}}
		steps["implementation_loop:verify:1"] = []m7MockAttempt{{
			Stdout: auditOneBlockerJSON,
		}}
		steps["implementation_loop:fix:1"] = []m7MockAttempt{{
			Writes: map[string]string{"src/m1.go": "package src\n\nconst V = 2\n"},
			Stdout: m7ReportJSON(t, "Contains em \u2014 dash.", "src/m1.go", "Parser", "Bad."),
		}}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "1",
			"--max-retries", "0",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 6 {
			t.Fatalf("exit code = %d, want 6; stderr=%s", code, stderr)
		}
		if slices.Contains(gitCommitSubjects(t, dir), "fix(m1): resolve verification findings") {
			t.Errorf("fix(m1) must not commit when milestone_report contains long dash")
		}
		devLogRaw, err := os.ReadFile(filepath.Join(dir, "dev-log.md"))
		if err != nil {
			t.Fatalf("read dev-log.md: %v", err)
		}
		if strings.Contains(string(devLogRaw), "## m1 (fix):") {
			t.Errorf("dev-log.md must not append m1 (fix) when report contains long dash")
		}
		assertM7TestsUnlockedOnDisk(t, dir, "tests", "tests/m1_test.txt")
	})
}

func TestImplLevel1FinalizeStage9(t *testing.T) {
	t.Run("full_test_cmd_and_lint_cmd_pass_unlocks_tests", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		fullTestLog := filepath.Join(helperDir, "full.log")
		lintLog := filepath.Join(helperDir, "lint.log")

		fullTestScript := m6WriteScript(t, helperDir, "full.sh",
			"echo run >> "+m6ShellQuote(fullTestLog)+"\ntest -f src/m1.go",
		)
		lintScript := m6WriteScript(t, helperDir, "lint.sh",
			"echo run >> "+m6ShellQuote(lintLog),
		)
		manifest := m7OneMilestoneManifest("test -f src/stub.go", m6ShellQuote(lintScript), "test -f src/m1.go", m6ShellQuote(fullTestScript))
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{{
			Writes: map[string]string{"src/m1.go": "package src\n"},
			Stdout: m7ReportJSON(t, "Implemented m1.", "src/m1.go", "Parser", "Done."),
		}}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "0",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%s", code, stderr)
		}
		if got := m7CountLines(t, fullTestLog); got != 1 {
			t.Errorf("full_test_cmd runs = %d, want 1", got)
		}
		if got := m7CountLines(t, lintLog); got != 3 {
			t.Errorf("lint_cmd runs = %d, want 3 (m0 + dev_m1 + finalize)", got)
		}
		state := readWorkflowState(t, dir)
		wantHash := sha256FileHex(t, filepath.Join(dir, "milestones.json"))
		if state.MilestonesSHA256 != wantHash {
			t.Errorf("state.MilestonesSHA256 = %q, want %q", state.MilestonesSHA256, wantHash)
		}
		if state.Status != model.StatusCompleted || state.NextStage != model.StageDone || state.ExitCode != 0 || state.TestsLocked {
			t.Errorf("unexpected state: status=%q stage=%q exit=%d tests_locked=%v", state.Status, state.NextStage, state.ExitCode, state.TestsLocked)
		}
		assertM7TestsUnlockedOnDisk(t, dir, "tests", "tests/m1_test.txt")
	})

	t.Run("empty_lint_cmd_skipped_in_finalize", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		fullTestLog := filepath.Join(helperDir, "full.log")

		fullTestScript := m6WriteScript(t, helperDir, "full.sh",
			"echo run >> "+m6ShellQuote(fullTestLog)+"\ntest -f src/m1.go",
		)
		manifest := m7OneMilestoneManifest("test -f src/stub.go", "", "test -f src/m1.go", m6ShellQuote(fullTestScript))
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{{
			Writes: map[string]string{"src/m1.go": "package src\n"},
			Stdout: m7ReportJSON(t, "Implemented m1.", "src/m1.go", "Parser", "Done."),
		}}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "0",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%s", code, stderr)
		}
		if got := m7CountLines(t, fullTestLog); got != 1 {
			t.Errorf("full_test_cmd runs = %d, want 1", got)
		}
		assertM7TestsUnlockedOnDisk(t, dir, "tests", "tests/m1_test.txt")
	})

	t.Run("full_test_cmd_failure_exits_6_and_unlocks_tests", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		manifest := m7OneMilestoneManifest("test -f src/stub.go", "true", "test -f src/m1.go", "sh -c 'exit 1'")
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{{
			Writes: map[string]string{"src/m1.go": "package src\n"},
			Stdout: m7ReportJSON(t, "Implemented m1.", "src/m1.go", "Parser", "Done."),
		}}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "0",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 6 {
			t.Fatalf("exit code = %d, want 6; stderr=%s", code, stderr)
		}
		if !slices.Contains(gitCommitSubjects(t, dir), "feat(m1): core parser") {
			t.Errorf("feat(m1) should already be committed before finalize")
		}
		state := readWorkflowState(t, dir)
		if state.Status != model.StatusFailed || state.ExitCode != 6 || state.TestsLocked {
			t.Errorf("unexpected state: status=%q exit=%d tests_locked=%v", state.Status, state.ExitCode, state.TestsLocked)
		}
		if state.NextStage != model.StageFinalize {
			t.Errorf("state.NextStage = %q, want %q", state.NextStage, model.StageFinalize)
		}
		assertM7TestsUnlockedOnDisk(t, dir, "tests", "tests/m1_test.txt")
	})

	t.Run("lint_cmd_failure_in_finalize_exits_6_and_unlocks_tests", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		lintCount := filepath.Join(helperDir, "lint.count")

		lintScript := m6WriteScript(t, helperDir, "lint.sh", fmt.Sprintf(
			"echo x >> %s\nn=$(wc -l < %s | tr -d ' ')\nif [ \"$n\" -ge 3 ]; then exit 1; fi\nexit 0",
			m6ShellQuote(lintCount), m6ShellQuote(lintCount),
		))
		manifest := m7OneMilestoneManifest("test -f src/stub.go", m6ShellQuote(lintScript), "test -f src/m1.go", "test -f src/m1.go")
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{{
			Writes: map[string]string{"src/m1.go": "package src\n"},
			Stdout: m7ReportJSON(t, "Implemented m1.", "src/m1.go", "Parser", "Done."),
		}}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "0",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 6 {
			t.Fatalf("exit code = %d, want 6; stderr=%s", code, stderr)
		}
		if !slices.Contains(gitCommitSubjects(t, dir), "feat(m1): core parser") {
			t.Errorf("feat(m1) should already be committed before finalize lint failure")
		}
		state := readWorkflowState(t, dir)
		if state.Status != model.StatusFailed || state.ExitCode != 6 || state.TestsLocked {
			t.Errorf("unexpected state: status=%q exit=%d tests_locked=%v", state.Status, state.ExitCode, state.TestsLocked)
		}
		if state.NextStage != model.StageFinalize {
			t.Errorf("state.NextStage = %q, want %q", state.NextStage, model.StageFinalize)
		}
		assertM7TestsUnlockedOnDisk(t, dir, "tests", "tests/m1_test.txt")
	})

	t.Run("milestones_sha256_mismatch_before_finalize_exits_2", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		fullTestLog := filepath.Join(helperDir, "full.log")

		fullTestScript := m6WriteScript(t, helperDir, "full.sh",
			"echo run >> "+m6ShellQuote(fullTestLog)+"\nexit 1",
		)
		manifest := m7OneMilestoneManifest("test -f src/stub.go", "true", "test -f src/m1.go", m6ShellQuote(fullTestScript))
		steps := m7BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m7MockAttempt{{
			Writes: map[string]string{"src/m1.go": "package src\n"},
			Stdout: m7ReportJSON(t, "Implemented m1.", "src/m1.go", "Parser", "Done."),
		}}

		mock := buildM7MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--level", "0",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 6 {
			t.Fatalf("initial exit code = %d, want 6; stderr=%s", code, stderr)
		}
		if got := m7CountLines(t, fullTestLog); got != 1 {
			t.Fatalf("initial full_test_cmd runs = %d, want 1", got)
		}

		writeFile(t, filepath.Join(dir, "milestones.json"), `{"tampered":true}`+"\n", 0o644)

		resumeCode, _, resumeStderr := runKeel(t, "run",
			"--resume",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if resumeCode != 2 {
			t.Fatalf("resume exit code = %d, want 2 on milestones_sha256 mismatch; stderr=%s", resumeCode, resumeStderr)
		}
		if got := m7CountLines(t, fullTestLog); got != 1 {
			t.Errorf("full_test_cmd must not run when milestones_sha256 mismatches: runs = %d", got)
		}
	})
}
