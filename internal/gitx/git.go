package gitx

import (
	"context"
	"errors"
)

type Repo struct {
	projectDir string
	now        string
}

func NewRepo(projectDir string, now string) *Repo {
	return &Repo{projectDir: projectDir, now: now}
}

func (r *Repo) Init(ctx context.Context) error {
	return errors.New("not implemented")
}

func (r *Repo) SymbolicRefHead(ctx context.Context) (string, error) {
	return "", errors.New("not implemented")
}

func (r *Repo) RevParseHead(ctx context.Context) (string, error) {
	return "", errors.New("not implemented")
}

func (r *Repo) StatusPorcelain(ctx context.Context) ([]StatusEntry, error) {
	return nil, errors.New("not implemented")
}

func (r *Repo) DiffNames(ctx context.Context, rev string, paths []string) ([]string, error) {
	return nil, errors.New("not implemented")
}

func (r *Repo) DiffPatch(ctx context.Context, fromRev, toRev string) ([]byte, error) {
	return nil, errors.New("not implemented")
}

func (r *Repo) ResetIndex(ctx context.Context) error {
	return errors.New("not implemented")
}

func (r *Repo) RestoreBranchAndResetHard(ctx context.Context, headRef, sha string) error {
	return errors.New("not implemented")
}

func (r *Repo) CleanUntracked(ctx context.Context, excludes []string) error {
	return errors.New("not implemented")
}

func (r *Repo) StagePaths(ctx context.Context, paths []string) error {
	return errors.New("not implemented")
}

func (r *Repo) Commit(ctx context.Context, message string) (string, error) {
	return "", errors.New("not implemented")
}
