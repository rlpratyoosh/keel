package integrity

import "errors"

type ControlSnapshot struct{}

func TakeControlSnapshot(projectDir string, diffPatchPath string) (*ControlSnapshot, error) {
	return nil, errors.New("not implemented")
}

func VerifyControlSnapshot(projectDir string, snap *ControlSnapshot) error {
	return errors.New("not implemented")
}

func RestoreControlSnapshot(projectDir string, snap *ControlSnapshot) error {
	return errors.New("not implemented")
}
