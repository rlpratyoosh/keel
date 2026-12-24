package agy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/keel-cli/keel/internal/cli"
	"github.com/keel-cli/keel/internal/execx"
	"github.com/keel-cli/keel/internal/model"
	"github.com/keel-cli/keel/internal/schema"
)

const (
	maxPromptBytes   = 32 * 1024
	outerKillBuffer  = 15 * time.Second
)

type Client struct {
	cfg cli.Config
}

func NewClient(cfg cli.Config) *Client {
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

	res, err := execx.RunCommand(ctx, execx.CmdSpec{
		Dir:     c.cfg.ProjectDir,
		Name:    c.cfg.AgyBin,
		Args:    args,
		Timeout: timeout,
		LogPath: req.LogPath,
	})
	if err != nil {
		return CallOutcome{}, err
	}

	outcome := classifyExit(req, res)
	if outcome.ExitClass != "ok" {
		return outcome, nil
	}

	if req.SchemaPath != "" {
		extracted, err := ExtractStructuredJSON(res.StdoutTail)
		if err != nil {
			return CallOutcome{
				ExitClass:  "schema",
				ExitCode:   0,
				Diagnostic: fmt.Sprintf("invalid structured JSON: %v\n%s", err, outcome.Diagnostic),
			}, nil
		}
		if err := validateSchemaByPath(req.SchemaPath, extracted); err != nil {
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

func buildArgs(cfg cli.Config, req CallRequest) []string {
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
		args = append(args, "--mode", "plan")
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

	for _, wrapperKey := range []string{"structured_output", "result"} {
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
