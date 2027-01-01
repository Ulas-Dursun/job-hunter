//go:build integration

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ulasdursun/job-hunter/internal/analyzer"
	"github.com/ulasdursun/job-hunter/internal/store"
)

// Yalnızca bu testin oluşturduğu geçici küme. TCP, kullanıcı DSN'i ve kalıcı veri yok.
func TestIsolatedPostgres(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "db")
	run := func(name string, args ...string) {
		c := exec.Command(name, args...)
		c.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C"}
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", name, err, out)
		}
	}
	run("initdb", "-D", data, "-U", "fixture", "-A", "trust", "-E", "UTF8", "--no-locale")
	run("pg_ctl", "-D", data, "-l", filepath.Join(dir, "log"), "-o", "-h '' -k "+dir, "-w", "start")
	defer run("pg_ctl", "-D", data, "-m", "fast", "-w", "stop")
	for _, variable := range []string{"PGSERVICE", "PGHOSTADDR", "PGOPTIONS", "PGPASSWORD", "PGPORT", "PGHOST", "PGDATABASE", "PGUSER"} {
		t.Setenv(variable, "")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	open := func() *store.PostgresPool {
		p, e := store.NewPostgresPool(ctx, "host="+dir+" user=fixture dbname=postgres port=5432 sslmode=disable")
		if e != nil {
			t.Fatal(e)
		}
		return p
	}
	p := open()
	p.Close()
	p = open()
	defer p.Close()
	repo := NewRepository(p.Pool())
	jobs := store.NewJobStore(p.Pool())
	h := NewHandlers(repo, nil, nil)
	manual := func(want int) JobDTO {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/jobs", strings.NewReader(`{"company":"A","title":"Backend","url":"https://example.org/role"}`))
		h.AddManual(rec, req)
		if rec.Code != want {
			t.Fatalf("manual: %d %s", rec.Code, rec.Body)
		}
		var j JobDTO
		if e := json.Unmarshal(rec.Body.Bytes(), &j); e != nil {
			t.Fatal(e)
		}
		return j
	}
	m := manual(201)
	manual(409)
	if m.MatchScore != nil || m.AIAction != nil {
		t.Fatal("manual scored")
	}
	req := httptest.NewRequest("POST", "/check?manual=true", nil)
	req.SetPathValue("id", m.ID)
	rec := httptest.NewRecorder()
	h.CheckPosting(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"availability":"open"`) {
		t.Fatal(rec.Code, rec.Body)
	}
	insert := func(key, desc string) store.JobRecord {
		j := store.JobRecord{Source: "fixture", ExternalID: key, Company: "Company", Title: "Backend", URL: "https://example.org/" + key, Description: desc, Score: &analyzer.ScoreResult{Action: "apply", MatchScore: 9}}
		if err := jobs.Upsert(ctx, j); err != nil {
			t.Fatal(err)
		}
		return j
	}
	tracked := insert("tracked", "Go")
	insert("blocked", "Minimum 4 years of professional experience.")
	insert("expired", "Application deadline: 2001-01-01")
	apply := "apply"
	list, total, err := repo.ListJobs(ctx, JobFilter{Action: &apply, Limit: 1})
	if err != nil || total != 1 || len(list) != 1 || list[0].URL != tracked.URL {
		t.Fatalf("apply %d %v %v", total, list, err)
	}
	stats, err := repo.GetStats(ctx)
	if err != nil || stats.TotalJobs != 4 || stats.ApplyCount != 1 || stats.SkipCount != 2 {
		t.Fatalf("stats %+v %v", stats, err)
	}
	id := list[0].ID
	note := "contact"
	if _, err := repo.UpdateTracking(ctx, id, TrackingUpdate{Notes: &note}); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateStatus(ctx, id, "applied", ""); err != nil {
		t.Fatal(err)
	}
	tracked.Description = "Go and Java"
	if err := jobs.Upsert(ctx, tracked); err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.GetNotifiedAt(ctx, tracked.Source, tracked.ExternalID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("applied notification", err)
	}
	if err := repo.ClearAllJobs(ctx); err != nil {
		t.Fatal(err)
	}
	j, err := repo.GetJob(ctx, id)
	if err != nil || j.Notes != note || j.AppliedAt == nil || j.Description != tracked.Description {
		t.Fatalf("tracking %+v %v", j, err)
	}
	_, total, err = repo.ListJobs(ctx, JobFilter{Limit: 10})
	if err != nil || total != 2 {
		t.Fatal(total, err)
	}
}
