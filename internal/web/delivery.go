package web

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"teampulse/internal/app"
	"teampulse/internal/domain"
	"teampulse/internal/httpx"
	"teampulse/internal/metrics"
	"teampulse/internal/report"
)

type deliveryView struct {
	Filter     Filter
	period     domain.Period
	Teams      []domain.Team
	Summary    *report.Data
	AIReleases int
	Stable     *float64
	AITools    map[string]string
	Base
	domain.DeliveryData
	Authors   []domain.Author
	Names     map[int64]string
	Task      *domain.AcceptedTask
	Review    domain.DeliveryReview
	Change    domain.ReleasedChange
	TaskHours float64
}

func (h *Handler) loadDelivery(w http.ResponseWriter, r *http.Request) (deliveryView, bool) {
	p, ok := h.project(w, r)
	if !ok {
		return deliveryView{}, false
	}
	filter, period, err := parseFilter(r)
	if err != nil {
		h.fail(w, r, err)
		return deliveryView{}, false
	}
	d, err := h.App.Store.LoadDelivery(r.Context(), p.ID)
	if err != nil {
		h.fail(w, r, err)
		return deliveryView{}, false
	}
	authors, err := h.App.Store.ListAuthors(r.Context(), p.ID)
	if err != nil {
		h.fail(w, r, err)
		return deliveryView{}, false
	}
	v := deliveryView{
		Filter: filter, period: period,
		AITools: domain.AITools, Base: h.base(r, "Журнал поставки — "+p.Name), DeliveryData: d,
		Names: map[int64]string{},
	}
	v.Project, v.Tab = p, "delivery"
	v.Links = filter.projectLinks(p.ID)
	byID := make(map[int64]domain.Author, len(authors))
	for _, a := range authors {
		v.Names[a.ID], byID[a.ID] = a.Name, a
		if !metrics.IsBot(a) {
			v.Authors = append(v.Authors, a)
		}
	}
	q := r.URL.Query()
	if id, _ := strconv.ParseInt(q.Get("task"), 10, 64); id > 0 {
		if i := slices.IndexFunc(d.Tasks, func(t domain.AcceptedTask) bool { return t.CardID == id }); i >= 0 {
			v.Task = &d.Tasks[i]
			v.TaskHours = metrics.TaskPersonHours(v.Task.Work, byID)
		}
	}
	if ref := q.Get("review"); ref != "" {
		if i := slices.IndexFunc(d.Reviews, func(row domain.DeliveryReview) bool { return row.Ref == ref }); i >= 0 {
			v.Review = d.Reviews[i]
		}
	}
	if ref := q.Get("change"); ref != "" {
		if i := slices.IndexFunc(d.Changes, func(row domain.ReleasedChange) bool { return row.Ref == ref }); i >= 0 {
			v.Change = d.Changes[i]
		}
	}
	if v.Change.Evidence == nil {
		v.Change.Evidence = &domain.ReleaseEvidence{}
	}
	return v, true
}

func (h *Handler) delivery(w http.ResponseWriter, r *http.Request) {
	if v, ok := h.loadDelivery(w, r); ok {
		var err error
		v.Teams, err = h.App.Store.ListTeams(r.Context(), v.Project.ID)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		v.Summary, err = h.App.Analyze(r.Context(), v.Project.ID, v.period, app.Scope{TeamID: v.Filter.TeamID})
		if err != nil {
			h.fail(w, r, err)
			return
		}
		if agents := v.Summary.Agents; agents != nil {
			for _, g := range agents.Groups {
				if g.Period == "current" && (g.Mode == "agent" || g.Mode == "assisted") {
					v.AIReleases += g.Total
				}
			}
		}
		if rate := v.Summary.Snapshot.Summary.Regression14Share; rate != nil {
			stable := 100 - *rate
			v.Stable = &stable
		}
		h.render(w, r, http.StatusOK, "delivery.html", v)
	}
}

func (h *Handler) updateDelivery(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		h.fail(w, r, err)
		return
	}
	v, ok := h.loadDelivery(w, r)
	if !ok {
		return
	}
	anchor, err := h.saveDeliveryEntry(r, &v)
	if err != nil {
		status, msg := httpx.StatusOf(err)
		v.Error = msg
		h.render(w, r, status, "delivery.html", v)
		return
	}
	query := r.URL.Query()
	query.Set("msg", "saved")
	http.Redirect(w, r, r.URL.Path+"?"+query.Encode()+anchor, http.StatusSeeOther)
}

func (h *Handler) saveDeliveryEntry(r *http.Request, v *deliveryView) (string, error) {
	form, ctx, id, store := r.PostForm, r.Context(), v.Project.ID, h.App.Store
	now := time.Now().UTC()
	ref := strings.TrimSpace(form.Get("ref"))
	author := func(field string) (int64, error) {
		val := form.Get(field)
		if val == "" {
			return 0, nil
		}
		aid, _ := strconv.ParseInt(val, 10, 64)
		if !slices.ContainsFunc(v.Authors, func(a domain.Author) bool { return a.ID == aid }) {
			return 0, deliveryError("выберите участника проекта")
		}
		return aid, nil
	}

	action := form.Get("action")
	switch action {
	case "review", "review-delete", "release", "release-delete":
		if ref == "" || utf8.RuneCountInString(ref) > 200 {
			return "", deliveryError("укажите уникальный ID длиной до 200 символов")
		}
	case "work-add", "work-delete", "work-verify", "work-reopen":
		if v.Task == nil {
			return "", domain.ErrNotFound
		}
	}

	switch action {
	case "review":
		ready, reviewed, err := deliveryDates(form, now, "ready", "reviewed")
		if err != nil {
			return "#reviews", err
		}
		requester, err := author("author")
		if err != nil {
			return "#reviews", err
		}
		reviewer, err := author("reviewer")
		if err != nil {
			return "#reviews", err
		}
		if (reviewed == nil) != (reviewer == 0) || (reviewer != 0 && reviewer == requester) {
			return "#reviews", deliveryError("для ответа укажите другого участника и время его ответа")
		}
		v.Review = domain.DeliveryReview{Ref: ref, AuthorID: requester, ReadyAt: ready, ReviewedAt: reviewed, ReviewerID: reviewer}
		return "#reviews", store.SaveDeliveryReview(ctx, id, v.Review)
	case "review-delete":
		return "#reviews", store.DeleteDeliveryEntry(ctx, id, ref, true)
	case "release":
		released, incident, err := deliveryDates(form, now, "released", "incident")
		if err != nil {
			return "#releases", err
		}
		owner, err := author("author")
		if err != nil {
			return "#releases", err
		}
		kind := form.Get("kind")
		if (incident == nil && kind != "") || (incident != nil && kind != "regression" && kind != "rollback") {
			return "#releases", deliveryError("для инцидента укажите время и выберите регрессию или откат")
		}
		ev := &domain.ReleaseEvidence{Tool: form.Get("tool"), Mode: form.Get("mode"), Risk: form.Get("risk"), Tests: form.Get("tests"), Security: form.Get("security")}
		for key, dst := range map[string]**int{"review_minutes": &ev.ReviewMinutes, "fix_minutes": &ev.FixMinutes} {
			if raw := form.Get(key); raw != "" {
				n, err := strconv.Atoi(raw)
				if err != nil {
					return "#releases", deliveryError("укажите целое число минут")
				}
				*dst = &n
			}
		}
		if !ev.Valid() {
			return "#releases", deliveryError("указывайте инструмент только для работы с ИИ. Проверьте режим, риск, результаты проверок и минуты")
		}
		if !form.Has("mode") {
			ev = nil
		}
		v.Change = domain.ReleasedChange{Evidence: ev, Ref: ref, AuthorID: owner, ReleasedAt: released, IncidentAt: incident, IncidentKind: kind}
		return "#releases", store.SaveReleasedChange(ctx, id, v.Change)
	case "release-delete":
		return "#releases", store.DeleteDeliveryEntry(ctx, id, ref, false)
	case "work-add", "work-delete":
		start, end, err := deliveryDates(form, now, "started", "ended")
		if err != nil {
			return "#work", err
		}
		if end == nil || !end.After(start) || end.After(v.Task.AcceptedAt) {
			return "#work", deliveryError("интервал должен закончиться после начала и не позже приёмки")
		}
		worker, err := author("author")
		if err != nil {
			return "#work", err
		}
		if worker == 0 {
			return "#work", deliveryError("укажите участника, который выполнил работу")
		}
		return "#work", store.ChangeTaskWork(ctx, id, v.Task.CardID, domain.TaskWork{
			AuthorID: worker, StartedAt: start, EndedAt: *end,
		}, action == "work-delete")
	case "work-verify", "work-reopen":
		var verified *time.Time
		if action == "work-verify" {
			if len(v.Task.Work) == 0 {
				return "#work", deliveryError("добавьте фактические интервалы работы")
			}
			verified = &now
		}
		return "#work", store.VerifyTaskWork(ctx, id, v.Task.CardID, verified)
	default:
		return "", deliveryError("неизвестное действие с журналом")
	}
}

const deliveryDateLayout = "2006-01-02T15:04:05"

func deliveryDates(form url.Values, now time.Time, startField, endField string) (time.Time, *time.Time, error) {
	parse := func(field string) (time.Time, error) {
		raw := form.Get(field)
		at, err := time.Parse(deliveryDateLayout, raw)
		if err != nil {
			at, err = time.Parse("2006-01-02T15:04", raw)
		}
		if err != nil || at.IsZero() || at.After(now) {
			return time.Time{}, deliveryError("укажите действительные дату и время UTC в прошлом")
		}
		return at, nil
	}
	start, err := parse(startField)
	if err != nil || form.Get(endField) == "" {
		return start, nil, err
	}
	end, err := parse(endField)
	if err != nil {
		return start, nil, err
	}
	if end.Before(start) {
		return start, nil, deliveryError("вторая дата должна быть не раньше первой")
	}
	return start, &end, nil
}

func deliveryError(msg string) error {
	return fmt.Errorf("%w: %s", domain.ErrInvalid, msg)
}
