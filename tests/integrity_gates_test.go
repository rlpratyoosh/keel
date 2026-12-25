package tests

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/rlpratyoosh/keel/internal/integrity"
	"github.com/rlpratyoosh/keel/internal/logs"
	"github.com/rlpratyoosh/keel/internal/model"
)

const canonicalRulesHeader = `# Project LLM Rules

## Mandatory Base Rules
1. The developer LLM must never create, modify, rename, or delete any file inside ` + "`tests/`" + ` or any governance document (` + "`spec.md`" + `, ` + "`architecture.md`" + `, ` + "`plan.md`" + `, ` + "`tests-plan.md`" + `, ` + "`milestones.json`" + `, ` + "`RULES.md`" + `).
2. Write the least amount of comments possible; every variable, function, constant, and type name must be self-explanatory.
3. Never use long dashes (em-dash U+2014 or en-dash U+2013) anywhere in code, documentation, comments, or reports. Use standard ASCII hyphens (` + "`-`" + `) only.
4. Neither LLM may directly edit ` + "`dev-log.md`" + ` or ` + "`tests-log.md`" + `; milestone explanations must be returned only via the structured JSON response so ` + "`keel`" + ` can append them safely.
5. Never run ` + "`git commit`" + `, ` + "`git checkout`" + `, ` + "`git reset`" + `, ` + "`git branch`" + `, or modify ` + "`.workflow/`" + ` or ` + "`.keel.json`" + `.`

func setupSnapshotFixture(t *testing.T, withKeelJSON bool) string {
	t.Helper()
	projectDir := t.TempDir()

	writeFile(t, filepath.Join(projectDir, ".git", "info", "exclude"), ".workflow/\n.keel.json\n", 0o644)
	writeFile(t, filepath.Join(projectDir, ".workflow", "state.json"), `{"schema_version":1,"status":"running","next_stage":"implementation_loop"}`+"\n", 0o644)
	writeFile(t, filepath.Join(projectDir, ".workflow", "schemas", "audit_report.schema.json"), `{"type":"object","additionalProperties":false}`+"\n", 0o644)
	writeFile(t, filepath.Join(projectDir, ".workflow", "schemas", "milestones.schema.json"), `{"type":"object","title":"milestones"}`+"\n", 0o644)
	writeFile(t, filepath.Join(projectDir, ".workflow", "reports", "spec-audit-1.json"), `{"status":"pass","blockers":[],"nits":[]}`+"\n", 0o644)
	writeFile(t, filepath.Join(projectDir, ".workflow", "reports", "verify-m1.json"), `{"status":"fail","blockers":[{"id":"B1"}],"nits":[]}`+"\n", 0o644)
	writeFile(t, filepath.Join(projectDir, ".workflow", "logs", "initial.log"), "initial log line\n", 0o644)

	if withKeelJSON {
		writeFile(t, filepath.Join(projectDir, ".keel.json"), `{"level":1,"spec_iters":3}`+"\n", 0o644)
	}

	return projectDir
}

func assertFileBytes(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("file %s content = %q, want %q", path, string(got), string(want))
	}
}

func TestIntegrityGatesControlSnapshotCleanAndIgnoredLogs(t *testing.T) {
	projectDir := setupSnapshotFixture(t, true)

	snap, err := integrity.TakeControlSnapshot(projectDir, "")
	if err != nil {
		t.Fatalf("TakeControlSnapshot failed: %v", err)
	}

	if err := integrity.VerifyControlSnapshot(projectDir, snap); err != nil {
		t.Fatalf("VerifyControlSnapshot failed on clean state: %v", err)
	}

	newLog := filepath.Join(projectDir, ".workflow", "logs", "step-m1.log")
	writeFile(t, newLog, "new stdout from agy\n", 0o644)
	writeFile(t, filepath.Join(projectDir, ".workflow", "logs", "initial.log"), "appended log line\n", 0o644)

	if err := integrity.VerifyControlSnapshot(projectDir, snap); err != nil {
		t.Fatalf("VerifyControlSnapshot should ignore .workflow/logs changes, got: %v", err)
	}

	if err := integrity.RestoreControlSnapshot(projectDir, snap); err != nil {
		t.Fatalf("RestoreControlSnapshot failed: %v", err)
	}

	assertFileBytes(t, newLog, []byte("new stdout from agy\n"))
}

func TestIntegrityGatesControlSnapshotTamperAndRestore(t *testing.T) {
	cases := []struct {
		name      string
		mutate    func(t *testing.T, projectDir string)
		checkPost func(t *testing.T, projectDir string)
	}{
		{
			name: "modify_report_json",
			mutate: func(t *testing.T, projectDir string) {
				writeFile(t, filepath.Join(projectDir, ".workflow", "reports", "spec-audit-1.json"), `{"tampered":true}`, 0o644)
			},
			checkPost: func(t *testing.T, projectDir string) {
				assertFileBytes(t, filepath.Join(projectDir, ".workflow", "reports", "spec-audit-1.json"), []byte(`{"status":"pass","blockers":[],"nits":[]}`+"\n"))
			},
		},
		{
			name: "delete_report_json",
			mutate: func(t *testing.T, projectDir string) {
				if err := os.Remove(filepath.Join(projectDir, ".workflow", "reports", "verify-m1.json")); err != nil {
					t.Fatalf("remove report: %v", err)
				}
			},
			checkPost: func(t *testing.T, projectDir string) {
				assertFileBytes(t, filepath.Join(projectDir, ".workflow", "reports", "verify-m1.json"), []byte(`{"status":"fail","blockers":[{"id":"B1"}],"nits":[]}`+"\n"))
			},
		},
		{
			name: "modify_schema_file",
			mutate: func(t *testing.T, projectDir string) {
				writeFile(t, filepath.Join(projectDir, ".workflow", "schemas", "audit_report.schema.json"), `{"type":"object"}`, 0o644)
			},
			checkPost: func(t *testing.T, projectDir string) {
				assertFileBytes(t, filepath.Join(projectDir, ".workflow", "schemas", "audit_report.schema.json"), []byte(`{"type":"object","additionalProperties":false}`+"\n"))
			},
		},
		{
			name: "delete_schema_file",
			mutate: func(t *testing.T, projectDir string) {
				if err := os.Remove(filepath.Join(projectDir, ".workflow", "schemas", "milestones.schema.json")); err != nil {
					t.Fatalf("remove schema: %v", err)
				}
			},
			checkPost: func(t *testing.T, projectDir string) {
				assertFileBytes(t, filepath.Join(projectDir, ".workflow", "schemas", "milestones.schema.json"), []byte(`{"type":"object","title":"milestones"}`+"\n"))
			},
		},
		{
			name: "modify_state_json",
			mutate: func(t *testing.T, projectDir string) {
				writeFile(t, filepath.Join(projectDir, ".workflow", "state.json"), `{"status":"completed"}`, 0o644)
			},
			checkPost: func(t *testing.T, projectDir string) {
				assertFileBytes(t, filepath.Join(projectDir, ".workflow", "state.json"), []byte(`{"schema_version":1,"status":"running","next_stage":"implementation_loop"}`+"\n"))
			},
		},
		{
			name: "delete_state_json",
			mutate: func(t *testing.T, projectDir string) {
				if err := os.Remove(filepath.Join(projectDir, ".workflow", "state.json")); err != nil {
					t.Fatalf("remove state: %v", err)
				}
			},
			checkPost: func(t *testing.T, projectDir string) {
				assertFileBytes(t, filepath.Join(projectDir, ".workflow", "state.json"), []byte(`{"schema_version":1,"status":"running","next_stage":"implementation_loop"}`+"\n"))
			},
		},
		{
			name: "modify_keel_json",
			mutate: func(t *testing.T, projectDir string) {
				writeFile(t, filepath.Join(projectDir, ".keel.json"), `{"level":0}`, 0o644)
			},
			checkPost: func(t *testing.T, projectDir string) {
				assertFileBytes(t, filepath.Join(projectDir, ".keel.json"), []byte(`{"level":1,"spec_iters":3}`+"\n"))
			},
		},
		{
			name: "delete_keel_json",
			mutate: func(t *testing.T, projectDir string) {
				if err := os.Remove(filepath.Join(projectDir, ".keel.json")); err != nil {
					t.Fatalf("remove .keel.json: %v", err)
				}
			},
			checkPost: func(t *testing.T, projectDir string) {
				assertFileBytes(t, filepath.Join(projectDir, ".keel.json"), []byte(`{"level":1,"spec_iters":3}`+"\n"))
			},
		},
		{
			name: "modify_git_exclude",
			mutate: func(t *testing.T, projectDir string) {
				writeFile(t, filepath.Join(projectDir, ".git", "info", "exclude"), "", 0o644)
			},
			checkPost: func(t *testing.T, projectDir string) {
				assertFileBytes(t, filepath.Join(projectDir, ".git", "info", "exclude"), []byte(".workflow/\n.keel.json\n"))
			},
		},
		{
			name: "delete_git_exclude",
			mutate: func(t *testing.T, projectDir string) {
				if err := os.Remove(filepath.Join(projectDir, ".git", "info", "exclude")); err != nil {
					t.Fatalf("remove exclude: %v", err)
				}
			},
			checkPost: func(t *testing.T, projectDir string) {
				assertFileBytes(t, filepath.Join(projectDir, ".git", "info", "exclude"), []byte(".workflow/\n.keel.json\n"))
			},
		},
		{
			name: "add_unauthorized_report_json",
			mutate: func(t *testing.T, projectDir string) {
				writeFile(t, filepath.Join(projectDir, ".workflow", "reports", "evil.json"), `{"status":"pass"}`, 0o644)
			},
			checkPost: func(t *testing.T, projectDir string) {
				if fileExists(filepath.Join(projectDir, ".workflow", "reports", "evil.json")) {
					t.Errorf("unauthorized report evil.json was not deleted")
				}
			},
		},
		{
			name: "add_unauthorized_report_non_json",
			mutate: func(t *testing.T, projectDir string) {
				writeFile(t, filepath.Join(projectDir, ".workflow", "reports", "evil.txt"), "injected", 0o644)
			},
			checkPost: func(t *testing.T, projectDir string) {
				if fileExists(filepath.Join(projectDir, ".workflow", "reports", "evil.txt")) {
					t.Errorf("unauthorized file evil.txt was not deleted")
				}
			},
		},
		{
			name: "add_unauthorized_schema_file",
			mutate: func(t *testing.T, projectDir string) {
				writeFile(t, filepath.Join(projectDir, ".workflow", "schemas", "evil.schema.json"), `{}`, 0o644)
			},
			checkPost: func(t *testing.T, projectDir string) {
				if fileExists(filepath.Join(projectDir, ".workflow", "schemas", "evil.schema.json")) {
					t.Errorf("unauthorized schema evil.schema.json was not deleted")
				}
			},
		},
		{
			name: "combined_tampering",
			mutate: func(t *testing.T, projectDir string) {
				writeFile(t, filepath.Join(projectDir, ".workflow", "reports", "spec-audit-1.json"), `{}`, 0o644)
				writeFile(t, filepath.Join(projectDir, ".workflow", "reports", "extra.json"), `{}`, 0o644)
				writeFile(t, filepath.Join(projectDir, ".workflow", "schemas", "extra.json"), `{}`, 0o644)
				if err := os.Remove(filepath.Join(projectDir, ".keel.json")); err != nil {
					t.Fatalf("remove .keel.json: %v", err)
				}
				writeFile(t, filepath.Join(projectDir, ".git", "info", "exclude"), "corrupted\n", 0o644)
			},
			checkPost: func(t *testing.T, projectDir string) {
				assertFileBytes(t, filepath.Join(projectDir, ".workflow", "reports", "spec-audit-1.json"), []byte(`{"status":"pass","blockers":[],"nits":[]}`+"\n"))
				assertFileBytes(t, filepath.Join(projectDir, ".keel.json"), []byte(`{"level":1,"spec_iters":3}`+"\n"))
				assertFileBytes(t, filepath.Join(projectDir, ".git", "info", "exclude"), []byte(".workflow/\n.keel.json\n"))
				if fileExists(filepath.Join(projectDir, ".workflow", "reports", "extra.json")) {
					t.Errorf("extra.json in reports was not deleted")
				}
				if fileExists(filepath.Join(projectDir, ".workflow", "schemas", "extra.json")) {
					t.Errorf("extra.json in schemas was not deleted")
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			projectDir := setupSnapshotFixture(t, true)
			snap, err := integrity.TakeControlSnapshot(projectDir, "")
			if err != nil {
				t.Fatalf("TakeControlSnapshot failed: %v", err)
			}

			tc.mutate(t, projectDir)

			if err := integrity.VerifyControlSnapshot(projectDir, snap); err == nil {
				t.Fatalf("expected VerifyControlSnapshot to detect %s, got nil", tc.name)
			}

			if err := integrity.RestoreControlSnapshot(projectDir, snap); err != nil {
				t.Fatalf("RestoreControlSnapshot failed: %v", err)
			}

			tc.checkPost(t, projectDir)

			if err := integrity.VerifyControlSnapshot(projectDir, snap); err != nil {
				t.Fatalf("VerifyControlSnapshot failed after restore: %v", err)
			}
		})
	}
}

func TestIntegrityGatesControlSnapshotAbsentKeelJSON(t *testing.T) {
	projectDir := setupSnapshotFixture(t, false)
	keelPath := filepath.Join(projectDir, ".keel.json")

	snap, err := integrity.TakeControlSnapshot(projectDir, "")
	if err != nil {
		t.Fatalf("TakeControlSnapshot failed: %v", err)
	}

	if err := integrity.VerifyControlSnapshot(projectDir, snap); err != nil {
		t.Fatalf("VerifyControlSnapshot failed when .keel.json absent: %v", err)
	}

	writeFile(t, keelPath, `{"level":0,"agy_bin":"/evil"}`, 0o644)

	if err := integrity.VerifyControlSnapshot(projectDir, snap); err == nil {
		t.Fatalf("expected VerifyControlSnapshot to detect injected .keel.json, got nil")
	}

	if err := integrity.RestoreControlSnapshot(projectDir, snap); err != nil {
		t.Fatalf("RestoreControlSnapshot failed: %v", err)
	}

	if fileExists(keelPath) {
		t.Fatalf(".keel.json should have been deleted by RestoreControlSnapshot")
	}

	if err := integrity.VerifyControlSnapshot(projectDir, snap); err != nil {
		t.Fatalf("VerifyControlSnapshot failed after deleting injected .keel.json: %v", err)
	}
}

func TestIntegrityGatesControlSnapshotDiffPatchSHA256(t *testing.T) {
	originalPatch := "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-old\n+new\n"

	t.Run("detects_modification", func(t *testing.T) {
		projectDir := setupSnapshotFixture(t, true)
		diffPath := filepath.Join(projectDir, ".workflow", "reports", "diff-m1.patch")
		writeFile(t, diffPath, originalPatch, 0o644)

		snap, err := integrity.TakeControlSnapshot(projectDir, diffPath)
		if err != nil {
			t.Fatalf("TakeControlSnapshot failed: %v", err)
		}
		if err := integrity.VerifyControlSnapshot(projectDir, snap); err != nil {
			t.Fatalf("VerifyControlSnapshot failed on clean diff patch: %v", err)
		}

		writeFile(t, diffPath, originalPatch+"+tampered\n", 0o644)
		if err := integrity.VerifyControlSnapshot(projectDir, snap); err == nil {
			t.Fatalf("expected VerifyControlSnapshot to detect modified diff-m1.patch, got nil")
		}

		writeFile(t, diffPath, originalPatch, 0o644)
		if err := integrity.VerifyControlSnapshot(projectDir, snap); err != nil {
			t.Fatalf("VerifyControlSnapshot failed after regenerating original diff-m1.patch: %v", err)
		}
	})

	t.Run("detects_deletion", func(t *testing.T) {
		projectDir := setupSnapshotFixture(t, true)
		diffPath := filepath.Join(projectDir, ".workflow", "reports", "diff-m1.patch")
		writeFile(t, diffPath, originalPatch, 0o644)

		snap, err := integrity.TakeControlSnapshot(projectDir, diffPath)
		if err != nil {
			t.Fatalf("TakeControlSnapshot failed: %v", err)
		}

		if err := os.Remove(diffPath); err != nil {
			t.Fatalf("remove diff patch: %v", err)
		}
		if err := integrity.VerifyControlSnapshot(projectDir, snap); err == nil {
			t.Fatalf("expected VerifyControlSnapshot to detect deleted diff-m1.patch, got nil")
		}

		writeFile(t, diffPath, originalPatch, 0o644)
		if err := integrity.VerifyControlSnapshot(projectDir, snap); err != nil {
			t.Fatalf("VerifyControlSnapshot failed after restoring diff-m1.patch: %v", err)
		}
	})

	t.Run("restore_preserves_patch_and_removes_extra_report", func(t *testing.T) {
		projectDir := setupSnapshotFixture(t, true)
		diffPath := filepath.Join(projectDir, ".workflow", "reports", "diff-m1.patch")
		extraPath := filepath.Join(projectDir, ".workflow", "reports", "extra.json")
		writeFile(t, diffPath, originalPatch, 0o644)

		snap, err := integrity.TakeControlSnapshot(projectDir, diffPath)
		if err != nil {
			t.Fatalf("TakeControlSnapshot failed: %v", err)
		}

		writeFile(t, extraPath, `{}`, 0o644)
		if err := integrity.VerifyControlSnapshot(projectDir, snap); err == nil {
			t.Fatalf("expected VerifyControlSnapshot to detect extra.json, got nil")
		}

		if err := integrity.RestoreControlSnapshot(projectDir, snap); err != nil {
			t.Fatalf("RestoreControlSnapshot failed: %v", err)
		}
		if fileExists(extraPath) {
			t.Fatalf("extra.json should have been removed by RestoreControlSnapshot")
		}
		assertFileBytes(t, diffPath, []byte(originalPatch))
		if err := integrity.VerifyControlSnapshot(projectDir, snap); err != nil {
			t.Fatalf("VerifyControlSnapshot failed after restore: %v", err)
		}
	})
}

func TestIntegrityGatesScanLongDashesString(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		wantFound bool
		wantRune  rune
	}{
		{"empty", "", false, 0},
		{"ascii_hyphens", "a - b -- c --- d", false, 0},
		{"unicode_without_dashes", "cafe naive 日本語", false, 0},
		{"em_dash", "before \u2014 after", true, '\u2014'},
		{"en_dash", "pages 10\u201320", true, '\u2013'},
		{"em_dash_multiline", "clean line\nsecond line\u2014here\n", true, '\u2014'},
		{"en_dash_after_multibyte", "日本語\u2013test", true, '\u2013'},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			found, r := integrity.ScanLongDashesString(tc.input)
			if found != tc.wantFound || r != tc.wantRune {
				t.Errorf("ScanLongDashesString(%q) = (%v, %U), want (%v, %U)", tc.input, found, r, tc.wantFound, tc.wantRune)
			}
		})
	}
}

func TestIntegrityGatesScanLongDashesFile(t *testing.T) {
	t.Run("clean_files", func(t *testing.T) {
		dir := t.TempDir()
		emptyPath := filepath.Join(dir, "empty.txt")
		cleanPath := filepath.Join(dir, "clean.md")
		writeFile(t, emptyPath, "", 0o644)
		writeFile(t, cleanPath, "line 1 - ok\nline 2 -- ok\nline 3 --- ok\n日本語\n", 0o644)

		for _, path := range []string{emptyPath, cleanPath} {
			line, r, err := integrity.ScanLongDashesFile(path)
			if err != nil {
				t.Fatalf("ScanLongDashesFile(%s) error: %v", path, err)
			}
			if line != 0 || r != 0 {
				t.Errorf("ScanLongDashesFile(%s) = (line=%d, rune=%U), want (0, 0)", path, line, r)
			}
		}
	})

	t.Run("exact_line_numbers", func(t *testing.T) {
		dir := t.TempDir()
		cases := []struct {
			name     string
			content  string
			wantLine int
			wantRune rune
		}{
			{"em_dash_line_1", "\u2014 first line\nsecond line\n", 1, '\u2014'},
			{"en_dash_line_3", "one\ntwo\nthree 1\u20132\nfour\n", 3, '\u2013'},
			{"em_dash_last_line_no_newline", "one\ntwo\nthree\u2014end", 3, '\u2014'},
			{"en_dash_crlf_line_4", "one\r\ntwo\r\nthree\r\nfour\u2013dash\r\n", 4, '\u2013'},
			{"em_dash_in_long_line_over_64k", "header\n" + strings.Repeat("a", 70000) + "\u2014tail\n", 2, '\u2014'},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				path := filepath.Join(dir, tc.name+".txt")
				writeFile(t, path, tc.content, 0o644)
				line, r, err := integrity.ScanLongDashesFile(path)
				if err != nil {
					t.Fatalf("ScanLongDashesFile failed: %v", err)
				}
				if line != tc.wantLine || r != tc.wantRune {
					t.Errorf("got (line=%d, rune=%U), want (line=%d, rune=%U)", line, r, tc.wantLine, tc.wantRune)
				}
			})
		}
	})

	t.Run("skips_binary_with_nul_in_first_8k", func(t *testing.T) {
		dir := t.TempDir()

		nulAtStart := filepath.Join(dir, "nul_start.bin")
		dataStart := append([]byte{0x00, 'a', 'b'}, []byte("\u2014binary")...)
		if err := os.WriteFile(nulAtStart, dataStart, 0o644); err != nil {
			t.Fatalf("write nul_start.bin: %v", err)
		}

		nulAt8191 := filepath.Join(dir, "nul_8191.bin")
		data8191 := make([]byte, 8192)
		for i := 0; i < 8191; i++ {
			data8191[i] = 'x'
		}
		data8191[8191] = 0x00
		data8191 = append(data8191, []byte("\n\u2013dash")...)
		if err := os.WriteFile(nulAt8191, data8191, 0o644); err != nil {
			t.Fatalf("write nul_8191.bin: %v", err)
		}

		for _, path := range []string{nulAtStart, nulAt8191} {
			line, r, err := integrity.ScanLongDashesFile(path)
			if err != nil {
				t.Fatalf("ScanLongDashesFile(%s) error: %v", path, err)
			}
			if line != 0 || r != 0 {
				t.Errorf("ScanLongDashesFile(%s) = (line=%d, rune=%U), want (0, 0) for binary file", path, line, r)
			}
		}
	})

	t.Run("scans_file_with_nul_after_first_8k", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "nul_8192.txt")
		var buf bytes.Buffer
		buf.WriteString(strings.Repeat("a", 8191))
		buf.WriteByte('\n')
		buf.WriteByte(0x00)
		buf.WriteString("\u2014after-8k\n")
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatalf("write nul_8192.txt: %v", err)
		}

		line, r, err := integrity.ScanLongDashesFile(path)
		if err != nil {
			t.Fatalf("ScanLongDashesFile failed: %v", err)
		}
		if line != 2 || r != '\u2014' {
			t.Errorf("got (line=%d, rune=%U), want (line=2, rune=U+2014)", line, r)
		}
	})

	t.Run("missing_file_returns_error", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "does-not-exist.txt")
		if _, _, err := integrity.ScanLongDashesFile(missing); err == nil {
			t.Fatalf("expected error for missing file, got nil")
		}
	})
}

func TestIntegrityGatesCheckHeadingParity(t *testing.T) {
	manifest := model.MilestonesManifest{
		BuildCmd:       "go build ./...",
		LintCmd:        "go vet ./...",
		TestCompileCmd: "go test -run=^$ ./tests/...",
		FullTestCmd:    "go test ./tests/...",
		Milestones: []model.Milestone{
			{ID: 1, Tag: "m1", Title: "Config", TestCmd: "go test ./tests/...", CommitSummary: "add config"},
			{ID: 2, Tag: "m2", Title: "Engine", TestCmd: "go test ./tests/...", CommitSummary: "add engine"},
		},
	}

	validPlan := strings.Join([]string{
		"# Plan",
		"",
		"## Overview",
		"Summary of work.",
		"",
		"## m0: Setup",
		"### m1: Not a milestone heading",
		"## m1: Config",
		"## Notes",
		"## m2: Engine",
	}, "\n")

	validTestsPlan := strings.Join([]string{
		"# Tests Plan",
		"",
		"## Overview",
		"Test strategy.",
		"",
		"## m1: Config tests",
		"## m2: Engine tests",
	}, "\n")

	t.Run("valid_with_overview_and_subheadings", func(t *testing.T) {
		if err := integrity.CheckHeadingParity(validPlan, validTestsPlan, manifest); err != nil {
			t.Fatalf("CheckHeadingParity failed on valid plans: %v", err)
		}
	})

	t.Run("valid_crlf_line_endings", func(t *testing.T) {
		planCRLF := strings.ReplaceAll(validPlan, "\n", "\r\n")
		testsCRLF := strings.ReplaceAll(validTestsPlan, "\n", "\r\n")
		if err := integrity.CheckHeadingParity(planCRLF, testsCRLF, manifest); err != nil {
			t.Fatalf("CheckHeadingParity failed on CRLF plans: %v", err)
		}
	})

	invalidCases := []struct {
		name      string
		plan      string
		testsPlan string
		manifest  model.MilestonesManifest
	}{
		{
			name:      "plan_missing_m0",
			plan:      "## m1: Config\n## m2: Engine\n",
			testsPlan: validTestsPlan,
			manifest:  manifest,
		},
		{
			name:      "plan_missing_m2",
			plan:      "## m0: Setup\n## m1: Config\n",
			testsPlan: validTestsPlan,
			manifest:  manifest,
		},
		{
			name:      "plan_extra_m3",
			plan:      "## m0: Setup\n## m1: Config\n## m2: Engine\n## m3: Extra\n",
			testsPlan: validTestsPlan,
			manifest:  manifest,
		},
		{
			name:      "plan_duplicate_m1",
			plan:      "## m0: Setup\n## m1: Config\n## m1: Duplicate\n## m2: Engine\n",
			testsPlan: validTestsPlan,
			manifest:  manifest,
		},
		{
			name:      "plan_out_of_order",
			plan:      "## m0: Setup\n## m2: Engine\n## m1: Config\n",
			testsPlan: validTestsPlan,
			manifest:  manifest,
		},
		{
			name:      "plan_m0_after_m1",
			plan:      "## m1: Config\n## m0: Setup\n## m2: Engine\n",
			testsPlan: validTestsPlan,
			manifest:  manifest,
		},
		{
			name:      "plan_leading_zero_heading",
			plan:      "## m0: Setup\n## m01: Config\n## m2: Engine\n",
			testsPlan: validTestsPlan,
			manifest:  manifest,
		},
		{
			name:      "plan_missing_colon",
			plan:      "## m0: Setup\n## m1 Config\n## m2: Engine\n",
			testsPlan: validTestsPlan,
			manifest:  manifest,
		},
		{
			name:      "tests_plan_includes_m0",
			plan:      validPlan,
			testsPlan: "## m0: Setup\n## m1: Config\n## m2: Engine\n",
			manifest:  manifest,
		},
		{
			name:      "tests_plan_missing_m2",
			plan:      validPlan,
			testsPlan: "## m1: Config\n",
			manifest:  manifest,
		},
		{
			name:      "tests_plan_extra_m3",
			plan:      validPlan,
			testsPlan: "## m1: Config\n## m2: Engine\n## m3: Extra\n",
			manifest:  manifest,
		},
		{
			name:      "tests_plan_duplicate_m1",
			plan:      validPlan,
			testsPlan: "## m1: Config\n## m1: Duplicate\n## m2: Engine\n",
			manifest:  manifest,
		},
		{
			name:      "tests_plan_out_of_order",
			plan:      validPlan,
			testsPlan: "## m2: Engine\n## m1: Config\n",
			manifest:  manifest,
		},
		{
			name:      "manifest_empty",
			plan:      "## m0: Setup\n",
			testsPlan: "## Overview\n",
			manifest: model.MilestonesManifest{
				BuildCmd:       "go build ./...",
				TestCompileCmd: "go test -run=^$ ./tests/...",
				FullTestCmd:    "go test ./tests/...",
				Milestones:     nil,
			},
		},
		{
			name:      "manifest_tag_mismatch",
			plan:      validPlan,
			testsPlan: validTestsPlan,
			manifest: model.MilestonesManifest{
				BuildCmd:       "go build ./...",
				TestCompileCmd: "go test -run=^$ ./tests/...",
				FullTestCmd:    "go test ./tests/...",
				Milestones: []model.Milestone{
					{ID: 1, Tag: "m1", Title: "Config", TestCmd: "go test ./tests/...", CommitSummary: "add config"},
					{ID: 2, Tag: "m3", Title: "Mismatch", TestCmd: "go test ./tests/...", CommitSummary: "mismatch"},
				},
			},
		},
	}

	for _, tc := range invalidCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			if err := integrity.CheckHeadingParity(tc.plan, tc.testsPlan, tc.manifest); err == nil {
				t.Fatalf("expected CheckHeadingParity error for %s, got nil", tc.name)
			}
		})
	}
}

func TestIntegrityGatesCheckGitignoreEntries(t *testing.T) {
	validCases := []struct {
		name    string
		content string
	}{
		{"exact_only", ".workflow/\n.keel.json\n"},
		{"with_other_entries_and_comments", "# generated\nbin/\n.workflow/\ncoverage.out\n\n.keel.json\n*.tmp\n"},
		{"no_trailing_newline", ".workflow/\n.keel.json"},
		{"crlf_line_endings", ".workflow/\r\n.keel.json\r\n"},
	}

	for _, tc := range validCases {
		t.Run("valid_"+tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, ".gitignore"), tc.content, 0o644)
			if err := integrity.CheckGitignoreEntries(dir); err != nil {
				t.Fatalf("CheckGitignoreEntries failed for %s: %v", tc.name, err)
			}
		})
	}

	t.Run("reject_missing_gitignore", func(t *testing.T) {
		dir := t.TempDir()
		if err := integrity.CheckGitignoreEntries(dir); err == nil {
			t.Fatalf("expected error when .gitignore is missing, got nil")
		}
	})

	invalidCases := []struct {
		name    string
		content string
	}{
		{"empty", ""},
		{"missing_workflow", ".keel.json\n"},
		{"missing_keel_json", ".workflow/\n"},
		{"workflow_without_slash", ".workflow\n.keel.json\n"},
		{"workflow_commented_out", "#.workflow/\n.keel.json\n"},
		{"keel_json_commented_out", ".workflow/\n#.keel.json\n"},
		{"keel_json_prefix_match", ".workflow/\n.keel.json.bak\n"},
		{"leading_space_workflow", " .workflow/\n.keel.json\n"},
		{"trailing_space_keel_json", ".workflow/\n.keel.json \n"},
	}

	for _, tc := range invalidCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, ".gitignore"), tc.content, 0o644)
			if err := integrity.CheckGitignoreEntries(dir); err == nil {
				t.Fatalf("expected CheckGitignoreEntries error for %s, got nil", tc.name)
			}
		})
	}
}

func TestIntegrityGatesRenderRulesMD(t *testing.T) {
	doc := model.RulesDoc{
		ProjectRules: []string{
			"Use Go standard library only.",
			"Keep CLI output deterministic.",
		},
	}

	rendered := logs.RenderRulesMD(doc)
	if !strings.HasPrefix(rendered, canonicalRulesHeader) {
		t.Fatalf("RenderRulesMD does not start with canonical header:\ngot:\n%s\nwant prefix:\n%s", rendered, canonicalRulesHeader)
	}

	rest := strings.TrimPrefix(rendered, canonicalRulesHeader)
	sectionIdx := strings.Index(rest, "## Project-Specific Rules")
	if sectionIdx == -1 {
		t.Fatalf("RenderRulesMD missing '## Project-Specific Rules' section after canonical header:\n%s", rendered)
	}

	projectSection := rest[sectionIdx:]
	firstIdx := strings.Index(projectSection, doc.ProjectRules[0])
	secondIdx := strings.Index(projectSection, doc.ProjectRules[1])
	if firstIdx == -1 || secondIdx == -1 || firstIdx >= secondIdx {
		t.Errorf("project rules not rendered in order under Project-Specific Rules:\n%s", projectSection)
	}

	if found, r := integrity.ScanLongDashesString(rendered); found {
		t.Errorf("RenderRulesMD output contains long dash %U", r)
	}

	renderedAgain := logs.RenderRulesMD(doc)
	if renderedAgain != rendered {
		t.Errorf("RenderRulesMD is not deterministic across calls")
	}
}

func TestIntegrityGatesAppendLogEntry(t *testing.T) {
	timestampPattern := regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}`)

	reportM0 := model.MilestoneReport{
		Summary: "Initialized module layout and stubs.",
		KeyFiles: []model.KeyFile{
			{Path: "go.mod", Responsibility: "Defines Go module path"},
			{Path: "cmd/keel/main.go", Responsibility: "CLI entrypoint"},
		},
		ContractsAndDecisions: []string{
			"Uses standard library only.",
		},
	}
	reportM1 := model.MilestoneReport{
		Summary: "Implemented config parsing and validation.",
		KeyFiles: []model.KeyFile{
			{Path: "internal/cli/config.go", Responsibility: "Loads config with precedence"},
		},
		ContractsAndDecisions: []string{
			"Rejects unknown fields in .keel.json.",
			"CLI flags override env vars and file config.",
		},
	}
	reportM1Fix := model.MilestoneReport{
		Summary: "Resolved verification finding on timeout parsing.",
		KeyFiles: []model.KeyFile{
			{Path: "internal/cli/config.go", Responsibility: "Rejects non-positive timeouts"},
		},
		ContractsAndDecisions: []string{
			"step_timeout must be strictly greater than zero.",
		},
	}
	reportTestM1 := model.MilestoneReport{
		Summary: "Added upfront tests for config precedence and preflight.",
		KeyFiles: []model.KeyFile{
			{Path: "tests/config_preflight_test.go", Responsibility: "Covers m1 contracts"},
		},
		ContractsAndDecisions: []string{
			"Runs in isolated temp directories.",
		},
	}

	dir := t.TempDir()
	devLogA := filepath.Join(dir, "dev-log-a.md")
	devLogB := filepath.Join(dir, "dev-log-b.md")
	testsLog := filepath.Join(dir, "tests-log.md")

	if err := logs.AppendLogEntry(devLogA, "m0", "Project setup and stubs", "dev", reportM0); err != nil {
		t.Fatalf("AppendLogEntry m0 failed: %v", err)
	}
	if err := logs.AppendLogEntry(devLogA, "m1", "Config loader", "dev", reportM1); err != nil {
		t.Fatalf("AppendLogEntry m1 dev failed: %v", err)
	}
	if err := logs.AppendLogEntry(devLogA, "m1", "Config loader", "level1-fix", reportM1Fix); err != nil {
		t.Fatalf("AppendLogEntry m1 fix failed: %v", err)
	}

	if err := logs.AppendLogEntry(devLogB, "m0", "Project setup and stubs", "dev", reportM0); err != nil {
		t.Fatalf("AppendLogEntry m0 (B) failed: %v", err)
	}
	if err := logs.AppendLogEntry(devLogB, "m1", "Config loader", "dev", reportM1); err != nil {
		t.Fatalf("AppendLogEntry m1 dev (B) failed: %v", err)
	}
	if err := logs.AppendLogEntry(devLogB, "m1", "Config loader", "level1-fix", reportM1Fix); err != nil {
		t.Fatalf("AppendLogEntry m1 fix (B) failed: %v", err)
	}

	devBytesA, err := os.ReadFile(devLogA)
	if err != nil {
		t.Fatalf("read dev-log-a.md: %v", err)
	}
	devBytesB, err := os.ReadFile(devLogB)
	if err != nil {
		t.Fatalf("read dev-log-b.md: %v", err)
	}
	if !bytes.Equal(devBytesA, devBytesB) {
		t.Errorf("dev log output is not deterministic across identical appends")
	}

	devText := string(devBytesA)
	if timestampPattern.MatchString(devText) {
		t.Errorf("dev log unexpectedly contains wall-clock timestamp:\n%s", devText)
	}

	expectedM0Block := strings.Join([]string{
		"## m0: Project setup and stubs",
		"",
		"- **Role:** dev",
		"- **Summary:** Initialized module layout and stubs.",
		"- **Key Files:**",
		"  - `go.mod`: Defines Go module path",
		"  - `cmd/keel/main.go`: CLI entrypoint",
		"- **Contracts & Decisions:**",
		"  - Uses standard library only.",
	}, "\n")
	expectedM1Block := strings.Join([]string{
		"## m1: Config loader",
		"",
		"- **Role:** dev",
		"- **Summary:** Implemented config parsing and validation.",
		"- **Key Files:**",
		"  - `internal/cli/config.go`: Loads config with precedence",
		"- **Contracts & Decisions:**",
		"  - Rejects unknown fields in .keel.json.",
		"  - CLI flags override env vars and file config.",
	}, "\n")
	expectedM1FixBlock := strings.Join([]string{
		"## m1 (fix): Config loader",
		"",
		"- **Role:** level1-fix",
		"- **Summary:** Resolved verification finding on timeout parsing.",
		"- **Key Files:**",
		"  - `internal/cli/config.go`: Rejects non-positive timeouts",
		"- **Contracts & Decisions:**",
		"  - step_timeout must be strictly greater than zero.",
	}, "\n")

	posM0 := strings.Index(devText, expectedM0Block)
	posM1 := strings.Index(devText, expectedM1Block)
	posM1Fix := strings.Index(devText, expectedM1FixBlock)
	if posM0 == -1 {
		t.Errorf("dev log missing exact m0 block:\nwant:\n%s\ngot:\n%s", expectedM0Block, devText)
	}
	if posM1 == -1 {
		t.Errorf("dev log missing exact m1 dev block:\nwant:\n%s\ngot:\n%s", expectedM1Block, devText)
	}
	if posM1Fix == -1 {
		t.Errorf("dev log missing exact m1 fix block:\nwant:\n%s\ngot:\n%s", expectedM1FixBlock, devText)
	}
	if posM0 >= posM1 || posM1 >= posM1Fix {
		t.Errorf("dev log entries out of order: m0=%d m1=%d m1_fix=%d", posM0, posM1, posM1Fix)
	}

	if err := logs.AppendLogEntry(testsLog, "m1", "Config loader", "test", reportTestM1); err != nil {
		t.Fatalf("AppendLogEntry tests m1 failed: %v", err)
	}
	testBytes, err := os.ReadFile(testsLog)
	if err != nil {
		t.Fatalf("read tests-log.md: %v", err)
	}
	testText := string(testBytes)
	if timestampPattern.MatchString(testText) {
		t.Errorf("tests log unexpectedly contains wall-clock timestamp:\n%s", testText)
	}

	expectedTestBlock := strings.Join([]string{
		"## m1: Config loader",
		"",
		"- **Role:** test",
		"- **Summary:** Added upfront tests for config precedence and preflight.",
		"- **Key Files:**",
		"  - `tests/config_preflight_test.go`: Covers m1 contracts",
		"- **Contracts & Decisions:**",
		"  - Runs in isolated temp directories.",
	}, "\n")
	if !strings.Contains(testText, expectedTestBlock) {
		t.Errorf("tests log missing exact m1 test block:\nwant:\n%s\ngot:\n%s", expectedTestBlock, testText)
	}
}
