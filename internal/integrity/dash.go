package integrity

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
)

const (
	emDash           = '\u2014'
	enDash           = '\u2013'
	binaryProbeBytes = 8192
)

func ScanLongDashesString(s string) (bool, rune) {
	for _, r := range s {
		if r == emDash || r == enDash {
			return true, r
		}
	}
	return false, 0
}

func ScanLongDashesFile(path string) (int, rune, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()

	probe := make([]byte, binaryProbeBytes)
	n, err := io.ReadFull(f, probe)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return 0, 0, err
	}
	probe = probe[:n]
	if n == 0 || bytes.IndexByte(probe, 0) >= 0 {
		return 0, 0, nil
	}

	br := bufio.NewReader(io.MultiReader(bytes.NewReader(probe), f))
	line := 1
	for {
		r, _, err := br.ReadRune()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return 0, 0, nil
			}
			return 0, 0, err
		}
		if r == '\n' {
			line++
			continue
		}
		if r == emDash || r == enDash {
			return line, r, nil
		}
	}
}
