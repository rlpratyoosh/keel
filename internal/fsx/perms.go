package fsx

import "errors"

func LockDir(dir string) error {
	return errors.New("not implemented")
}

func UnlockDirTopDown(dir string) error {
	return errors.New("not implemented")
}

func IsDirLocked(dir string) (bool, error) {
	return false, errors.New("not implemented")
}
