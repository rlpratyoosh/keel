package schema

import (
	"errors"

	"github.com/keel-cli/keel/internal/model"
)

func ValidateAuditReport(raw []byte) (model.AuditReport, error) {
	return model.AuditReport{}, errors.New("not implemented")
}

func ValidateMilestones(raw []byte) (model.MilestonesManifest, error) {
	return model.MilestonesManifest{}, errors.New("not implemented")
}

func ValidateRulesDoc(raw []byte) (model.RulesDoc, error) {
	return model.RulesDoc{}, errors.New("not implemented")
}

func ValidateMilestoneReport(raw []byte) (model.MilestoneReport, error) {
	return model.MilestoneReport{}, errors.New("not implemented")
}
