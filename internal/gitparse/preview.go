package gitparse

import (
	"bytes"
	"context"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/utils/diff"

	"teampulse/internal/domain"
)

const previewLimit = 256 << 10

type Preview struct {
	Message      string `json:"message"`
	Content      string `json:"content"`
	Changes      string `json:"changes,omitempty"`
	Status       string `json:"status"`
	PreviousPath string `json:"previous_path,omitempty"`
}

// Читаем объект Git, не обращаясь к файлам рабочей копии или сети.
func previewText(c *object.Commit, path string) (string, string) {
	f, err := c.File(path)
	if err != nil {
		return "", "unavailable"
	}
	r, err := f.Reader()
	if err != nil {
		return "", "unavailable"
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, previewLimit+1))
	if err != nil {
		return "", "unavailable"
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return "", "binary"
	}
	status := "ok"
	if len(b) > previewLimit {
		b = b[:previewLimit]
		for i := 0; i < utf8.UTFMax && !utf8.Valid(b); i++ {
			b = b[:len(b)-1]
		}
		status = "truncated"
	}
	if !utf8.Valid(b) {
		return "", "binary"
	}
	return string(b), status
}

func FilePreview(ctx context.Context, src, dir string, allowLocal bool, sha string, f domain.FileChange) Preview {
	out := Preview{Status: "unavailable", PreviousPath: f.PreviousPath}
	commit, err := CachedCommit(ctx, src, dir, allowLocal, sha)
	if err != nil {
		return out
	}
	if f.Kind == "delete" {
		out.Status = "deleted"
	} else {
		out.Content, out.Status = previewText(commit, f.Path)
		if out.Status != "ok" {
			return out
		}
	}
	var before string
	if f.Kind != "add" && commit.NumParents() > 0 {
		parent, err := commit.Parent(0)
		if err != nil {
			return out
		}
		path := f.Path
		if f.PreviousPath != "" {
			path = f.PreviousPath
		}
		var status string
		before, status = previewText(parent, path)
		if status != "ok" {
			return out
		}
	}
	if ctx.Err() != nil || before == out.Content {
		return out
	}
	var changes strings.Builder
	for _, part := range diff.DoWithTimeout(before, out.Content, 250*time.Millisecond) {
		if part.Type == 0 {
			continue
		}
		prefix := "- "
		if part.Type > 0 {
			prefix = "+ "
		}
		for text := range strings.SplitAfterSeq(part.Text, "\n") {
			if text == "" {
				continue
			}
			changes.WriteString(prefix)
			changes.WriteString(text)
			if !strings.HasSuffix(text, "\n") {
				changes.WriteByte('\n')
			}
		}
	}
	out.Changes = changes.String()
	return out
}

// CachedCommit читает синхронизированный снимок без fetch и без доступа к рабочим файлам.
func CachedCommit(ctx context.Context, src, dir string, allowLocal bool, sha string) (*object.Commit, error) {
	var repo *git.Repository
	var err error
	if IsLocalPath(src) {
		repo, err = Open(ctx, src, dir, "", allowLocal)
	} else {
		repo, err = git.PlainOpen(dir)
	}
	if err != nil {
		return nil, err
	}
	return repo.CommitObject(plumbing.NewHash(sha))
}

func SnapshotPreview(commit *object.Commit, path string) Preview {
	content, status := previewText(commit, path)
	return Preview{Content: content, Status: status}
}
