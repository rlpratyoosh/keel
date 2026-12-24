package testutil

import "testing"

func NewTempProject(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

func InitIsolatedGitRepo(t *testing.T, dir string) string {
	t.Helper()
	return dir
}

func BuildMockAgy(t *testing.T, script string) string {
	t.Helper()
	return ""
}
