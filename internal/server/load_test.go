//go:build loadtest && (linux || darwin)

package server

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"teampulse/internal/app"
	"teampulse/internal/domain"
	"teampulse/internal/testutil"
)

// The only database is newEnv's temporary SQLite file. Never sync the seeded
// project against a real repository: its commit IDs are synthetic.
func TestSyntheticLoad(t *testing.T) {
	n, err := strconv.Atoi(os.Getenv("LOAD_COMMITS"))
	if err != nil || n < 10000 || n > 1000000 {
		t.Fatal("LOAD_COMMITS must be in [10000,1000000]")
	}
	e, owner, id := offlineProject(t)
	path := filepath.Join(filepath.Dir(e.app.Cfg.ReposDir), "db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	now := time.Now().UTC().Truncate(24 * time.Hour)
	start := time.Now()
	for _, q := range []string{
		fmt.Sprintf(`WITH RECURSIVE a(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM a WHERE i<100)
 INSERT INTO authors(id,project_id,name,email) SELECT i,%d,'dev'||i,'dev'||i||'@example.org' FROM a`, id),
		fmt.Sprintf(`WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i<%d)
 INSERT INTO commits(project_id,sha,author_id,authored_at,message,additions,deletions,files_changed,paths_indexed)
 SELECT %d,printf('%%040x',i),1+(i%%100),%d-i*864,'feat: synthetic',4,1,1,1 FROM c`, n, id, now.Unix()),
		`INSERT INTO file_changes(project_id,sha,path,additions,deletions)
 SELECT project_id,sha,printf('src/pkg%d/f%d.go',rowid%100,rowid%10000),4,1 FROM commits`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.app.Store.SetSyncState(t.Context(), id, domain.SyncOK, "", fmt.Sprintf("%040x", 1)); err != nil {
		t.Fatal(err)
	}
	var size, pages int64
	if err := db.QueryRow("SELECT page_count,page_size FROM pragma_page_count,pragma_page_size").Scan(&pages, &size); err != nil {
		t.Fatal(err)
	}
	t.Logf("rows=%d db_MiB=%.1f seed=%s go=%s os=%s/%s procs=%d", n, float64(size*pages)/(1<<20), time.Since(start), runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0))
	from := now.AddDate(0, 0, -101).Format("2006-01-02")
	graph := fmt.Sprintf("/api/projects/%d/graph?limit=300&from=%s&to=%s", id, from, now.Format("2006-01-02"))
	base := fmt.Sprintf("/projects/%d", id)
	paths := []string{base, base + "?days=7", graph, base + "/reports"}
	client := &http.Client{Jar: owner.c.Jar, Timeout: 90 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	run := func(path string) error {
		resp, err := client.Get(e.srv.URL + path)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		_, err = io.Copy(io.Discard, resp.Body)
		return err
	}
	for _, p := range paths {
		if err := run(p); err != nil {
			t.Fatalf("%s %v", p, err)
		}
	}
	res, body := owner.get(graph)
	var g app.Graph
	if res.StatusCode != 200 || json.Unmarshal([]byte(body), &g) != nil || len(g.Files) == 0 {
		t.Fatal("empty graph")
	}
	t.Logf("graph authors=%d matches=%d visible_files=%d", len(g.Authors), g.Matches, len(g.Files))
	if os.Getenv("LOAD_BROWSER") == "1" {
		u, _ := url.Parse(e.srv.URL)
		cookies := map[string]string{}
		for _, c := range client.Jar.Cookies(u) {
			cookies[c.Name] = c.Value
		}
		payload, _ := json.Marshal(cookies)
		cmd := exec.CommandContext(t.Context(), "node", "testdata/load.cjs", e.srv.URL+base+"/graph")
		cmd.Stdin = bytes.NewReader(payload)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("browser: %v %.600s", err, out)
		}
		t.Logf("browser %s", out)
	}
	// Time the underlying analytical read separately from HTTP and rendering.
	for range 3 {
		begin := time.Now()
		ds, err := e.app.Store.LoadWindow(t.Context(), id, now.AddDate(0, 0, -395), now, true)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("SQLite LoadWindow rows=%d elapsed=%s", len(ds.Commits), time.Since(begin))
	}
	for _, vu := range []int{10, 50, 100} {
		if maxVU, _ := strconv.Atoi(os.Getenv("LOAD_MAX_VU")); maxVU > 0 && vu > maxVU {
			continue
		}
		type sample struct {
			path int
			ms   float64
			err  error
		}
		samples := make(chan sample, vu*len(paths))
		var wg sync.WaitGroup
		gate := make(chan struct{})
		for i := range vu {
			wg.Go(func() {
				<-gate
				for step := range paths {
					k := (step + i) % len(paths)
					begin := time.Now()
					err := run(paths[k])
					samples <- sample{k, float64(time.Since(begin).Microseconds()) / 1000, err}
				}
			})
		}
		cpu := func() (float64, int64) {
			var r syscall.Rusage
			if err := syscall.Getrusage(syscall.RUSAGE_SELF, &r); err != nil {
				t.Fatal(err)
			}
			rss := int64(r.Maxrss)
			if runtime.GOOS == "linux" {
				rss *= 1024
			}
			return float64(r.Utime.Nano()+r.Stime.Nano()) / 1e9, rss >> 20
		}
		before, _ := cpu()
		wait := e.app.Store.Stats().WaitDuration
		begin := time.Now()
		close(gate)
		wg.Wait()
		close(samples)
		elapsed := time.Since(begin).Seconds()
		after, rss := cpu()
		values := make([][]float64, len(paths)+1)
		failed := 0
		for s := range samples {
			if s.err != nil {
				failed++
				if failed == 1 {
					t.Errorf("%v", s.err)
				}
			}
			values[s.path] = append(values[s.path], s.ms)
			values[len(paths)] = append(values[len(paths)], s.ms)
		}
		t.Logf("VU=%d requests=%d errors=%d rps=%.2f cpu_cores=%.2f maxRSS_MiB=%d db_wait=%s", vu, vu*len(paths), failed, float64(vu*len(paths))/elapsed, (after-before)/elapsed, rss, e.app.Store.Stats().WaitDuration-wait)
		for i, v := range values {
			slices.Sort(v)
			p := func(q float64) float64 { return v[int(math.Ceil(q*float64(len(v))))-1] }
			t.Logf("%s p50=%.1f p95=%.1f p99=%.1f ms", []string{"dashboard", "filter", "graph", "reports", "all"}[i], p(.5), p(.95), p(.99))
		}
	}
	// Stress the API cap with a single author touching every distinct path.
	if _, err := db.Exec("UPDATE commits SET author_id=1 WHERE authored_at>=?", now.AddDate(0, 0, -101).Unix()); err != nil {
		t.Fatal(err)
	}
	begin := time.Now()
	res, body = owner.get(graph + "&author=1")
	g = app.Graph{}
	if res.StatusCode != 200 || json.Unmarshal([]byte(body), &g) != nil || g.Matches != 10000 || len(g.Files) != 299 {
		t.Fatalf("graph bound: %d / %d", g.Matches, len(g.Files))
	}
	t.Logf("full focus matches=%d visible=%d elapsed=%s", g.Matches, len(g.Files)+1, time.Since(begin))
}

func TestLoadParallelSync(t *testing.T) {
	e := newEnv(t)
	e.app.Log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	var ids []int64
	for i := range 3 {
		r := testutil.NewRepo(t)
		for k := range 100 {
			r.Commit(testutil.FakeCommit{Author: "dev", Email: "dev@example.org", When: time.Now().Add(time.Duration(k-101) * time.Minute), Message: "feat", Files: map[string]string{"a.go": strconv.Itoa(k)}})
		}
		p, err := e.app.CreateProject(t.Context(), 0, app.ProjectInput{Name: fmt.Sprint(i), RepoURL: r.Dir})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, p.ID)
	}
	for _, want := range []int{100, 0} {
		var wg sync.WaitGroup
		start := time.Now()
		for _, id := range ids {
			wg.Go(func() {
				req, _ := http.NewRequestWithContext(t.Context(), "POST", fmt.Sprintf("%s/api/projects/%d/sync?wait=true", e.srv.URL, id), nil)
				req.Header.Set("Authorization", "Bearer "+e.app.Cfg.APIToken)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Error(err)
					return
				}
				defer resp.Body.Close()
				var result app.SyncResult
				if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&result) != nil || result.NewCommits != want || result.Status != domain.SyncOK {
					t.Errorf("sync %d: HTTP %d %+v", id, resp.StatusCode, result)
				}
			})
		}
		wg.Wait()
		t.Logf("3 repositories, new=%d each, elapsed=%s", want, time.Since(start))
	}
}
