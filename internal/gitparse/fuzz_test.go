package gitparse

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/memory"
)

func FuzzParseCommit(f *testing.F) {
	f.Add("feat: файл\n", int64(1700000000))
	f.Add(strings.Repeat("𐍈", 1200)+"\xff", int64(0))
	f.Fuzz(func(t *testing.T, message string, stamp int64) {
		if len(message) > 16384 {
			return
		}
		repo, err := git.Init(memory.NewStorage(), nil)
		if err != nil {
			t.Fatal(err)
		}
		store := func(enc interface {
			Encode(plumbing.EncodedObject) error
		}) plumbing.Hash {
			obj := repo.Storer.NewEncodedObject()
			if err := enc.Encode(obj); err != nil {
				t.Fatal(err)
			}
			sha, err := repo.Storer.SetEncodedObject(obj)
			if err != nil {
				t.Fatal(err)
			}
			return sha
		}
		now := time.Unix(1800000000, 0).UTC()
		c := &object.Commit{Message: message, TreeHash: store(&object.Tree{}), Author: object.Signature{Name: "dev", Email: "dev@example.org", When: time.Unix(stamp%4000000000, 0).UTC()}, Committer: object.Signature{Name: "bot", Email: "test@example.org", When: now}}
		head := store(c)
		res, err := Parse(t.Context(), repo, head, ParseOptions{Now: now})
		if err != nil || len(res.Commits) != 1 {
			t.Fatal(err, len(res.Commits))
		}
		got := res.Commits[0]
		if got.SHA != head.String() || !utf8.ValidString(got.Message) || len(got.Message) > maxMessageLen+len("…") || got.AuthoredAt.After(now.Add(48*time.Hour)) || got.AuthoredAt.Year() < 2000 {
			t.Fatal("invalid parsed commit")
		}
		again, err := Parse(t.Context(), repo, head, ParseOptions{Known: map[string]bool{got.SHA: true}, Now: now})
		if err != nil || len(again.Commits) != 0 || len(again.Unreachable) != 0 {
			t.Fatal("known SHA reimported", err)
		}
	})
}
