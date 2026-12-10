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
	base.DashboardURL = fmt.Sprintf("/projects/%d?%s", p.ID, filter.Query())
	base.BoardURL = fmt.Sprintf("/projects/%d/board?%s", p.ID, filter.Query())
	base.ReportsURL = fmt.Sprintf("/projects/%d/reports?%s", p.ID, filter.Query())
	v := boardView{Base: base, Board: b, AuthorNames: map[int64]string{}, Awards: map[int64]*domain.BoardAward{}, MaxPoints: maxBoardCardPoints}
	for _, a := range authors {
		v.AuthorNames[a.ID] = a.Name
		if !metrics.IsBot(a) {
			v.Developers = append(v.Developers, a)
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
	anchor, err := applyBoardChange(&v.Board, r.PostForm)
	var award *domain.BoardAward
	message := "board_saved"
	if err == nil && r.PostForm.Get("action") == "card-close" {
		cardID, _ := strconv.ParseInt(r.PostForm.Get("card"), 10, 64)
		authorID, _ := strconv.ParseInt(r.PostForm.Get("author"), 10, 64)
		award, err = closeBoardCard(&v.Board, cardID, authorID, v.Developers)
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
	if err := h.App.Store.SaveBoard(r.Context(), v.Project.ID, v.Board, award); err != nil {
		h.fail(w, r, err)
		return
	}
	http.Redirect(w, r, v.BoardURL+"&msg="+message+anchor, http.StatusSeeOther)
}

func applyBoardChange(b *domain.Board, form url.Values) (string, error) {
	id := func(name string) int64 {
		v, _ := strconv.ParseInt(form.Get(name), 10, 64)
		return v
	}
	action := form.Get("action")
	switch action {
	case "column-add", "column-edit", "column-delete":
		return changeBoardColumn(b, action, id("column"), id("move_to"), strings.TrimSpace(form.Get("title")))
	case "card-move":
		cardID := id("card")
		return fmt.Sprintf("#card-%d", cardID), b.MoveCard(cardID, id("column"), id("before"))
	case "card-add", "card-edit", "card-delete", "card-close":
		card := domain.BoardCard{ID: id("card"), Title: strings.TrimSpace(form.Get("title")), Description: strings.TrimSpace(form.Get("description"))}
		return changeBoardCard(b, action, id("column"), card, strings.TrimSpace(form.Get("points")))
	default:
		return "", fmt.Errorf("%w: неизвестное действие с доской", domain.ErrInvalid)
	}
}

func changeBoardColumn(b *domain.Board, action string, id, moveTo int64, title string) (string, error) {
	if action != "column-delete" && (title == "" || utf8.RuneCountInString(title) > 80) {
		return "", fmt.Errorf("%w: введите название столбца длиной от 1 до 80 символов", domain.ErrInvalid)
	}
	if action == "column-add" {
		id = b.NextID
		b.NextID++
		b.Columns = append(b.Columns, domain.BoardColumn{ID: id, Title: title})
		return fmt.Sprintf("#column-%d", id), nil
	}
	i := b.ColumnIndex(id)
	if i < 0 {
		return "", domain.ErrNotFound
	}
	if action == "column-edit" {
		b.Columns[i].Title = title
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
	card.Closed, card.Points = previous.Closed, previous.Points
	if !card.Closed {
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

func closeBoardCard(b *domain.Board, cardID, authorID int64, developers []domain.Author) (*domain.BoardAward, error) {
	col, row := b.CardIndex(cardID)
	if col < 0 {
		return nil, domain.ErrNotFound
	}
	card := &b.Columns[col].Cards[row]
	if card.Closed {
		return nil, fmt.Errorf("%w: задание уже закрыто", domain.ErrConflict)
	}
	if card.Points > 0 && !slices.ContainsFunc(developers, func(a domain.Author) bool { return a.ID == authorID }) {
		return nil, fmt.Errorf("%w: выберите разработчика для начисления баллов", domain.ErrInvalid)
	}
	card.Closed = true
	if card.Points == 0 {
		return nil, nil
	}
	return &domain.BoardAward{CardID: card.ID, AuthorID: authorID, Points: card.Points, Title: card.Title, ClosedAt: time.Now().UTC()}, nil
}
