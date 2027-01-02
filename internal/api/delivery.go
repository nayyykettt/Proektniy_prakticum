package api

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"teampulse/internal/domain"
	"teampulse/internal/httpx"
	"teampulse/internal/metrics"
)

func (h *Handler) board(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	board, err := h.App.Store.LoadBoard(r.Context(), id)
	if err != nil {
		h.fail(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, board)
}

func (h *Handler) delivery(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	data, err := h.App.Store.LoadDelivery(r.Context(), id)
	if err != nil {
		h.fail(w, err)
		return
	}
	data.ObservedAt = time.Now().UTC()
	httpx.JSON(w, http.StatusOK, data)
}

func (h *Handler) recordDelivery(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err == nil {
		err = h.saveDelivery(r, id)
	}
	if err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// События приходят от систем, в которых зафиксированы фактические даты.
// Не подменяем готовность временем открытия MR или выпуск датой merge.
func (h *Handler) saveDelivery(r *http.Request, id int64) error {
	ctx, store := r.Context(), h.App.Store
	authors, err := store.ListAuthors(ctx, id)
	if err != nil {
		return err
	}
	people := slices.DeleteFunc(authors, metrics.IsBot)
	participant := func(aid int64) bool {
		return aid == 0 || slices.ContainsFunc(people, func(a domain.Author) bool { return a.ID == aid })
	}
	now := time.Now().UTC()
	validEntry := func(ref string, author int64, start time.Time, end *time.Time) bool {
		return ref != "" && utf8.RuneCountInString(ref) <= 200 && participant(author) && !start.IsZero() && !start.After(now) &&
			(end == nil || (!end.Before(start) && !end.After(now)))
	}
	switch r.PathValue("kind") {
	case "reviews":
		var review domain.DeliveryReview
		if err := decode(r, &review); err != nil {
			return err
		}
		review.Ref = strings.TrimSpace(review.Ref)
		if !validEntry(review.Ref, review.AuthorID, review.ReadyAt, review.ReviewedAt) || !participant(review.ReviewerID) ||
			(review.ReviewedAt == nil) != (review.ReviewerID == 0) || (review.ReviewerID != 0 && review.ReviewerID == review.AuthorID) {
			return fmt.Errorf("%w: проверьте ID, участников и даты ревью", domain.ErrInvalid)
		}
		return store.SaveDeliveryReview(ctx, id, review)
	case "releases":
		var change domain.ReleasedChange
		if err := decode(r, &change); err != nil {
			return err
		}
		change.Ref = strings.TrimSpace(change.Ref)
		if !validEntry(change.Ref, change.AuthorID, change.ReleasedAt, change.IncidentAt) ||
			(change.IncidentAt == nil && change.IncidentKind != "") ||
			(change.IncidentAt != nil && change.IncidentKind != "regression" && change.IncidentKind != "rollback") {
			return fmt.Errorf("%w: проверьте ID, автора, даты и тип инцидента", domain.ErrInvalid)
		}
		return store.SaveReleasedChange(ctx, id, change)
	case "accept":
		// Service keys collect raw observations. They cannot impersonate an
		// owner, approve a budget, backdate credit or attest delivery.
		actor := httpx.User(r).ID
		if actor == 0 || httpx.IsService(r) {
			return fmt.Errorf("%w: приёмка требует авторизованного владельца проекта", domain.ErrInvalid)
		}
		var in struct {
			CardID     int64     `json:"card_id"`
			AuthorID   int64     `json:"author_id"`
			AcceptedAt time.Time `json:"accepted_at,omitempty"`
			Kind       string    `json:"evidence_kind"`
			Ref        string    `json:"evidence_ref"`
			PRRefs     string    `json:"linked_prs,omitempty"`
			Note       string    `json:"evidence_note"`
			Confirmed  bool      `json:"confirmed"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		if !participant(in.AuthorID) || !in.Confirmed || (!in.AcceptedAt.IsZero() && in.AcceptedAt.After(now)) {
			return domain.ErrInvalid
		}
		board, err := store.LoadBoard(ctx, id)
		if err != nil {
			return err
		}
		card := board.Card(in.CardID)
		if card == nil {
			return domain.ErrNotFound
		}
		proof := domain.BoardAcceptance{Kind: in.Kind, Ref: in.Ref, PRRefs: in.PRRefs, Note: in.Note, AcceptedBy: actor, Confirmed: in.Confirmed}
		if _, _, err := proof.Normalize(*card); err != nil {
			return err
		}
		// Replays are idempotent only for the same owner, recipient and proof.
		if card.Closed {
			if card.Acceptance != nil && *card.Acceptance == proof && card.AssigneeID == in.AuthorID {
				return nil
			}
			return fmt.Errorf("%w: результат уже принят с другими данными", domain.ErrConflict)
		}
		at := now.UTC().Truncate(time.Second) // never use a caller's report date
		award, task, err := board.Accept(in.CardID, in.AuthorID, people, at, proof)
		if err != nil {
			return err
		}
		return store.SaveBoard(ctx, id, board, award, task)
	case "work":
		var in struct {
			CardID int64 `json:"card_id"`
			domain.TaskWork
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		task, err := store.Acceptance(ctx, id, in.CardID)
		if err != nil {
			return err
		}
		if task == nil {
			return domain.ErrNotFound
		}
		if !participant(in.AuthorID) || in.AuthorID == 0 || in.StartedAt.IsZero() || in.EndedAt.Unix() <= in.StartedAt.Unix() || in.EndedAt.After(task.AcceptedAt) {
			return fmt.Errorf("%w: проверьте участника и интервал работы до приёмки", domain.ErrInvalid)
		}
		return store.ChangeTaskWork(ctx, id, in.CardID, in.TaskWork, false)
	case "verify":
		var in struct {
			CardID int64 `json:"card_id"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		return store.VerifyTaskWork(ctx, id, in.CardID, &now)
	default:
		return domain.ErrNotFound
	}
}
