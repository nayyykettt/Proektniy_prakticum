package app

import (
	"context"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/metrics"
	"teampulse/internal/provider"
	"teampulse/internal/zerocracy"
)

func (a *App) syncProvider(ctx context.Context, p domain.Project, res *SyncResult) error {
	if p.Provider != domain.ProviderT1Code {
		if provider.NewGitHub(p.RepoURL, "") != nil {
			if err := a.syncGitHub(ctx, p); err != nil {
				res.Warnings = append(res.Warnings, err.Error())
			} else {
				prs, _, _, meta, metaErr := a.Store.Pulls(ctx, p.ID)
				if metaErr == nil {
					res.MergeRequests = len(prs)
				}
				token, err := a.Box.Decrypt(p.TokenEnc)
				if err == nil && metaErr == nil {
					gh := a.NewGitHub(p.RepoURL, token)
					if reader, ok := gh.(interface {
						FetchGitHubIssues(context.Context, time.Time) ([]domain.Issue, error)
					}); ok {
						started := time.Now().UTC()
						since := started.AddDate(0, -3, 0)
						if !meta.GitHubIssuesSyncedAt.IsZero() {
							since = meta.GitHubIssuesSyncedAt.Add(-time.Hour)
						}
						bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
						issues, e := reader.FetchGitHubIssues(bounded, since)
						cancel()
						if e == nil {
							e = a.Store.SaveIssues(ctx, p.ID, issues)
						}
						if e != nil {
							res.Warnings = append(res.Warnings, "GitHub Issues: "+e.Error())
						} else {
							res.Issues = len(issues)
							meta.GitHubIssuesSyncedAt = started
							if e := a.Store.SavePulls(ctx, p.ID, nil, meta); e != nil {
								res.Warnings = append(res.Warnings, "GitHub Issues: "+e.Error())
							}
						}
					}
				}
			}
		}
		return nil
	}
	token, err := a.Box.Decrypt(p.TokenEnc)
	if err != nil {
		return err
	}
	prov, err := a.NewProvider(p, token)
	if err != nil || prov == nil {
		return err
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
	if err := a.Store.SaveMergeRequests(ctx, p.ID, mrs); err != nil {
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
		res.Assigned = a.autoAssign(ctx, p, prov)
	}
	return nil
}

// autoAssign назначает неназначенные задачи лучшему кандидату (Zerocracy).
func (a *App) autoAssign(ctx context.Context, p domain.Project, prov provider.Provider) int {
	now := time.Now()
	ds, err := a.Store.LoadWindow(ctx, p.ID, now.Add(-zerocracy.ActiveWindow), now.Add(time.Second), false)
	if err != nil {
		return 0
	}
	ds = metrics.WithoutBots(ds)
	assigned := 0
	for _, s := range zerocracy.Suggest(ds, now, nil, 20) {
		if len(s.Candidates) == 0 || s.Candidates[0].Login == "" || s.Candidates[0].Expertise == 0 {
			continue
		}
		c := s.Candidates[0]
		if err := prov.AssignIssue(ctx, s.IssueIID, c.Login); err != nil {
			a.Log.Warn("автоназначение не удалось", "project", p.ID, "issue", s.IssueIID, "err", err)
			continue
		}
		a.Log.Info("задача назначена автоматически", "project", p.ID, "issue", s.IssueIID, "login", c.Login)
		assigned++
	}
	return assigned
}
