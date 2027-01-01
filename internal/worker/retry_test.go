package worker

import (
	"context"
	"errors"
	"io"
	"net"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/redis/go-redis/v9"
	"github.com/ulasdursun/job-hunter/internal/analyzer"
	"github.com/ulasdursun/job-hunter/internal/config"
	"github.com/ulasdursun/job-hunter/internal/store"
)

type retryProbe struct {
	jobRepository
	fail                  string
	dbErr                 error
	reads, scores, writes int
	result                *analyzer.ScoreResult
}

func (p *retryProbe) errOrDefault() error {
	if p.dbErr != nil {
		return p.dbErr
	}
	return &pgconn.PgError{Code: "08006", Message: "connection failure"}
}

func (p *retryProbe) AlreadyScored(context.Context, store.JobRecord) (bool, error) {
	p.reads++
	if p.fail == "read" {
		return false, p.errOrDefault()
	}
	return false, nil
}
func (p *retryProbe) HasLowScoreTwin(context.Context, store.JobRecord) (bool, error) {
	if p.fail == "twin" {
		return false, p.errOrDefault()
	}
	return false, nil
}
func (p *retryProbe) Analyze(context.Context, string, string, string, string) (*analyzer.ScoreResult, error) {
	p.scores++
	p.result = &analyzer.ScoreResult{Action: "apply", MatchScore: 9}
	return p.result, nil
}
func (p *retryProbe) Upsert(_ context.Context, r store.JobRecord) error {
	p.writes++
	if r.Score != p.result {
		panic("score changed during retry")
	}
	if p.fail == "write" || p.fail == "recover" && p.writes == 1 {
		return p.errOrDefault()
	}
	return nil
}
func (p *retryProbe) GetNotifiedAt(context.Context, string, string) (*time.Time, error) {
	p.reads++
	return nil, pgx.ErrNoRows
}

func TestBoundedRetriesAndExpiredJobs(t *testing.T) {
	for _, tc := range []struct {
		stage                         string
		reads, scores, writes, failed int
	}{
		{"closed", 2, 1, 1, 0}, {"expired", 0, 0, 0, 0}, {"read", 5, 0, 0, 1}, {"twin", 5, 0, 0, 1}, {"write", 1, 1, 5, 1}, {"recover", 1, 1, 2, 0},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				failed, acks := 0, 0
				client := newStubWorkerRedisClient(func(_ context.Context, cmd redis.Cmder) error {
					switch cmd.Name() {
					case "xadd":
						failed++
						cmd.(*redis.StringCmd).SetVal("6-0")
					case "xack":
						acks++
						cmd.(*redis.IntCmd).SetVal(1)
					}
					return nil
				})
				defer client.Close()
				p := NewJobProcessor(client, nil, nil, nil, &config.RedisConfig{StreamFiltered: "filtered", StreamFailed: "failed", ConsumerGroup: "test"}, &config.ScoringConfig{}, nil, tc.stage == "closed")
				probe := &retryProbe{fail: tc.stage}
				p.analyzer, p.jobStore = probe, probe
				msg := redis.XMessage{ID: "2-1", Values: map[string]any{"title": "Engineer", "company": "A", "source": "ats", "external_id": "2", "url": "https://example.org/jobs/2"}}
				if tc.stage == "expired" {
					msg.Values["description"] = "Job closing date: 19.10.1999"
				}
				if !p.Process(t.Context(), msg, 0) || acks != 1 || failed != tc.failed || probe.reads != tc.reads || probe.scores != tc.scores || probe.writes != tc.writes {
					t.Fatalf("probe %+v, failed %d ack %d", probe, failed, acks)
				}
			})
		})
	}
}

func TestIsTransientDBError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"canceled", context.Canceled, false},
		{"deadline exceeded", context.DeadlineExceeded, true},
		{"io eof", io.EOF, true},
		{"unexpected eof", io.ErrUnexpectedEOF, true},
		{"conn refused", syscall.ECONNREFUSED, true},
		{"net error", &net.DNSError{Err: "timeout", IsTimeout: true}, true},
		{"pg 08006", &pgconn.PgError{Code: "08006"}, true},
		{"pg 40001", &pgconn.PgError{Code: "40001"}, true},
		{"pg 40P01", &pgconn.PgError{Code: "40P01"}, true},
		{"pg 53300", &pgconn.PgError{Code: "53300"}, true},
		{"pg 57P01", &pgconn.PgError{Code: "57P01"}, true},
		{"pg 57P02", &pgconn.PgError{Code: "57P02"}, true},
		{"pg 57P03", &pgconn.PgError{Code: "57P03"}, true},
		{"pg 22021", &pgconn.PgError{Code: "22021"}, false},
		{"pg 23502", &pgconn.PgError{Code: "23502"}, false},
		{"pg 23505", &pgconn.PgError{Code: "23505"}, false},
		{"pg 42P01", &pgconn.PgError{Code: "42P01"}, false},
		{"unknown", errors.New("unexpected bug"), false},
	}
	for _, tc := range cases {
		if got := isTransientDBError(tc.err); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDBErrorRetryClassification(t *testing.T) {
	t.Run("permanent PgError fails immediately with no sleep and keeps dedup keys", func(t *testing.T) {
		for _, code := range []string{"23502", "22021"} {
			t.Run(code, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					failed, acks, dedupClears := 0, 0, 0
					client := newStubWorkerRedisClient(func(_ context.Context, cmd redis.Cmder) error {
						switch cmd.Name() {
						case "xadd":
							failed++
							cmd.(*redis.StringCmd).SetVal("6-0")
						case "xack":
							acks++
							cmd.(*redis.IntCmd).SetVal(1)
						case "incr", "srem", "del":
							dedupClears++
						}
						return nil
					})
					defer client.Close()
					cfg := &config.RedisConfig{StreamFiltered: "filtered", StreamFailed: "failed", ConsumerGroup: "test", DedupSetKey: "jobs:dedup"}
					p := NewJobProcessor(client, nil, nil, nil, cfg, &config.ScoringConfig{}, nil, false)
					probe := &retryProbe{fail: "write", dbErr: &pgconn.PgError{Code: code, Message: "permanent"}}
					p.analyzer, p.jobStore = probe, probe
					msg := redis.XMessage{ID: "3-1", Values: map[string]any{"title": "Engineer", "company": "A", "source": "ats", "external_id": "3", "url": "https://example.org/jobs/3", "dedup_hash": "abc"}}

					start := time.Now()
					ok := p.Process(t.Context(), msg, 0)
					elapsed := time.Since(start)

					if !ok || acks != 1 || failed != 1 || probe.writes != 1 || dedupClears != 0 || elapsed != 0 {
						t.Fatalf("code=%s: ok=%v acks=%d failed=%d writes=%d dedupClears=%d elapsed=%v", code, ok, acks, failed, probe.writes, dedupClears, elapsed)
					}
				})
			})
		}
	})

	t.Run("transient PgError 40P01 recovers on retry and 08006 clears dedup on exhaustion", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			failed, acks, dedupClears := 0, 0, 0
			client := newStubWorkerRedisClient(func(_ context.Context, cmd redis.Cmder) error {
				switch cmd.Name() {
				case "xadd":
					failed++
					cmd.(*redis.StringCmd).SetVal("6-0")
				case "xack":
					acks++
					cmd.(*redis.IntCmd).SetVal(1)
				case "incr":
					cmd.(*redis.IntCmd).SetVal(1)
				case "srem":
					dedupClears++
					cmd.(*redis.IntCmd).SetVal(1)
				case "del":
					cmd.(*redis.IntCmd).SetVal(1)
				case "expire":
					cmd.(*redis.BoolCmd).SetVal(true)
				}
				return nil
			})
			defer client.Close()
			cfg := &config.RedisConfig{StreamFiltered: "filtered", StreamFailed: "failed", ConsumerGroup: "test", DedupSetKey: "jobs:dedup"}
			p := NewJobProcessor(client, nil, nil, nil, cfg, &config.ScoringConfig{}, nil, false)
			msg := redis.XMessage{ID: "4-1", Values: map[string]any{"title": "Engineer", "company": "A", "source": "ats", "external_id": "4", "url": "https://example.org/jobs/4", "dedup_hash": "def"}}

			// 40P01 recovers on attempt 2
			recProbe := &retryProbe{fail: "recover", dbErr: &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}}
			p.analyzer, p.jobStore = recProbe, recProbe
			if !p.Process(t.Context(), msg, 0) || recProbe.writes != 2 || failed != 0 {
				t.Fatalf("recover: writes=%d failed=%d", recProbe.writes, failed)
			}

			// 08006 exhausts retries and marks transient=true (clears dedup key)
			exProbe := &retryProbe{fail: "write", dbErr: &pgconn.PgError{Code: "08006", Message: "connection failure"}}
			p.analyzer, p.jobStore = exProbe, exProbe
			if !p.Process(t.Context(), msg, 0) || exProbe.writes != maxDBRetries || failed != 1 || dedupClears != 1 || acks != 2 {
				t.Fatalf("exhaust: writes=%d failed=%d dedupClears=%d acks=%d", exProbe.writes, failed, dedupClears, acks)
			}
		})
	})
}
