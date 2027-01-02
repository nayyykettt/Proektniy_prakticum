package httpx

import (
	"fmt"
	"net/http"
	"strconv"

	"teampulse/internal/app"
	"teampulse/internal/domain"
)

// CheckAccess проверяет доступ к проекту {id} и отчёту {rid} из пути запроса.
// Чужой проект неотличим от несуществующего (404), чтобы не раскрывать его наличие.
func CheckAccess(r *http.Request, a *app.App) error {
	var projectID int64
	if r.PathValue("rid") != "" {
		rid, err := PathID(r, "rid")
		if err != nil {
			return err
		}
		rep, err := a.Store.GetReport(r.Context(), rid)
		if err != nil {
			return err
		}
		projectID = rep.ProjectID
	}
	if r.PathValue("id") != "" {
		id, err := PathID(r, "id")
		if err != nil {
			return err
		}
		projectID = id
	}
	if projectID == 0 {
		return nil
	}
	p, err := a.Store.GetProject(r.Context(), projectID)
	if err != nil {
		return err
	}
	if !CanAccess(r, p) {
		return domain.ErrNotFound
	}
	return nil
}

// PathID разбирает числовой параметр пути.
func PathID(r *http.Request, name string) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("%w: некорректный идентификатор %s", domain.ErrInvalid, name)
	}
	return id, nil
}

// ParseTeamID разбирает фильтр команды. Пустое значение и 0 означают весь проект.
func ParseTeamID(value string) (int64, error) {
	if value == "" {
		return 0, nil
	}
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id < 0 {
		return 0, fmt.Errorf("%w: некорректный team", domain.ErrInvalid)
	}
	return id, nil
}
