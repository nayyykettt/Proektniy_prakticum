package domain

import (
	"fmt"
	"slices"
	"time"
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
	IssueIID    int        `json:"issue_iid,omitempty"`
	ID          int64      `json:"id"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Points      int        `json:"points"`
	Closed      bool       `json:"closed"`
	Type        string     `json:"type,omitempty"`
	Size        string     `json:"size,omitempty"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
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

// Accept фиксирует приёмку. Связанная задача получает баллы только в Т1 Код.
func (b *Board) Accept(cardID, authorID int64, developers []Author, at time.Time) (*BoardAward, *AcceptedTask, error) {
	col, row := b.CardIndex(cardID)
	if col < 0 {
		return nil, nil, ErrNotFound
	}
	card := &b.Columns[col].Cards[row]
	if card.Closed {
		return nil, nil, fmt.Errorf("%w: задание уже закрыто", ErrConflict)
	}
	if card.StartedAt != nil && at.Before(*card.StartedAt) {
		return nil, nil, fmt.Errorf("%w: приёмка раньше начала работы", ErrInvalid)
	}
	if (card.Points > 0 || authorID != 0) && !slices.ContainsFunc(developers, func(a Author) bool { return a.ID == authorID }) {
		return nil, nil, fmt.Errorf("%w: выберите разработчика для начисления баллов", ErrInvalid)
	}
	card.Closed = true
	task := &AcceptedTask{CardID: card.ID, IssueIID: card.IssueIID, AuthorID: authorID, Title: card.Title, Type: card.Type, Size: card.Size, StartedAt: card.StartedAt, AcceptedAt: at}
	if card.Points == 0 || card.IssueIID != 0 {
		return nil, task, nil
	}
	return &BoardAward{CardID: card.ID, AuthorID: authorID, Points: card.Points, Title: card.Title, ClosedAt: at}, task, nil
}
