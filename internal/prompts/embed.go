package prompts

import (
	"embed"
	"errors"
)

//go:embed templates/*.tmpl
var EmbeddedTemplates embed.FS

type Loader struct{}

func NewLoader(overrideDir string) (*Loader, error) {
	return nil, errors.New("not implemented")
}
