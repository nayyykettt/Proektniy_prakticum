package app

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"teampulse/internal/domain"
	"teampulse/internal/gitparse"
	"teampulse/internal/secure"
)

// ProjectInput — данные формы/запроса создания и изменения проекта.
type ProjectInput struct {
	Name              string `json:"name"`
	RepoURL           string `json:"repo_url"`
	Branch            string `json:"branch"`
	Provider          string `json:"provider"`
	ProviderURL       string `json:"provider_url"`
	ProviderProjectID string `json:"provider_project_id"`
	Token             string `json:"token"`       // пусто при изменении — оставить прежний
	ClearToken        bool   `json:"clear_token"` // удалить сохранённый токен
}

// validate нормализует и проверяет ввод; защищает от SSRF и некорректных данных.
func (a *App) validate(ctx context.Context, in *ProjectInput) error {
	in.Name = strings.TrimSpace(in.Name)
	in.RepoURL = strings.TrimSpace(in.RepoURL)
	in.Branch = strings.TrimSpace(in.Branch)
	in.Provider = strings.TrimSpace(in.Provider)
	in.ProviderURL = strings.TrimSpace(in.ProviderURL)
	in.ProviderProjectID = strings.TrimSpace(in.ProviderProjectID)
	in.Token = strings.TrimSpace(in.Token)

	if n := utf8.RuneCountInString(in.Name); n == 0 || n > 100 {
		return invalid("название проекта: от 1 до 100 символов")
	}
	if in.RepoURL == "" {
		return invalid("укажите адрес репозитория")
	}
	if len(in.Branch) > 200 || strings.ContainsAny(in.Branch, " ~^:?*[\\") || strings.Contains(in.Branch, "..") {
		return invalid("некорректное имя ветки")
	}
	if gitparse.IsLocalPath(in.RepoURL) {
		if !a.Cfg.AllowLocalRepos {
			return invalid("локальные пути отключены (ALLOW_LOCAL_REPOS=false) — укажите https-адрес")
		}
		if _, err := os.Stat(strings.TrimPrefix(in.RepoURL, "file://")); err != nil {
			return invalid("локальный путь не найден")
		}
	} else if _, err := secure.ValidateRemoteURL(ctx, in.RepoURL, a.Cfg.AllowLocalRepos); err != nil {
		return invalid("адрес репозитория: %v", err)
	}
	switch in.Provider {
	case "", domain.ProviderNone:
		in.Provider = domain.ProviderNone
		in.ProviderURL, in.ProviderProjectID = "", ""
	case domain.ProviderT1Code:
		if in.ProviderProjectID == "" || in.ProviderURL == "" {
			return invalid("для Т1 Код укажите адрес инстанса и ID/путь проекта")
		}
		if _, err := secure.ValidateRemoteURL(ctx, in.ProviderURL, a.Cfg.AllowLocalRepos); err != nil {
			return invalid("адрес Т1 Код: %v", err)
		}
	default:
		return invalid("неизвестный провайдер %q", in.Provider)
	}
	if in.Token != "" && !in.ClearToken {
		destination := in.ProviderURL
		if destination == "" && !gitparse.IsLocalPath(in.RepoURL) {
			destination = in.RepoURL
		}
		if destination != "" {
			u, err := url.Parse(destination)
			if err != nil || secure.ValidateTokenURL(u) != nil {
				return invalid("для передачи токена нужен HTTPS или локальный IP loopback")
			}
		}
	}
	if len(in.Token) > 500 {
		return invalid("слишком длинный токен")
	}
	return nil
}

// При разных адресах общий токен предназначен только для API провайдера.
func gitToken(repo, provider, token string) string {
	if token == "" || gitparse.IsLocalPath(repo) {
		return ""
	}
	if provider == "" {
		return token
	}
	r, err := url.Parse(repo)
	p, perr := url.Parse(provider)
	if err != nil || perr != nil || r.Scheme != p.Scheme || !strings.EqualFold(r.Host, p.Host) {
		return ""
	}
	return token
}

// CreateProject создаёт проект пользователя ownerID (0 — без владельца, например по
// сервисному API-токену); токен сохраняется только в зашифрованном виде.
func (a *App) CreateProject(ctx context.Context, ownerID int64, in ProjectInput) (domain.Project, error) {
	if err := a.validate(ctx, &in); err != nil {
		return domain.Project{}, err
	}
	enc, err := a.Box.Encrypt(in.Token)
	if err != nil {
		return domain.Project{}, err
	}
	p := domain.Project{OwnerID: ownerID, Name: in.Name, RepoURL: in.RepoURL, Branch: in.Branch, Provider: in.Provider,
		ProviderURL: in.ProviderURL, ProviderProjectID: in.ProviderProjectID, TokenEnc: enc}
	if err := a.Store.CreateProject(ctx, &p); err != nil {
		return domain.Project{}, err
	}
	a.Log.Info("проект создан", "project", p.ID, "name", p.Name, "owner", ownerID)
	return p, nil
}

// UpdateProject изменяет настройки проекта. Смена репозитория сбрасывает клон.
func (a *App) UpdateProject(ctx context.Context, id int64, in ProjectInput) (domain.Project, error) {
	if !a.acquire(id) {
		return domain.Project{}, domain.ErrSyncActive
	}
	defer a.release(id)
	p, err := a.Store.GetProject(ctx, id)
	if err != nil {
		return p, err
	}
	if err := a.validate(ctx, &in); err != nil {
		return p, err
	}
	switch {
	case in.ClearToken:
		p.TokenEnc = nil
	case in.Token != "":
		if p.TokenEnc, err = a.Box.Encrypt(in.Token); err != nil {
			return p, err
		}
	case p.RepoURL != in.RepoURL || p.ProviderURL != in.ProviderURL || p.Provider != in.Provider:
		p.TokenEnc = nil
	}
	repoChanged := p.RepoURL != in.RepoURL
	p.Name, p.RepoURL, p.Branch, p.Provider = in.Name, in.RepoURL, in.Branch, in.Provider
	p.ProviderURL, p.ProviderProjectID = in.ProviderURL, in.ProviderProjectID
	if err := a.Store.UpdateProject(ctx, &p); err != nil {
		return p, err
	}
	if repoChanged {
		_ = os.RemoveAll(a.repoDir(id))
	}
	p.HasToken = len(p.TokenEnc) > 0
	return p, nil
}

// DeleteProject удаляет проект, его данные и клон.
func (a *App) DeleteProject(ctx context.Context, id int64) error {
	if !a.acquire(id) {
		return domain.ErrSyncActive
	}
	defer a.release(id)
	if err := a.Store.DeleteProject(ctx, id); err != nil {
		return err
	}
	a.reviewSnapshots.Delete(id)
	return os.RemoveAll(a.repoDir(id))
}

func (a *App) repoDir(id int64) string {
	return filepath.Join(a.Cfg.ReposDir, fmt.Sprint(id))
}
