package fsx

import "errors"

type FileLock struct{}

func AcquireLock(path string) (*FileLock, error) {
	return nil, errors.New("not implemented")
}

func (l *FileLock) Release() error {
	return errors.New("not implemented")
}
