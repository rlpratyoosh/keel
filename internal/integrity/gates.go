package integrity

import (
	"errors"

	"github.com/keel-cli/keel/internal/model"
)

func CheckHeadingParity(planContent, testsPlanContent string, manifest model.MilestonesManifest) error {
	return errors.New("not implemented")
}

func CheckGitignoreEntries(projectDir string) error {
	return errors.New("not implemented")
}
