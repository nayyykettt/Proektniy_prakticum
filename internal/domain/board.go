package domain

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type Board struct {
	Revision int64         `json:"-"`
	NextID   int64         `json:"next_id"`
	Columns  []BoardColumn `json:"columns"`
}

type BoardColumn struct {
	Label string      `json:"label,omitempty"`
	ID    int64       `json:"id"`
	Title string      `json:"title"`
	Cards []BoardCard `json:"cards"`
}

type BoardCard struct {
	IssueIID          int              `json:"issue_iid,omitempty"`
	ID                int64            `json:"id"`
	Title             string           `json:"title"`
	Description       string           `json:"description"`
	Points            int              `json:"points"`
	Closed            bool             `json:"closed"`
	Type              string           `json:"type,omitempty"`
	Size              string           `json:"size,omitempty"`
	StartedAt         *time.Time       `json:"started_at,omitempty"`
	ResultID          int64            `json:"result_id,omitempty"`
	AssigneeID        int64            `json:"assignee_id,omitempty"`
	CreditRole        string           `json:"credit_role,omitempty"`
	PlanVersion       int64            `json:"plan_version,omitempty"`
	PlanPolicyVersion int64            `json:"plan_policy_version,omitempty"`
	PlanApprovedAt    *time.Time       `json:"plan_approved_at,omitempty"`
	PlanApprovedBy    int64            `json:"plan_approved_by,omitempty"`
	PlanReason        string           `json:"plan_reason,omitempty"`
	PendingPlan       *BoardPlanChange `json:"pending_plan,omitempty"`
	RejectedPlan      *BoardPlanChange `json:"rejected_plan,omitempty"`
	PlanRejectedAt    *time.Time       `json:"plan_rejected_at,omitempty"`
	PlanRejectedBy    int64            `json:"plan_rejected_by,omitempty"`
	Acceptance        *BoardAcceptance `json:"acceptance,omitempty"`
}

// BoardPlanChange is a separate proposal; an approved budget never changes by editing a card.
type BoardPlanChange struct {
	Points     int       `json:"points"`
	AssigneeID int64     `json:"assignee_id"`
	Reason     string    `json:"reason"`
	ProposedAt time.Time `json:"proposed_at"`
	ProposedBy int64     `json:"proposed_by"`
}

// BoardAcceptance identifies the accepted artifact, not a quantity of activity.
// The owner attestation is explicit, not represented as an independent reviewer.
type BoardAcceptance struct {
	Kind       string `json:"evidence_kind"`
	Ref        string `json:"evidence_ref"`
	PRRefs     string `json:"linked_prs,omitempty"`
	Note       string `json:"evidence_note"`
	AcceptedBy int64  `json:"accepted_by"`
	Confirmed  bool   `json:"confirmed"`
}

func (c BoardCard) RootID() int64 {
	if c.ResultID == 0 {
		return c.ID
	}
	return c.ResultID
}
func (c BoardCard) AwardRole() string {
	if c.CreditRole == "" {
		return "contributor"
	}
	return c.CreditRole
}
func (c BoardCard) IsSubtask() bool { return c.RootID() != c.ID }

func (b *Board) Card(id int64) *BoardCard {
	col, row := b.CardIndex(id)
	if col < 0 {
		return nil
	}
	return &b.Columns[col].Cards[row]
}

func validBoardRecipient(id int64, points int, developers []Author) bool {
	return (id == 0 && points == 0) || (id != 0 && slices.ContainsFunc(developers, func(a Author) bool { return a.ID == id && (points == 0 || a.Verified) }))
}

func (b *Board) ApprovePlan(cardID, actor int64, people []Author, now time.Time, reason string) error {
	c := b.Card(cardID)
	if c == nil {
		return ErrNotFound
	}
	if actor <= 0 || c.Closed || c.PendingPlan != nil {
		return ErrInvalid
	}
	if c.PlanApprovedAt != nil {
		return nil
	}
	if c.Points < 0 || c.Points > 10000 || !validBoardRecipient(c.AssigneeID, c.Points, people) {
		return fmt.Errorf("%w: выберите исполнителя и допустимый бюджет результата", ErrInvalid)
	}
	if c.StartedAt != nil && strings.TrimSpace(reason) == "" {
		return fmt.Errorf("%w: для уже начатой карточки объясните первоначальное утверждение бюджета", ErrInvalid)
	}
	c.ResultID = c.RootID()
	c.PlanApprovedAt, c.PlanApprovedBy, c.PlanVersion = &now, actor, 1
	c.PlanReason = strings.TrimSpace(reason)
	if !c.IsSubtask() {
		for i := range b.Columns {
			for j := range b.Columns[i].Cards {
				child := &b.Columns[i].Cards[j]
				if child.IsSubtask() && child.RootID() == c.ID && !child.Closed && child.PlanApprovedAt == nil {
					if err := b.ApprovePlan(child.ID, actor, people, now, reason); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func (b *Board) Start(cardID, actor int64, people []Author, now time.Time) error {
	c := b.Card(cardID)
	if c == nil {
		return ErrNotFound
	}
	if c.Closed {
		return ErrConflict
	}
	if c.StartedAt != nil {
		return nil
	}
	if c.IsSubtask() {
		root := b.Card(c.RootID())
		if root == nil || root.Closed {
			return ErrConflict
		}
		if err := b.ApprovePlan(root.ID, actor, people, now, "Начало работы по подзадаче"); err != nil {
			return err
		}
	}
	if err := b.ApprovePlan(cardID, actor, people, now, "Начало работы"); err != nil {
		return err
	}
	c.StartedAt = &now
	return nil
}

func (b *Board) ProposePlan(cardID, actor, assignee int64, points int, reason string, people []Author, now time.Time) error {
	c := b.Card(cardID)
	if c == nil {
		return ErrNotFound
	}
	reason = strings.TrimSpace(reason)
	if actor <= 0 || c.Closed || c.PlanApprovedAt == nil || c.PendingPlan != nil || points < 0 || points > 10000 || !validBoardRecipient(assignee, points, people) || reason == "" || utf8.RuneCountInString(reason) > 1000 || (points == c.Points && assignee == c.AssigneeID) {
		return fmt.Errorf("%w: изменение утверждённого плана требует нового бюджета или исполнителя и причины", ErrInvalid)
	}
	c.PendingPlan = &BoardPlanChange{Points: points, AssigneeID: assignee, Reason: reason, ProposedBy: actor, ProposedAt: now}
	return nil
}

func (b *Board) RejectPlan(cardID, actor int64, now time.Time, confirmed bool) error {
	c := b.Card(cardID)
	if c == nil {
		return ErrNotFound
	}
	if actor <= 0 || !confirmed || c.Closed || c.PendingPlan == nil {
		return ErrInvalid
	}
	c.RejectedPlan, c.PendingPlan = c.PendingPlan, nil
	c.PlanRejectedBy, c.PlanRejectedAt = actor, &now
	return nil
}

func (b *Board) ConfirmPlan(cardID, actor int64, people []Author, now time.Time, confirmed bool) error {
	c := b.Card(cardID)
	if c == nil {
		return ErrNotFound
	}
	if actor <= 0 || !confirmed || c.Closed || c.PendingPlan == nil || !validBoardRecipient(c.PendingPlan.AssigneeID, c.PendingPlan.Points, people) {
		return ErrInvalid
	}
	p := c.PendingPlan
	c.Points, c.AssigneeID, c.PlanReason, c.PendingPlan = p.Points, p.AssigneeID, p.Reason, nil
	c.PlanApprovedAt, c.PlanApprovedBy = &now, actor
	c.PlanVersion++
	// The original approved scoring policy version remains frozen.
	return nil
}

func (a *BoardAcceptance) Normalize(c BoardCard) (key string, iid int64, err error) {
	a.Kind = strings.ToLower(strings.TrimSpace(a.Kind))
	a.Ref = strings.TrimSpace(a.Ref)
	a.Note = strings.TrimSpace(a.Note)
	a.PRRefs = strings.TrimSpace(a.PRRefs)
	invalid := func() (string, int64, error) {
		return "", 0, fmt.Errorf("%w: подтвердите приёмку и укажите устойчивый идентификатор результата и критерии", ErrInvalid)
	}
	if !a.Confirmed || a.AcceptedBy <= 0 || a.Note == "" || utf8.RuneCountInString(a.Note) > 2000 || utf8.RuneCountInString(a.Ref) > 300 {
		return invalid()
	}
	prIDs, err := a.LinkedPRIDs()
	if err != nil {
		return "", 0, err
	}
	normalized := []string{}
	for _, id := range prIDs {
		normalized = append(normalized, strconv.Itoa(id))
	}
	a.PRRefs = strings.Join(normalized, ",")
	if c.IsSubtask() {
		if a.PRRefs != "" {
			return invalid()
		}
		if a.Kind == "" {
			a.Kind = "subtask"
		}
		if a.Kind == "subtask" {
			return fmt.Sprintf("subtask:%d", c.ID), 0, nil
		}
		return invalid()
	}
	if c.IssueIID != 0 {
		if a.Kind != "issue" || (a.Ref != "" && strings.TrimPrefix(a.Ref, "#") != strconv.Itoa(c.IssueIID)) {
			return invalid()
		}
		a.Ref = strconv.Itoa(c.IssueIID)
		return "issue:" + a.Ref, int64(c.IssueIID), nil
	}
	switch a.Kind {
	case "pr":
		ref := strings.TrimLeft(a.Ref, "#!")
		iid, err := strconv.ParseInt(ref, 10, 64)
		if err != nil || iid <= 0 {
			return invalid()
		}
		a.Ref = strconv.FormatInt(iid, 10)
		return "pr:" + a.Ref, iid, nil
	case "artifact":
		if a.Ref == "" {
			return invalid()
		}
		ref := strings.ToLower(a.Ref)
		if strings.HasPrefix(ref, "#") || strings.HasPrefix(ref, "!") || strings.HasPrefix(ref, "pr:") || strings.HasPrefix(ref, "issue:") || strings.Contains(ref, "/pull/") || strings.Contains(ref, "/merge_requests/") || strings.Contains(ref, "/issues/") {
			return "", 0, fmt.Errorf("%w: PR и задачи источника должны учитываться в собственном типе доказательства", ErrInvalid)
		}
		a.Ref = strings.Join(strings.Fields(a.Ref), " ")
		return "artifact:" + strings.ToLower(a.Ref), 0, nil
	default:
		return invalid()
	}
}

// LinkedPRIDs canonicalizes optional associated PRs for a result. Their
// claims are exclusive across the project's entire acceptance ledger.
func (a BoardAcceptance) LinkedPRIDs() ([]int, error) {
	if strings.TrimSpace(a.PRRefs) == "" {
		return nil, nil
	}
	var ids []int
	seen := map[int]bool{}
	for _, ref := range strings.FieldsFunc(a.PRRefs, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' || r == '\t' }) {
		n, err := strconv.Atoi(strings.TrimLeft(ref, "#!"))
		if err != nil || n <= 0 || len(ids) >= 50 {
			return nil, fmt.Errorf("%w: укажите до 50 номеров связанных PR", ErrInvalid)
		}
		if !seen[n] {
			seen[n] = true
			ids = append(ids, n)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

type BoardAward struct {
	CardID   int64
	AuthorID int64
	Points   int
	Title    string
	ClosedAt time.Time
}

const BoardInProgressColumnID int64 = 2

func NewBoard() Board {
	return Board{NextID: 4, Columns: []BoardColumn{
		{ID: 1, Title: "К выполнению"}, {ID: BoardInProgressColumnID, Title: "В работе"}, {ID: 3, Title: "Готово"},
	}}
}

func (b *Board) ColumnIndex(id int64) int {
	return slices.IndexFunc(b.Columns, func(c BoardColumn) bool { return c.ID == id })
}

func (b *Board) CardIndex(id int64) (int, int) {
	for i, col := range b.Columns {
		if index := slices.IndexFunc(col.Cards, func(c BoardCard) bool { return c.ID == id }); index >= 0 {
			return i, index
		}
	}
	return -1, -1
}

// MoveCard перемещает карточку перед указанной карточкой или в конец столбца.
func (b *Board) MoveCard(id, columnID, beforeID int64) error {
	from, cardIndex := b.CardIndex(id)
	to := b.ColumnIndex(columnID)
	if from < 0 || to < 0 {
		return ErrNotFound
	}
	if from == to && id == beforeID {
		return nil
	}
	insert := len(b.Columns[to].Cards)
	if beforeID != 0 {
		insert = slices.IndexFunc(b.Columns[to].Cards, func(c BoardCard) bool { return c.ID == beforeID })
		if insert < 0 {
			return ErrNotFound
		}
	}
	if from == to && cardIndex < insert {
		insert--
	}
	card := b.Columns[from].Cards[cardIndex]
	b.Columns[from].Cards = slices.Delete(b.Columns[from].Cards, cardIndex, cardIndex+1)
	b.Columns[to].Cards = slices.Insert(b.Columns[to].Cards, insert, card)
	return nil
}

// Accept closes one reviewed result. Subtasks close without creating a second
// accepted result or awarding points. Historic cards and awards are not rewritten.
func (b *Board) Accept(cardID, authorID int64, developers []Author, at time.Time, proof ...BoardAcceptance) (*BoardAward, *AcceptedTask, error) {
	card := b.Card(cardID)
	if card == nil {
		return nil, nil, ErrNotFound
	}
	if card.Closed {
		return nil, nil, fmt.Errorf("%w: задание уже закрыто", ErrConflict)
	}
	invalid := func(reason string) (*BoardAward, *AcceptedTask, error) {
		return nil, nil, fmt.Errorf("%w: %s", ErrInvalid, reason)
	}
	if card.PlanApprovedAt == nil || card.PlanApprovedAt.After(at) || card.PendingPlan != nil {
		return invalid("сначала утвердите план и исполнителя")
	}
	if len(proof) != 1 {
		return invalid("приёмка требует подтверждения владельца и доказательства результата")
	}
	if card.AssigneeID != authorID || !validBoardRecipient(authorID, card.Points, developers) {
		return invalid("исполнитель должен совпадать с утверждённым планом")
	}
	if card.StartedAt != nil && at.Before(*card.StartedAt) {
		return invalid("приёмка раньше начала работы")
	}
	acceptance := proof[0]
	if _, _, err := acceptance.Normalize(*card); err != nil {
		return nil, nil, err
	}
	if card.IsSubtask() {
		root := b.Card(card.RootID())
		if root == nil || root.Closed || root.PlanApprovedAt == nil {
			return invalid("подзадача должна относиться к открытому результату")
		}
		card.Closed, card.Acceptance = true, &acceptance
		return nil, nil, nil
	}
	for _, col := range b.Columns {
		for _, child := range col.Cards {
			if child.IsSubtask() && child.RootID() == card.ID && !child.Closed {
				return invalid("сначала завершите подзадачи результата")
			}
		}
	}
	remaining := card.Points
	for _, col := range b.Columns {
		for _, child := range col.Cards {
			if child.IsSubtask() && child.RootID() == card.ID {
				remaining -= child.Points
			}
		}
	}
	if remaining < 0 {
		return invalid("сумма долей превышает бюджет результата")
	}
	card.Closed, card.Acceptance = true, &acceptance
	task := &AcceptedTask{CardID: card.ID, IssueIID: card.IssueIID, AuthorID: authorID, Title: card.Title, Type: card.Type, Size: card.Size, StartedAt: card.StartedAt, AcceptedAt: at}
	if remaining == 0 {
		return nil, task, nil
	}
	return &BoardAward{CardID: card.ID, AuthorID: authorID, Points: remaining, Title: card.Title, ClosedAt: at}, task, nil
}
