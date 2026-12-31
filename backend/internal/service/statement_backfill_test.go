package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zentrix-app/zentrix-broker/internal/entity"
)

type statementServer struct {
	mu    sync.Mutex
	calls []string
	fail  map[string]bool
}

func (s *statementServer) handler(w http.ResponseWriter, r *http.Request) {
	date := r.URL.Query().Get("date")
	s.mu.Lock()
	s.calls = append(s.calls, date)
	failing := s.fail[date]
	s.mu.Unlock()
	if failing {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	st := statement(nil, nil)
	st.StatementDate = date
	_ = json.NewEncoder(w).Encode(st)
}

func (s *statementServer) takeCalls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.calls
	s.calls = nil
	return out
}

func newBackfillPuller(t *testing.T, srv *statementServer, now *time.Time) (*StatementPuller, func(rec entity.StatementRecord)) {
	ts := httptest.NewServer(http.HandlerFunc(srv.handler))
	t.Cleanup(ts.Close)
	p, store, _ := newTestProcessor()
	puller := &StatementPuller{
		Sources:     staticSources{"exness": {Code: "exness", TenantID: exness, URL: ts.URL, Token: "tok"}},
		Fetcher:     HTTPFetcher{Client: ts.Client()},
		Processor:   p,
		PullHourUTC: 2,
		now:         func() time.Time { return *now },
	}
	p.now = puller.now
	seed := func(rec entity.StatementRecord) {
		rec.TenantID = exness
		_ = store.RecordStatement(context.Background(), &rec)
	}
	return puller, seed
}

func equalDates(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestPullerBackfillsDaysMissedSinceLastSuccess(t *testing.T) {
	srv := &statementServer{}
	now := time.Date(2026, 10, 24, 3, 0, 0, 0, time.UTC)
	puller, seed := newBackfillPuller(t, srv, &now)
	seed(entity.StatementRecord{StatementDate: "2026-10-20", Status: entity.StatementProcessed})

	puller.RunOnce(context.Background())
	if got := srv.takeCalls(); !equalDates(got, []string{"2026-10-21", "2026-10-22", "2026-10-23"}) {
		t.Fatalf("calls %v, want the missed days oldest first", got)
	}
	puller.RunOnce(context.Background())
	if got := srv.takeCalls(); len(got) != 0 {
		t.Fatalf("processed days must not be pulled again, got %v", got)
	}
}

func TestPullerTakesADayAgainThatCameEarly(t *testing.T) {
	srv := &statementServer{}
	now := time.Date(2026, 10, 23, 3, 0, 0, 0, time.UTC)
	puller, seed := newBackfillPuller(t, srv, &now)
	seed(entity.StatementRecord{StatementDate: "2026-10-22", Status: entity.StatementProcessed, ReceivedAt: time.Date(2026, 10, 22, 23, 0, 0, 0, time.UTC)})
	for _, want := range [][]string{{"2026-10-22"}, {}} {
		puller.RunOnce(context.Background())
		if got := srv.takeCalls(); !equalDates(got, want) {
			t.Fatalf("calls %v, want %v", got, want)
		}
	}
}

func TestPullerRetriesMissedDayAfterDateRollsOver(t *testing.T) {
	srv := &statementServer{fail: map[string]bool{"2026-10-22": true}}
	now := time.Date(2026, 10, 23, 2, 0, 0, 0, time.UTC)
	puller, seed := newBackfillPuller(t, srv, &now)
	seed(entity.StatementRecord{StatementDate: "2026-10-21", Status: entity.StatementProcessed})

	puller.RunOnce(context.Background())
	if got := srv.takeCalls(); !equalDates(got, []string{"2026-10-22"}) {
		t.Fatalf("calls %v", got)
	}

	// The broker was down all day; next day the puller must still go back for 10-22.
	now = time.Date(2026, 10, 24, 2, 0, 0, 0, time.UTC)
	puller.RunOnce(context.Background())
	if got := srv.takeCalls(); !equalDates(got, []string{"2026-10-22", "2026-10-23"}) {
		t.Fatalf("calls %v, want failed 10-22 retried and 10-23 still pulled", got)
	}

	srv.mu.Lock()
	srv.fail = nil
	srv.mu.Unlock()
	puller.RunOnce(context.Background())
	if got := srv.takeCalls(); !equalDates(got, []string{"2026-10-22"}) {
		t.Fatalf("calls %v, want only the still-missing day", got)
	}
	puller.RunOnce(context.Background())
	if got := srv.takeCalls(); len(got) != 0 {
		t.Fatalf("calls %v, want nothing left to pull", got)
	}
}

func TestPullerBackfillIsBoundedAndSkipsDaysBeforeFirstRecord(t *testing.T) {
	srv := &statementServer{}
	now := time.Date(2026, 10, 30, 3, 0, 0, 0, time.UTC)
	puller, seed := newBackfillPuller(t, srv, &now)

	// A brand-new tenant starts at yesterday only.
	puller.RunOnce(context.Background())
	if got := srv.takeCalls(); !equalDates(got, []string{"2026-10-29"}) {
		t.Fatalf("calls %v, want yesterday only", got)
	}

	// Last success long ago: only the bounded window is re-pulled.
	now = time.Date(2026, 11, 30, 3, 0, 0, 0, time.UTC)
	seed(entity.StatementRecord{StatementDate: "2026-01-01", Status: entity.StatementProcessed})
	puller.RunOnce(context.Background())
	got := srv.takeCalls()
	if len(got) != StatementBackfillDays || got[0] != "2026-11-23" || got[len(got)-1] != "2026-11-29" {
		t.Fatalf("calls %v, want the last %d days", got, StatementBackfillDays)
	}
}

func TestPullerRetriesPartialDayOncePerDay(t *testing.T) {
	srv := &statementServer{fail: map[string]bool{"2026-10-20": true}}
	now := time.Date(2026, 10, 23, 3, 0, 0, 0, time.UTC)
	puller, seed := newBackfillPuller(t, srv, &now)
	seed(entity.StatementRecord{StatementDate: "2026-10-20", Status: entity.StatementPartial, Source: entity.StatementSourcePull, ReceivedAt: now.Add(-24 * time.Hour)})
	for _, date := range []string{"2026-10-21", "2026-10-22"} {
		seed(entity.StatementRecord{StatementDate: date, Status: entity.StatementProcessed})
	}

	// The retry fails; it still was today's attempt.
	for _, want := range [][]string{{"2026-10-20"}, {}} {
		puller.RunOnce(context.Background())
		if got := srv.takeCalls(); !equalDates(got, want) {
			t.Fatalf("calls %v, want %v", got, want)
		}
	}
	srv.mu.Lock()
	srv.fail = nil
	srv.mu.Unlock()
	now = now.Add(24 * time.Hour)
	for _, want := range [][]string{{"2026-10-20", "2026-10-23"}, {}} {
		puller.RunOnce(context.Background())
		if got := srv.takeCalls(); !equalDates(got, want) {
			t.Fatalf("calls %v, want %v", got, want)
		}
	}
	now = now.Add(24 * time.Hour)
	puller.RunOnce(context.Background())
	if got := srv.takeCalls(); !equalDates(got, []string{"2026-10-24"}) {
		t.Fatalf("calls %v, a day that became PROCESSED must never be pulled again", got)
	}
}

func TestPullErrorsNeverShowTheStatementURL(t *testing.T) {
	const secret = "s3cr3t"
	loop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "http://other.example/?"+r.URL.RawQuery, http.StatusFound)
		case "/bad-location":
			w.Header().Set("Location", "http://[::1?"+r.URL.RawQuery)
			w.WriteHeader(http.StatusFound)
		default:
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer loop.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	for name, raw := range map[string]string{
		"connection refused": closed.URL + "/?key=" + secret,
		"redirect":           loop.URL + "/redirect?key=" + secret,
		"bad location":       loop.URL + "/bad-location?key=" + secret,
		"status":             loop.URL + "/?key=" + secret,
		"unparseable":        "http://exa mple/?key=" + secret,
	} {
		t.Run(name, func(t *testing.T) {
			p, store, _ := newTestProcessor()
			puller := &StatementPuller{Sources: staticSources{"exness": {Code: "exness", TenantID: exness, URL: raw, Token: "tok"}}, Fetcher: HTTPFetcher{}, Processor: p}
			_, err := puller.PullNow(context.Background(), exness, "exness", "2026-10-22")
			var ue *url.Error
			if err == nil || errors.As(err, &ue) || strings.Contains(err.Error(), secret) {
				t.Fatalf("logged error %v", err)
			}
			if rec := store.Statements()[0]; rec.Status != entity.StatementFailed || *rec.Error != failedDownload {
				t.Fatalf("stored error %q", *rec.Error)
			}
		})
	}
}

func TestProcessingFailureStoresNoDriverDetail(t *testing.T) {
	p, store, _ := newTestProcessor()
	hook := func(context.Context, *entity.StatementRecord, *Result) error {
		return errors.New(`ERROR: relation "admin_audit_logs" does not exist (SQLSTATE 42P01)`)
	}
	if _, err := p.ProcessStatement(context.Background(), exness, statement(nil, nil), entity.StatementSourceUpload, hook); err == nil || !strings.Contains(err.Error(), "42P01") {
		t.Fatalf("the caller must still get the cause to log it, got %v", err)
	}
	if rec := store.Statements()[0]; *rec.Error != failedProcessing {
		t.Fatalf("stored error %q", *rec.Error)
	}
}
