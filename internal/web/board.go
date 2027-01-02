package web

import (
	"encoding/json"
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
	"teampulse/internal/zerocracy"
)

type boardView struct {
	Base
	Board          domain.Board
	Available      map[int]domain.Issue
	Linked         map[int]domain.Issue
	Developers     []domain.Author
	AuthorNames    map[int64]string
	Awards         map[int64]*domain.BoardAward
	OpenCardID     int64
	MaxPoints      int
	Roots          []domain.BoardCard
	AssignedShares map[int64]int
	SourceLabel    string
	Policy         zerocracy.Policy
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

	v := boardView{Base: base, Board: b, AuthorNames: map[int64]string{}, Awards: map[int64]*domain.BoardAward{}, MaxPoints: maxBoardCardPoints, AssignedShares: map[int64]int{}, Policy: h.App.Policy}
	if p.ScoringPolicy != "" {
		if err := json.Unmarshal([]byte(p.ScoringPolicy), &v.Policy); err != nil {
			h.fail(w, r, err)
			return v, false
		}
	}
	for _, a := range authors {
		v.AuthorNames[a.ID] = a.Name
		if !metrics.IsBot(a) {
			v.Developers = append(v.Developers, a)

		}
	}
	v.SourceLabel = "GitHub"
	if p.Provider == domain.ProviderT1Code {
		v.SourceLabel = "Т1 Код"
	}
	{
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
	for _, col := range b.Columns {
		for _, c := range col.Cards {
			if c.IsSubtask() {
				v.AssignedShares[c.RootID()] += c.Points
			}
			if !c.IsSubtask() && !c.Closed {
				v.Roots = append(v.Roots, c)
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
	now := time.Now().UTC().Truncate(time.Second)
	actor := v.User.ID
	form := r.PostForm
	author := func(name string) int64 { x, _ := strconv.ParseInt(form.Get(name), 10, 64); return x }
	previousCard := v.Board.Card(previousID)
	planAction := action == "card-approve-plan" || action == "card-propose-plan" || action == "card-confirm-plan" || action == "card-reject-plan"
	if action == "issue-link" {
		anchor, err = v.linkIssue(form)
	} else if planAction {
		anchor = fmt.Sprintf("#card-%d", previousID)
		if previousCard == nil {
			err = domain.ErrNotFound
		} else {
			switch action {
			case "card-approve-plan":
				if !previousCard.Closed && previousCard.PlanApprovedAt == nil {
					newPoints, e := boardCardPrice(form.Get("points"), previousCard.Points)
					if e != nil {
						err = e
						break
					}
					previousCard.Points = newPoints
					if form.Has("credit_role") {
						previousCard.CreditRole = form.Get("credit_role")
						if !validCreditRole(previousCard.CreditRole) {
							err = domain.ErrInvalid
							break
						}
					}
					if form.Has("author") {
						previousCard.AssigneeID = author("author")
					}
				}
				err = v.Board.ApprovePlan(previousID, actor, v.Developers, now, form.Get("reason"))
			case "card-propose-plan":
				pts, e := boardCardPrice(form.Get("new_points"), previousCard.Points)
				if e != nil {
					err = e
					break
				}
				err = v.Board.ProposePlan(previousID, actor, author("new_author"), pts, form.Get("reason"), v.Developers, now)
			case "card-confirm-plan":
				err = v.Board.ConfirmPlan(previousID, actor, v.Developers, now, form.Get("confirmed") == "1")
			case "card-reject-plan":
				err = v.Board.RejectPlan(previousID, actor, now, form.Get("confirmed") == "1")
			}
		}
	} else {
		anchor, err = applyBoardChange(&v.Board, form)
	}
	var award *domain.BoardAward
	var accepted *domain.AcceptedTask
	cardID, _ := strconv.ParseInt(strings.TrimPrefix(anchor, "#card-"), 10, 64)
	if err == nil && cardID > 0 {
		col, row := v.Board.CardIndex(cardID)
		if col >= 0 {
			card := &v.Board.Columns[col].Cards[row]
			enteredWork := !wasInProgress && v.Board.Columns[col].ID == domain.BoardInProgressColumnID && action != "card-close"
			if !card.Closed && card.StartedAt == nil && (action == "card-start" || enteredWork) {
				if card.PlanApprovedAt == nil && form.Has("author") {
					card.AssigneeID = author("author")
				}
				if card.PlanApprovedAt == nil && form.Has("credit_role") {
					card.CreditRole = form.Get("credit_role")
					if !validCreditRole(card.CreditRole) {
						err = domain.ErrInvalid
					}
				}
				if err == nil && card.PlanApprovedAt == nil && form.Has("points") {
					card.Points, err = boardCardPrice(form.Get("points"), card.Points)
				}
				if err == nil {
					err = v.Board.Start(card.ID, actor, v.Developers, now)
				}
			}
		}
	}
	message := "board_saved"
	if err == nil && action == "column-delete" && anchor == fmt.Sprintf("#column-%d", domain.BoardInProgressColumnID) {
		i := v.Board.ColumnIndex(domain.BoardInProgressColumnID)
		for j := workCount; j < len(v.Board.Columns[i].Cards); j++ {
			card := &v.Board.Columns[i].Cards[j]
			if !card.Closed && card.StartedAt == nil {
				if err = v.Board.Start(card.ID, actor, v.Developers, now); err != nil {
					break
				}
			}
		}
	}
	if err == nil && action == "card-close" {
		card := v.Board.Card(cardID)
		authorID := card.AssigneeID
		if form.Has("author") && author("author") != authorID {
			err = fmt.Errorf("%w: исполнитель должен совпадать с утверждённым планом", domain.ErrInvalid)
		} else {
			award, accepted, err = v.Board.Accept(cardID, authorID, v.Developers, now, domain.BoardAcceptance{Kind: form.Get("evidence_kind"), Ref: form.Get("evidence_ref"), PRRefs: form.Get("linked_prs"), Note: form.Get("evidence_note"), AcceptedBy: actor, Confirmed: form.Get("confirmed") == "1"})
		}
		message = "board_closed"
		if award != nil {
			message = "board_awarded"
		}
	}
	if err != nil {
		// A failed proposal may have modified several cards in memory (e.g.,
		// approving a root with an invalid child). Never display them as saved.
		saved, ok := h.loadBoard(w, r)
		if !ok {
			return
		}
		status, msg := httpx.StatusOf(err)
		saved.Error, saved.OpenCardID = msg, previousID
		h.render(w, r, status, "board.html", saved)
		return
	}
	if err := h.App.Store.SaveBoard(r.Context(), v.Project.ID, v.Board, award, accepted); err != nil {
		// Reload persisted state; an unsuccessful approval must not appear
		// as if the proposed plan/acceptance had been written.
		saved, ok := h.loadBoard(w, r)
		if !ok {
			return
		}
		status, msg := httpx.StatusOf(err)
		saved.Error, saved.OpenCardID = msg, previousID
		h.render(w, r, status, "board.html", saved)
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
		card := domain.BoardCard{ID: id("card"), ResultID: id("result"), AssigneeID: id("author"), CreditRole: strings.TrimSpace(form.Get("credit_role")), Title: strings.TrimSpace(form.Get("title")), Description: strings.TrimSpace(form.Get("description"))}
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
		if previous := b.Card(card.ID); previous != nil {
			if !form.Has("author") {
				card.AssigneeID = previous.AssigneeID
			}
			if !form.Has("credit_role") {
				card.CreditRole = previous.CreditRole
			}
		}
		switch card.CreditRole {
		case "", "contributor", "development", "review", "testing", "design", "documentation", "research":
		default:
			return "", domain.ErrInvalid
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
		if card.ResultID == 0 {
			card.ResultID = card.ID
		} else {
			root := b.Card(card.ResultID)
			if root == nil || root.IsSubtask() || root.Closed {
				return "", fmt.Errorf("%w: выберите открытый основной результат", domain.ErrInvalid)
			}
			if root.PlanApprovedAt != nil && points != 0 {
				return "", fmt.Errorf("%w: для утверждённого результата новую долю сначала создайте без баллов, затем согласуйте изменение", domain.ErrInvalid)
			}
		}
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
		previous := b.Columns[from].Cards[i]
		if previous.PlanApprovedAt != nil && !previous.Closed {
			return "", fmt.Errorf("%w: утверждённое задание нельзя удалить до завершения", domain.ErrConflict)
		}
		for _, col := range b.Columns {
			for _, child := range col.Cards {
				if child.IsSubtask() && child.RootID() == previous.ID {
					return "", fmt.Errorf("%w: сначала сохраните или удалите связанные подзадачи", domain.ErrConflict)
				}
			}
		}
		if previous.IsSubtask() {
			if root := b.Card(previous.RootID()); root != nil && root.PlanApprovedAt != nil {
				return "", fmt.Errorf("%w: доля результата сохраняется в журнале", domain.ErrConflict)
			}
		}
		b.Columns[from].Cards = slices.Delete(b.Columns[from].Cards, i, i+1)
		return fmt.Sprintf("#column-%d", b.Columns[from].ID), nil
	}
	if b.ColumnIndex(columnID) < 0 {
		return "", domain.ErrNotFound
	}
	previous := b.Columns[from].Cards[i]
	newPoints, err := boardCardPrice(price, previous.Points)
	if err != nil {
		return "", err
	}
	if previous.Closed || previous.StartedAt != nil || previous.PlanApprovedAt != nil || action == "card-close" {
		if !previous.Closed && (newPoints != previous.Points || card.AssigneeID != previous.AssigneeID || card.CreditRole != previous.CreditRole) {
			return "", fmt.Errorf("%w: утверждённые баллы и исполнитель меняются только отдельным согласованием", domain.ErrConflict)
		}
		newPoints, card.AssigneeID, card.CreditRole = previous.Points, previous.AssigneeID, previous.CreditRole
	}
	previous.Title, previous.Description, previous.Type, previous.Size = card.Title, card.Description, card.Type, card.Size
	previous.Points, previous.AssigneeID, previous.CreditRole = newPoints, card.AssigneeID, card.CreditRole
	card = previous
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
		return "", fmt.Errorf("%w: выберите доступную задачу из репозитория", domain.ErrInvalid)
	}
	b := &v.Board
	if form.Get("card") != "" {
		id, err := strconv.ParseInt(form.Get("card"), 10, 64)
		col, row := b.CardIndex(id)
		if err != nil || col < 0 {
			return "", domain.ErrNotFound
		}
		card := &b.Columns[col].Cards[row]
		if card.Closed || card.IssueIID != 0 || card.PlanApprovedAt != nil || card.IsSubtask() {
			return "", fmt.Errorf("%w: карточка уже принята или связана", domain.ErrConflict)
		}
		card.IssueIID = iid
		card.Points, _ = zerocracy.IssuePoints(issue, v.Policy)
		card.Points = max(0, min(maxBoardCardPoints, card.Points))
		card.AssigneeID = issue.AssigneeID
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
		title = []rune(fmt.Sprintf("%s #%d", v.SourceLabel, iid))
	}
	card := domain.BoardCard{IssueIID: iid, Title: string(title), AssigneeID: issue.AssigneeID}
	points, _ := zerocracy.IssuePoints(issue, v.Policy)
	return changeBoardCard(b, "card-add", b.Columns[0].ID, card, strconv.Itoa(max(0, min(maxBoardCardPoints, points))))
}

func validCreditRole(role string) bool {
	switch role {
	case "", "contributor", "development", "review", "testing", "design", "documentation", "research":
		return true
	}
	return false
}
