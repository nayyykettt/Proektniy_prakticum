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

	"teampulse/internal/domain"
	"teampulse/internal/httpx"
	"teampulse/internal/metrics"
)

type boardView struct {
	Base
	Board       domain.Board
	Available   map[int]domain.Issue
	Linked      map[int]domain.Issue
	Developers  []domain.Author
	AuthorNames map[int64]string
	Awards      map[int64]*domain.BoardAward
	OpenCardID  int64
	MaxPoints   int
}

const maxBoardCardPoints = 10000

func (h *Handler) loadBoard(w http.ResponseWriter, r *http.Request) (boardView, bool) {
	p, ok := h.project(w, r)
	if !ok {
		return boardView{}, false
	}
	filter, _, err := parseFilter(r)
	if err != nil {
		h.fail(w, r, err)
		return boardView{}, false
	}
	b, err := h.App.Store.LoadBoard(r.Context(), p.ID)
	if err != nil {
		h.fail(w, r, err)
		return boardView{}, false
	}
	authors, err := h.App.Store.ListAuthors(r.Context(), p.ID)
	if err != nil {
		h.fail(w, r, err)
		return boardView{}, false
	}
	awards, err := h.App.Store.ListBoardAwards(r.Context(), p.ID, nil)
	if err != nil {
		h.fail(w, r, err)
		return boardView{}, false
	}
	base := h.base(r, "Доска — "+p.Name)
	base.Project, base.Tab = p, "board"
	base.Links = filter.projectLinks(p.ID)

	v := boardView{Base: base, Board: b, AuthorNames: map[int64]string{}, Awards: map[int64]*domain.BoardAward{}, MaxPoints: maxBoardCardPoints}
	for _, a := range authors {
		v.AuthorNames[a.ID] = a.Name
		if !metrics.IsBot(a) {
			v.Developers = append(v.Developers, a)
		}
	}
	if p.Provider == domain.ProviderT1Code {
		issues, err := h.App.Store.BoardIssues(r.Context(), p.ID)
		if err != nil {
			h.fail(w, r, err)
			return v, false
		}
		v.Available = map[int]domain.Issue{}
		v.Linked = map[int]domain.Issue{}
		for _, issue := range issues {
			v.Available[issue.IID] = issue
		}
		for _, col := range b.Columns {
			for _, card := range col.Cards {
				if issue, ok := v.Available[card.IssueIID]; ok {
					v.Linked[issue.IID] = issue
					delete(v.Available, issue.IID)
				}
			}
		}
	}
	for i := range awards {
		v.Awards[awards[i].CardID] = &awards[i]
	}
	return v, true
}

func (h *Handler) board(w http.ResponseWriter, r *http.Request) {
	if v, ok := h.loadBoard(w, r); ok {
		h.render(w, r, http.StatusOK, "board.html", v)
	}
}

func (h *Handler) updateBoard(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		h.fail(w, r, err)
		return
	}
	v, ok := h.loadBoard(w, r)
	if !ok {
		return
	}
	revision, err := strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
	if err != nil || revision != v.Board.Revision {
		v.Error = "Доска уже изменилась. Повторите действие."
		h.render(w, r, http.StatusConflict, "board.html", v)
		return
	}
	action := r.PostForm.Get("action")
	previousID, _ := strconv.ParseInt(r.PostForm.Get("card"), 10, 64)
	previousColumn, _ := v.Board.CardIndex(previousID)
	wasInProgress := previousColumn >= 0 && v.Board.Columns[previousColumn].ID == domain.BoardInProgressColumnID
	workCount := 0
	if i := v.Board.ColumnIndex(domain.BoardInProgressColumnID); i >= 0 {
		workCount = len(v.Board.Columns[i].Cards)
	}
	var anchor string
	if action == "issue-link" {
		anchor, err = v.linkIssue(r.PostForm)
	} else {
		anchor, err = applyBoardChange(&v.Board, r.PostForm)
	}
	var award *domain.BoardAward
	var accepted *domain.AcceptedTask
	cardID, _ := strconv.ParseInt(strings.TrimPrefix(anchor, "#card-"), 10, 64)
	now := time.Now().UTC().Truncate(time.Second)
	if err == nil && cardID > 0 {
		col, row := v.Board.CardIndex(cardID)
		if col >= 0 {
			card := &v.Board.Columns[col].Cards[row]
			enteredWork := !wasInProgress && v.Board.Columns[col].ID == domain.BoardInProgressColumnID && action != "card-close"
			if !card.Closed && card.StartedAt == nil && (action == "card-start" || enteredWork) {
				card.StartedAt = &now
			}
		}
	}
	message := "board_saved"
	if err == nil && action == "column-delete" && anchor == fmt.Sprintf("#column-%d", domain.BoardInProgressColumnID) {
		i := v.Board.ColumnIndex(domain.BoardInProgressColumnID)
		for j := workCount; j < len(v.Board.Columns[i].Cards); j++ {
			card := &v.Board.Columns[i].Cards[j]
			if !card.Closed && card.StartedAt == nil {
				card.StartedAt = &now
			}
		}
	}
	if err == nil && action == "card-close" {
		authorID, _ := strconv.ParseInt(r.PostForm.Get("author"), 10, 64)
		award, accepted, err = v.Board.Accept(cardID, authorID, v.Developers, now)
		message = "board_closed"
		if award != nil {
			message = "board_awarded"
		}
	}
	if err != nil {
		status, msg := httpx.StatusOf(err)
		v.Error = msg
		v.OpenCardID, _ = strconv.ParseInt(r.PostForm.Get("card"), 10, 64)
		h.render(w, r, status, "board.html", v)
		return
	}
	if err := h.App.Store.SaveBoard(r.Context(), v.Project.ID, v.Board, award, accepted); err != nil {
		h.fail(w, r, err)
		return
	}
	http.Redirect(w, r, v.Links.Board+"&msg="+message+anchor, http.StatusSeeOther)
}

func applyBoardChange(b *domain.Board, form url.Values) (string, error) {
	id := func(name string) int64 {
		v, _ := strconv.ParseInt(form.Get(name), 10, 64)
		return v
	}
	action := form.Get("action")
	switch action {
	case "column-add", "column-edit", "column-delete":
		label := form.Get("label")
		if i := b.ColumnIndex(id("column")); i >= 0 && !form.Has("label") {
			label = b.Columns[i].Label
		}
		switch label {
		case "", "planned", "active", "review", "done":
		default:
			return "", fmt.Errorf("%w: неизвестная метка столбца", domain.ErrInvalid)
		}
		return changeBoardColumn(b, action, id("column"), id("move_to"), strings.TrimSpace(form.Get("title")), label)
	case "card-start":
		cardID := id("card")
		col, _ := b.CardIndex(cardID)
		if col < 0 {
			return "", domain.ErrNotFound
		}
		return fmt.Sprintf("#card-%d", cardID), nil
	case "card-move":
		cardID := id("card")
		return fmt.Sprintf("#card-%d", cardID), b.MoveCard(cardID, id("column"), id("before"))
	case "card-add", "card-edit", "card-delete", "card-close":
		card := domain.BoardCard{ID: id("card"), Title: strings.TrimSpace(form.Get("title")), Description: strings.TrimSpace(form.Get("description"))}
		card.Type = strings.TrimSpace(form.Get("type"))
		card.Size = strings.TrimSpace(form.Get("size"))
		if col, row := b.CardIndex(card.ID); col >= 0 {
			previous := b.Columns[col].Cards[row]
			if previous.Closed || !form.Has("type") {
				card.Type = previous.Type
			}
			if previous.Closed || !form.Has("size") {
				card.Size = previous.Size
			}
		}
		return changeBoardCard(b, action, id("column"), card, strings.TrimSpace(form.Get("points")))
	default:
		return "", fmt.Errorf("%w: неизвестное действие с доской", domain.ErrInvalid)
	}
}

func changeBoardColumn(b *domain.Board, action string, id, moveTo int64, title, label string) (string, error) {
	if action != "column-delete" && (title == "" || utf8.RuneCountInString(title) > 80) {
		return "", fmt.Errorf("%w: введите название столбца длиной от 1 до 80 символов", domain.ErrInvalid)
	}
	if action == "column-add" {
		id = b.NextID
		b.NextID++
		b.Columns = append(b.Columns, domain.BoardColumn{ID: id, Title: title, Label: label})
		return fmt.Sprintf("#column-%d", id), nil
	}
	i := b.ColumnIndex(id)
	if i < 0 {
		return "", domain.ErrNotFound
	}
	if action == "column-edit" {
		b.Columns[i].Title = title
		b.Columns[i].Label = label
		return fmt.Sprintf("#column-%d", id), nil
	}
	var anchor string
	if len(b.Columns[i].Cards) > 0 {
		to := b.ColumnIndex(moveTo)
		if to < 0 || to == i {
			return "", fmt.Errorf("%w: выберите другой столбец, чтобы сохранить карточки", domain.ErrInvalid)
		}
		b.Columns[to].Cards = append(b.Columns[to].Cards, b.Columns[i].Cards...)
		anchor = fmt.Sprintf("#column-%d", moveTo)
	}
	b.Columns = slices.Delete(b.Columns, i, i+1)
	return anchor, nil
}

func changeBoardCard(b *domain.Board, action string, columnID int64, card domain.BoardCard, price string) (string, error) {
	if action != "card-delete" {
		if card.Title == "" || utf8.RuneCountInString(card.Title) > 120 {
			return "", fmt.Errorf("%w: введите название карточки длиной от 1 до 120 символов", domain.ErrInvalid)
		}
		if utf8.RuneCountInString(card.Description) > 4000 {
			return "", fmt.Errorf("%w: описание карточки должно быть не длиннее 4000 символов", domain.ErrInvalid)
		}
	}
	if action != "card-delete" && (utf8.RuneCountInString(card.Type) > 40 || utf8.RuneCountInString(card.Size) > 20) {
		return "", fmt.Errorf("%w: тип задачи — до 40 символов, размер — до 20", domain.ErrInvalid)
	}
	if action == "card-add" {
		points, err := boardCardPrice(price, 0)
		if err != nil {
			return "", err
		}
		i := b.ColumnIndex(columnID)
		if i < 0 {
			return "", domain.ErrNotFound
		}
		card.ID = b.NextID
		card.Points = points
		b.NextID++
		b.Columns[i].Cards = append(b.Columns[i].Cards, card)
		return fmt.Sprintf("#card-%d", card.ID), nil
	}
	from, i := b.CardIndex(card.ID)
	if from < 0 {
		return "", domain.ErrNotFound
	}
	if action == "card-delete" {
		b.Columns[from].Cards = slices.Delete(b.Columns[from].Cards, i, i+1)
		return fmt.Sprintf("#column-%d", b.Columns[from].ID), nil
	}
	if b.ColumnIndex(columnID) < 0 {
		return "", domain.ErrNotFound
	}
	previous := b.Columns[from].Cards[i]
	card.Closed, card.Points, card.StartedAt = previous.Closed, previous.Points, previous.StartedAt
	card.IssueIID = previous.IssueIID
	if !card.Closed && card.IssueIID == 0 {
		points, err := boardCardPrice(price, previous.Points)
		if err != nil {
			return "", err
		}
		card.Points = points
	}
	b.Columns[from].Cards[i] = card
	if columnID != b.Columns[from].ID {
		if err := b.MoveCard(card.ID, columnID, 0); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("#card-%d", card.ID), nil
}

func boardCardPrice(value string, current int) (int, error) {
	if value == "" {
		return current, nil
	}
	points, err := strconv.Atoi(value)
	if err != nil || points < 0 || points > maxBoardCardPoints {
		return 0, fmt.Errorf("%w: цена задания — целое число от 0 до %d баллов", domain.ErrInvalid, maxBoardCardPoints)
	}
	return points, nil
}

// linkIssue связывает исходную задачу с одной карточкой. Приёмка остаётся
// отдельным событием поставки, единственный источник баллов — Т1 Код.
func (v *boardView) linkIssue(form url.Values) (string, error) {
	iid, err := strconv.Atoi(form.Get("issue"))
	issue, ok := v.Available[iid]
	if err != nil || iid <= 0 || !ok {
		return "", fmt.Errorf("%w: выберите доступную задачу Т1 Код", domain.ErrInvalid)
	}
	b := &v.Board
	if form.Get("card") != "" {
		id, err := strconv.ParseInt(form.Get("card"), 10, 64)
		col, row := b.CardIndex(id)
		if err != nil || col < 0 {
			return "", domain.ErrNotFound
		}
		card := &b.Columns[col].Cards[row]
		if card.Closed || card.IssueIID != 0 {
			return "", fmt.Errorf("%w: карточка уже принята или связана", domain.ErrConflict)
		}
		card.IssueIID = iid
		card.Points = 0
		return fmt.Sprintf("#card-%d", id), nil
	}
	if len(b.Columns) == 0 {
		return "", fmt.Errorf("%w: сначала добавьте столбец", domain.ErrInvalid)
	}
	title := []rune(strings.TrimSpace(issue.Title))
	if len(title) > 120 {
		title = title[:120]
	}
	if len(title) == 0 {
		title = []rune(fmt.Sprintf("Т1 Код #%d", iid))
	}
	card := domain.BoardCard{IssueIID: iid, Title: string(title)}
	return changeBoardCard(b, "card-add", b.Columns[0].ID, card, "0")
}
