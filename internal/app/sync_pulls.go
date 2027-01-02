package app

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/provider"
)

func (a *App) RefreshPulls(ctx context.Context, id int64) error {
	if !a.acquire(id) {
		return domain.ErrSyncActive
	}
	defer a.release(id)
	if err := a.enterImport(ctx); err != nil {
		return err
	}
	defer a.leaveImport()
	p, err := a.Store.GetProject(ctx, id)
	if err != nil {
		return err
	}
	if p.Provider != domain.ProviderT1Code {
		err := a.syncGitHub(ctx, p)
		// Manual refresh successfully stored an incremental batch; its warning
		// is already visible in the PR view.
		if errors.Is(err, provider.ErrPartialPulls) {
			return nil
		}
		return err
	}
	token, err := a.Box.Decrypt(p.TokenEnc)
	if err != nil {
		return err
	}
	client, err := a.NewProvider(p, token)
	if err != nil {
		return err
	}
	_, _, _, meta, err := a.Store.Pulls(ctx, id)
	if err != nil {
		return err
	}
	since := meta.Updated
	if meta.ReviewEventVersion < 2 {
		since = time.Time{}
	}
	if !since.IsZero() {
		since = since.Add(-time.Hour)
	}
	mrs, err := client.FetchMergeRequests(ctx, since)
	if err != nil {
		return invalid("Т1 Код недоступен, проверьте подключение и права")
	}
	return a.cacheT1(ctx, p.ID, mrs, client)
}

func (a *App) cacheT1(ctx context.Context, id int64, mrs []domain.MergeRequest, client provider.Provider) error {
	old, _, _, meta, err := a.Store.Pulls(ctx, id)
	if err != nil {
		return err
	}
	if t1, ok := client.(*provider.T1Code); ok {
		meta.AccessError = ""
		if e := t1.ReviewMembers(ctx, &meta); e != nil {
			meta.AccessError = "Т1 Код не вернул участников проекта"
			a.Log.Warn(meta.AccessError, "project", id, "err", e)
		}
	}
	byID := map[int]*domain.Pull{}
	for _, p := range old {
		byID[p.IID] = p
	}
	var pulls []*domain.Pull
	meta.Updated = time.Now().UTC()
	meta.ReviewEventVersion = 2
	meta.Warning = ""
	for _, mr := range mrs {
		pull := mr.Details
		if pull == nil {
			pull = &domain.Pull{}
		}
		mr.Details = nil
		mr.AuthorLogin = strings.ToLower(mr.AuthorLogin)
		mr.FirstReviewAt = nil
		mr.Reviews = nil
		pull.MergeRequest = mr
		pull.Fetched = meta.Updated
		if !pull.FilesOK {
			meta.Warning = "Т1 Код не вернул часть файлов"
			if cached := byID[mr.IID]; cached != nil {
				pull.Changes = cached.Changes
			}
		}
		byID[mr.IID] = pull
	}
	for _, pull := range byID {
		pulls = append(pulls, pull)
	}
	if err = a.indexPulls(ctx, id, pulls, meta); err != nil {
		return err
	}
	return a.Store.SaveSyncedPulls(ctx, id, pulls, meta, mrs)
}

func (a *App) syncGitHub(ctx context.Context, p domain.Project) error {
	token, err := a.Box.Decrypt(p.TokenEnc)
	if err != nil {
		return err
	}
	gh := a.NewGitHub(p.RepoURL, token)
	if gh == nil {
		return invalid("для PR нужен репозиторий GitHub или подключение Т1 Код")
	}
	old, _, _, meta, err := a.Store.Pulls(ctx, p.ID)
	if err != nil {
		return err
	}
	if meta.RetryAt.After(time.Now()) && meta.Authenticated == p.HasToken {
		return quotaWait(meta.RetryAt)
	}
	meta.LastAttempt = time.Now().UTC()
	meta.Authenticated = p.HasToken
	meta.AccessError = ""
	bounded, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	if token == "" {
		meta.Access = nil
	}
	if token != "" {
		if e := gh.Collaborators(bounded, &meta); e != nil {
			a.Log.Warn("GitHub collaborators", "err", e)
			meta.AccessError = e.Error()
			meta.Access = nil
		}
	}
	accounts := maps.Clone(meta.Accounts)
	pulls, fetchErr := gh.Pulls(bounded, old, &meta)
	meta.RetryAt = gh.RetryAt()
	meta.Warning = ""
	if fetchErr != nil {
		meta.Warning = fetchErr.Error()
	}
	// Email-to-login mappings and the local Git history determine who
	// receives credit. A review-only change can reuse the file index.
	reindex := meta.IndexedSHA != p.LastSyncedSHA || !maps.Equal(accounts, meta.Accounts)
	meta.IndexedSHA = p.LastSyncedSHA
	var changed []*domain.Pull
	for _, pr := range pulls {
		if pr.FilesOK && (reindex || pr.IndexVersion != reviewIndexVersion || pr.Stack == nil || pr.History == nil || len(pr.Changes) > 0 && pr.Changes[0].People == nil) {
			changed = append(changed, pr)
		}
	}
	if err = a.indexPulls(ctx, p.ID, changed, meta); err != nil {
		return err
	}
	mrs := make([]domain.MergeRequest, 0, len(pulls))
	for _, pr := range pulls {
		mrs = append(mrs, provider.NormalizeGitHubPull(pr, meta))
	}
	if err = a.Store.SaveSyncedPulls(ctx, p.ID, pulls, meta, mrs); err != nil {
		return err
	}
	if errors.Is(fetchErr, provider.ErrPartialPulls) {
		return fetchErr
	}
	if fetchErr != nil {
		return invalid("%s", meta.Warning)
	}
	return nil
}

func (a *App) RefreshOnePull(ctx context.Context, id int64, iid int) error {
	if !a.acquire(id) {
		return domain.ErrSyncActive
	}
	defer a.release(id)
	if err := a.enterImport(ctx); err != nil {
		return err
	}
	defer a.leaveImport()
	p, err := a.Store.GetProject(ctx, id)
	if err != nil {
		return err
	}
	if p.Provider == domain.ProviderT1Code {
		return invalid("обновите очередь Т1 Код")
	}
	token, err := a.Box.Decrypt(p.TokenEnc)
	if err != nil {
		return err
	}
	gh := a.NewGitHub(p.RepoURL, token)
	if gh == nil {
		return invalid("нужен репозиторий GitHub")
	}
	meta, err := a.Store.PullMeta(ctx, id)
	if err != nil {
		return err
	}
	if meta.RetryAt.After(time.Now()) && meta.Authenticated == p.HasToken {
		return quotaWait(meta.RetryAt)
	}
	// Вебхук может прийти до появления нового PR в очереди.
	bounded, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	updated, err := gh.RefreshOne(bounded, iid, &meta)
	meta.RetryAt = gh.RetryAt()
	if err != nil {
		if !meta.RetryAt.IsZero() {
			if e := a.Store.SavePulls(ctx, id, nil, meta); e != nil {
				return e
			}
		}
		return invalid("%s", err)
	}
	one := []*domain.Pull{updated}
	cached, err := a.Store.CachedPull(ctx, id, iid)
	if err != nil {
		return err
	}
	if meta.IndexedSHA == p.LastSyncedSHA && sameReviewFiles(cached, updated) && cached.IndexVersion == reviewIndexVersion {
		updated.IndexVersion = cached.IndexVersion
		updated.Stack, updated.History, updated.DirectoryHistory = cached.Stack, cached.History, cached.DirectoryHistory
		updated.Changes = cached.Changes
	} else if err = a.indexPulls(ctx, id, one, meta); err != nil {
		return err
	}
	return a.Store.SaveSyncedPulls(ctx, id, one, meta, []domain.MergeRequest{provider.NormalizeGitHubPull(updated, meta)})
}

func quotaWait(at time.Time) error {
	return invalid("лимит GitHub API исчерпан, следующая попытка после %s", at.UTC().Format("02.01 15:04 MST"))
}

func sameReviewFiles(old, fresh *domain.Pull) bool {
	if old == nil || fresh == nil || !old.FilesOK || !fresh.FilesOK || fresh.MissingCommits ||
		old.HeadSHA != fresh.HeadSHA || old.Target != fresh.Target ||
		!slices.Equal(old.CommitsSHA, fresh.CommitsSHA) {
		return false
	}
	return slices.EqualFunc(old.Changes, fresh.Changes, func(a, b domain.PullFile) bool {
		return a.Path == b.Path && a.PreviousPath == b.PreviousPath && a.Kind == b.Kind && a.Additions == b.Additions && a.Deletions == b.Deletions
	})
}
