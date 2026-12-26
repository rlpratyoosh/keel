package agy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rlpratyoosh/keel/internal/execx"
	"github.com/rlpratyoosh/keel/internal/model"
	"github.com/rlpratyoosh/keel/internal/schema"
)

const (
	maxPromptBytes           = 32 * 1024
	maxStructuredStdoutBytes = 16 * 1024 * 1024
	outerKillBuffer          = 15 * time.Second
	planModeSettingsJSON     = `{"permissions":{"allow":["read_file(*)","command(*)"],"deny":["write_file(*)","command(rm)","command(mv)","command(cp)","command(chmod)","command(chown)","command(sudo)","command(tee)","command(touch)","command(mkdir)","command(git commit)","command(git checkout)","command(git reset)","command(git branch)","command(git clean)","command(git add)","command(git push)","command(git apply)","command(git rebase)","command(git merge)"]}}`
)

type agyDeniedAction struct {
	Action      string `json:"action"`
	DisplayName string `json:"display_name"`
}

type Client struct {
	cfg model.Config
}

func NewClient(cfg model.Config) *Client {
	return &Client{cfg: cfg}
}

func (c *Client) Invoke(ctx context.Context, req CallRequest) (CallOutcome, error) {
	if len(req.Prompt) > maxPromptBytes {
		return CallOutcome{}, model.NewExitError(1, fmt.Sprintf("prompt for %s exceeds %d bytes (%d bytes)", req.StepName, maxPromptBytes, len(req.Prompt)), nil)
	}
	if req.AgyLogPath != "" {
		if err := os.MkdirAll(filepath.Dir(req.AgyLogPath), 0o755); err != nil {
			return CallOutcome{}, model.NewExitError(1, "failed to create agy log directory", err)
		}
	}

	args := buildArgs(c.cfg, req)
	timeout := c.cfg.StepTimeout
	if timeout > 0 {
		timeout += outerKillBuffer
	}

	var stdoutPath string
	if req.SchemaPath != "" && req.LogPath != "" {
		stdoutPath = strings.TrimSuffix(req.LogPath, ".log") + ".stdout.json"
	}

	res, err := execx.RunCommand(ctx, execx.CmdSpec{
		Dir:        c.cfg.ProjectDir,
		Name:       c.cfg.AgyBin,
		Args:       args,
		Timeout:    timeout,
		LogPath:    req.LogPath,
		StdoutPath: stdoutPath,
	})
	if err != nil {
		return CallOutcome{}, err
	}

	outcome := classifyExit(req, res)
	if outcome.ExitClass != "ok" {
		return outcome, nil
	}

	if req.SchemaPath != "" {
		stdoutData := res.StdoutTail
		if stdoutPath != "" {
			full, readErr := readBoundedFile(stdoutPath, maxStructuredStdoutBytes)
			if readErr != nil {
				return CallOutcome{}, model.NewExitError(1, "failed to read agy structured stdout", readErr)
			}
			stdoutData = full
		}
		extracted, err := ExtractStructuredJSON(stdoutData)
		if err != nil {
			if denied := formatDeniedActions(stdoutData); denied != "" {
				return CallOutcome{
					ExitClass:  "crash",
					ExitCode:   0,
					Diagnostic: fmt.Sprintf("%s\n%s", denied, outcome.Diagnostic),
				}, nil
			}
			return CallOutcome{
				ExitClass:  "schema",
				ExitCode:   0,
				Diagnostic: fmt.Sprintf("invalid structured JSON: %v\n%s", err, outcome.Diagnostic),
			}, nil
		}
		if err := validateSchemaByPath(req.SchemaPath, extracted); err != nil {
			if denied := formatDeniedActions(stdoutData); denied != "" {
				return CallOutcome{
					ExitClass:  "crash",
					ExitCode:   0,
					Diagnostic: fmt.Sprintf("%s\n%s", denied, outcome.Diagnostic),
				}, nil
			}
			return CallOutcome{
				ExitClass:  "schema",
				ExitCode:   0,
				Diagnostic: fmt.Sprintf("schema validation failed: %v\n%s", err, outcome.Diagnostic),
			}, nil
		}
		outcome.RawJSON = extracted
	} else {
		outcome.RawJSON = bytes.TrimSpace(res.StdoutTail)
	}
	outcome.Diagnostic = ""
	return outcome, nil
}

func buildArgs(cfg model.Config, req CallRequest) []string {
	args := []string{
		"-p", req.Prompt,
		"--disable-slash-commands",
		"--effort", req.Effort,
		"--print-timeout", cfg.StepTimeout.String(),
		"--log-file", req.AgyLogPath,
	}
	if cfg.AgyNoServer {
		args = append(args, "--no-server")
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	switch req.Mode {
	case ModePlan:
		args = append(args, "--mode", "plan", "--settings", planModeSettingsJSON)
	case ModeAuto:
		args = append(args, "--mode", "auto", "--dangerously-skip-permissions")
		if cfg.AgySandbox {
			args = append(args, "--sandbox")
		}
	}
	if req.SchemaPath != "" {
		args = append(args, "--output-format", "json", "--json-schema", req.SchemaPath)
	}
	return args
}

func validateSchemaByPath(schemaPath string, raw []byte) error {
	switch filepath.Base(schemaPath) {
	case "audit_report.schema.json":
		_, err := schema.ValidateAuditReport(raw)
		return err
	case "milestones.schema.json":
		_, err := schema.ValidateMilestones(raw)
		return err
	case "rules_doc.schema.json":
		_, err := schema.ValidateRulesDoc(raw)
		return err
	case "milestone_report.schema.json":
		_, err := schema.ValidateMilestoneReport(raw)
		return err
	default:
		return nil
	}
}

func ExtractStructuredJSON(stdout []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty JSON output")
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return nil, fmt.Errorf("expected top-level JSON object")
	}

	fields := make(map[string]json.RawMessage)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("invalid JSON key: %w", err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, fmt.Errorf("expected string key in JSON object")
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, fmt.Errorf("invalid JSON value for key %q: %w", key, err)
		}
		fields[key] = bytes.TrimSpace(val)
	}

	endTok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("invalid JSON object terminator: %w", err)
	}
	if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
		return nil, fmt.Errorf("expected closing brace")
	}

	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("unexpected trailing data after JSON object")
	}

	for _, wrapperKey := range []string{"structured_output", "result", "response"} {
		raw, exists := fields[wrapperKey]
		if !exists {
			continue
		}
		extracted, ok, err := unwrapWrapperValue(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid %s field: %w", wrapperKey, err)
		}
		if ok {
			return extracted, nil
		}
	}

	return trimmed, nil
}

func unwrapWrapperValue(raw json.RawMessage) ([]byte, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, false, nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return nil, false, err
		}
		inner := bytes.TrimSpace([]byte(s))
		if !json.Valid(inner) {
			return nil, false, fmt.Errorf("string value is not valid JSON")
		}
		return inner, true, nil
	}
	if !json.Valid(trimmed) {
		return nil, false, fmt.Errorf("value is not valid JSON")
	}
	return trimmed, true, nil
}

func readBoundedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = f.Close()
	}()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file %s exceeds %d byte limit", path, maxBytes)
	}
	return data, nil
}

func formatDeniedActions(stdout []byte) string {
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		return ""
	}
	var envelope struct {
		DeniedActions []agyDeniedAction `json:"denied_actions"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err != nil || len(envelope.DeniedActions) == 0 {
		return ""
	}
	var labels []string
	for _, da := range envelope.DeniedActions {
		switch {
		case da.Action != "" && da.DisplayName != "":
			labels = append(labels, fmt.Sprintf("%s (%s)", da.Action, da.DisplayName))
		case da.Action != "":
			labels = append(labels, da.Action)
		case da.DisplayName != "":
			labels = append(labels, da.DisplayName)
		}
	}
	if len(labels) == 0 {
		return "agy denied one or more tool permissions in headless mode"
	}
	return fmt.Sprintf("agy denied tool permission(s) in headless mode: %s", strings.Join(labels, ", "))
}
