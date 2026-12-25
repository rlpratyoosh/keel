package agy

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/rlpratyoosh/keel/internal/execx"
)

const maxAgyLogTailBytes = 16 * 1024

var authIndicators = []string{
	"not logged in",
	"authentication",
	"unauthorized",
	"http 401",
	"quota",
	"rate limit",
	"http 429",
	"usage limit",
	"agy login",
}

type SessionMode string

const (
	ModePlan SessionMode = "plan"
	ModeAuto SessionMode = "auto"
)

type CallRequest struct {
	StepName   string
	Mode       SessionMode
	Effort     string
	Model      string
	Prompt     string
	SchemaPath string
	LogPath    string
	AgyLogPath string
}

type CallOutcome struct {
	RawJSON    []byte
	ExitClass  string
	ExitCode   int
	Diagnostic string
}

func classifyExit(req CallRequest, res execx.CmdResult) CallOutcome {
	agyLogTail := readFileTail(req.AgyLogPath, maxAgyLogTailBytes)
	diag := buildDiagnostic(res.StdoutTail, res.StderrTail, agyLogTail)

	if res.TimedOut {
		if diag == "" {
			diag = "agy subprocess timed out"
		}
		return CallOutcome{
			ExitClass:  "timeout",
			ExitCode:   res.ExitCode,
			Diagnostic: diag,
		}
	}

	if res.ExitCode != 0 {
		if isAuthFailure(res.StdoutTail, res.StderrTail, agyLogTail) {
			if diag == "" {
				diag = fmt.Sprintf("agy authentication or quota failure (exit %d)", res.ExitCode)
			}
			return CallOutcome{
				ExitClass:  "auth",
				ExitCode:   res.ExitCode,
				Diagnostic: diag,
			}
		}
		if diag == "" {
			diag = fmt.Sprintf("agy exited with status %d", res.ExitCode)
		}
		return CallOutcome{
			ExitClass:  "crash",
			ExitCode:   res.ExitCode,
			Diagnostic: diag,
		}
	}

	return CallOutcome{
		ExitClass:  "ok",
		ExitCode:   0,
		Diagnostic: diag,
	}
}

func isAuthFailure(chunks ...[]byte) bool {
	for _, chunk := range chunks {
		if len(chunk) == 0 {
			continue
		}
		lower := strings.ToLower(string(chunk))
		for _, indicator := range authIndicators {
			if strings.Contains(lower, indicator) {
				return true
			}
		}
	}
	return false
}

func readFileTail(path string, maxBytes int64) []byte {
	if path == "" || maxBytes <= 0 {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() {
		_ = f.Close()
	}()

	info, err := f.Stat()
	if err != nil {
		return nil
	}
	size := info.Size()
	if size <= 0 {
		return nil
	}
	offset := size - maxBytes
	if offset < 0 {
		offset = 0
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return nil
	}
	return data
}

func buildDiagnostic(stdoutTail, stderrTail, agyLogTail []byte) string {
	var parts []string
	if s := strings.TrimSpace(string(stderrTail)); s != "" {
		parts = append(parts, "stderr:\n"+s)
	}
	if s := strings.TrimSpace(string(stdoutTail)); s != "" {
		parts = append(parts, "stdout:\n"+s)
	}
	if s := strings.TrimSpace(string(bytes.TrimSpace(agyLogTail))); s != "" {
		parts = append(parts, "agy.log:\n"+s)
	}
	return strings.Join(parts, "\n")
}
