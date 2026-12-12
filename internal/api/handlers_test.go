package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ulasdursun/job-hunter/internal/intelligence"
)

type fakeMarketAnalyzer struct {
	gotDays int
	report  *intelligence.MarketReport
	err     error
}

func (f *fakeMarketAnalyzer) Analyze(_ context.Context, periodDays int) (*intelligence.MarketReport, error) {
	f.gotDays = periodDays
	if f.err != nil {
		return nil, f.err
	}
	return f.report, nil
}

func TestHealthEndpoint(t *testing.T) {
	t.Run("db up returns 200", func(t *testing.T) {
		h := NewHandlers(nil, nil, nil)
		h.pingFn = func(context.Context) error { return nil }

		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/health", h.Health)

		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("got status %d, want 200", rec.Code)
		}
		var resp HealthResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal health response: %v", err)
		}
		if resp.Status != "ok" || resp.DB != "up" {
			t.Fatalf("unexpected health body: %+v", resp)
		}
		if _, err := time.Parse(time.RFC3339, resp.Timestamp); err != nil {
			t.Fatalf("invalid RFC3339 timestamp %q: %v", resp.Timestamp, err)
		}
	})

	t.Run("db down returns 503 without leaking error or DSN", func(t *testing.T) {
		h := NewHandlers(nil, nil, nil)
		h.pingFn = func(context.Context) error {
			return errors.New("dial tcp 127.0.0.1:5433: postgres://secretuser:secretpass@localhost:5433/db failed")
		}

		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		rec := httptest.NewRecorder()
		h.Health(rec, req)

		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("got status %d, want 503", rec.Code)
		}
		body := rec.Body.String()
		for _, secret := range []string{"secretuser", "secretpass", "postgres://", "5433", "dial tcp"} {
			if strings.Contains(body, secret) {
				t.Fatalf("health response leaked %q in body: %s", secret, body)
			}
		}
		var resp HealthResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal degraded health response: %v", err)
		}
		if resp.Status != "degraded" || resp.DB != "down" {
			t.Fatalf("unexpected degraded health body: %+v", resp)
		}
	})

	t.Run("nil repo pingFn returns 503 safely", func(t *testing.T) {
		h := NewHandlers(nil, nil, nil)
		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		rec := httptest.NewRecorder()
		h.Health(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("got status %d, want 503", rec.Code)
		}
	})
}

func TestGetMarketSkillsEndpoint(t *testing.T) {
	t.Run("nil market analyzer returns 503", func(t *testing.T) {
		h := NewHandlers(nil, nil, nil)
		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/market-skills", h.GetMarketSkills)

		req := httptest.NewRequest(http.MethodGet, "/api/market-skills", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("got %d, want 503", rec.Code)
		}
	})

	t.Run("days query param clamping and fallback", func(t *testing.T) {
		cases := []struct {
			query string
			want  int
		}{
			{"", 30},
			{"?days=abc", 30},
			{"?days=0", 30},
			{"?days=-10", 30},
			{"?days=1", 1},
			{"?days=14", 14},
			{"?days=90", 90},
			{"?days=365", 90},
		}

		for _, tc := range cases {
			fake := &fakeMarketAnalyzer{
				report: &intelligence.MarketReport{
					GeneratedAt:     time.Now().UTC(),
					PeriodDays:      30,
					MatchingSkills:  []intelligence.SkillStat{},
					GapSkills:       []intelligence.SkillStat{},
					TopMarketSkills: []intelligence.SkillStat{},
					TopCompanies:    []intelligence.CompanyStat{},
				},
			}
			h := NewHandlers(nil, nil, nil)
			h.market = fake

			req := httptest.NewRequest(http.MethodGet, "/api/market-skills"+tc.query, nil)
			rec := httptest.NewRecorder()
			h.GetMarketSkills(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("query %q: got %d, want 200", tc.query, rec.Code)
			}
			if fake.gotDays != tc.want {
				t.Fatalf("query %q: Analyzer called with days=%d, want %d", tc.query, fake.gotDays, tc.want)
			}
		}
	})

	t.Run("analyzer error returns 500 without leak", func(t *testing.T) {
		h := NewHandlers(nil, nil, nil)
		h.market = &fakeMarketAnalyzer{err: errors.New("sql: syntax error near SELECT")}

		req := httptest.NewRequest(http.MethodGet, "/api/market-skills?days=15", nil)
		rec := httptest.NewRecorder()
		h.GetMarketSkills(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("got %d, want 500", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "syntax error") {
			t.Fatalf("500 response leaked internal error: %s", rec.Body.String())
		}
	})
}

func TestListJobsFreshnessParamsAndSQLBuilder(t *testing.T) {
	t.Run("handler clamps max_age_hours and validates sort", func(t *testing.T) {
		cases := []struct {
			query       string
			wantSort    string
			wantMaxAge  int
		}{
			{"", "score", 0},
			{"?sort=date&max_age_hours=24", "date", 24},
			{"?sort=fresh_score&max_age_hours=72", "fresh_score", 72},
			{"?sort=invalid_expr&max_age_hours=0", "score", 0},
			{"?sort=score&max_age_hours=-5", "score", 0},
			{"?max_age_hours=abc", "score", 0},
			{"?max_age_hours=99999", "score", 24 * 365},
		}

		for _, tc := range cases {
			var captured JobFilter
			h := NewHandlers(nil, nil, nil)
			h.listJobsFn = func(_ context.Context, f JobFilter) ([]JobDTO, int, error) {
				captured = f
				return []JobDTO{}, 0, nil
			}

			req := httptest.NewRequest(http.MethodGet, "/api/jobs"+tc.query, nil)
			rec := httptest.NewRecorder()
			h.ListJobs(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("query %q: got %d, want 200", tc.query, rec.Code)
			}
			if captured.Sort != tc.wantSort || captured.MaxAgeHours != tc.wantMaxAge {
				t.Fatalf("query %q: got Sort=%q MaxAgeHours=%d, want Sort=%q MaxAgeHours=%d",
					tc.query, captured.Sort, captured.MaxAgeHours, tc.wantSort, tc.wantMaxAge)
			}
		}
	})

	t.Run("SQL builder for sort modes and max_age_hours", func(t *testing.T) {
		qDefault, argsDefault := buildListJobsQuery(JobFilter{Sort: "score", Limit: 50, Offset: 0})
		if !strings.Contains(qDefault, "ORDER BY match_score DESC NULLS LAST, COALESCE(posted_at, scraped_at) DESC") {
			t.Fatalf("unexpected default ORDER BY: %s", qDefault)
		}
		if strings.Contains(qDefault, "make_interval") {
			t.Fatalf("unexpected make_interval when MaxAgeHours=0: %s", qDefault)
		}
		if !strings.Contains(qDefault, "LIMIT $6::int OFFSET $7::int") || len(argsDefault) != 7 {
			t.Fatalf("unexpected LIMIT/OFFSET or args len (%d): %s", len(argsDefault), qDefault)
		}

		qDate, _ := buildListJobsQuery(JobFilter{Sort: "date", Limit: 20})
		if !strings.Contains(qDate, "ORDER BY COALESCE(posted_at, scraped_at) DESC, match_score DESC NULLS LAST") {
			t.Fatalf("unexpected date ORDER BY: %s", qDate)
		}

		qFresh, argsFresh := buildListJobsQuery(JobFilter{Sort: "fresh_score", MaxAgeHours: 48, Limit: 25, Offset: 5})
		wantFreshOrder := "ORDER BY (COALESCE(match_score, 0) + CASE WHEN COALESCE(posted_at, scraped_at) >= NOW() - INTERVAL '24 hours' THEN 0.8 WHEN COALESCE(posted_at, scraped_at) >= NOW() - INTERVAL '72 hours' THEN 0.4 ELSE 0 END) DESC, COALESCE(posted_at, scraped_at) DESC"
		if !strings.Contains(qFresh, wantFreshOrder) {
			t.Fatalf("unexpected fresh_score ORDER BY: %s", qFresh)
		}
		if !strings.Contains(qFresh, "COALESCE(posted_at, scraped_at) >= NOW() - make_interval(hours => $6)") {
			t.Fatalf("expected make_interval filter in query: %s", qFresh)
		}
		if !strings.Contains(qFresh, "LIMIT $7::int OFFSET $8::int") || len(argsFresh) != 8 || argsFresh[5] != 48 || argsFresh[6] != 25 || argsFresh[7] != 5 {
			t.Fatalf("unexpected args (%v) or LIMIT/OFFSET in query: %s", argsFresh, qFresh)
		}

		qCount, argsCount := buildCountJobsQuery(JobFilter{MaxAgeHours: 48})
		if !strings.Contains(qCount, "COALESCE(posted_at, scraped_at) >= NOW() - make_interval(hours => $6)") || len(argsCount) != 6 || argsCount[5] != 48 {
			t.Fatalf("unexpected count query (%v): %s", argsCount, qCount)
		}
	})

	t.Run("JobDTO includes new tracking and freshness columns", func(t *testing.T) {
		for _, col := range []string{
			"effective_posted_at",
			"COALESCE(notes, '')",
			"COALESCE(outreach_status, 'none')",
			"follow_up_at",
			"applied_at",
		} {
			if !strings.Contains(baseJobColumns, col) {
				t.Errorf("baseJobColumns missing %q", col)
			}
			if !strings.Contains(listJobColumns, col) {
				t.Errorf("listJobColumns missing %q", col)
			}
		}

		now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
		dto := JobDTO{
			ID:                "123e4567-e89b-12d3-a456-426614174000",
			EffectivePostedAt: now,
			Notes:             "Ping recruiter",
			OutreachStatus:    "drafted",
		}
		raw, err := json.Marshal(dto)
		if err != nil {
			t.Fatalf("marshal JobDTO: %v", err)
		}
		s := string(raw)
		for _, k := range []string{`"effective_posted_at":`, `"notes":"Ping recruiter"`, `"outreach_status":"drafted"`, `"follow_up_at":null`} {
			if !strings.Contains(s, k) {
				t.Errorf("expected %s in JobDTO JSON: %s", k, s)
			}
		}
		if strings.Contains(s, `"applied_at"`) {
			t.Errorf("expected nil applied_at to be omitted: %s", s)
		}
	})
}

func TestUpdateJobTrackingEndpoint(t *testing.T) {
	validID := "123e4567-e89b-12d3-a456-426614174000"

	newMux := func(fn func(context.Context, string, TrackingUpdate) (*JobDTO, error)) *http.ServeMux {
		h := NewHandlers(nil, nil, nil)
		h.updateTrackingFn = fn
		mux := http.NewServeMux()
		mux.HandleFunc("PATCH /api/jobs/{id}/tracking", h.UpdateJobTracking)
		return mux
	}

	t.Run("invalid job id returns 400", func(t *testing.T) {
		mux := newMux(nil)
		req := httptest.NewRequest(http.MethodPatch, "/api/jobs/not-a-uuid/tracking", strings.NewReader(`{"notes":"ok"}`))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("got %d, want 400", rec.Code)
		}
	})

	t.Run("rejects bad JSON, unknown fields, and trailing tokens", func(t *testing.T) {
		mux := newMux(func(context.Context, string, TrackingUpdate) (*JobDTO, error) {
			t.Fatal("repository should not be called on invalid payload")
			return nil, nil
		})
		badBodies := []string{
			``,
			`{invalid`,
			`{"unknown_field":"x"}`,
			`{"notes":"ok"}{"notes":"extra"}`,
		}
		for _, body := range badBodies {
			req := httptest.NewRequest(http.MethodPatch, "/api/jobs/"+validID+"/tracking", strings.NewReader(body))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("body %q: got %d, want 400", body, rec.Code)
			}
		}
	})

	t.Run("notes rune length validation (4000 ok, 4001 rejected)", func(t *testing.T) {
		var savedNotes string
		mux := newMux(func(_ context.Context, id string, u TrackingUpdate) (*JobDTO, error) {
			if u.Notes != nil {
				savedNotes = *u.Notes
			}
			return &JobDTO{ID: id, Notes: savedNotes, OutreachStatus: "none"}, nil
		})

		tooLong := strings.Repeat("ş", 4001)
		reqFail := httptest.NewRequest(http.MethodPatch, "/api/jobs/"+validID+"/tracking", strings.NewReader(`{"notes":"`+tooLong+`"}`))
		recFail := httptest.NewRecorder()
		mux.ServeHTTP(recFail, reqFail)
		if recFail.Code != http.StatusBadRequest {
			t.Fatalf("4001 runes: got %d, want 400", recFail.Code)
		}

		exactMax := strings.Repeat("ş", 4000)
		reqOK := httptest.NewRequest(http.MethodPatch, "/api/jobs/"+validID+"/tracking", strings.NewReader(`{"notes":"`+exactMax+`"}`))
		recOK := httptest.NewRecorder()
		mux.ServeHTTP(recOK, reqOK)
		if recOK.Code != http.StatusOK {
			t.Fatalf("4000 runes: got %d, want 200", recOK.Code)
		}
		if savedNotes != exactMax {
			t.Fatalf("expected 4000-rune note to be saved intact")
		}
	})

	t.Run("outreach_status enum validation", func(t *testing.T) {
		mux := newMux(func(_ context.Context, id string, u TrackingUpdate) (*JobDTO, error) {
			status := "none"
			if u.OutreachStatus != nil {
				status = *u.OutreachStatus
			}
			return &JobDTO{ID: id, OutreachStatus: status}, nil
		})

		for _, bad := range []string{"", "pending", "SENT", "sent ", "archived"} {
			req := httptest.NewRequest(http.MethodPatch, "/api/jobs/"+validID+"/tracking", strings.NewReader(`{"outreach_status":"`+bad+`"}`))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("invalid outreach_status %q: got %d, want 400", bad, rec.Code)
			}
		}

		for _, good := range []string{"none", "drafted", "sent", "followed_up", "replied"} {
			req := httptest.NewRequest(http.MethodPatch, "/api/jobs/"+validID+"/tracking", strings.NewReader(`{"outreach_status":"`+good+`"}`))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("valid outreach_status %q: got %d, want 200", good, rec.Code)
			}
		}
	})

	t.Run("follow_up_at parsing and clearing", func(t *testing.T) {
		var gotUpdate TrackingUpdate
		mux := newMux(func(_ context.Context, id string, u TrackingUpdate) (*JobDTO, error) {
			gotUpdate = u
			return &JobDTO{ID: id, FollowUpAt: u.FollowUpAt, OutreachStatus: "none"}, nil
		})

		// Geçersiz tarih
		reqBad := httptest.NewRequest(http.MethodPatch, "/api/jobs/"+validID+"/tracking", strings.NewReader(`{"follow_up_at":"15/12/2026"}`))
		recBad := httptest.NewRecorder()
		mux.ServeHTTP(recBad, reqBad)
		if recBad.Code != http.StatusBadRequest {
			t.Fatalf("invalid follow_up_at: got %d, want 400", recBad.Code)
		}

		// Boş string -> NULL temizle
		reqClear := httptest.NewRequest(http.MethodPatch, "/api/jobs/"+validID+"/tracking", strings.NewReader(`{"follow_up_at":"   "}`))
		recClear := httptest.NewRecorder()
		mux.ServeHTTP(recClear, reqClear)
		if recClear.Code != http.StatusOK || !gotUpdate.SetFollowUpAt || gotUpdate.FollowUpAt != nil {
			t.Fatalf("clear follow_up_at failed: code=%d update=%+v", recClear.Code, gotUpdate)
		}

		// YYYY-MM-DD -> UTC
		reqDate := httptest.NewRequest(http.MethodPatch, "/api/jobs/"+validID+"/tracking", strings.NewReader(`{"follow_up_at":"2026-12-20"}`))
		recDate := httptest.NewRecorder()
		mux.ServeHTTP(recDate, reqDate)
		if recDate.Code != http.StatusOK || !gotUpdate.SetFollowUpAt || gotUpdate.FollowUpAt == nil {
			t.Fatalf("YYYY-MM-DD failed: code=%d update=%+v", recDate.Code, gotUpdate)
		}
		if gotUpdate.FollowUpAt.Format(time.RFC3339) != "2026-12-20T00:00:00Z" {
			t.Fatalf("unexpected YYYY-MM-DD parsed time: %s", gotUpdate.FollowUpAt.Format(time.RFC3339))
		}

		// RFC3339 with offset -> UTC
		reqRFC := httptest.NewRequest(http.MethodPatch, "/api/jobs/"+validID+"/tracking", strings.NewReader(`{"follow_up_at":"2026-12-20T14:30:00+03:00"}`))
		recRFC := httptest.NewRecorder()
		mux.ServeHTTP(recRFC, reqRFC)
		if recRFC.Code != http.StatusOK || !gotUpdate.SetFollowUpAt || gotUpdate.FollowUpAt == nil {
			t.Fatalf("RFC3339 failed: code=%d update=%+v", recRFC.Code, gotUpdate)
		}
		if gotUpdate.FollowUpAt.Format(time.RFC3339) != "2026-12-20T11:30:00Z" {
			t.Fatalf("unexpected RFC3339 parsed time: %s", gotUpdate.FollowUpAt.Format(time.RFC3339))
		}

		// Omitted follow_up_at -> SetFollowUpAt false
		reqOmit := httptest.NewRequest(http.MethodPatch, "/api/jobs/"+validID+"/tracking", strings.NewReader(`{"notes":"ping"}`))
		recOmit := httptest.NewRecorder()
		mux.ServeHTTP(recOmit, reqOmit)
		if recOmit.Code != http.StatusOK || gotUpdate.SetFollowUpAt {
			t.Fatalf("expected SetFollowUpAt=false when omitted, got %+v", gotUpdate)
		}
	})

	t.Run("not found returns 404", func(t *testing.T) {
		mux := newMux(func(context.Context, string, TrackingUpdate) (*JobDTO, error) {
			return nil, ErrNotFound
		})
		req := httptest.NewRequest(http.MethodPatch, "/api/jobs/"+validID+"/tracking", strings.NewReader(`{"notes":"hi"}`))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("got %d, want 404", rec.Code)
		}
	})
}

func TestBuildUpdateTrackingQuery(t *testing.T) {
	notes := "followed up on LinkedIn"
	status := "followed_up"
	ts := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	qAll, argsAll := buildUpdateTrackingQuery("123e4567-e89b-12d3-a456-426614174000", TrackingUpdate{
		Notes:          &notes,
		OutreachStatus: &status,
		SetFollowUpAt:  true,
		FollowUpAt:     &ts,
	})
	if !strings.Contains(qAll, "notes = $1::text") ||
		!strings.Contains(qAll, "outreach_status = $2::text") ||
		!strings.Contains(qAll, "follow_up_at = $3::timestamptz") ||
		!strings.Contains(qAll, "WHERE id = $4::uuid RETURNING") {
		t.Fatalf("unexpected full update query: %s", qAll)
	}
	if len(argsAll) != 4 {
		t.Fatalf("expected 4 args, got %d", len(argsAll))
	}

	qClear, argsClear := buildUpdateTrackingQuery("123e4567-e89b-12d3-a456-426614174000", TrackingUpdate{
		SetFollowUpAt: true,
		FollowUpAt:    nil,
	})
	if !strings.Contains(qClear, "follow_up_at = $1::timestamptz") || !strings.Contains(qClear, "WHERE id = $2::uuid") {
		t.Fatalf("unexpected clear follow_up_at query: %s", qClear)
	}
	if len(argsClear) != 2 {
		t.Fatalf("expected 2 args, got %d", len(argsClear))
	}
}
