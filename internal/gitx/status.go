package gitx

import (
	"bytes"
	"fmt"
)

type StatusEntry struct {
	XY       string
	Path     string
	OrigPath string
}

func parseStatusPorcelainZ(data []byte) ([]StatusEntry, error) {
	if len(data) == 0 {
		return nil, nil
	}
	tokens := bytes.Split(data, []byte{0})
	var entries []StatusEntry
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if len(tok) == 0 {
			continue
		}
		if len(tok) < 4 || tok[2] != ' ' {
			return nil, fmt.Errorf("unexpected git status entry: %q", string(tok))
		}
		xy := string(tok[:2])
		path := string(tok[3:])
		var origPath string
		if xy[0] == 'R' || xy[0] == 'C' || xy[1] == 'R' || xy[1] == 'C' {
			if i+1 >= len(tokens) {
				return nil, fmt.Errorf("truncated rename/copy entry in git status: %q", string(tok))
			}
			origPath = string(tokens[i+1])
			i++
		}
		entries = append(entries, StatusEntry{
			XY:       xy,
			Path:     path,
			OrigPath: origPath,
		})
	}
	return entries, nil
}
