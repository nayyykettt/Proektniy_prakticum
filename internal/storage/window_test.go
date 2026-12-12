package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"teampulse/internal/domain"
)

// 20 000 коммитов за пять с половиной лет, по три файла на коммит.
// Сравниваем полную выгрузку и окно для двух недель с историей владения.
func BenchmarkLoadHistory(b *testing.B) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(b.TempDir(), "history.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	p := domain.Project{Name: "history", RepoURL: "local"}
	if err := s.CreateProject(ctx, &p); err != nil {
		b.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO authors(project_id,name) VALUES(1,'tester')`,
		`WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i<20000)
 INSERT INTO commits(project_id,sha,author_id,authored_at,message)
 SELECT 1,printf('%040x',i),1,1600000000+i*8640,'change' FROM seq`,
		`INSERT INTO file_changes(project_id,sha,path,additions,deletions)
 SELECT 1,sha,printf('file%d-%d.go',rowid%1000,n),3,1 FROM commits
 CROSS JOIN (SELECT 1 AS n UNION ALL SELECT 2 UNION ALL SELECT 3)`,
	} {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			b.Fatal(err)
		}
	}
	to := time.Unix(1600000000+20000*8640+1, 0)
	for _, window := range []bool{false, true} {
		name := "full"
		if window {
			name = "window"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var ds *domain.Dataset
				if window {
					ds, err = s.LoadWindow(ctx, p.ID, to.AddDate(0, 0, -372), to, true)
				} else {
					ds, err = s.LoadDataset(ctx, p.ID, to)
				}
				if err != nil {
					b.Fatal(err)
				}
				if window && (len(ds.Commits) != 3720 || len(ds.EarlierChanges) != 3000) || !window && len(ds.Commits) != 20000 {
					b.Fatalf("data: %d / %d", len(ds.Commits), len(ds.EarlierChanges))
				}
			}
		})
	}
}
