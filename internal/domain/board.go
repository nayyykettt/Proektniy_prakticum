package domain

import (
	"slices"
	"time"
)

type Board struct {
	Revision int64         `json:"-"`
	NextID   int64         `json:"next_id"`
	Columns  []BoardColumn `json:"columns"`
}

type BoardColumn struct {
	ID    int64       `json:"id"`
	Title string      `json:"title"`
	Cards []BoardCard `json:"cards"`
}

type BoardCard struct {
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
