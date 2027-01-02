package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/metrics"
	"teampulse/internal/provider"
	"teampulse/internal/zerocracy"
)

func (a *App) syncProvider(ctx context.Context, p domain.Project, res *SyncResult) error {
	if p.Provider != domain.ProviderT1Code {
		if provider.NewGitHub(p.RepoURL, "") == nil {
			return nil
		}
		prErr := a.syncGitHub(ctx, p)
		if prErr != nil && !errors.Is(prErr, provider.ErrPartialPulls) {
			return prErr
		}
		prs, _, _, meta, err := a.Store.Pulls(ctx, p.ID)
		if err != nil {
			return err
		}
		res.MergeRequests = len(prs)
		if meta.RetryAt.After(time.Now()) {
			return quotaWait(meta.RetryAt)
		}
		token, err := a.Box.Decrypt(p.TokenEnc)
		if err != nil {
			return err
		}
		gh := a.NewGitHub(p.RepoURL, token)
		reader, ok := gh.(interface {
			FetchGitHubIssues(context.Context, time.Time) ([]domain.Issue, error)
		})
		if !ok {
			return prErr
		}
		started := time.Now().UTC()
		since := started.AddDate(0, -3, 0)
		if !meta.GitHubIssuesSyncedAt.IsZero() {
			since = meta.GitHubIssuesSyncedAt.Add(-time.Hour)
		}
		bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		issues, err := reader.FetchGitHubIssues(bounded, since)
		if next := gh.RetryAt(); next.After(time.Now()) {
			meta.RetryAt = next
			if e := a.Store.SavePulls(ctx, p.ID, nil, meta); e != nil {
				return e
			}
			if err != nil {
				return quotaWait(next)
			}
		}
		if err != nil {
			return fmt.Errorf("GitHub Issues: %w", err)
		}
		if err := a.Store.SaveIssues(ctx, p.ID, issues); err != nil {
			return err
		}
		res.Issues = len(issues)
		meta.GitHubIssuesSyncedAt = started
		if err := a.Store.SavePulls(ctx, p.ID, nil, meta); err != nil {
			return err
		}
		return prErr
	}
	token, err := a.Box.Decrypt(p.TokenEnc)
	if err != nil {
		return err
	}
	prov, err := a.NewProvider(p, token)
	if err != nil {
		return err
	}
	if prov == nil {
		return invalid("не удалось создать клиент Т1 Код")
	}
	// Инкрементально: всё, что менялось с прошлой успешной синхронизации (с запасом в сутки).
	var since time.Time
	_, _, _, meta, err := a.Store.Pulls(ctx, p.ID)
	if err != nil {
		return err
	}
	if meta.ReviewEventVersion >= 2 && !meta.Updated.IsZero() && p.LastSyncAt != nil && p.SyncStatus == domain.SyncOK {
		since = p.LastSyncAt.Add(-24 * time.Hour)
	}
	mrs, err := prov.FetchMergeRequests(ctx, since)
	if err != nil {
		return err
	}
	if err := a.cacheT1(ctx, p.ID, mrs, prov); err != nil {
		return err
	}
	issues, err := prov.FetchIssues(ctx, since)
	if err != nil {
		return err
	}
	if err := a.Store.SaveIssues(ctx, p.ID, issues); err != nil {
		return err
	}
	res.MergeRequests, res.Issues = len(mrs), len(issues)
	if a.Cfg.AutoAssign {
		res.Assigned, err = a.autoAssign(ctx, p, prov)
		return err
	}
	return nil
}

// autoAssign назначает неназначенные задачи лучшему кандидату (Zerocracy).
func (a *App) autoAssign(ctx context.Context, p domain.Project, prov provider.Provider) (int, error) {
	now := time.Now()
	ds, err := a.Store.LoadWindow(ctx, p.ID, now.Add(-zerocracy.ActiveWindow), now.Add(time.Second), false)
	if err != nil {
		return 0, err
	}
	ds = metrics.WithoutBots(ds)
	assigned := 0
	for _, s := range zerocracy.Suggest(ds, now, nil, 20) {
		if len(s.Candidates) == 0 || s.Candidates[0].Login == "" || s.Candidates[0].Expertise == 0 {
			continue
		}
		c := s.Candidates[0]
		reserved, err := a.Store.ReserveAssignment(ctx, p.ID, s.IssueIID)
		if err != nil {
			return assigned, err
		}
		if !reserved {
			continue
		}
		if err := prov.AssignIssue(ctx, s.IssueIID, c.Login); err != nil {
			return assigned, fmt.Errorf("проверьте назначение задачи #%d в Т1 Код: %w", s.IssueIID, err)
		}
		if err := a.Store.ConfirmAssignment(ctx, p.ID, s.IssueIID); err != nil {
			return assigned, err
		}
		a.Log.Info("задача назначена автоматически", "project", p.ID, "issue", s.IssueIID, "login", c.Login)
		assigned++
	}
	return assigned, nil
}
