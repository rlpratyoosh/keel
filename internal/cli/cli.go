package cli

import (
	"context"
	"io"
)

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return 1
}
