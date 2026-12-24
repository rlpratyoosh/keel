package model

type Blocker struct {
	ID          string `json:"id"`
	Category    string `json:"category"`
	Location    string `json:"location"`
	Issue       string `json:"issue"`
	RequiredFix string `json:"required_fix"`
}

type AuditReport struct {
	Status   string    `json:"status"`
	Blockers []Blocker `json:"blockers"`
	Nits     []string  `json:"nits"`
}

type Milestone struct {
	ID            int    `json:"id"`
	Tag           string `json:"tag"`
	Title         string `json:"title"`
	TestCmd       string `json:"test_cmd"`
	CommitSummary string `json:"commit_summary"`
}

type MilestonesManifest struct {
	BuildCmd       string      `json:"build_cmd"`
	LintCmd        string      `json:"lint_cmd"`
	TestCompileCmd string      `json:"test_compile_cmd"`
	FullTestCmd    string      `json:"full_test_cmd"`
	Milestones     []Milestone `json:"milestones"`
}

type RulesDoc struct {
	ProjectRules []string `json:"project_rules"`
}

type KeyFile struct {
	Path           string `json:"path"`
	Responsibility string `json:"responsibility"`
}

type MilestoneReport struct {
	Summary               string    `json:"summary"`
	KeyFiles              []KeyFile `json:"key_files"`
	ContractsAndDecisions []string  `json:"contracts_and_decisions"`
}
