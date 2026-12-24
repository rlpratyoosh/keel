package fsx

import (
	"errors"
	"os"
)

func AtomicWriteFile(path string, data []byte, perm os.FileMode) error {
	return errors.New("not implemented")
}
