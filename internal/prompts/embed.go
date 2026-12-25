package prompts

import (
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"text/template"

	"github.com/rlpratyoosh/keel/internal/model"
)

//go:embed templates/*.tmpl
var EmbeddedTemplates embed.FS

var requiredTemplates = []string{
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

type Loader struct {
	templates map[string]*template.Template
}

func NewLoader(overrideDir string) (*Loader, error) {
	if overrideDir != "" {
		info, err := os.Stat(overrideDir)
		if err != nil {
			return nil, model.NewExitError(2, fmt.Sprintf("prompts directory %q is inaccessible", overrideDir), err)
		}
		if !info.IsDir() {
			return nil, model.NewExitError(2, fmt.Sprintf("prompts path %q is not a directory", overrideDir), nil)
		}
	}

	parsed := make(map[string]*template.Template, len(requiredTemplates))
	for _, name := range requiredTemplates {
		var (
			data []byte
			err  error
		)
		if overrideDir != "" {
			overridePath := filepath.Join(overrideDir, name)
			data, err = os.ReadFile(overridePath)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, model.NewExitError(2, fmt.Sprintf("failed to read prompt template %s", name), err)
			}
		}
		if data == nil {
			data, err = EmbeddedTemplates.ReadFile("templates/" + name)
			if err != nil {
				return nil, model.NewExitError(1, fmt.Sprintf("failed to read embedded template %s", name), err)
			}
		}
		tmpl, err := template.New(name).Parse(string(data))
		if err != nil {
			return nil, model.NewExitError(2, fmt.Sprintf("invalid prompt template %s", name), err)
		}
		parsed[name] = tmpl
	}

	return &Loader{templates: parsed}, nil
}
