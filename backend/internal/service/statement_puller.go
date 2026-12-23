package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-broker/pkg/core/logger"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
)

// maxStatementBytes bounds a pulled statement (~200k lines).
const maxStatementBytes = 64 << 20

// StatementBackfillDays bounds how far back a missed daily statement is re-pulled automatically.
const StatementBackfillDays = 7

// StatementSource is a broker endpoint Zentrix pulls daily statements from:
// GET {URL}?date=YYYY-MM-DD with "Authorization: Bearer {Token}", answering a
// entity.Statement. A broker with its own format gets its own Fetcher.
type StatementSource struct {
	Code     string
	TenantID uuid.UUID
	URL      string
	Token    string
	// Guarded marks a URL typed into the admin UI: it is fetched only through HTTPFetcher.Guarded.
	Guarded bool
}

// StatementSources is the live set of brokers statements can be pulled from.
type StatementSources interface {
	// Statement returns ErrUnknownSource or ErrBrokerDisabled when the broker cannot be pulled.
	Statement(code string) (StatementSource, error)
	Statements() map[string]StatementSource
}

// Fetcher downloads one day's statement.
type Fetcher interface {
	Fetch(ctx context.Context, src StatementSource, date string) (*entity.Statement, error)
}

// HTTPFetcher fetches statements in the Zentrix contract format.
type HTTPFetcher struct {
	Client *http.Client
	// Guarded fetches sources marked Guarded; see NewGuardedClient.
	Guarded *http.Client
}

func (f HTTPFetcher) Fetch(ctx context.Context, src StatementSource, date string) (*entity.Statement, error) {
	u, err := url.Parse(src.URL)
	if err != nil {
		return nil, err
	}
	if err := ValidateGuardedURL(u, true); err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("date", date)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+src.Token)
	req.Header.Set("Accept", "application/json")

	client := f.Client
	if src.Guarded {
		if f.Guarded == nil {
			return nil, errors.New("no guarded http client configured")
		}
		client = f.Guarded
	} else if client == nil {
		client = newPlainClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("statement endpoint returned %s", resp.Status)
	}

	var st entity.Statement
	dec := json.NewDecoder(io.LimitReader(resp.Body, maxStatementBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil {
		return nil, fmt.Errorf("decode statement: %w", err)
	}
	if st.StatementDate != date {
		return nil, fmt.Errorf("asked for %s, broker returned statement_date %s", date, st.StatementDate)
	}
	return &st, nil
}

// StatementPuller pulls each recent day still missing a processed statement after PullHourUTC; re-pulls are idempotent.
type StatementPuller struct {
	Sources     StatementSources
	Fetcher     Fetcher
	Processor   *Processor
	PullHourUTC int
	Logger      logger.Logger
	// AutoPull reports whether the scheduled pull may run for a tenant; nil means always. Manual pulls ignore it.
	AutoPull func(ctx context.Context, tenantID uuid.UUID) (bool, error)
	now      func() time.Time
}

var (
	ErrUnknownSource  = errors.New("no statement source configured for this broker")
	ErrBrokerDisabled = errors.New("broker connection is disabled")
	ErrBrokerChanged  = errors.New("broker was moved to another tenant, retry")
)

// PullNow pulls one broker's statement for date (YYYY-MM-DD). tenantID is the tenant the caller was authorised for.
func (p *StatementPuller) PullNow(ctx context.Context, tenantID uuid.UUID, code, date string, hooks ...CommitHook) (*Result, error) {
	src, err := p.Sources.Statement(code)
	if err != nil {
		return nil, err
	}
	if src.TenantID != tenantID {
		return nil, ErrBrokerChanged
	}
	if _, err := entity.ParseStatementDate(date); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}
	st, err := p.Fetcher.Fetch(ctx, src, date)
	if err != nil {
		p.Processor.recordFailure(ctx, &entity.StatementRecord{
			ID: uuid.New(), TenantID: src.TenantID, StatementDate: date,
			Source: entity.StatementSourcePull, ReceivedAt: p.clock().UTC(),
		}, err)
		return nil, infra(fmt.Errorf("pull %s statement %s: %w", code, date, err))
	}
	return p.Processor.ProcessStatement(ctx, src.TenantID, st, entity.StatementSourcePull, hooks...)
}

// Run checks every few minutes and pulls each source once per day after
// PullHourUTC. A failed pull is retried on the next tick.
func (p *StatementPuller) Run(ctx context.Context, tick time.Duration) {
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		p.RunOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RunOnce pulls, oldest first, each recent day lacking a PROCESSED/PARTIAL statement.
func (p *StatementPuller) RunOnce(ctx context.Context) {
	now := p.clock().UTC()
	if now.Hour() < p.PullHourUTC {
		return
	}
	yesterday := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -1)

	for code, src := range p.Sources.Statements() {
		if !p.autoPullAllowed(ctx, code, src.TenantID) {
			continue
		}
		for _, date := range p.missingDates(ctx, code, src, yesterday) {
			res, err := p.PullNow(ctx, src.TenantID, code, date)
			if err != nil {
				if p.Logger != nil {
					p.Logger.Error("statement pull failed, will retry", logger.String("broker", code), logger.String("date", date), logger.Error(err))
				}
				continue
			}
			if p.Logger != nil {
				p.Logger.Info("statement pulled", logger.String("broker", code), logger.String("date", date),
					logger.Int("accepted", res.Accepted), logger.Int("rejected", res.Rejected))
			}
		}
	}
}

// autoPullAllowed skips the source for this tick when the flag cannot be read; the next tick retries.
func (p *StatementPuller) autoPullAllowed(ctx context.Context, code string, tenantID uuid.UUID) bool {
	if p.AutoPull == nil {
		return true
	}
	on, err := p.AutoPull(ctx, tenantID)
	if err != nil && p.Logger != nil {
		p.Logger.Error("statement_auto_pull flag unavailable, pull postponed", logger.String("broker", code), logger.Error(err))
	}
	return err == nil && on
}

// missingDates skips days before the tenant's first recorded statement, so a new tenant starts at yesterday.
func (p *StatementPuller) missingDates(ctx context.Context, code string, src StatementSource, yesterday time.Time) []string {
	last := yesterday.Format(time.DateOnly)
	from := yesterday.AddDate(0, 0, -(StatementBackfillDays - 1))
	earliest, done, err := p.Processor.store.StatementHistory(ctx, src.TenantID, from.Format(time.DateOnly))
	if err != nil {
		if p.Logger != nil {
			p.Logger.Error("statement history unavailable, pulling yesterday only", logger.String("broker", code), logger.Error(err))
		}
		return []string{last}
	}

	var dates []string
	for d := from; !d.After(yesterday); d = d.AddDate(0, 0, 1) {
		date := d.Format(time.DateOnly)
		if done[date] || (date != last && (earliest == "" || date < earliest)) {
			continue
		}
		if d.Equal(from) && date != last && p.Logger != nil {
			p.Logger.Error("statement still missing on the last automatic pull day; pull it manually if this attempt fails",
				logger.String("broker", code), logger.String("date", date))
		}
		dates = append(dates, date)
	}
	return dates
}

func (p *StatementPuller) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}
