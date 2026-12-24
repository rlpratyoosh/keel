package schema

import (
	"embed"
	"errors"
)

//go:embed schemas/*.json
var EmbeddedSchemas embed.FS

func MaterializeSchemas(schemasDir string) error {
	return errors.New("not implemented")
}
