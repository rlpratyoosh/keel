package schema

import (
	"embed"
	"io/fs"
	"path/filepath"

	"github.com/rlpratyoosh/keel/internal/fsx"
)

//go:embed schemas/*.json
var EmbeddedSchemas embed.FS

func MaterializeSchemas(schemasDir string) error {
	entries, err := fs.ReadDir(EmbeddedSchemas, "schemas")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := EmbeddedSchemas.ReadFile("schemas/" + entry.Name())
		if err != nil {
			return err
		}
		if err := fsx.AtomicWriteFile(filepath.Join(schemasDir, entry.Name()), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}
