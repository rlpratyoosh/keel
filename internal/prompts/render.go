package prompts

import (
	"errors"

	"github.com/keel-cli/keel/internal/model"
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
	return "", errors.New("not implemented")
}
