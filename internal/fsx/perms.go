package fsx

import (
	"errors"
	"os"
	"path/filepath"
)

const (
	ownerWriteBit os.FileMode = 0o200
	allWriteBits  os.FileMode = 0o222
)

func LockDir(dir string) error {
	return lockPathBottomUp(dir)
}

func lockPathBottomUp(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	if info.IsDir() {
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := lockPathBottomUp(filepath.Join(path, entry.Name())); err != nil {
				return err
			}
		}
	}
	perm := info.Mode().Perm()
	if perm&allWriteBits != 0 {
		if err := os.Chmod(path, perm&^allWriteBits); err != nil {
			return err
		}
	}
	return nil
}

func UnlockDirTopDown(dir string) error {
	return unlockPathTopDown(dir)
}

func unlockPathTopDown(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	perm := info.Mode().Perm()
	if perm&ownerWriteBit == 0 {
		if err := os.Chmod(path, perm|ownerWriteBit); err != nil {
			return err
		}
	}
	if !info.IsDir() {
		return nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := unlockPathTopDown(filepath.Join(path, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func IsDirLocked(dir string) (bool, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return false, err
	}
	return isPathLocked(dir, info)
}

func isPathLocked(path string, info os.FileInfo) (bool, error) {
	if info.Mode()&os.ModeSymlink != 0 {
		return false, nil
	}
	if info.Mode().Perm()&ownerWriteBit == 0 {
		return true, nil
	}
	if !info.IsDir() {
		return false, nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return true, nil
		}
		return false, err
	}
	for _, entry := range entries {
		childPath := filepath.Join(path, entry.Name())
		childInfo, err := os.Lstat(childPath)
		if err != nil {
			if errors.Is(err, os.ErrPermission) {
				return true, nil
			}
			return false, err
		}
		locked, err := isPathLocked(childPath, childInfo)
		if err != nil || locked {
			return locked, err
		}
	}
	return false, nil
}
