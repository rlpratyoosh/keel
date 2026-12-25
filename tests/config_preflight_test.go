package tests

import (
	"bytes"
	"context"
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

const testNowRFC3339 = "2026-12-24T00:00:00Z"

func isolateGitEnv(t *testing.T, withIdentity bool) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if withIdentity {
		t.Setenv("GIT_CONFIG_COUNT", "2")
		t.Setenv("GIT_CONFIG_KEY_0", "user.name")
		t.Setenv("GIT_CONFIG_VALUE_0", "Keel Test")
		t.Setenv("GIT_CONFIG_KEY_1", "user.email")
		t.Setenv("GIT_CONFIG_VALUE_1", "keel-test@example.com")
	} else {
		t.Setenv("GIT_CONFIG_COUNT", "0")
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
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
	return strings.TrimSpace(string(out))
}

func initTempGitRepo(t *testing.T, dir string) {
	t.Helper()
	cmd := exec.Command("git", "init", dir)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v\n%s", err, string(out))
	}
	runGit(t, dir, "config", "user.name", "Keel Test")
	runGit(t, dir, "config", "user.email", "keel-test@example.com")
}

func writeFile(t *testing.T, path, content string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func writeMockAgy(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mock-agy")
	script := "#!/bin/sh\n" + body + "\n"
	writeFile(t, path, script, 0o755)
	return path
}

func runKeel(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	code := cli.Run(ctx, args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func emptyEnv(string) string {
	return ""
}

func mapEnv(values map[string]string) func(string) string {
	return func(key string) string {
		return values[key]
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	raw := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	return raw
}

func readWorkflowState(t *testing.T, projectDir string) model.WorkflowState {
	t.Helper()
	statePath := filepath.Join(projectDir, ".workflow", "state.json")
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read %s: %v", statePath, err)
	}
	var state model.WorkflowState
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&state); err != nil {
		t.Fatalf("decode %s: %v\ncontent:\n%s", statePath, err, string(data))
	}
	return state
}

func TestConfigPreflightDefaults(t *testing.T) {
	dir := t.TempDir()

	cfg, err := cli.LoadConfig([]string{dir}, emptyEnv)
	if err != nil {
		t.Fatalf("LoadConfig returned unexpected error: %v", err)
	}

	if cfg.ProjectDir != dir {
		t.Errorf("ProjectDir = %q, want %q", cfg.ProjectDir, dir)
	}
	if cfg.Level != 0 || cfg.LevelExplicit {
		t.Errorf("Level = %d (explicit=%v), want 0 (explicit=false)", cfg.Level, cfg.LevelExplicit)
	}
	if cfg.SpecIters != 3 || cfg.SpecItersExplicit {
		t.Errorf("SpecIters = %d (explicit=%v), want 3 (explicit=false)", cfg.SpecIters, cfg.SpecItersExplicit)
	}
	if cfg.MaxRetries != 2 {
		t.Errorf("MaxRetries = %d, want 2", cfg.MaxRetries)
	}
	if cfg.StepTimeout != 15*time.Minute {
		t.Errorf("StepTimeout = %v, want 15m", cfg.StepTimeout)
	}
	if cfg.Resume {
		t.Errorf("Resume = true, want false")
	}
	if cfg.AgyBin != "agy" {
		t.Errorf("AgyBin = %q, want %q", cfg.AgyBin, "agy")
	}
	if cfg.EffortAudit != "high" {
		t.Errorf("EffortAudit = %q, want %q", cfg.EffortAudit, "high")
	}
	if cfg.EffortBuild != "medium" {
		t.Errorf("EffortBuild = %q, want %q", cfg.EffortBuild, "medium")
	}
	if cfg.ModelAudit != "" {
		t.Errorf("ModelAudit = %q, want empty", cfg.ModelAudit)
	}
	if cfg.ModelBuild != "" {
		t.Errorf("ModelBuild = %q, want empty", cfg.ModelBuild)
	}
	if !cfg.AgyNoServer {
		t.Errorf("AgyNoServer = false, want true")
	}
	if !cfg.AgySandbox {
		t.Errorf("AgySandbox = false, want true")
	}
	if cfg.AllowDirtySpec {
		t.Errorf("AllowDirtySpec = true, want false")
	}
	if cfg.PromptsDir != "" {
		t.Errorf("PromptsDir = %q, want empty", cfg.PromptsDir)
	}
	if cfg.Now != "" {
		t.Errorf("Now = %q, want empty", cfg.Now)
	}
}

func TestConfigPreflightPrecedence(t *testing.T) {
	t.Run("file_overrides_defaults_without_explicit_flags", func(t *testing.T) {
		dir := t.TempDir()
		fileCfg := `{
			"level": 1,
			"spec_iters": 4,
			"max_retries": 3,
			"step_timeout": "2m",
			"agy_bin": "/opt/file-agy",
			"effort_audit": "xhigh",
			"effort_build": "low",
			"model_audit": "audit-file",
			"model_build": "build-file",
			"agy_no_server": false,
			"agy_sandbox": false,
			"allow_dirty_spec": true,
			"prompts_dir": "/opt/file-prompts",
			"now": "2026-12-24T01:02:03Z"
		}`
		writeFile(t, filepath.Join(dir, ".keel.json"), fileCfg, 0o644)

		cfg, err := cli.LoadConfig([]string{dir}, emptyEnv)
		if err != nil {
			t.Fatalf("LoadConfig failed: %v", err)
		}
		if cfg.Level != 1 || cfg.LevelExplicit {
			t.Errorf("Level = %d (explicit=%v), want 1 (explicit=false)", cfg.Level, cfg.LevelExplicit)
		}
		if cfg.SpecIters != 4 || cfg.SpecItersExplicit {
			t.Errorf("SpecIters = %d (explicit=%v), want 4 (explicit=false)", cfg.SpecIters, cfg.SpecItersExplicit)
		}
		if cfg.MaxRetries != 3 {
			t.Errorf("MaxRetries = %d, want 3", cfg.MaxRetries)
		}
		if cfg.StepTimeout != 2*time.Minute {
			t.Errorf("StepTimeout = %v, want 2m", cfg.StepTimeout)
		}
		if cfg.AgyBin != "/opt/file-agy" {
			t.Errorf("AgyBin = %q, want /opt/file-agy", cfg.AgyBin)
		}
		if cfg.EffortAudit != "xhigh" || cfg.EffortBuild != "low" {
			t.Errorf("Efforts = (%q, %q), want (xhigh, low)", cfg.EffortAudit, cfg.EffortBuild)
		}
		if cfg.ModelAudit != "audit-file" || cfg.ModelBuild != "build-file" {
			t.Errorf("Models = (%q, %q), want (audit-file, build-file)", cfg.ModelAudit, cfg.ModelBuild)
		}
		if cfg.AgyNoServer || cfg.AgySandbox || !cfg.AllowDirtySpec {
			t.Errorf("Bools = (noServer=%v, sandbox=%v, allowDirty=%v), want (false, false, true)",
				cfg.AgyNoServer, cfg.AgySandbox, cfg.AllowDirtySpec)
		}
		if cfg.PromptsDir != "/opt/file-prompts" {
			t.Errorf("PromptsDir = %q, want /opt/file-prompts", cfg.PromptsDir)
		}
		if cfg.Now != "2026-12-24T01:02:03Z" {
			t.Errorf("Now = %q, want 2026-12-24T01:02:03Z", cfg.Now)
		}
	})

	t.Run("env_overrides_file_and_sets_explicit", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, ".keel.json"), `{
			"level": 1,
			"spec_iters": 4,
			"max_retries": 3,
			"step_timeout": "2m",
			"effort_audit": "xhigh",
			"model_audit": "audit-file",
			"agy_no_server": false
		}`, 0o644)

		env := mapEnv(map[string]string{
			"KEEL_LEVEL":            "0",
			"KEEL_SPEC_ITERS":       "2",
			"KEEL_MAX_RETRIES":      "5",
			"KEEL_STEP_TIMEOUT":     "45s",
			"KEEL_EFFORT_AUDIT":     "max",
			"KEEL_MODEL_AUDIT":      "audit-env",
			"KEEL_AGY_NO_SERVER":    "true",
			"KEEL_RESUME":           "true",
			"KEEL_ALLOW_DIRTY_SPEC": "true",
		})

		cfg, err := cli.LoadConfig([]string{dir}, env)
		if err != nil {
			t.Fatalf("LoadConfig failed: %v", err)
		}
		if cfg.Level != 0 || !cfg.LevelExplicit {
			t.Errorf("Level = %d (explicit=%v), want 0 (explicit=true)", cfg.Level, cfg.LevelExplicit)
		}
		if cfg.SpecIters != 2 || !cfg.SpecItersExplicit {
			t.Errorf("SpecIters = %d (explicit=%v), want 2 (explicit=true)", cfg.SpecIters, cfg.SpecItersExplicit)
		}
		if cfg.MaxRetries != 5 {
			t.Errorf("MaxRetries = %d, want 5", cfg.MaxRetries)
		}
		if cfg.StepTimeout != 45*time.Second {
			t.Errorf("StepTimeout = %v, want 45s", cfg.StepTimeout)
		}
		if cfg.EffortAudit != "max" {
			t.Errorf("EffortAudit = %q, want max", cfg.EffortAudit)
		}
		if cfg.ModelAudit != "audit-env" {
			t.Errorf("ModelAudit = %q, want audit-env", cfg.ModelAudit)
		}
		if !cfg.AgyNoServer || !cfg.Resume || !cfg.AllowDirtySpec {
			t.Errorf("Bools = (noServer=%v, resume=%v, allowDirty=%v), want (true, true, true)",
				cfg.AgyNoServer, cfg.Resume, cfg.AllowDirtySpec)
		}
	})

	t.Run("cli_overrides_env_and_file", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, ".keel.json"), `{
			"level": 0,
			"spec_iters": 2,
			"max_retries": 1,
			"step_timeout": "2m",
			"effort_audit": "low",
			"effort_build": "low",
			"agy_sandbox": true
		}`, 0o644)

		env := mapEnv(map[string]string{
			"KEEL_LEVEL":            "0",
			"KEEL_SPEC_ITERS":       "2",
			"KEEL_MAX_RETRIES":      "4",
			"KEEL_STEP_TIMEOUT":     "45s",
			"KEEL_AGY_BIN":          "/opt/env-agy",
			"KEEL_EFFORT_AUDIT":     "medium",
			"KEEL_EFFORT_BUILD":     "high",
			"KEEL_AGY_SANDBOX":      "true",
			"KEEL_ALLOW_DIRTY_SPEC": "false",
		})

		args := []string{
			"--level", "1",
			"--spec-iters", "5",
			"--max-retries", "0",
			"--step-timeout", "90s",
			"--agy-bin", "/opt/cli-agy",
			"--effort-audit", "none",
			"--effort-build", "max",
			"--agy-sandbox=false",
			"--allow-dirty-spec=true",
			"--now", testNowRFC3339,
			dir,
		}

		cfg, err := cli.LoadConfig(args, env)
		if err != nil {
			t.Fatalf("LoadConfig failed: %v", err)
		}
		if cfg.Level != 1 || !cfg.LevelExplicit {
			t.Errorf("Level = %d (explicit=%v), want 1 (explicit=true)", cfg.Level, cfg.LevelExplicit)
		}
		if cfg.SpecIters != 5 || !cfg.SpecItersExplicit {
			t.Errorf("SpecIters = %d (explicit=%v), want 5 (explicit=true)", cfg.SpecIters, cfg.SpecItersExplicit)
		}
		if cfg.MaxRetries != 0 {
			t.Errorf("MaxRetries = %d, want 0", cfg.MaxRetries)
		}
		if cfg.StepTimeout != 90*time.Second {
			t.Errorf("StepTimeout = %v, want 90s", cfg.StepTimeout)
		}
		if cfg.AgyBin != "/opt/cli-agy" {
			t.Errorf("AgyBin = %q, want /opt/cli-agy", cfg.AgyBin)
		}
		if cfg.EffortAudit != "none" || cfg.EffortBuild != "max" {
			t.Errorf("Efforts = (%q, %q), want (none, max)", cfg.EffortAudit, cfg.EffortBuild)
		}
		if cfg.AgySandbox || !cfg.AllowDirtySpec {
			t.Errorf("Bools = (sandbox=%v, allowDirty=%v), want (false, true)", cfg.AgySandbox, cfg.AllowDirtySpec)
		}
		if cfg.Now != testNowRFC3339 {
			t.Errorf("Now = %q, want %q", cfg.Now, testNowRFC3339)
		}
	})
}

func TestConfigPreflightConfigValidation(t *testing.T) {
	invalidFileCases := []struct {
		name string
		json string
	}{
		{"unknown_field", `{"unknown_key": true}`},
		{"resume_true_rejected", `{"resume": true}`},
		{"resume_false_rejected", `{"resume": false}`},
		{"malformed_json", `{"level":`},
		{"level_too_high", `{"level": 2}`},
		{"level_negative", `{"level": -1}`},
		{"spec_iters_zero", `{"spec_iters": 0}`},
		{"spec_iters_six", `{"spec_iters": 6}`},
		{"max_retries_negative", `{"max_retries": -1}`},
		{"max_retries_six", `{"max_retries": 6}`},
		{"step_timeout_zero", `{"step_timeout": "0s"}`},
		{"step_timeout_negative", `{"step_timeout": "-10s"}`},
		{"step_timeout_invalid", `{"step_timeout": "forever"}`},
		{"effort_audit_invalid", `{"effort_audit": "ultra"}`},
		{"effort_build_invalid", `{"effort_build": "turbo"}`},
		{"now_invalid", `{"now": "2026-12-24 00:00:00"}`},
	}

	for _, tc := range invalidFileCases {
		t.Run("file_"+tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, ".keel.json"), tc.json, 0o644)
			if _, err := cli.LoadConfig([]string{dir}, emptyEnv); err == nil {
				t.Fatalf("expected error for .keel.json %s, got nil", tc.json)
			}
		})
	}

	invalidCLICases := []struct {
		name string
		args []string
	}{
		{"missing_project_dir", nil},
		{"unknown_flag", []string{"--bogus"}},
		{"level_two", []string{"--level", "2"}},
		{"level_negative", []string{"--level", "-1"}},
		{"spec_iters_zero", []string{"--spec-iters", "0"}},
		{"spec_iters_six", []string{"--spec-iters", "6"}},
		{"max_retries_negative", []string{"--max-retries", "-1"}},
		{"max_retries_six", []string{"--max-retries", "6"}},
		{"step_timeout_zero", []string{"--step-timeout", "0s"}},
		{"step_timeout_negative", []string{"--step-timeout", "-1s"}},
		{"effort_audit_invalid", []string{"--effort-audit", "invalid"}},
		{"effort_build_invalid", []string{"--effort-build", "invalid"}},
		{"now_invalid", []string{"--now", "not-rfc3339"}},
	}

	for _, tc := range invalidCLICases {
		t.Run("cli_"+tc.name, func(t *testing.T) {
			dir := t.TempDir()
			args := append([]string{}, tc.args...)
			if tc.name != "missing_project_dir" {
				args = append(args, dir)
			}
			if _, err := cli.LoadConfig(args, emptyEnv); err == nil {
				t.Fatalf("expected error for args %v, got nil", args)
			}
		})
	}

	invalidEnvCases := []struct {
		name string
		key  string
		val  string
	}{
		{"level_bad", "KEEL_LEVEL", "2"},
		{"spec_iters_bad", "KEEL_SPEC_ITERS", "0"},
		{"max_retries_bad", "KEEL_MAX_RETRIES", "6"},
		{"step_timeout_bad", "KEEL_STEP_TIMEOUT", "0s"},
		{"effort_audit_bad", "KEEL_EFFORT_AUDIT", "extreme"},
		{"effort_build_bad", "KEEL_EFFORT_BUILD", "extreme"},
		{"bool_bad", "KEEL_AGY_SANDBOX", "maybe"},
	}

	for _, tc := range invalidEnvCases {
		t.Run("env_"+tc.name, func(t *testing.T) {
			dir := t.TempDir()
			env := mapEnv(map[string]string{tc.key: tc.val})
			if _, err := cli.LoadConfig([]string{dir}, env); err == nil {
				t.Fatalf("expected error for %s=%s, got nil", tc.key, tc.val)
			}
		})
	}

	validEfforts := []string{"none", "low", "medium", "high", "xhigh", "max"}
	for _, effort := range validEfforts {
		t.Run("valid_effort_"+effort, func(t *testing.T) {
			dir := t.TempDir()
			cfg, err := cli.LoadConfig([]string{
				"--effort-audit", effort,
				"--effort-build", effort,
				dir,
			}, emptyEnv)
			if err != nil {
				t.Fatalf("LoadConfig rejected valid effort %q: %v", effort, err)
			}
			if cfg.EffortAudit != effort || cfg.EffortBuild != effort {
				t.Errorf("got (%q, %q), want (%q, %q)", cfg.EffortAudit, cfg.EffortBuild, effort, effort)
			}
		})
	}
}

func TestConfigPreflightReadOnlyFailures(t *testing.T) {
	mockAgy := writeMockAgy(t, "exit 0")

	t.Run("missing_project_dir", func(t *testing.T) {
		isolateGitEnv(t, true)
		missing := filepath.Join(t.TempDir(), "does-not-exist")
		code, _, _ := runKeel(t, "run", "--agy-bin", mockAgy, missing)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
	})

	t.Run("project_dir_is_file", func(t *testing.T) {
		isolateGitEnv(t, true)
		filePath := filepath.Join(t.TempDir(), "not-a-dir")
		writeFile(t, filePath, "hello", 0o644)
		code, _, _ := runKeel(t, "run", "--agy-bin", mockAgy, filePath)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
	})

	t.Run("missing_spec_md", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := t.TempDir()
		code, _, _ := runKeel(t, "run", "--agy-bin", mockAgy, dir)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
		assertNoMutations(t, dir)
	})

	t.Run("empty_spec_md", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "spec.md"), "", 0o644)
		code, _, _ := runKeel(t, "run", "--agy-bin", mockAgy, dir)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
		assertNoMutations(t, dir)
	})

	t.Run("spec_md_with_em_dash", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "spec.md"), "# Spec\nBad \u2014 dash\n", 0o644)
		code, _, _ := runKeel(t, "run", "--agy-bin", mockAgy, dir)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
		assertNoMutations(t, dir)
	})

	t.Run("spec_md_with_en_dash", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "spec.md"), "# Spec\nBad \u2013 dash\n", 0o644)
		code, _, _ := runKeel(t, "run", "--agy-bin", mockAgy, dir)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
		assertNoMutations(t, dir)
	})

	t.Run("missing_agy_binary", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "spec.md"), "# Valid Spec\n", 0o644)
		missingAgy := filepath.Join(t.TempDir(), "no-such-agy")
		code, _, _ := runKeel(t, "run", "--agy-bin", missingAgy, dir)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
		assertNoMutations(t, dir)
	})

	t.Run("non_executable_agy_binary", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "spec.md"), "# Valid Spec\n", 0o644)
		nonExec := filepath.Join(t.TempDir(), "agy-noexec")
		writeFile(t, nonExec, "#!/bin/sh\nexit 0\n", 0o644)
		code, _, _ := runKeel(t, "run", "--agy-bin", nonExec, dir)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
		assertNoMutations(t, dir)
	})

	t.Run("invalid_prompts_dir_template", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "spec.md"), "# Valid Spec\n", 0o644)
		promptsDir := t.TempDir()
		writeFile(t, filepath.Join(promptsDir, "spec_audit.tmpl"), "{{ .Broken", 0o644)
		code, _, _ := runKeel(t, "run", "--agy-bin", mockAgy, "--prompts-dir", promptsDir, dir)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
		assertNoMutations(t, dir)
	})

	t.Run("non_git_dir_with_extra_notes_txt", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "spec.md"), "# Valid Spec\n", 0o644)
		notesPath := filepath.Join(dir, "notes.txt")
		writeFile(t, notesPath, "keep me", 0o644)

		code, _, _ := runKeel(t, "run", "--agy-bin", mockAgy, dir)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
		assertNoMutations(t, dir)
		data, err := os.ReadFile(notesPath)
		if err != nil {
			t.Fatalf("notes.txt missing after preflight failure: %v", err)
		}
		if string(data) != "keep me" {
			t.Fatalf("notes.txt content changed: %q", string(data))
		}
	})

	t.Run("existing_git_repo_detached_head", func(t *testing.T) {
		isolateGitEnv(t, false)
		dir := t.TempDir()
		initTempGitRepo(t, dir)
		writeFile(t, filepath.Join(dir, "spec.md"), "# Valid Spec\n", 0o644)
		runGit(t, dir, "add", "--", "spec.md")
		runGit(t, dir, "-c", "commit.gpgsign=false", "commit", "--no-gpg-sign", "-m", "seed: spec")
		sha := runGit(t, dir, "rev-parse", "HEAD")
		runGit(t, dir, "checkout", "--detach", sha)

		code, _, _ := runKeel(t, "run", "--agy-bin", mockAgy, dir)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
		if fileExists(filepath.Join(dir, ".workflow")) {
			t.Fatalf(".workflow created on detached HEAD failure")
		}
		if got := runGit(t, dir, "rev-parse", "HEAD"); got != sha {
			t.Fatalf("HEAD changed from %s to %s", sha, got)
		}
	})

	t.Run("existing_git_repo_dirty_tracked_file", func(t *testing.T) {
		isolateGitEnv(t, false)
		dir := t.TempDir()
		initTempGitRepo(t, dir)
		specPath := filepath.Join(dir, "spec.md")
		writeFile(t, specPath, "# Valid Spec\n", 0o644)
		runGit(t, dir, "add", "--", "spec.md")
		runGit(t, dir, "-c", "commit.gpgsign=false", "commit", "--no-gpg-sign", "-m", "seed: spec")
		writeFile(t, specPath, "# Modified Spec\n", 0o644)

		code, _, _ := runKeel(t, "run", "--agy-bin", mockAgy, dir)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
		if fileExists(filepath.Join(dir, ".workflow")) {
			t.Fatalf(".workflow created on dirty tracked file failure")
		}
	})

	t.Run("existing_git_repo_disallowed_untracked_file", func(t *testing.T) {
		isolateGitEnv(t, false)
		dir := t.TempDir()
		initTempGitRepo(t, dir)
		writeFile(t, filepath.Join(dir, "spec.md"), "# Valid Spec\n", 0o644)
		runGit(t, dir, "add", "--", "spec.md")
		runGit(t, dir, "-c", "commit.gpgsign=false", "commit", "--no-gpg-sign", "-m", "seed: spec")
		writeFile(t, filepath.Join(dir, "notes.txt"), "untracked", 0o644)

		code, _, _ := runKeel(t, "run", "--agy-bin", mockAgy, dir)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
		if fileExists(filepath.Join(dir, ".workflow")) {
			t.Fatalf(".workflow created on untracked file failure")
		}
	})

	t.Run("existing_git_repo_staged_change", func(t *testing.T) {
		isolateGitEnv(t, false)
		dir := t.TempDir()
		initTempGitRepo(t, dir)
		writeFile(t, filepath.Join(dir, "spec.md"), "# Valid Spec\n", 0o644)
		runGit(t, dir, "add", "--", "spec.md")
		runGit(t, dir, "-c", "commit.gpgsign=false", "commit", "--no-gpg-sign", "-m", "seed: spec")
		writeFile(t, filepath.Join(dir, "spec.md"), "# Staged Spec\n", 0o644)
		runGit(t, dir, "add", "--", "spec.md")

		code, _, _ := runKeel(t, "run", "--agy-bin", mockAgy, dir)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
		if fileExists(filepath.Join(dir, ".workflow")) {
			t.Fatalf(".workflow created on staged change failure")
		}
	})

	t.Run("invalid_keel_json_exits_2", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "spec.md"), "# Valid Spec\n", 0o644)
		writeFile(t, filepath.Join(dir, ".keel.json"), `{"unknown_key": 1}`, 0o644)

		code, _, _ := runKeel(t, "run", "--agy-bin", mockAgy, dir)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
		assertNoMutations(t, dir)
	})
}

func TestConfigPreflightGitIdentityIsolation(t *testing.T) {
	mockAgy := writeMockAgy(t, "exit 0")

	t.Run("missing_identity_fails_preflight", func(t *testing.T) {
		isolateGitEnv(t, false)
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "spec.md"), "# Valid Spec\n", 0o644)

		code, _, _ := runKeel(t, "run", "--agy-bin", mockAgy, dir)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
		assertNoMutations(t, dir)
	})

	t.Run("does_not_leak_ancestor_repo_identity", func(t *testing.T) {
		isolateGitEnv(t, false)
		parent := t.TempDir()
		initTempGitRepo(t, parent)
		child := filepath.Join(parent, "child")
		writeFile(t, filepath.Join(child, "spec.md"), "# Valid Spec\n", 0o644)

		code, _, _ := runKeel(t, "run", "--agy-bin", mockAgy, child)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2 (ancestor repo identity must not leak)", code)
		}
		assertNoMutations(t, child)
	})
}

func TestConfigPreflightStage0InitFreshDir(t *testing.T) {
	isolateGitEnv(t, true)
	mockAgy := writeMockAgy(t, `echo "not logged in" >&2; exit 1`)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "spec.md"), "# Keel Sample Spec\n\nInitial content.\n", 0o644)

	runKeel(t, "run", "--agy-bin", mockAgy, "--now", testNowRFC3339, dir)

	if !fileExists(filepath.Join(dir, ".git")) {
		t.Fatalf("expected .git directory to be created in Stage 0 init")
	}

	for _, ignorePath := range []string{
		filepath.Join(dir, ".gitignore"),
		filepath.Join(dir, ".git", "info", "exclude"),
	} {
		lines := readLines(t, ignorePath)
		if !slices.Contains(lines, ".workflow/") {
			t.Errorf("%s missing exact line .workflow/; lines=%v", ignorePath, lines)
		}
		if !slices.Contains(lines, ".keel.json") {
			t.Errorf("%s missing exact line .keel.json; lines=%v", ignorePath, lines)
		}
	}

	for _, sub := range []string{"reports", "logs", "schemas"} {
		p := filepath.Join(dir, ".workflow", sub)
		info, err := os.Stat(p)
		if err != nil || !info.IsDir() {
			t.Errorf("expected directory %s to exist", p)
		}
	}

	subject := runGit(t, dir, "log", "-1", "--pretty=%s")
	if subject != "chore(init): add initial spec" {
		t.Errorf("HEAD commit subject = %q, want %q", subject, "chore(init): add initial spec")
	}

	headSHA := runGit(t, dir, "rev-parse", "HEAD")
	headRef := runGit(t, dir, "symbolic-ref", "--quiet", "HEAD")
	state := readWorkflowState(t, dir)

	if state.SchemaVersion != 1 {
		t.Errorf("SchemaVersion = %d, want 1", state.SchemaVersion)
	}
	if state.Level != 0 {
		t.Errorf("Level = %d, want 0", state.Level)
	}
	if state.SpecIters != 3 {
		t.Errorf("SpecIters = %d, want 3", state.SpecIters)
	}
	if state.NextStage != model.StageSpecLoop {
		t.Errorf("NextStage = %q, want %q", state.NextStage, model.StageSpecLoop)
	}
	if state.NextSpecIter != 1 {
		t.Errorf("NextSpecIter = %d, want 1", state.NextSpecIter)
	}
	if state.NextSubstep != model.SubstepAudit {
		t.Errorf("NextSubstep = %q, want %q", state.NextSubstep, model.SubstepAudit)
	}
	if state.GitHeadRef != headRef {
		t.Errorf("GitHeadRef = %q, want %q", state.GitHeadRef, headRef)
	}
	if state.LastCommitSHA != headSHA {
		t.Errorf("LastCommitSHA = %q, want %q", state.LastCommitSHA, headSHA)
	}
	if state.TestsLocked {
		t.Errorf("TestsLocked = true, want false")
	}
	if state.UpdatedAt != testNowRFC3339 {
		t.Errorf("UpdatedAt = %q, want %q", state.UpdatedAt, testNowRFC3339)
	}
}

func TestConfigPreflightStage0InitSkipsEmptyCommit(t *testing.T) {
	isolateGitEnv(t, false)
	mockAgy := writeMockAgy(t, `echo "not logged in" >&2; exit 1`)
	dir := t.TempDir()
	initTempGitRepo(t, dir)
	writeFile(t, filepath.Join(dir, "spec.md"), "# Seed Spec\n", 0o644)
	writeFile(t, filepath.Join(dir, ".gitignore"), ".workflow/\n.keel.json\n", 0o644)
	runGit(t, dir, "add", "--", "spec.md", ".gitignore")
	runGit(t, dir, "-c", "commit.gpgsign=false", "commit", "--no-gpg-sign", "-m", "seed: already committed")
	seedSHA := runGit(t, dir, "rev-parse", "HEAD")

	runKeel(t, "run", "--agy-bin", mockAgy, "--now", testNowRFC3339, dir)

	if got := runGit(t, dir, "rev-list", "--count", "HEAD"); got != "1" {
		t.Errorf("commit count = %s, want 1 (empty init commit should be skipped)", got)
	}
	if got := runGit(t, dir, "rev-parse", "HEAD"); got != seedSHA {
		t.Errorf("HEAD = %s, want seed %s", got, seedSHA)
	}

	excludeLines := readLines(t, filepath.Join(dir, ".git", "info", "exclude"))
	if !slices.Contains(excludeLines, ".workflow/") {
		t.Errorf(".git/info/exclude missing exact line .workflow/")
	}
	if !slices.Contains(excludeLines, ".keel.json") {
		t.Errorf(".git/info/exclude missing exact line .keel.json")
	}

	state := readWorkflowState(t, dir)
	if state.LastCommitSHA != seedSHA {
		t.Errorf("state.LastCommitSHA = %q, want %q", state.LastCommitSHA, seedSHA)
	}
	if state.NextStage != model.StageSpecLoop || state.NextSpecIter != 1 || state.NextSubstep != model.SubstepAudit {
		t.Errorf("unexpected cursor: stage=%q iter=%d substep=%q", state.NextStage, state.NextSpecIter, state.NextSubstep)
	}
	if state.UpdatedAt != testNowRFC3339 {
		t.Errorf("UpdatedAt = %q, want %q", state.UpdatedAt, testNowRFC3339)
	}
}

func TestConfigPreflightStage0InitCommitsDirtyIgnore(t *testing.T) {
	isolateGitEnv(t, false)
	mockAgy := writeMockAgy(t, `echo "not logged in" >&2; exit 1`)
	dir := t.TempDir()
	initTempGitRepo(t, dir)
	writeFile(t, filepath.Join(dir, "spec.md"), "# Seed Spec\n", 0o644)
	runGit(t, dir, "add", "--", "spec.md")
	runGit(t, dir, "-c", "commit.gpgsign=false", "commit", "--no-gpg-sign", "-m", "seed: spec only")

	runKeel(t, "run", "--agy-bin", mockAgy, "--now", testNowRFC3339, dir)

	if got := runGit(t, dir, "rev-list", "--count", "HEAD"); got != "2" {
		t.Errorf("commit count = %s, want 2", got)
	}
	if subject := runGit(t, dir, "log", "-1", "--pretty=%s"); subject != "chore(init): add initial spec" {
		t.Errorf("HEAD subject = %q, want %q", subject, "chore(init): add initial spec")
	}
	lines := readLines(t, filepath.Join(dir, ".gitignore"))
	if !slices.Contains(lines, ".workflow/") || !slices.Contains(lines, ".keel.json") {
		t.Errorf(".gitignore missing required entries: %v", lines)
	}
}

func TestConfigPreflightStage0ExistingStateRejected(t *testing.T) {
	isolateGitEnv(t, true)
	mockAgy := writeMockAgy(t, "exit 0")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "spec.md"), "# Spec\n", 0o644)
	writeFile(t, filepath.Join(dir, ".workflow", "state.json"), `{"schema_version":1}`, 0o644)

	code, _, _ := runKeel(t, "run", "--agy-bin", mockAgy, dir)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2 when state.json already exists on fresh run", code)
	}
}

func TestConfigPreflightSubcommands(t *testing.T) {
	t.Run("missing_or_unknown_subcommand", func(t *testing.T) {
		if code, _, _ := runKeel(t); code != 2 {
			t.Errorf("no args exit code = %d, want 2", code)
		}
		if code, _, _ := runKeel(t, "bogus"); code != 2 {
			t.Errorf("unknown subcommand exit code = %d, want 2", code)
		}
	})

	t.Run("status_errors", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing")
		if code, _, _ := runKeel(t, "status", missing); code != 2 {
			t.Errorf("status missing dir exit code = %d, want 2", code)
		}

		noState := t.TempDir()
		if code, _, _ := runKeel(t, "status", noState); code != 2 {
			t.Errorf("status without state.json exit code = %d, want 2", code)
		}

		badState := t.TempDir()
		writeFile(t, filepath.Join(badState, ".workflow", "state.json"), "{invalid json", 0o644)
		if code, _, _ := runKeel(t, "status", badState); code != 1 {
			t.Errorf("status malformed state.json exit code = %d, want 1", code)
		}
	})

	t.Run("status_human_and_json", func(t *testing.T) {
		dir := t.TempDir()
		state := model.WorkflowState{
			SchemaVersion: 1,
			Status:        model.StatusRunning,
			ExitCode:      0,
			Level:         1,
			SpecIters:     3,
			NextStage:     model.StageSpecLoop,
			NextSpecIter:  1,
			NextSubstep:   model.SubstepAudit,
			LastCommitSHA: "abc123",
			TestsLocked:   false,
			UpdatedAt:     testNowRFC3339,
			LastError:     "",
		}
		raw, err := json.Marshal(state)
		if err != nil {
			t.Fatalf("marshal state: %v", err)
		}
		writeFile(t, filepath.Join(dir, ".workflow", "state.json"), string(raw), 0o644)

		code, out, stderr := runKeel(t, "status", dir)
		if code != 0 {
			t.Fatalf("status exit code = %d, want 0 (stderr=%s)", code, stderr)
		}
		for _, want := range []string{"status:", "level:", "next_stage:", "last_commit_sha:"} {
			if !strings.Contains(out, want) {
				t.Errorf("human status missing %q in output:\n%s", want, out)
			}
		}

		code, jsonOut, stderr := runKeel(t, "status", "--json", dir)
		if code != 0 {
			t.Fatalf("status --json exit code = %d, want 0 (stderr=%s)", code, stderr)
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(jsonOut), &parsed); err != nil {
			t.Fatalf("status --json invalid JSON: %v\noutput:\n%s", err, jsonOut)
		}
		requiredKeys := []string{
			"status", "exit_code", "level", "next_stage", "next_spec_iter",
			"next_milestone", "next_substep", "last_commit_sha",
			"tests_locked_state", "tests_locked_fs", "updated_at", "last_error",
		}
		for _, key := range requiredKeys {
			if _, ok := parsed[key]; !ok {
				t.Errorf("status --json missing key %q in %s", key, jsonOut)
			}
		}
		if parsed["next_stage"] != string(model.StageSpecLoop) {
			t.Errorf("next_stage = %v, want %s", parsed["next_stage"], model.StageSpecLoop)
		}
		if parsed["last_commit_sha"] != "abc123" {
			t.Errorf("last_commit_sha = %v, want abc123", parsed["last_commit_sha"])
		}
	})

	t.Run("unlock_contracts", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing")
		if code, _, _ := runKeel(t, "unlock", missing); code != 2 {
			t.Errorf("unlock missing dir exit code = %d, want 2", code)
		}

		filePath := filepath.Join(t.TempDir(), "file")
		writeFile(t, filePath, "x", 0o644)
		if code, _, _ := runKeel(t, "unlock", filePath); code != 2 {
			t.Errorf("unlock file exit code = %d, want 2", code)
		}

		noTests := t.TempDir()
		if code, out, stderr := runKeel(t, "unlock", noTests); code != 0 {
			t.Errorf("unlock without tests/ exit code = %d, want 0 (stderr=%s)", code, stderr)
		} else if strings.TrimSpace(out+stderr) == "" {
			t.Errorf("unlock without tests/ expected notice message")
		}

		dir := t.TempDir()
		nestedDir := filepath.Join(dir, "tests", "sub")
		nestedFile := filepath.Join(nestedDir, "sample_test.go")
		writeFile(t, nestedFile, "package sub\n", 0o644)
		t.Cleanup(func() {
			_ = os.Chmod(filepath.Join(dir, "tests"), 0o755)
			_ = os.Chmod(nestedDir, 0o755)
			_ = os.Chmod(nestedFile, 0o644)
		})
		if err := os.Chmod(nestedFile, 0o444); err != nil {
			t.Fatalf("chmod file: %v", err)
		}
		if err := os.Chmod(nestedDir, 0o555); err != nil {
			t.Fatalf("chmod nestedDir: %v", err)
		}
		if err := os.Chmod(filepath.Join(dir, "tests"), 0o555); err != nil {
			t.Fatalf("chmod tests: %v", err)
		}

		if code, _, stderr := runKeel(t, "unlock", dir); code != 0 {
			t.Fatalf("unlock exit code = %d, want 0 (stderr=%s)", code, stderr)
		}
		if err := os.Remove(nestedFile); err != nil {
			t.Fatalf("expected unlocked nested file to be removable, got: %v", err)
		}
		if code, _, stderr := runKeel(t, "unlock", dir); code != 0 {
			t.Fatalf("second idempotent unlock exit code = %d, want 0 (stderr=%s)", code, stderr)
		}
	})
}

func assertNoMutations(t *testing.T, dir string) {
	t.Helper()
	if fileExists(filepath.Join(dir, ".git")) {
		t.Errorf("preflight must not create .git in %s", dir)
	}
	if fileExists(filepath.Join(dir, ".workflow")) {
		t.Errorf("preflight must not create .workflow in %s", dir)
	}
}
