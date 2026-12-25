package schema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/rlpratyoosh/keel/internal/model"
)

const (
	emDash = '\u2014'
	enDash = '\u2013'
)

var (
	validAuditCategories = map[string]bool{
		"contradiction":        true,
		"ambiguity":            true,
		"missing_failure_mode": true,
		"non_determinism":      true,
		"scope_creep":          true,
		"spec_drift":           true,
		"security":             true,
	}
	milestoneTagPattern = regexp.MustCompile(`^m[0-9]+$`)
)

func ValidateAuditReport(raw []byte) (model.AuditReport, error) {
	obj, err := parseStrictObject(raw)
	if err != nil {
		return model.AuditReport{}, fmt.Errorf("audit_report: %w", err)
	}
	if err := requireExactKeys(obj, "status", "blockers", "nits"); err != nil {
		return model.AuditReport{}, fmt.Errorf("audit_report: %w", err)
	}

	status, err := decodeString(obj["status"])
	if err != nil {
		return model.AuditReport{}, fmt.Errorf("audit_report.status: %w", err)
	}
	if status != "pass" && status != "fail" {
		return model.AuditReport{}, fmt.Errorf("audit_report.status: invalid value %q", status)
	}

	rawBlockers, err := decodeArray(obj["blockers"])
	if err != nil {
		return model.AuditReport{}, fmt.Errorf("audit_report.blockers: %w", err)
	}
	blockers := make([]model.Blocker, len(rawBlockers))
	for i, item := range rawBlockers {
		bObj, err := parseStrictObject(item)
		if err != nil {
			return model.AuditReport{}, fmt.Errorf("audit_report.blockers[%d]: %w", i, err)
		}
		if err := requireExactKeys(bObj, "id", "category", "location", "issue", "required_fix"); err != nil {
			return model.AuditReport{}, fmt.Errorf("audit_report.blockers[%d]: %w", i, err)
		}
		id, err := decodeNonEmptyString(bObj["id"])
		if err != nil {
			return model.AuditReport{}, fmt.Errorf("audit_report.blockers[%d].id: %w", i, err)
		}
		category, err := decodeString(bObj["category"])
		if err != nil {
			return model.AuditReport{}, fmt.Errorf("audit_report.blockers[%d].category: %w", i, err)
		}
		if !validAuditCategories[category] {
			return model.AuditReport{}, fmt.Errorf("audit_report.blockers[%d].category: invalid value %q", i, category)
		}
		location, err := decodeNonEmptyString(bObj["location"])
		if err != nil {
			return model.AuditReport{}, fmt.Errorf("audit_report.blockers[%d].location: %w", i, err)
		}
		issue, err := decodeNonEmptyString(bObj["issue"])
		if err != nil {
			return model.AuditReport{}, fmt.Errorf("audit_report.blockers[%d].issue: %w", i, err)
		}
		requiredFix, err := decodeNonEmptyString(bObj["required_fix"])
		if err != nil {
			return model.AuditReport{}, fmt.Errorf("audit_report.blockers[%d].required_fix: %w", i, err)
		}
		blockers[i] = model.Blocker{
			ID:          id,
			Category:    category,
			Location:    location,
			Issue:       issue,
			RequiredFix: requiredFix,
		}
	}

	rawNits, err := decodeArray(obj["nits"])
	if err != nil {
		return model.AuditReport{}, fmt.Errorf("audit_report.nits: %w", err)
	}
	nits := make([]string, len(rawNits))
	for i, item := range rawNits {
		nit, err := decodeString(item)
		if err != nil {
			return model.AuditReport{}, fmt.Errorf("audit_report.nits[%d]: %w", i, err)
		}
		nits[i] = nit
	}

	return model.AuditReport{
		Status:   status,
		Blockers: blockers,
		Nits:     nits,
	}, nil
}

func ValidateMilestones(raw []byte) (model.MilestonesManifest, error) {
	obj, err := parseStrictObject(raw)
	if err != nil {
		return model.MilestonesManifest{}, fmt.Errorf("milestones: %w", err)
	}
	if err := requireExactKeys(obj, "build_cmd", "lint_cmd", "test_compile_cmd", "full_test_cmd", "milestones"); err != nil {
		return model.MilestonesManifest{}, fmt.Errorf("milestones: %w", err)
	}

	buildCmd, err := decodeNonEmptyString(obj["build_cmd"])
	if err != nil {
		return model.MilestonesManifest{}, fmt.Errorf("milestones.build_cmd: %w", err)
	}
	lintCmd, err := decodeString(obj["lint_cmd"])
	if err != nil {
		return model.MilestonesManifest{}, fmt.Errorf("milestones.lint_cmd: %w", err)
	}
	testCompileCmd, err := decodeNonEmptyString(obj["test_compile_cmd"])
	if err != nil {
		return model.MilestonesManifest{}, fmt.Errorf("milestones.test_compile_cmd: %w", err)
	}
	fullTestCmd, err := decodeNonEmptyString(obj["full_test_cmd"])
	if err != nil {
		return model.MilestonesManifest{}, fmt.Errorf("milestones.full_test_cmd: %w", err)
	}

	rawMilestones, err := decodeArray(obj["milestones"])
	if err != nil {
		return model.MilestonesManifest{}, fmt.Errorf("milestones.milestones: %w", err)
	}
	if len(rawMilestones) == 0 {
		return model.MilestonesManifest{}, fmt.Errorf("milestones.milestones: must contain at least 1 item")
	}

	milestones := make([]model.Milestone, len(rawMilestones))
	for i, item := range rawMilestones {
		mObj, err := parseStrictObject(item)
		if err != nil {
			return model.MilestonesManifest{}, fmt.Errorf("milestones.milestones[%d]: %w", i, err)
		}
		if err := requireExactKeys(mObj, "id", "tag", "title", "test_cmd", "commit_summary"); err != nil {
			return model.MilestonesManifest{}, fmt.Errorf("milestones.milestones[%d]: %w", i, err)
		}

		id, err := decodeInt(mObj["id"])
		if err != nil {
			return model.MilestonesManifest{}, fmt.Errorf("milestones.milestones[%d].id: %w", i, err)
		}
		expectedID := i + 1
		if id != expectedID {
			return model.MilestonesManifest{}, fmt.Errorf("milestones.milestones[%d].id: got %d, want sequential %d", i, id, expectedID)
		}

		tag, err := decodeString(mObj["tag"])
		if err != nil {
			return model.MilestonesManifest{}, fmt.Errorf("milestones.milestones[%d].tag: %w", i, err)
		}
		expectedTag := fmt.Sprintf("m%d", id)
		if !milestoneTagPattern.MatchString(tag) || tag != expectedTag {
			return model.MilestonesManifest{}, fmt.Errorf("milestones.milestones[%d].tag: got %q, want %q", i, tag, expectedTag)
		}

		title, err := decodeNonEmptyString(mObj["title"])
		if err != nil {
			return model.MilestonesManifest{}, fmt.Errorf("milestones.milestones[%d].title: %w", i, err)
		}
		if strings.ContainsAny(title, "\r\n") {
			return model.MilestonesManifest{}, fmt.Errorf("milestones.milestones[%d].title: must be single-line", i)
		}

		testCmd, err := decodeNonEmptyString(mObj["test_cmd"])
		if err != nil {
			return model.MilestonesManifest{}, fmt.Errorf("milestones.milestones[%d].test_cmd: %w", i, err)
		}

		commitSummary, err := decodeString(mObj["commit_summary"])
		if err != nil {
			return model.MilestonesManifest{}, fmt.Errorf("milestones.milestones[%d].commit_summary: %w", i, err)
		}
		summaryLen := utf8.RuneCountInString(commitSummary)
		if summaryLen < 3 || summaryLen > 45 {
			return model.MilestonesManifest{}, fmt.Errorf("milestones.milestones[%d].commit_summary: length %d outside 3..45", i, summaryLen)
		}
		if strings.ContainsAny(commitSummary, "\r\n") {
			return model.MilestonesManifest{}, fmt.Errorf("milestones.milestones[%d].commit_summary: must be single-line", i)
		}
		if commitSummary != strings.ToLower(commitSummary) {
			return model.MilestonesManifest{}, fmt.Errorf("milestones.milestones[%d].commit_summary: must be lowercase", i)
		}
		if strings.HasSuffix(commitSummary, ".") {
			return model.MilestonesManifest{}, fmt.Errorf("milestones.milestones[%d].commit_summary: must not end with a period", i)
		}
		if strings.ContainsRune(commitSummary, emDash) || strings.ContainsRune(commitSummary, enDash) {
			return model.MilestonesManifest{}, fmt.Errorf("milestones.milestones[%d].commit_summary: must not contain long dashes", i)
		}

		milestones[i] = model.Milestone{
			ID:            id,
			Tag:           tag,
			Title:         title,
			TestCmd:       testCmd,
			CommitSummary: commitSummary,
		}
	}

	return model.MilestonesManifest{
		BuildCmd:       buildCmd,
		LintCmd:        lintCmd,
		TestCompileCmd: testCompileCmd,
		FullTestCmd:    fullTestCmd,
		Milestones:     milestones,
	}, nil
}

func ValidateRulesDoc(raw []byte) (model.RulesDoc, error) {
	obj, err := parseStrictObject(raw)
	if err != nil {
		return model.RulesDoc{}, fmt.Errorf("rules_doc: %w", err)
	}
	if err := requireExactKeys(obj, "project_rules"); err != nil {
		return model.RulesDoc{}, fmt.Errorf("rules_doc: %w", err)
	}

	rawRules, err := decodeArray(obj["project_rules"])
	if err != nil {
		return model.RulesDoc{}, fmt.Errorf("rules_doc.project_rules: %w", err)
	}
	if len(rawRules) < 1 || len(rawRules) > 25 {
		return model.RulesDoc{}, fmt.Errorf("rules_doc.project_rules: length %d outside 1..25", len(rawRules))
	}

	rules := make([]string, len(rawRules))
	for i, item := range rawRules {
		rule, err := decodeNonEmptyString(item)
		if err != nil {
			return model.RulesDoc{}, fmt.Errorf("rules_doc.project_rules[%d]: %w", i, err)
		}
		rules[i] = rule
	}

	return model.RulesDoc{ProjectRules: rules}, nil
}

func ValidateMilestoneReport(raw []byte) (model.MilestoneReport, error) {
	obj, err := parseStrictObject(raw)
	if err != nil {
		return model.MilestoneReport{}, fmt.Errorf("milestone_report: %w", err)
	}
	if err := requireExactKeys(obj, "summary", "key_files", "contracts_and_decisions"); err != nil {
		return model.MilestoneReport{}, fmt.Errorf("milestone_report: %w", err)
	}

	summary, err := decodeNonEmptyString(obj["summary"])
	if err != nil {
		return model.MilestoneReport{}, fmt.Errorf("milestone_report.summary: %w", err)
	}

	rawKeyFiles, err := decodeArray(obj["key_files"])
	if err != nil {
		return model.MilestoneReport{}, fmt.Errorf("milestone_report.key_files: %w", err)
	}
	keyFiles := make([]model.KeyFile, len(rawKeyFiles))
	for i, item := range rawKeyFiles {
		kfObj, err := parseStrictObject(item)
		if err != nil {
			return model.MilestoneReport{}, fmt.Errorf("milestone_report.key_files[%d]: %w", i, err)
		}
		if err := requireExactKeys(kfObj, "path", "responsibility"); err != nil {
			return model.MilestoneReport{}, fmt.Errorf("milestone_report.key_files[%d]: %w", i, err)
		}
		path, err := decodeNonEmptyString(kfObj["path"])
		if err != nil {
			return model.MilestoneReport{}, fmt.Errorf("milestone_report.key_files[%d].path: %w", i, err)
		}
		responsibility, err := decodeNonEmptyString(kfObj["responsibility"])
		if err != nil {
			return model.MilestoneReport{}, fmt.Errorf("milestone_report.key_files[%d].responsibility: %w", i, err)
		}
		keyFiles[i] = model.KeyFile{
			Path:           path,
			Responsibility: responsibility,
		}
	}

	rawContracts, err := decodeArray(obj["contracts_and_decisions"])
	if err != nil {
		return model.MilestoneReport{}, fmt.Errorf("milestone_report.contracts_and_decisions: %w", err)
	}
	if len(rawContracts) == 0 {
		return model.MilestoneReport{}, fmt.Errorf("milestone_report.contracts_and_decisions: must contain at least 1 item")
	}
	contracts := make([]string, len(rawContracts))
	for i, item := range rawContracts {
		c, err := decodeNonEmptyString(item)
		if err != nil {
			return model.MilestoneReport{}, fmt.Errorf("milestone_report.contracts_and_decisions[%d]: %w", i, err)
		}
		contracts[i] = c
	}

	return model.MilestoneReport{
		Summary:               summary,
		KeyFiles:              keyFiles,
		ContractsAndDecisions: contracts,
	}, nil
}

func parseStrictObject(raw []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return nil, fmt.Errorf("expected JSON object")
	}

	out := make(map[string]json.RawMessage)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("invalid object key: %w", err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, fmt.Errorf("expected string object key")
		}
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("duplicate key %q", key)
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, fmt.Errorf("invalid value for key %q: %w", key, err)
		}
		out[key] = bytes.TrimSpace(val)
	}

	endTok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("invalid object terminator: %w", err)
	}
	if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
		return nil, fmt.Errorf("expected closing brace")
	}

	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("unexpected trailing data")
	}
	return out, nil
}

func requireExactKeys(obj map[string]json.RawMessage, required ...string) error {
	allowed := make(map[string]bool, len(required))
	for _, k := range required {
		allowed[k] = true
		if _, ok := obj[k]; !ok {
			return fmt.Errorf("missing required field %q", k)
		}
	}
	for k := range obj {
		if !allowed[k] {
			return fmt.Errorf("unknown field %q", k)
		}
	}
	return nil
}

func decodeString(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", fmt.Errorf("expected string")
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", fmt.Errorf("invalid string: %w", err)
	}
	return s, nil
}

func decodeNonEmptyString(raw json.RawMessage) (string, error) {
	s, err := decodeString(raw)
	if err != nil {
		return "", err
	}
	if utf8.RuneCountInString(s) == 0 {
		return "", fmt.Errorf("must not be empty")
	}
	return s, nil
}

func decodeInt(raw json.RawMessage) (int, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, fmt.Errorf("expected integer")
	}
	if bytes.ContainsAny(trimmed, ".eE") {
		return 0, fmt.Errorf("expected integer")
	}
	v, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("expected integer: %w", err)
	}
	return int(v), nil
}

func decodeArray(raw json.RawMessage) ([]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, fmt.Errorf("expected array")
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, fmt.Errorf("invalid array: %w", err)
	}
	return items, nil
}
