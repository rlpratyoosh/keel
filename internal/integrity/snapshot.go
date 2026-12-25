package integrity

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rlpratyoosh/keel/internal/fsx"
)

type fileSnapshot struct {
	exists bool
	data   []byte
	perm   os.FileMode
}

type ControlSnapshot struct {
	exclude         fileSnapshot
	keelJSON        fileSnapshot
	stateJSON       fileSnapshot
	schemas         map[string]fileSnapshot
	schemaNames     []string
	reports         map[string]fileSnapshot
	reportNames     []string
	diffPatchPath   string
	diffPatchExists bool
	diffPatchHash   [32]byte
}

func TakeControlSnapshot(projectDir string, diffPatchPath string) (*ControlSnapshot, error) {
	excludeSnap, err := readFileSnapshot(filepath.Join(projectDir, ".git", "info", "exclude"))
	if err != nil {
		return nil, fmt.Errorf("snapshot .git/info/exclude: %w", err)
	}
	keelSnap, err := readFileSnapshot(filepath.Join(projectDir, ".keel.json"))
	if err != nil {
		return nil, fmt.Errorf("snapshot .keel.json: %w", err)
	}
	stateSnap, err := readFileSnapshot(filepath.Join(projectDir, ".workflow", "state.json"))
	if err != nil {
		return nil, fmt.Errorf("snapshot .workflow/state.json: %w", err)
	}

	schemasDir := filepath.Join(projectDir, ".workflow", "schemas")
	schemaNames, schemas, err := readDirSnapshot(schemasDir, false)
	if err != nil {
		return nil, fmt.Errorf("snapshot .workflow/schemas: %w", err)
	}

	reportsDir := filepath.Join(projectDir, ".workflow", "reports")
	reportNames, reports, err := readDirSnapshot(reportsDir, true)
	if err != nil {
		return nil, fmt.Errorf("snapshot .workflow/reports: %w", err)
	}

	snap := &ControlSnapshot{
		exclude:       excludeSnap,
		keelJSON:      keelSnap,
		stateJSON:     stateSnap,
		schemas:       schemas,
		schemaNames:   schemaNames,
		reports:       reports,
		reportNames:   reportNames,
		diffPatchPath: resolveDiffPatchPath(projectDir, diffPatchPath),
	}

	if snap.diffPatchPath != "" {
		exists, hash, err := hashFileIfExists(snap.diffPatchPath)
		if err != nil {
			return nil, fmt.Errorf("hash diff patch %s: %w", snap.diffPatchPath, err)
		}
		snap.diffPatchExists = exists
		snap.diffPatchHash = hash
	}

	return snap, nil
}

func VerifyControlSnapshot(projectDir string, snap *ControlSnapshot) error {
	if snap == nil {
		return errors.New("control snapshot is nil")
	}

	if err := verifyFileSnapshot(filepath.Join(projectDir, ".git", "info", "exclude"), ".git/info/exclude", snap.exclude); err != nil {
		return err
	}
	if err := verifyFileSnapshot(filepath.Join(projectDir, ".keel.json"), ".keel.json", snap.keelJSON); err != nil {
		return err
	}
	if err := verifyFileSnapshot(filepath.Join(projectDir, ".workflow", "state.json"), ".workflow/state.json", snap.stateJSON); err != nil {
		return err
	}

	if err := verifyDirSnapshot(filepath.Join(projectDir, ".workflow", "schemas"), ".workflow/schemas", snap.schemaNames, snap.schemas); err != nil {
		return err
	}
	if err := verifyDirSnapshot(filepath.Join(projectDir, ".workflow", "reports"), ".workflow/reports", snap.reportNames, snap.reports); err != nil {
		return err
	}

	if snap.diffPatchPath != "" {
		exists, hash, err := hashFileIfExists(snap.diffPatchPath)
		if err != nil {
			return fmt.Errorf("verify diff patch %s: %w", snap.diffPatchPath, err)
		}
		if exists != snap.diffPatchExists {
			if snap.diffPatchExists {
				return fmt.Errorf("control file deleted: %s", snap.diffPatchPath)
			}
			return fmt.Errorf("unexpected diff patch created: %s", snap.diffPatchPath)
		}
		if exists && hash != snap.diffPatchHash {
			return fmt.Errorf("control file modified: %s (sha256 mismatch)", snap.diffPatchPath)
		}
	}

	return nil
}

func RestoreControlSnapshot(projectDir string, snap *ControlSnapshot) error {
	if snap == nil {
		return errors.New("control snapshot is nil")
	}

	if err := restoreFileSnapshot(filepath.Join(projectDir, ".git", "info", "exclude"), snap.exclude); err != nil {
		return fmt.Errorf("restore .git/info/exclude: %w", err)
	}
	if err := restoreFileSnapshot(filepath.Join(projectDir, ".keel.json"), snap.keelJSON); err != nil {
		return fmt.Errorf("restore .keel.json: %w", err)
	}
	if err := restoreFileSnapshot(filepath.Join(projectDir, ".workflow", "state.json"), snap.stateJSON); err != nil {
		return fmt.Errorf("restore .workflow/state.json: %w", err)
	}

	if err := restoreDirSnapshot(filepath.Join(projectDir, ".workflow", "schemas"), snap.schemaNames, snap.schemas); err != nil {
		return fmt.Errorf("restore .workflow/schemas: %w", err)
	}
	if err := restoreDirSnapshot(filepath.Join(projectDir, ".workflow", "reports"), snap.reportNames, snap.reports); err != nil {
		return fmt.Errorf("restore .workflow/reports: %w", err)
	}

	return nil
}

func resolveDiffPatchPath(projectDir, diffPatchPath string) string {
	if diffPatchPath == "" {
		return ""
	}
	if filepath.IsAbs(diffPatchPath) {
		return diffPatchPath
	}
	return filepath.Join(projectDir, diffPatchPath)
}

func readFileSnapshot(path string) (fileSnapshot, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fileSnapshot{exists: false}, nil
		}
		return fileSnapshot{}, err
	}
	if info.IsDir() {
		return fileSnapshot{}, fmt.Errorf("expected file, got directory: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fileSnapshot{}, err
	}
	perm := info.Mode().Perm()
	if perm == 0 {
		perm = 0o644
	}
	return fileSnapshot{exists: true, data: data, perm: perm}, nil
}

func verifyFileSnapshot(path, label string, want fileSnapshot) error {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if want.exists {
				return fmt.Errorf("control file deleted: %s", label)
			}
			return nil
		}
		return fmt.Errorf("stat %s: %w", label, err)
	}
	if !want.exists {
		return fmt.Errorf("unauthorized control file created: %s", label)
	}
	if info.IsDir() {
		return fmt.Errorf("control file replaced with directory: %s", label)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", label, err)
	}
	if !bytes.Equal(got, want.data) {
		return fmt.Errorf("control file modified: %s", label)
	}
	return nil
}

func restoreFileSnapshot(path string, want fileSnapshot) error {
	if !want.exists {
		if err := os.RemoveAll(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	perm := want.perm
	if perm == 0 {
		perm = 0o644
	}
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		if err := os.RemoveAll(path); err != nil {
			return err
		}
	}
	return fsx.AtomicWriteFile(path, want.data, perm)
}

func readDirSnapshot(dir string, jsonOnly bool) ([]string, map[string]fileSnapshot, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, map[string]fileSnapshot{}, nil
		}
		return nil, nil, err
	}

	names := make([]string, 0, len(entries))
	files := make(map[string]fileSnapshot)
	for _, entry := range entries {
		name := entry.Name()
		names = append(names, name)
		if entry.IsDir() {
			continue
		}
		if jsonOnly && !strings.HasSuffix(name, ".json") {
			continue
		}
		snap, err := readFileSnapshot(filepath.Join(dir, name))
		if err != nil {
			return nil, nil, err
		}
		files[name] = snap
	}
	slices.Sort(names)
	return names, files, nil
}

func verifyDirSnapshot(dir, label string, wantNames []string, wantFiles map[string]fileSnapshot) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if len(wantNames) > 0 {
				return fmt.Errorf("control directory deleted: %s", label)
			}
			return nil
		}
		return fmt.Errorf("read dir %s: %w", label, err)
	}

	gotNames := make([]string, 0, len(entries))
	for _, entry := range entries {
		gotNames = append(gotNames, entry.Name())
	}
	slices.Sort(gotNames)

	if !slices.Equal(gotNames, wantNames) {
		return fmt.Errorf("control directory listing changed: %s (got %v, want %v)", label, gotNames, wantNames)
	}

	for name, want := range wantFiles {
		if err := verifyFileSnapshot(filepath.Join(dir, name), filepath.Join(label, name), want); err != nil {
			return err
		}
	}
	return nil
}

func restoreDirSnapshot(dir string, wantNames []string, wantFiles map[string]fileSnapshot) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if len(wantFiles) == 0 {
			return nil
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	} else {
		allowed := make(map[string]bool, len(wantNames))
		for _, name := range wantNames {
			allowed[name] = true
		}
		for _, entry := range entries {
			if !allowed[entry.Name()] {
				if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
					return err
				}
			}
		}
	}

	for name, want := range wantFiles {
		if err := restoreFileSnapshot(filepath.Join(dir, name), want); err != nil {
			return err
		}
	}
	return nil
}

func hashFileIfExists(path string) (bool, [32]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, [32]byte{}, nil
		}
		return false, [32]byte{}, err
	}
	if info.IsDir() {
		return false, [32]byte{}, fmt.Errorf("expected file, got directory: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, [32]byte{}, err
	}
	return true, sha256.Sum256(data), nil
}
