package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/go-git/go-git/v5/plumbing"

	"teampulse/internal/domain"
	"teampulse/internal/gitparse"
)

func (a *App) syncGit(ctx context.Context, p domain.Project, res *SyncResult) (string, error) {
	token, err := a.Box.Decrypt(p.TokenEnc)
	if err != nil {
		return "", err
	}
	gctx, cancel := context.WithTimeout(ctx, a.Cfg.CloneTimeout)
	defer cancel()
	repo, err := gitparse.Open(gctx, p.RepoURL, a.repoDir(p.ID), gitToken(p.RepoURL, p.ProviderURL, token), a.Cfg.AllowLocalRepos)
	if errors.Is(err, gitparse.ErrEmptyRepo) {
		res.Warnings = append(res.Warnings, "репозиторий пуст")
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var head plumbing.Hash
	if gitparse.IsLocalPath(p.RepoURL) {
		head, err = gitparse.ResolveBranch(repo, p.Branch)
	} else {
		head, err = gitparse.ResolveRemoteBranch(repo, p.Branch)
	}
	if errors.Is(err, gitparse.ErrEmptyRepo) {
		res.Warnings = append(res.Warnings, "репозиторий пуст")
		return "", nil
	}
	if err != nil {
		return "", err
	}
	known, err := a.Store.SyncIndex(ctx, p.ID)
	if err != nil {
		return "", err
	}
	parsed, err := gitparse.Parse(gctx, repo, head, gitparse.ParseOptions{
		Known: known, MaxCommits: a.Cfg.MaxCommits, Classifier: gitparse.NewClassifier(a.Cfg.ExcludePatterns),
	})
	if err != nil {
		return "", fmt.Errorf("разбор истории: %w", err)
	}
	if err := a.Store.SyncCommits(ctx, p.ID, parsed.Commits, parsed.Unreachable); err != nil {
		return "", err
	}
	for _, c := range parsed.Commits {
		if !c.RefreshPaths {
			res.NewCommits++
		}
	}
	res.Skipped, res.Truncated = parsed.Skipped, parsed.Truncated
	return parsed.HeadSHA, nil
}
