package agy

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
