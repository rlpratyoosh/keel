package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/rlpratyoosh/keel/internal/agy"
	"github.com/rlpratyoosh/keel/internal/cli"
	"github.com/rlpratyoosh/keel/internal/model"
	"github.com/rlpratyoosh/keel/internal/prompts"
	"github.com/rlpratyoosh/keel/internal/schema"
)

func TestSchemaPromptsAgyMaterializeSchemas(t *testing.T) {
	schemasDir := filepath.Join(t.TempDir(), "schemas")
	if err := os.MkdirAll(schemasDir, 0o755); err != nil {
		t.Fatalf("mkdir schemasDir: %v", err)
	}

	if err := schema.MaterializeSchemas(schemasDir); err != nil {
		t.Fatalf("MaterializeSchemas failed: %v", err)
	}

	expected := []string{
		"audit_report.schema.json",
		"milestones.schema.json",
		"rules_doc.schema.json",
		"milestone_report.schema.json",
	}

	for _, name := range expected {
		path := filepath.Join(schemasDir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if len(bytes.TrimSpace(data)) == 0 {
			t.Fatalf("%s is empty", name)
		}
		var doc map[string]any
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatalf("%s is not valid JSON object: %v", name, err)
		}
		addProps, ok := doc["additionalProperties"].(bool)
		if !ok || addProps {
			t.Errorf("%s additionalProperties = %#v, want false", name, doc["additionalProperties"])
		}
	}

	if err := schema.MaterializeSchemas(schemasDir); err != nil {
		t.Fatalf("second MaterializeSchemas (idempotency) failed: %v", err)
	}
}

func TestSchemaPromptsAgyValidateAuditReport(t *testing.T) {
	t.Run("valid_pass_empty_blockers", func(t *testing.T) {
		raw := []byte(`{"status":"pass","blockers":[],"nits":["minor wording"]}`)
		report, err := schema.ValidateAuditReport(raw)
		if err != nil {
			t.Fatalf("ValidateAuditReport failed: %v", err)
		}
		if report.Status != "pass" || len(report.Blockers) != 0 || len(report.Nits) != 1 {
			t.Errorf("unexpected report: %+v", report)
		}
	})

	categories := []string{
		"contradiction",
		"ambiguity",
		"missing_failure_mode",
		"non_determinism",
		"scope_creep",
		"spec_drift",
		"security",
	}
	for _, cat := range categories {
		t.Run("valid_category_"+cat, func(t *testing.T) {
			raw := []byte(`{
				"status": "fail",
				"blockers": [{
					"id": "B1",
					"category": "` + cat + `",
					"location": "spec.md:10",
					"issue": "missing detail",
					"required_fix": "specify exact behavior"
				}],
				"nits": []
			}`)
			report, err := schema.ValidateAuditReport(raw)
			if err != nil {
				t.Fatalf("ValidateAuditReport rejected valid category %q: %v", cat, err)
			}
			if len(report.Blockers) != 1 || report.Blockers[0].Category != cat {
				t.Errorf("unexpected blockers: %+v", report.Blockers)
			}
		})
	}

	invalidCases := []struct {
		name string
		raw  string
	}{
		{"unknown_top_level_field", `{"status":"pass","blockers":[],"nits":[],"extra":true}`},
		{"unknown_blocker_field", `{"status":"fail","blockers":[{"id":"B1","category":"ambiguity","location":"a","issue":"b","required_fix":"c","extra":1}],"nits":[]}`},
		{"missing_status", `{"blockers":[],"nits":[]}`},
		{"missing_blockers", `{"status":"pass","nits":[]}`},
		{"missing_nits", `{"status":"pass","blockers":[]}`},
		{"null_blockers", `{"status":"pass","blockers":null,"nits":[]}`},
		{"null_nits", `{"status":"pass","blockers":[],"nits":null}`},
		{"invalid_status", `{"status":"warn","blockers":[],"nits":[]}`},
		{"invalid_category", `{"status":"fail","blockers":[{"id":"B1","category":"style","location":"a","issue":"b","required_fix":"c"}],"nits":[]}`},
		{"empty_blocker_id", `{"status":"fail","blockers":[{"id":"","category":"ambiguity","location":"a","issue":"b","required_fix":"c"}],"nits":[]}`},
		{"empty_blocker_location", `{"status":"fail","blockers":[{"id":"B1","category":"ambiguity","location":"","issue":"b","required_fix":"c"}],"nits":[]}`},
		{"empty_blocker_issue", `{"status":"fail","blockers":[{"id":"B1","category":"ambiguity","location":"a","issue":"","required_fix":"c"}],"nits":[]}`},
		{"empty_blocker_required_fix", `{"status":"fail","blockers":[{"id":"B1","category":"ambiguity","location":"a","issue":"b","required_fix":""}],"nits":[]}`},
		{"missing_blocker_required_fix", `{"status":"fail","blockers":[{"id":"B1","category":"ambiguity","location":"a","issue":"b"}],"nits":[]}`},
		{"malformed_json", `{"status":"pass"`},
		{"trailing_garbage", `{"status":"pass","blockers":[],"nits":[]} {}`},
	}

	for _, tc := range invalidCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			if _, err := schema.ValidateAuditReport([]byte(tc.raw)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestSchemaPromptsAgyValidateMilestones(t *testing.T) {
	validWithLint := `{
		"build_cmd": "go build ./...",
		"lint_cmd": "go vet ./...",
		"test_compile_cmd": "go test -run=^$ ./tests/...",
		"full_test_cmd": "go test -race ./tests/...",
		"milestones": [
			{"id": 1, "tag": "m1", "title": "Config loader", "test_cmd": "go test -run TestM1 ./tests/...", "commit_summary": "add config loader"},
			{"id": 2, "tag": "m2", "title": "Core engine", "test_cmd": "go test -run TestM2 ./tests/...", "commit_summary": "add core engine"}
		]
	}`

	manifest, err := schema.ValidateMilestones([]byte(validWithLint))
	if err != nil {
		t.Fatalf("ValidateMilestones failed on valid manifest: %v", err)
	}
	if len(manifest.Milestones) != 2 || manifest.Milestones[0].Tag != "m1" || manifest.Milestones[1].Tag != "m2" {
		t.Errorf("unexpected manifest: %+v", manifest)
	}

	validEmptyLint := strings.Replace(validWithLint, `"go vet ./..."`, `""`, 1)
	if _, err := schema.ValidateMilestones([]byte(validEmptyLint)); err != nil {
		t.Fatalf("ValidateMilestones rejected empty lint_cmd: %v", err)
	}

	summary45 := strings.Repeat("a", 45)
	summary46 := strings.Repeat("a", 46)
	validMaxSummary := `{
		"build_cmd": "go build ./...",
		"lint_cmd": "",
		"test_compile_cmd": "go test -run=^$ ./tests/...",
		"full_test_cmd": "go test ./tests/...",
		"milestones": [
			{"id": 1, "tag": "m1", "title": "Boundary", "test_cmd": "go test ./tests/...", "commit_summary": "` + summary45 + `"}
		]
	}`
	if _, err := schema.ValidateMilestones([]byte(validMaxSummary)); err != nil {
		t.Fatalf("ValidateMilestones rejected 45-char commit_summary: %v", err)
	}

	makeOne := func(title, summary string) string {
		b, _ := json.Marshal(map[string]any{
			"build_cmd":        "go build ./...",
			"lint_cmd":         "",
			"test_compile_cmd": "go test -run=^$ ./tests/...",
			"full_test_cmd":    "go test ./tests/...",
			"milestones": []map[string]any{
				{
					"id":             1,
					"tag":            "m1",
					"title":          title,
					"test_cmd":       "go test ./tests/...",
					"commit_summary": summary,
				},
			},
		})
		return string(b)
	}

	invalidCases := []struct {
		name string
		raw  string
	}{
		{"unknown_top_level_field", `{"build_cmd":"a","lint_cmd":"","test_compile_cmd":"b","full_test_cmd":"c","milestones":[{"id":1,"tag":"m1","title":"T","test_cmd":"t","commit_summary":"add one"}],"extra":1}`},
		{"unknown_milestone_field", `{"build_cmd":"a","lint_cmd":"","test_compile_cmd":"b","full_test_cmd":"c","milestones":[{"id":1,"tag":"m1","title":"T","test_cmd":"t","commit_summary":"add one","extra":1}]}`},
		{"empty_build_cmd", `{"build_cmd":"","lint_cmd":"","test_compile_cmd":"b","full_test_cmd":"c","milestones":[{"id":1,"tag":"m1","title":"T","test_cmd":"t","commit_summary":"add one"}]}`},
		{"empty_test_compile_cmd", `{"build_cmd":"a","lint_cmd":"","test_compile_cmd":"","full_test_cmd":"c","milestones":[{"id":1,"tag":"m1","title":"T","test_cmd":"t","commit_summary":"add one"}]}`},
		{"empty_full_test_cmd", `{"build_cmd":"a","lint_cmd":"","test_compile_cmd":"b","full_test_cmd":"","milestones":[{"id":1,"tag":"m1","title":"T","test_cmd":"t","commit_summary":"add one"}]}`},
		{"empty_milestones", `{"build_cmd":"a","lint_cmd":"","test_compile_cmd":"b","full_test_cmd":"c","milestones":[]}`},
		{"id_starts_at_zero", `{"build_cmd":"a","lint_cmd":"","test_compile_cmd":"b","full_test_cmd":"c","milestones":[{"id":0,"tag":"m0","title":"T","test_cmd":"t","commit_summary":"add zero"}]}`},
		{"id_starts_at_two", `{"build_cmd":"a","lint_cmd":"","test_compile_cmd":"b","full_test_cmd":"c","milestones":[{"id":2,"tag":"m2","title":"T","test_cmd":"t","commit_summary":"add two"}]}`},
		{"id_gap", `{"build_cmd":"a","lint_cmd":"","test_compile_cmd":"b","full_test_cmd":"c","milestones":[{"id":1,"tag":"m1","title":"T1","test_cmd":"t","commit_summary":"add one"},{"id":3,"tag":"m3","title":"T3","test_cmd":"t","commit_summary":"add three"}]}`},
		{"id_duplicate", `{"build_cmd":"a","lint_cmd":"","test_compile_cmd":"b","full_test_cmd":"c","milestones":[{"id":1,"tag":"m1","title":"T1","test_cmd":"t","commit_summary":"add one"},{"id":1,"tag":"m1","title":"T2","test_cmd":"t","commit_summary":"add dup"}]}`},
		{"id_out_of_order", `{"build_cmd":"a","lint_cmd":"","test_compile_cmd":"b","full_test_cmd":"c","milestones":[{"id":2,"tag":"m2","title":"T2","test_cmd":"t","commit_summary":"add two"},{"id":1,"tag":"m1","title":"T1","test_cmd":"t","commit_summary":"add one"}]}`},
		{"tag_mismatch", `{"build_cmd":"a","lint_cmd":"","test_compile_cmd":"b","full_test_cmd":"c","milestones":[{"id":1,"tag":"m2","title":"T1","test_cmd":"t","commit_summary":"add one"}]}`},
		{"tag_bad_format", `{"build_cmd":"a","lint_cmd":"","test_compile_cmd":"b","full_test_cmd":"c","milestones":[{"id":1,"tag":"milestone-1","title":"T1","test_cmd":"t","commit_summary":"add one"}]}`},
		{"empty_title", makeOne("", "add one")},
		{"title_with_lf", makeOne("line one\nline two", "add one")},
		{"title_with_cr", makeOne("line one\rline two", "add one")},
		{"empty_test_cmd", `{"build_cmd":"a","lint_cmd":"","test_compile_cmd":"b","full_test_cmd":"c","milestones":[{"id":1,"tag":"m1","title":"T1","test_cmd":"","commit_summary":"add one"}]}`},
		{"summary_too_short", makeOne("Title", "ab")},
		{"summary_too_long", makeOne("Title", summary46)},
		{"summary_with_lf", makeOne("Title", "add one\ntwo")},
		{"summary_with_cr", makeOne("Title", "add one\rtwo")},
		{"summary_uppercase", makeOne("Title", "Add feature")},
		{"summary_trailing_period", makeOne("Title", "add feature.")},
		{"summary_em_dash", makeOne("Title", "add \u2014 feature")},
		{"summary_en_dash", makeOne("Title", "add \u2013 feature")},
		{"malformed_json", `{"build_cmd":`},
		{"trailing_garbage", validEmptyLint + ` []`},
	}

	for _, tc := range invalidCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			if _, err := schema.ValidateMilestones([]byte(tc.raw)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestSchemaPromptsAgyValidateRulesDoc(t *testing.T) {
	validOne := []byte(`{"project_rules":["Use Go standard library only."]}`)
	doc, err := schema.ValidateRulesDoc(validOne)
	if err != nil {
		t.Fatalf("ValidateRulesDoc failed: %v", err)
	}
	if len(doc.ProjectRules) != 1 {
		t.Errorf("len(ProjectRules) = %d, want 1", len(doc.ProjectRules))
	}

	rules25 := make([]string, 25)
	for i := range rules25 {
		rules25[i] = "rule entry"
	}
	raw25, _ := json.Marshal(map[string]any{"project_rules": rules25})
	if _, err := schema.ValidateRulesDoc(raw25); err != nil {
		t.Fatalf("ValidateRulesDoc rejected 25 rules: %v", err)
	}

	rules26 := make([]string, 26)
	for i := range rules26 {
		rules26[i] = "rule entry"
	}
	raw26, _ := json.Marshal(map[string]any{"project_rules": rules26})

	invalidCases := []struct {
		name string
		raw  []byte
	}{
		{"unknown_field", []byte(`{"project_rules":["ok"],"extra":1}`)},
		{"missing_project_rules", []byte(`{}`)},
		{"empty_rules", []byte(`{"project_rules":[]}`)},
		{"too_many_rules", raw26},
		{"empty_rule_string", []byte(`{"project_rules":[""]}`)},
		{"malformed_json", []byte(`{"project_rules":[`)},
	}

	for _, tc := range invalidCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			if _, err := schema.ValidateRulesDoc(tc.raw); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestSchemaPromptsAgyValidateMilestoneReport(t *testing.T) {
	valid := []byte(`{
		"summary": "Implemented config loader and validation.",
		"key_files": [
			{"path": "internal/cli/config.go", "responsibility": "Loads and validates configuration"}
		],
		"contracts_and_decisions": [
			"CLI flags take precedence over env vars and .keel.json."
		]
	}`)
	report, err := schema.ValidateMilestoneReport(valid)
	if err != nil {
		t.Fatalf("ValidateMilestoneReport failed: %v", err)
	}
	if report.Summary == "" || len(report.KeyFiles) != 1 || len(report.ContractsAndDecisions) != 1 {
		t.Errorf("unexpected report: %+v", report)
	}

	invalidCases := []struct {
		name string
		raw  string
	}{
		{"unknown_top_level_field", `{"summary":"s","key_files":[{"path":"a","responsibility":"b"}],"contracts_and_decisions":["c"],"extra":true}`},
		{"unknown_key_file_field", `{"summary":"s","key_files":[{"path":"a","responsibility":"b","extra":1}],"contracts_and_decisions":["c"]}`},
		{"empty_summary", `{"summary":"","key_files":[{"path":"a","responsibility":"b"}],"contracts_and_decisions":["c"]}`},
		{"missing_key_files", `{"summary":"s","contracts_and_decisions":["c"]}`},
		{"empty_key_file_path", `{"summary":"s","key_files":[{"path":"","responsibility":"b"}],"contracts_and_decisions":["c"]}`},
		{"empty_key_file_responsibility", `{"summary":"s","key_files":[{"path":"a","responsibility":""}],"contracts_and_decisions":["c"]}`},
		{"missing_contracts", `{"summary":"s","key_files":[{"path":"a","responsibility":"b"}]}`},
		{"empty_contracts", `{"summary":"s","key_files":[{"path":"a","responsibility":"b"}],"contracts_and_decisions":[]}`},
		{"empty_contract_element", `{"summary":"s","key_files":[{"path":"a","responsibility":"b"}],"contracts_and_decisions":[""]}`},
		{"malformed_json", `{"summary":"s"`},
	}

	for _, tc := range invalidCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			if _, err := schema.ValidateMilestoneReport([]byte(tc.raw)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestSchemaPromptsAgyPromptsLoader(t *testing.T) {
	allTemplates := []string{
		"spec_audit.tmpl",
		"spec_fix.tmpl",
		"architecture.tmpl",
		"planning.tmpl",
		"rules.tmpl",
		"milestone_0.tmpl",
		"test_milestone.tmpl",
		"dev_milestone.tmpl",
		"level1_verify.tmpl",
		"level1_fix.tmpl",
	}

	ctxData := prompts.Context{
		ProjectName: "demo-project",
		Stage:       "spec_loop",
		Iteration:   2,
		Milestone: model.Milestone{
			ID:            1,
			Tag:           "m1",
			Title:         "Config loader",
			TestCmd:       "go test ./tests/...",
			CommitSummary: "add config loader",
		},
		PrevCommitSHA:    "abc123def456",
		DiffPath:         ".workflow/reports/diff-m1.patch",
		ReportPath:       ".workflow/reports/spec-audit-1.json",
		RetryAttempt:     1,
		RetryDiagnostics: "build failed on line 42",
		FullLogPath:      ".workflow/logs/dev-m1.log",
	}

	t.Run("embedded_defaults_render_all", func(t *testing.T) {
		loader, err := prompts.NewLoader("")
		if err != nil {
			t.Fatalf("NewLoader(\"\") failed: %v", err)
		}
		for _, name := range allTemplates {
			rendered, renderErr := loader.Render(name, ctxData)
			if renderErr != nil {
				t.Errorf("Render(%s) failed: %v", name, renderErr)
				continue
			}
			if strings.TrimSpace(rendered) == "" {
				t.Errorf("Render(%s) returned empty string", name)
			}
		}
		if _, err := loader.Render("nonexistent.tmpl", ctxData); err == nil {
			t.Errorf("expected error rendering nonexistent.tmpl, got nil")
		}
	})

	t.Run("override_replaces_matching_and_falls_back", func(t *testing.T) {
		overrideDir := t.TempDir()
		marker := "CUSTOM_OVERRIDE_MARKER"
		tmplBody := strings.Join([]string{
			marker,
			"project={{.ProjectName}}",
			"stage={{.Stage}}",
			"iter={{.Iteration}}",
			"mid={{.Milestone.ID}}",
			"mtag={{.Milestone.Tag}}",
			"mtitle={{.Milestone.Title}}",
			"msum={{.Milestone.CommitSummary}}",
			"prev={{.PrevCommitSHA}}",
			"diff={{.DiffPath}}",
			"report={{.ReportPath}}",
			"retry={{.RetryAttempt}}",
			"diag={{.RetryDiagnostics}}",
			"log={{.FullLogPath}}",
		}, "|")
		writeFile(t, filepath.Join(overrideDir, "spec_audit.tmpl"), tmplBody, 0o644)

		loader, err := prompts.NewLoader(overrideDir)
		if err != nil {
			t.Fatalf("NewLoader(%s) failed: %v", overrideDir, err)
		}

		overridden, err := loader.Render("spec_audit.tmpl", ctxData)
		if err != nil {
			t.Fatalf("Render overridden spec_audit.tmpl failed: %v", err)
		}
		for _, want := range []string{
			marker,
			"project=demo-project",
			"stage=spec_loop",
			"iter=2",
			"mid=1",
			"mtag=m1",
			"mtitle=Config loader",
			"msum=add config loader",
			"prev=abc123def456",
			"diff=.workflow/reports/diff-m1.patch",
			"report=.workflow/reports/spec-audit-1.json",
			"retry=1",
			"diag=build failed on line 42",
			"log=.workflow/logs/dev-m1.log",
		} {
			if !strings.Contains(overridden, want) {
				t.Errorf("overridden output missing %q: %q", want, overridden)
			}
		}

		fallback, err := loader.Render("architecture.tmpl", ctxData)
		if err != nil {
			t.Fatalf("Render fallback architecture.tmpl failed: %v", err)
		}
		if strings.TrimSpace(fallback) == "" {
			t.Errorf("fallback architecture.tmpl returned empty output")
		}
		if strings.Contains(fallback, marker) {
			t.Errorf("fallback architecture.tmpl unexpectedly contained override marker")
		}
	})

	t.Run("invalid_override_template_syntax", func(t *testing.T) {
		overrideDir := t.TempDir()
		writeFile(t, filepath.Join(overrideDir, "spec_audit.tmpl"), "{{ .Unclosed", 0o644)
		if _, err := prompts.NewLoader(overrideDir); err == nil {
			t.Fatalf("expected error for invalid template syntax, got nil")
		}
	})
}

func TestSchemaPromptsAgyPromptsBudgetAndTruncation(t *testing.T) {
	t.Run("truncates_512k_diagnostics_on_utf8_boundary", func(t *testing.T) {
		overrideDir := t.TempDir()
		writeFile(t, filepath.Join(overrideDir, "dev_milestone.tmpl"), "{{.RetryDiagnostics}}", 0o644)

		loader, err := prompts.NewLoader(overrideDir)
		if err != nil {
			t.Fatalf("NewLoader failed: %v", err)
		}

		fullLogPath := ".workflow/logs/dev-m1.log"
		largeDiag := "ab" + strings.Repeat("中", 200000)
		if len(largeDiag) <= 512*1024 {
			t.Fatalf("test fixture too small: %d bytes", len(largeDiag))
		}

		rendered, err := loader.Render("dev_milestone.tmpl", prompts.Context{
			RetryAttempt:     1,
			RetryDiagnostics: largeDiag,
			FullLogPath:      fullLogPath,
		})
		if err != nil {
			t.Fatalf("Render failed: %v", err)
		}
		if len(rendered) == 0 {
			t.Fatalf("rendered diagnostics unexpectedly empty")
		}
		if len(rendered) > 16384 {
			t.Errorf("len(rendered diagnostics) = %d, want <= 16384", len(rendered))
		}
		if !utf8.ValidString(rendered) {
			t.Errorf("truncated diagnostics is not valid UTF-8")
		}
		if !strings.Contains(rendered, fullLogPath) {
			t.Errorf("truncated diagnostics missing FullLogPath %q", fullLogPath)
		}
	})

	t.Run("enforces_32k_total_prompt_cap", func(t *testing.T) {
		overrideDir := t.TempDir()
		writeFile(t, filepath.Join(overrideDir, "architecture.tmpl"), strings.Repeat("a", 32768), 0o644)
		writeFile(t, filepath.Join(overrideDir, "planning.tmpl"), strings.Repeat("a", 32769), 0o644)

		loader, err := prompts.NewLoader(overrideDir)
		if err != nil {
			t.Fatalf("NewLoader failed: %v", err)
		}

		exact, err := loader.Render("architecture.tmpl", prompts.Context{})
		if err != nil {
			t.Fatalf("expected 32768-byte prompt to succeed, got: %v", err)
		}
		if len(exact) != 32768 {
			t.Errorf("len(exact) = %d, want 32768", len(exact))
		}

		if _, err := loader.Render("planning.tmpl", prompts.Context{}); err == nil {
			t.Fatalf("expected 32769-byte prompt to fail, got nil")
		} else {
			var exitErr *model.ExitError
			if errors.As(err, &exitErr) && exitErr.Code != 1 {
				t.Errorf("ExitError code = %d, want 1", exitErr.Code)
			}
		}
	})
}

func TestSchemaPromptsAgyExtractStructuredJSON(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "structured_output_object_beats_result",
			input: `{"structured_output":{"winner":"so"},"result":{"winner":"res"}}`,
			want:  `{"winner":"so"}`,
		},
		{
			name:  "structured_output_stringified_json",
			input: `{"structured_output":"{\"winner\":\"so-str\"}","result":{"winner":"res"}}`,
			want:  `{"winner":"so-str"}`,
		},
		{
			name:  "null_structured_output_falls_back_to_result_object",
			input: `{"structured_output":null,"result":{"winner":"res"}}`,
			want:  `{"winner":"res"}`,
		},
		{
			name:  "result_stringified_json",
			input: `{"result":"{\"winner\":\"res-str\"}"}`,
			want:  `{"winner":"res-str"}`,
		},
		{
			name:  "null_result_falls_back_to_top_level",
			input: `{"status":"pass","result":null}`,
			want:  `{"status":"pass","result":null}`,
		},
		{
			name:  "top_level_object_direct",
			input: `{"status":"pass","blockers":[],"nits":[]}`,
			want:  `{"status":"pass","blockers":[],"nits":[]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := agy.ExtractStructuredJSON([]byte(tc.input))
			if err != nil {
				t.Fatalf("ExtractStructuredJSON failed: %v", err)
			}
			var gotVal, wantVal any
			if err := json.Unmarshal(got, &gotVal); err != nil {
				t.Fatalf("extracted bytes not valid JSON: %v (%q)", err, string(got))
			}
			if err := json.Unmarshal([]byte(tc.want), &wantVal); err != nil {
				t.Fatalf("want bytes not valid JSON: %v", err)
			}
			gotNorm, _ := json.Marshal(gotVal)
			wantNorm, _ := json.Marshal(wantVal)
			if !bytes.Equal(gotNorm, wantNorm) {
				t.Errorf("got %s, want %s", gotNorm, wantNorm)
			}
		})
	}

	invalidCases := []struct {
		name  string
		input string
	}{
		{"invalid_json", `not json`},
		{"top_level_array", `[1,2,3]`},
		{"top_level_string", `"hello"`},
		{"invalid_stringified_result", `{"result":"not json"}`},
		{"invalid_stringified_structured_output", `{"structured_output":"{broken"}`},
	}

	for _, tc := range invalidCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			if _, err := agy.ExtractStructuredJSON([]byte(tc.input)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func readTraceArgs(t *testing.T, tracePath string) (string, []string) {
	t.Helper()
	data, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatalf("read trace %s: %v", tracePath, err)
	}
	parts := bytes.Split(data, []byte{0})
	if len(parts) < 2 {
		t.Fatalf("trace file malformed: %q", string(data))
	}
	cwd := string(parts[0])
	var args []string
	for _, p := range parts[1:] {
		if len(p) == 0 {
			continue
		}
		args = append(args, string(p))
	}
	return cwd, args
}

func flagValue(args []string, flag string) (string, bool) {
	for i := 0; i < len(args); i++ {
		if args[i] == flag && i+1 < len(args) {
			return args[i+1], true
		}
		if strings.HasPrefix(args[i], flag+"=") {
			return strings.TrimPrefix(args[i], flag+"="), true
		}
	}
	return "", false
}

func hasFlag(args []string, flag string) bool {
	return slices.Contains(args, flag)
}

func assertNoForbiddenSessionFlags(t *testing.T, args []string) {
	t.Helper()
	for _, forbidden := range []string{"-c", "--continue", "-r", "--conversation", "--resume"} {
		for _, arg := range args {
			if arg == forbidden || strings.HasPrefix(arg, forbidden+"=") {
				t.Errorf("forbidden session flag %q passed in args: %v", arg, args)
			}
		}
	}
}

func TestSchemaPromptsAgyClientInvokeFlags(t *testing.T) {
	t.Run("plan_mode_with_no_server_and_model", func(t *testing.T) {
		projectDir := t.TempDir()
		tracePath := filepath.Join(t.TempDir(), "trace.bin")
		logPath := filepath.Join(projectDir, ".workflow", "logs", "audit.log")
		agyLogPath := filepath.Join(projectDir, ".workflow", "logs", "audit.agy.log")
		schemaPath := filepath.Join(projectDir, ".workflow", "schemas", "audit_report.schema.json")
		writeFile(t, schemaPath, `{}`, 0o644)
		if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
			t.Fatalf("mkdir logs: %v", err)
		}

		mockAgy := writeMockAgy(t, `printf '%s\0' "$PWD" "$@" > "`+tracePath+`"
printf '%s\n' '{"structured_output":{"status":"pass","blockers":[],"nits":[]}}'`)

		cfg := cli.Config{
			ProjectDir:  projectDir,
			StepTimeout: 2 * time.Minute,
			AgyBin:      mockAgy,
			AgyNoServer: true,
			AgySandbox:  true,
		}

		client := agy.NewClient(cfg)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		outcome, err := client.Invoke(ctx, agy.CallRequest{
			StepName:   "audit",
			Mode:       agy.ModePlan,
			Effort:     "high",
			Model:      "audit-model",
			Prompt:     "check spec carefully",
			SchemaPath: schemaPath,
			LogPath:    logPath,
			AgyLogPath: agyLogPath,
		})
		if err != nil {
			t.Fatalf("Invoke failed: %v", err)
		}
		if outcome.ExitClass != "ok" || outcome.ExitCode != 0 {
			t.Fatalf("outcome = (class=%q, code=%d), want (ok, 0)", outcome.ExitClass, outcome.ExitCode)
		}
		if !bytes.Contains(outcome.RawJSON, []byte(`"status":"pass"`)) {
			t.Errorf("unexpected RawJSON: %s", string(outcome.RawJSON))
		}

		cwd, args := readTraceArgs(t, tracePath)
		if cwd != projectDir {
			t.Errorf("cwd = %q, want %q", cwd, projectDir)
		}
		assertNoForbiddenSessionFlags(t, args)

		if !hasFlag(args, "--disable-slash-commands") {
			t.Errorf("missing --disable-slash-commands in %v", args)
		}
		if !hasFlag(args, "--no-server") {
			t.Errorf("missing --no-server in %v", args)
		}
		if hasFlag(args, "--dangerously-skip-permissions") {
			t.Errorf("unexpected --dangerously-skip-permissions in plan mode: %v", args)
		}
		if hasFlag(args, "--sandbox") {
			t.Errorf("unexpected --sandbox in plan mode: %v", args)
		}
		checks := map[string]string{
			"-p":              "check spec carefully",
			"--mode":          "plan",
			"--effort":        "high",
			"--model":         "audit-model",
			"--print-timeout": "2m0s",
			"--log-file":      agyLogPath,
			"--output-format": "json",
			"--json-schema":   schemaPath,
		}
		for flag, want := range checks {
			got, ok := flagValue(args, flag)
			if !ok || got != want {
				t.Errorf("flag %s = (%q, ok=%v), want (%q, ok=true) in %v", flag, got, ok, want, args)
			}
		}
	})

	t.Run("auto_mode_with_sandbox_and_without_no_server_or_model", func(t *testing.T) {
		projectDir := t.TempDir()
		tracePath := filepath.Join(t.TempDir(), "trace.bin")
		logPath := filepath.Join(projectDir, ".workflow", "logs", "dev.log")
		agyLogPath := filepath.Join(projectDir, ".workflow", "logs", "dev.agy.log")
		if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
			t.Fatalf("mkdir logs: %v", err)
		}

		mockAgy := writeMockAgy(t, `printf '%s\0' "$PWD" "$@" > "`+tracePath+`"`)

		cfg := cli.Config{
			ProjectDir:  projectDir,
			StepTimeout: 30 * time.Second,
			AgyBin:      mockAgy,
			AgyNoServer: false,
			AgySandbox:  true,
		}

		client := agy.NewClient(cfg)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		outcome, err := client.Invoke(ctx, agy.CallRequest{
			StepName:   "dev",
			Mode:       agy.ModeAuto,
			Effort:     "medium",
			Model:      "",
			Prompt:     "implement m1",
			LogPath:    logPath,
			AgyLogPath: agyLogPath,
		})
		if err != nil {
			t.Fatalf("Invoke failed: %v", err)
		}
		if outcome.ExitClass != "ok" {
			t.Fatalf("ExitClass = %q, want ok", outcome.ExitClass)
		}

		_, args := readTraceArgs(t, tracePath)
		assertNoForbiddenSessionFlags(t, args)

		if hasFlag(args, "--no-server") {
			t.Errorf("unexpected --no-server when AgyNoServer=false: %v", args)
		}
		if _, ok := flagValue(args, "--model"); ok {
			t.Errorf("unexpected --model when Model is empty: %v", args)
		}
		if !hasFlag(args, "--dangerously-skip-permissions") {
			t.Errorf("missing --dangerously-skip-permissions in auto mode: %v", args)
		}
		if !hasFlag(args, "--sandbox") {
			t.Errorf("missing --sandbox when AgySandbox=true: %v", args)
		}
		if got, ok := flagValue(args, "--mode"); !ok || got != "auto" {
			t.Errorf("--mode = (%q, %v), want (auto, true)", got, ok)
		}
		if got, ok := flagValue(args, "--print-timeout"); !ok || got != "30s" {
			t.Errorf("--print-timeout = (%q, %v), want (30s, true)", got, ok)
		}
	})

	t.Run("auto_mode_without_sandbox", func(t *testing.T) {
		projectDir := t.TempDir()
		tracePath := filepath.Join(t.TempDir(), "trace.bin")
		logPath := filepath.Join(projectDir, ".workflow", "logs", "dev.log")
		agyLogPath := filepath.Join(projectDir, ".workflow", "logs", "dev.agy.log")
		if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
			t.Fatalf("mkdir logs: %v", err)
		}

		mockAgy := writeMockAgy(t, `printf '%s\0' "$PWD" "$@" > "`+tracePath+`"`)

		cfg := cli.Config{
			ProjectDir:  projectDir,
			StepTimeout: 10 * time.Second,
			AgyBin:      mockAgy,
			AgyNoServer: true,
			AgySandbox:  false,
		}

		client := agy.NewClient(cfg)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		if _, err := client.Invoke(ctx, agy.CallRequest{
			StepName:   "dev",
			Mode:       agy.ModeAuto,
			Effort:     "low",
			Prompt:     "implement m1",
			LogPath:    logPath,
			AgyLogPath: agyLogPath,
		}); err != nil {
			t.Fatalf("Invoke failed: %v", err)
		}

		_, args := readTraceArgs(t, tracePath)
		assertNoForbiddenSessionFlags(t, args)
		if hasFlag(args, "--sandbox") {
			t.Errorf("unexpected --sandbox when AgySandbox=false: %v", args)
		}
	})
}

func TestSchemaPromptsAgyClientExitClassification(t *testing.T) {
	newReq := func(t *testing.T, projectDir, schemaPath string) agy.CallRequest {
		t.Helper()
		logDir := filepath.Join(projectDir, ".workflow", "logs")
		if err := os.MkdirAll(logDir, 0o755); err != nil {
			t.Fatalf("mkdir logs: %v", err)
		}
		return agy.CallRequest{
			StepName:   "classify",
			Mode:       agy.ModePlan,
			Effort:     "high",
			Prompt:     "test prompt",
			SchemaPath: schemaPath,
			LogPath:    filepath.Join(logDir, "classify.log"),
			AgyLogPath: filepath.Join(logDir, "classify.agy.log"),
		}
	}

	t.Run("schema_on_invalid_json_exit_zero", func(t *testing.T) {
		projectDir := t.TempDir()
		schemaPath := filepath.Join(projectDir, ".workflow", "schemas", "audit_report.schema.json")
		writeFile(t, schemaPath, `{}`, 0o644)
		mockAgy := writeMockAgy(t, `printf 'not valid json\n'`)

		client := agy.NewClient(cli.Config{
			ProjectDir:  projectDir,
			StepTimeout: 5 * time.Second,
			AgyBin:      mockAgy,
			AgyNoServer: true,
		})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		outcome, err := client.Invoke(ctx, newReq(t, projectDir, schemaPath))
		if err != nil {
			t.Fatalf("Invoke returned unexpected error: %v", err)
		}
		if outcome.ExitClass != "schema" {
			t.Errorf("ExitClass = %q, want schema", outcome.ExitClass)
		}
	})

	t.Run("crash_on_generic_nonzero_exit", func(t *testing.T) {
		projectDir := t.TempDir()
		mockAgy := writeMockAgy(t, `echo "upstream HTTP 502 bad gateway" >&2; exit 1`)

		client := agy.NewClient(cli.Config{
			ProjectDir:  projectDir,
			StepTimeout: 5 * time.Second,
			AgyBin:      mockAgy,
			AgyNoServer: true,
		})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		outcome, err := client.Invoke(ctx, newReq(t, projectDir, ""))
		if err != nil {
			t.Fatalf("Invoke returned unexpected error: %v", err)
		}
		if outcome.ExitClass != "crash" {
			t.Errorf("ExitClass = %q, want crash", outcome.ExitClass)
		}
		if outcome.ExitCode == 0 {
			t.Errorf("ExitCode = 0, want non-zero for crash")
		}
	})

	authCases := []struct {
		name   string
		script string
	}{
		{"stderr_not_logged_in", `echo "ERROR: Not Logged In" >&2; exit 1`},
		{"stdout_http_429_rate_limit", `echo "HTTP 429 rate limit exceeded"; exit 1`},
		{"stderr_authentication", `echo "Authentication failed" >&2; exit 1`},
		{"stderr_unauthorized_http_401", `echo "HTTP 401 UNAUTHORIZED" >&2; exit 1`},
		{"stderr_usage_limit", `echo "Usage Limit reached" >&2; exit 1`},
		{"agy_log_quota_and_login", `log=""
prev=""
for a in "$@"; do
  if [ "$prev" = "--log-file" ]; then log="$a"; fi
  prev="$a"
done
if [ -n "$log" ]; then
  printf 'quota exhausted, run agy login\n' >> "$log"
fi
echo "generic failure" >&2
exit 1`},
	}

	for _, tc := range authCases {
		t.Run("auth_"+tc.name, func(t *testing.T) {
			projectDir := t.TempDir()
			mockAgy := writeMockAgy(t, tc.script)

			client := agy.NewClient(cli.Config{
				ProjectDir:  projectDir,
				StepTimeout: 5 * time.Second,
				AgyBin:      mockAgy,
				AgyNoServer: true,
			})
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			outcome, err := client.Invoke(ctx, newReq(t, projectDir, ""))
			if err != nil {
				t.Fatalf("Invoke returned unexpected error: %v", err)
			}
			if outcome.ExitClass != "auth" {
				t.Errorf("ExitClass = %q, want auth (diag=%q)", outcome.ExitClass, outcome.Diagnostic)
			}
			if outcome.ExitCode == 0 {
				t.Errorf("ExitCode = 0, want non-zero for auth")
			}
		})
	}

	t.Run("timeout_takes_priority_over_auth", func(t *testing.T) {
		projectDir := t.TempDir()
		mockAgy := writeMockAgy(t, `echo "not logged in" >&2; exec sleep 30`)

		client := agy.NewClient(cli.Config{
			ProjectDir:  projectDir,
			StepTimeout: 150 * time.Millisecond,
			AgyBin:      mockAgy,
			AgyNoServer: true,
		})
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()

		outcome, err := client.Invoke(ctx, newReq(t, projectDir, ""))
		if err != nil {
			t.Fatalf("Invoke returned unexpected error: %v", err)
		}
		if outcome.ExitClass != "timeout" {
			t.Errorf("ExitClass = %q, want timeout (diag=%q)", outcome.ExitClass, outcome.Diagnostic)
		}
	})
}

func TestSchemaPromptsAgyRealCLIEnvelopeAndPlanSettings(t *testing.T) {
	t.Run("extracts_response_wrapper_stringified_json", func(t *testing.T) {
		raw := []byte(`{"conversation_id":"abc","status":"SUCCESS","response":"{\"status\":\"pass\",\"blockers\":[],\"nits\":[]}","denied_actions":[]}`)
		got, err := agy.ExtractStructuredJSON(raw)
		if err != nil {
			t.Fatalf("ExtractStructuredJSON failed: %v", err)
		}
		if string(got) != `{"status":"pass","blockers":[],"nits":[]}` {
			t.Errorf("got %s, want {\"status\":\"pass\",\"blockers\":[],\"nits\":[]}", string(got))
		}
	})

	t.Run("denied_actions_classified_as_crash_with_details", func(t *testing.T) {
		projectDir := t.TempDir()
		logDir := filepath.Join(projectDir, ".workflow", "logs")
		if err := os.MkdirAll(logDir, 0o755); err != nil {
			t.Fatalf("mkdir logs: %v", err)
		}
		schemaPath := filepath.Join(projectDir, ".workflow", "schemas", "audit_report.schema.json")
		writeFile(t, schemaPath, `{}`, 0o644)

		mockAgy := writeMockAgy(t, `printf '%s\n' '{"conversation_id":"3d1bc626","status":"SUCCESS","response":"","denied_actions":[{"action":"command","display_name":"Bash"}]}'`)

		client := agy.NewClient(cli.Config{
			ProjectDir:  projectDir,
			StepTimeout: 5 * time.Second,
			AgyBin:      mockAgy,
			AgyNoServer: true,
		})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		outcome, err := client.Invoke(ctx, agy.CallRequest{
			StepName:   "audit",
			Mode:       agy.ModePlan,
			Effort:     "high",
			Prompt:     "audit spec",
			SchemaPath: schemaPath,
			LogPath:    filepath.Join(logDir, "audit.log"),
			AgyLogPath: filepath.Join(logDir, "audit.agy.log"),
		})
		if err != nil {
			t.Fatalf("Invoke returned unexpected error: %v", err)
		}
		if outcome.ExitClass != "crash" {
			t.Errorf("ExitClass = %q, want crash (diag=%q)", outcome.ExitClass, outcome.Diagnostic)
		}
		if !strings.Contains(outcome.Diagnostic, "command (Bash)") {
			t.Errorf("Diagnostic = %q, want denied action detail 'command (Bash)'", outcome.Diagnostic)
		}
	})

	t.Run("plan_mode_passes_valid_settings_json", func(t *testing.T) {
		projectDir := t.TempDir()
		tracePath := filepath.Join(t.TempDir(), "trace.bin")
		logDir := filepath.Join(projectDir, ".workflow", "logs")
		if err := os.MkdirAll(logDir, 0o755); err != nil {
			t.Fatalf("mkdir logs: %v", err)
		}
		mockAgy := writeMockAgy(t, `printf '%s\0' "$PWD" "$@" > "`+tracePath+`"`)

		client := agy.NewClient(cli.Config{
			ProjectDir:  projectDir,
			StepTimeout: 5 * time.Second,
			AgyBin:      mockAgy,
			AgyNoServer: true,
		})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		if _, err := client.Invoke(ctx, agy.CallRequest{
			StepName:   "audit",
			Mode:       agy.ModePlan,
			Effort:     "high",
			Prompt:     "audit spec",
			LogPath:    filepath.Join(logDir, "audit.log"),
			AgyLogPath: filepath.Join(logDir, "audit.agy.log"),
		}); err != nil {
			t.Fatalf("Invoke failed: %v", err)
		}

		_, args := readTraceArgs(t, tracePath)
		rawSettings, ok := flagValue(args, "--settings")
		if !ok {
			t.Fatalf("missing --settings flag in plan mode args: %v", args)
		}
		var parsed struct {
			Permissions struct {
				Allow []string `json:"allow"`
				Deny  []string `json:"deny"`
			} `json:"permissions"`
		}
		if err := json.Unmarshal([]byte(rawSettings), &parsed); err != nil {
			t.Fatalf("invalid --settings JSON %q: %v", rawSettings, err)
		}
		if len(parsed.Permissions.Allow) == 0 || len(parsed.Permissions.Deny) == 0 {
			t.Errorf("expected non-empty permissions allow and deny lists, got %+v", parsed.Permissions)
		}
	})

	t.Run("parses_large_structured_stdout_over_16kib", func(t *testing.T) {
		projectDir := t.TempDir()
		logDir := filepath.Join(projectDir, ".workflow", "logs")
		if err := os.MkdirAll(logDir, 0o755); err != nil {
			t.Fatalf("mkdir logs: %v", err)
		}
		schemaPath := filepath.Join(projectDir, ".workflow", "schemas", "audit_report.schema.json")
		writeFile(t, schemaPath, `{}`, 0o644)

		bigIssue := strings.Repeat("detailed blocker description ", 900)
		payloadObj := map[string]any{
			"conversation_id": "big-conv",
			"status":          "fail",
			"structured_output": map[string]any{
				"status": "fail",
				"blockers": []map[string]string{{
					"id":           "B-001",
					"category":     "ambiguity",
					"location":     "Section 1",
					"issue":        bigIssue,
					"required_fix": "Clarify requirement.",
				}},
				"nits": []string{"Minor wording cleanup."},
			},
		}
		payloadBytes, err := json.Marshal(payloadObj)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		if len(payloadBytes) <= 16*1024 {
			t.Fatalf("expected payload > 16 KiB, got %d", len(payloadBytes))
		}
		payloadPath := filepath.Join(t.TempDir(), "big-stdout.json")
		writeFile(t, payloadPath, string(payloadBytes)+"\n", 0o644)

		mockAgy := writeMockAgy(t, "echo 'warning: --mode plan has no effect while slash command expansion is disabled.' >&2\ncat '"+payloadPath+"'\n")

		client := agy.NewClient(cli.Config{
			ProjectDir:  projectDir,
			StepTimeout: 5 * time.Second,
			AgyBin:      mockAgy,
			AgyNoServer: true,
		})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		outcome, err := client.Invoke(ctx, agy.CallRequest{
			StepName:   "audit",
			Mode:       agy.ModePlan,
			Effort:     "high",
			Prompt:     "audit spec",
			SchemaPath: schemaPath,
			LogPath:    filepath.Join(logDir, "spec-audit-1.log"),
			AgyLogPath: filepath.Join(logDir, "spec-audit-1.agy.log"),
		})
		if err != nil {
			t.Fatalf("Invoke returned unexpected error: %v", err)
		}
		if outcome.ExitClass != "ok" {
			t.Fatalf("ExitClass = %q, want ok (diag=%q)", outcome.ExitClass, outcome.Diagnostic)
		}
		if !bytes.Contains(outcome.RawJSON, []byte(`"id":"B-001"`)) {
			t.Errorf("RawJSON missing B-001: %s", string(outcome.RawJSON[:min(len(outcome.RawJSON), 200)]))
		}
	})
}
