package execx

import (
	"context"
	"errors"
	"time"
)

type CmdSpec struct {
	Dir     string
	Name    string
	Args    []string
	Env     []string
	Timeout time.Duration
	LogPath string
}

type CmdResult struct {
	ExitCode   int
	TimedOut   bool
	StdoutTail []byte
	StderrTail []byte
}

func RunCommand(ctx context.Context, spec CmdSpec) (CmdResult, error) {
	return CmdResult{}, errors.New("not implemented")
}
