package logs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/rlpratyoosh/keel/internal/fsx"
	"github.com/rlpratyoosh/keel/internal/model"
)

const canonicalRulesHeader = `# Project LLM Rules

## Mandatory Base Rules
1. The developer LLM must never create, modify, rename, or delete any file inside ` + "`tests/`" + ` or any governance document (` + "`spec.md`" + `, ` + "`architecture.md`" + `, ` + "`plan.md`" + `, ` + "`tests-plan.md`" + `, ` + "`milestones.json`" + `, ` + "`RULES.md`" + `).
2. Write the least amount of comments possible; every variable, function, constant, and type name must be self-explanatory.
3. Never use long dashes (em-dash U+2014 or en-dash U+2013) anywhere in code, documentation, comments, or reports. Use standard ASCII hyphens (` + "`-`" + `) only.
4. Neither LLM may directly edit ` + "`dev-log.md`" + ` or ` + "`tests-log.md`" + `; milestone explanations must be returned only via the structured JSON response so ` + "`keel`" + ` can append them safely.
5. Never run ` + "`git commit`" + `, ` + "`git checkout`" + `, ` + "`git reset`" + `, ` + "`git branch`" + `, or modify ` + "`.workflow/`" + ` or ` + "`.keel.json`" + `.`

func RenderRulesMD(doc model.RulesDoc) string {
	var b strings.Builder
	b.WriteString(canonicalRulesHeader)
	b.WriteString("\n\n## Project-Specific Rules\n")
	for i, rule := range doc.ProjectRules {
		fmt.Fprintf(&b, "%d. %s\n", i+1, rule)
	}
	return b.String()
}

func AppendLogEntry(path, tag, title, role string, report model.MilestoneReport) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	heading := fmt.Sprintf("## %s: %s", tag, title)
	if role == "level1-fix" {
		heading = fmt.Sprintf("## %s (fix): %s", tag, title)
	}

	var entry strings.Builder
	entry.WriteString(heading)
	entry.WriteString("\n\n")
	fmt.Fprintf(&entry, "- **Role:** %s\n", role)
	fmt.Fprintf(&entry, "- **Summary:** %s\n", report.Summary)
	entry.WriteString("- **Key Files:**\n")
	for _, kf := range report.KeyFiles {
		fmt.Fprintf(&entry, "  - `%s`: %s\n", kf.Path, kf.Responsibility)
	}
	entry.WriteString("- **Contracts & Decisions:**\n")
	for _, decision := range report.ContractsAndDecisions {
		fmt.Fprintf(&entry, "  - %s\n", decision)
	}

	var out strings.Builder
	out.Write(existing)
	if len(existing) > 0 {
		if existing[len(existing)-1] != '\n' {
			out.WriteString("\n\n")
		} else if len(existing) < 2 || existing[len(existing)-2] != '\n' {
			out.WriteByte('\n')
		}
	}
	out.WriteString(entry.String())

	return fsx.AtomicWriteFile(path, []byte(out.String()), 0o644)
}
