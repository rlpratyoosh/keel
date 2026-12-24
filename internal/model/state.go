package model

type Status string

const (
	StatusRunning     Status = "running"
	StatusInterrupted Status = "interrupted"
	StatusFailed      Status = "failed"
	StatusCompleted   Status = "completed"
)

type Stage string

const (
	StageInit               Stage = "init"
	StageSpecLoop           Stage = "spec_loop"
	StageArchitecture       Stage = "architecture"
	StagePlanning           Stage = "planning"
	StageRules              Stage = "rules"
	StageMilestone0         Stage = "milestone_0"
	StageTestMilestones     Stage = "test_milestones"
	StageLockTests          Stage = "lock_tests"
	StageImplementationLoop Stage = "implementation_loop"
	StageFinalize           Stage = "finalize"
	StageDone               Stage = "done"
)

type Substep string

const (
	SubstepNone       Substep = ""
	SubstepAudit      Substep = "audit"
	SubstepFix        Substep = "fix"
	SubstepFinalAudit Substep = "final_audit"
	SubstepDev        Substep = "dev"
	SubstepVerify     Substep = "verify"
)

type WorkflowState struct {
	SchemaVersion    int     `json:"schema_version"`
	Status           Status  `json:"status"`
	ExitCode         int     `json:"exit_code"`
	Level            int     `json:"level"`
	SpecIters        int     `json:"spec_iters"`
	NextStage        Stage   `json:"next_stage"`
	NextSpecIter     int     `json:"next_spec_iter"`
	NextMilestone    int     `json:"next_milestone"`
	NextSubstep      Substep `json:"next_substep"`
	GitHeadRef       string  `json:"git_head_ref"`
	LastCommitSHA    string  `json:"last_commit_sha"`
	TestsLockSHA     string  `json:"tests_lock_sha"`
	PrevMilestoneSHA string  `json:"prev_milestone_sha"`
	MilestonesSHA256 string  `json:"milestones_sha256"`
	TestsLocked      bool    `json:"tests_locked"`
	UpdatedAt        string  `json:"updated_at"`
	LastError        string  `json:"last_error"`
}
