package prompts

import (
	"bytes"
	"fmt"
	"unicode/utf8"

	"github.com/rlpratyoosh/keel/internal/model"
)

const (
	maxDiagnosticBytes = 16 * 1024
	maxPromptBytes     = 32 * 1024
)

type Context struct {
	ProjectName      string
	Stage            string
	Iteration        int
	Milestone        model.Milestone
	PrevCommitSHA    string
	DiffPath         string
	ReportPath       string
	RetryAttempt     int
	RetryDiagnostics string
	FullLogPath      string
}

func (l *Loader) Render(templateName string, data Context) (string, error) {
	if l == nil {
		return "", model.NewExitError(1, "prompt loader is nil", nil)
	}
	tmpl, ok := l.templates[templateName]
	if !ok {
		return "", model.NewExitError(1, fmt.Sprintf("unknown prompt template %q", templateName), nil)
	}

	if len(data.RetryDiagnostics) > maxDiagnosticBytes {
		data.RetryDiagnostics = truncateDiagnostics(data.RetryDiagnostics, data.FullLogPath, maxDiagnosticBytes)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", model.NewExitError(1, fmt.Sprintf("failed to render prompt template %s", templateName), err)
	}
	if buf.Len() > maxPromptBytes {
		return "", model.NewExitError(1, fmt.Sprintf("rendered prompt for %s exceeds %d bytes (%d bytes)", templateName, maxPromptBytes, buf.Len()), nil)
	}
	return buf.String(), nil
}

func truncateDiagnostics(diag, fullLogPath string, limit int) string {
	suffix := "\n[truncated]"
	if fullLogPath != "" {
		suffix = "\n[truncated; see full log: " + fullLogPath + "]"
	}
	if len(suffix) >= limit {
		return truncateUTF8Head(suffix, limit)
	}
	bodyBudget := limit - len(suffix)
	body := truncateUTF8Tail(diag, bodyBudget)
	return body + suffix
}

func truncateUTF8Tail(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func truncateUTF8Head(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}
