// Package testutil holds in-memory doubles for broker-svc tests.
package testutil

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/internal/repository"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-broker/pkg/core/messaging"
)

var _ messaging.Publisher = (*MockPublisher)(nil)

type key struct {
	tenant uuid.UUID
	id     string
}

type mockTxKey struct{}

// MockStore is an in-memory service.Store that mirrors repository.Store: rows
// are scoped by tenant, SaveAccount fails on a missing row, and transactions
// run one at a time (standing in for row locks).
type MockStore struct {
	txMu sync.Mutex
	mu   sync.Mutex

	accounts    map[key]*entity.TradingAccount
	clients     map[key]entity.BrokerClient
	memberships map[key]uuid.UUID
	statements  []entity.StatementRecord
	lines       map[key]entity.StatementLine
	failures    []entity.IngestFailure

	FailWith error
}

func NewMockStore() *MockStore {
	return &MockStore{
		accounts:    map[key]*entity.TradingAccount{},
		clients:     map[key]entity.BrokerClient{},
		memberships: map[key]uuid.UUID{},
		lines:       map[key]entity.StatementLine{},
	}
}

// SetMembership links a broker client id to a tenant user (tenant_users.external_user_uuid).
func (s *MockStore) SetMembership(tenantID uuid.UUID, clientID string, tenantUserID uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.memberships[key{tenantID, clientID}] = tenantUserID
}

// Account returns a copy of the stored account, or nil.
func (s *MockStore) Account(tenantID uuid.UUID, accountNumber string) *entity.TradingAccount {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a, ok := s.accounts[key{tenantID, accountNumber}]; ok {
		cp := *a
		return &cp
	}
	return nil
}

// Statements returns copies of the recorded statement runs, oldest first.
func (s *MockStore) Statements() []entity.StatementRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]entity.StatementRecord(nil), s.statements...)
}

func (s *MockStore) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	if ctx.Value(mockTxKey{}) != nil {
		return fn(ctx)
	}
	s.txMu.Lock()
	defer s.txMu.Unlock()
	s.mu.Lock()
	accounts, clients, statements := maps.Clone(s.accounts), maps.Clone(s.clients), slices.Clone(s.statements)
	lines, failures := maps.Clone(s.lines), slices.Clone(s.failures)
	s.mu.Unlock()
	err := fn(context.WithValue(ctx, mockTxKey{}, true))
	if err != nil {
		s.mu.Lock()
		s.accounts, s.clients, s.statements = accounts, clients, statements
		s.lines, s.failures = lines, failures
		s.mu.Unlock()
	}
	return err
}

func (s *MockStore) UpsertClient(_ context.Context, tenantID uuid.UUID, c entity.ClientUpsert, reportedAt time.Time) (bool, error) {
	if s.FailWith != nil {
		return false, s.FailWith
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key{tenantID, c.ClientID}
	row, ok := s.clients[k]
	row.TenantID, row.ExternalClientID = tenantID, c.ClientID
	if !ok || !reportedAt.Before(row.ReportedAt) {
		row.IsPartner, row.PartnerCode, row.ReportedAt = c.IsPartner, nil, reportedAt
		if c.PartnerCode != "" {
			row.PartnerCode = &c.PartnerCode
		}
		row.DisplayName = cmp.Or(c.Name, row.DisplayName)
	}
	changed := false
	if rank := entity.TreeReportRank(c, reportedAt); c.Tier != "" && !rank.Before(row.TierReportedAt) {
		changed = row.Tier != c.Tier || row.ParentClientID != c.ParentClientID || (c.TierSince != nil && !c.TierSince.Equal(row.TierSince))
		row.TierReportedAt = rank
		if changed {
			row.Tier, row.ParentClientID, row.TierSince, row.TierPending = c.Tier, c.ParentClientID, reportedAt, true
			if c.TierSince != nil {
				row.TierSince = *c.TierSince
			}
		}
	}
	s.clients[k] = row
	return changed, nil
}

// Client returns what is stored about a broker client; the zero value when nothing is.
func (s *MockStore) Client(tenantID uuid.UUID, clientID string) entity.BrokerClient {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clients[key{tenantID, clientID}]
}

func (s *MockStore) FindAccount(_ context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error) {
	if s.FailWith != nil {
		return nil, s.FailWith
	}
	return s.Account(tenantID, accountNumber), nil
}

func (s *MockStore) FindAccountForUpdate(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error) {
	return s.FindAccount(ctx, tenantID, accountNumber)
}

func (s *MockStore) CreateAccountIfAbsent(_ context.Context, acc *entity.TradingAccount) (*entity.TradingAccount, error) {
	if s.FailWith != nil {
		return nil, s.FailWith
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key{acc.TenantID, acc.AccountNumber}
	if _, ok := s.accounts[k]; !ok {
		cp := *acc
		if cp.ID == uuid.Nil {
			cp.ID = uuid.New()
		}
		cp.CreatedAt, cp.UpdatedAt = time.Now().UTC(), time.Now().UTC()
		s.accounts[k] = &cp
	}
	out := *s.accounts[k]
	return &out, nil
}

func (s *MockStore) SaveAccount(_ context.Context, acc *entity.TradingAccount) error {
	if s.FailWith != nil {
		return s.FailWith
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, a := range s.accounts {
		if a.ID == acc.ID {
			cp := *acc
			cp.UpdatedAt = time.Now().UTC()
			s.accounts[k] = &cp
			return nil
		}
	}
	return repository.ErrTradingAccountNotFound
}

func (s *MockStore) FindMembershipByClient(_ context.Context, tenantID uuid.UUID, clientID string) (*uuid.UUID, error) {
	if s.FailWith != nil {
		return nil, s.FailWith
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if id, ok := s.memberships[key{tenantID, clientID}]; ok {
		return &id, nil
	}
	return nil, nil
}

func (s *MockStore) RecordStatement(_ context.Context, rec *entity.StatementRecord) error {
	if s.FailWith != nil {
		return s.FailWith
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.ReceivedAt.IsZero() {
		rec.ReceivedAt = time.Now().UTC()
	}
	s.statements = append(s.statements, *rec)
	return nil
}

func (s *MockStore) StatementHistory(_ context.Context, tenantID uuid.UUID, from string, today time.Time) (string, map[string]bool, error) {
	if s.FailWith != nil {
		return "", nil, s.FailWith
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	earliest := ""
	done, partial, tried := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, rec := range s.statements {
		if rec.TenantID != tenantID {
			continue
		}
		if earliest == "" || rec.StatementDate < earliest {
			earliest = rec.StatementDate
		}
		if rec.StatementDate < from {
			continue
		}
		switch isPartial := rec.Status == entity.StatementPartial; {
		case rec.Status == entity.StatementProcessed:
			day, err := time.Parse(time.DateOnly, rec.StatementDate)
			if err != nil {
				return "", nil, err
			}
			if !rec.ReceivedAt.Before(day.AddDate(0, 0, 1)) {
				done[rec.StatementDate] = true
			}
		case isPartial || rec.Source == entity.StatementSourcePull:
			partial[rec.StatementDate] = partial[rec.StatementDate] || isPartial
			tried[rec.StatementDate] = tried[rec.StatementDate] || !rec.ReceivedAt.Before(today)
		}
	}
	for date := range partial {
		if partial[date] && tried[date] {
			done[date] = true
		}
	}
	return earliest, done, nil
}

func (s *MockStore) IngestReady(context.Context) (bool, error) { return true, s.FailWith }

func (s *MockStore) SaveStatementLines(_ context.Context, tenantID uuid.UUID, _ string, lines []entity.StatementLine) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range lines {
		s.lines[key{tenantID, l.Kind + ":" + l.Ref}] = l
	}
	return s.FailWith
}

func (s *MockStore) SettleIngest(_ context.Context, tenantID uuid.UUID, source, date string, accepted []entity.LineKey, refused []entity.IngestFailure) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, f := range s.failures {
		if f.TenantID == tenantID && slices.Contains(accepted, f.LineKey) {
			s.failures[i].Status = entity.IngestResolved
		}
	}
	for _, f := range refused {
		f.ID, f.TenantID, f.Source, f.StatementDate, f.Status, f.CreatedAt = uuid.New(), tenantID, source, date, entity.IngestOpen, time.Now()
		i := slices.IndexFunc(s.failures, func(o entity.IngestFailure) bool {
			return o.TenantID == tenantID && o.Source == source && o.LineKey == f.LineKey && o.Status == entity.IngestOpen
		})
		if i < 0 {
			s.failures = append(s.failures, f)
		} else {
			f.ID, f.CreatedAt = s.failures[i].ID, s.failures[i].CreatedAt
			s.failures[i] = f
		}
	}
	return s.FailWith
}

// Failures returns copies of the stored failures, oldest first.
func (s *MockStore) Failures() []entity.IngestFailure {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.failures)
}

func (s *MockStore) FindIngestFailure(_ context.Context, id uuid.UUID) (*entity.IngestFailure, error) {
	for _, f := range s.Failures() {
		if f.ID == id {
			return &f, nil
		}
	}
	return nil, s.FailWith
}

func (s *MockStore) ResolveIngestFailure(_ context.Context, _, id, _ uuid.UUID) (bool, error) {
	return s.updateOpen(id, func(f *entity.IngestFailure) { f.Status = entity.IngestResolved })
}

func (s *MockStore) CountIngestAttempt(_ context.Context, _, id uuid.UUID, reason string) (bool, error) {
	return s.updateOpen(id, func(f *entity.IngestFailure) { f.Reason = reason })
}

func (s *MockStore) updateOpen(id uuid.UUID, change func(*entity.IngestFailure)) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.failures {
		if s.failures[i].ID == id && s.failures[i].Status == entity.IngestOpen {
			change(&s.failures[i])
			return true, s.FailWith
		}
	}
	return false, s.FailWith
}

// MockPublisher records rebate, partner and tree events published to event bus.
type MockPublisher struct {
	mu     sync.Mutex
	Events []contracts.RebateEvent
	Keys   []string
	// Partner holds statement.processed and other partner events.
	Partner []contracts.PartnerEvent
	Tree    []contracts.TreeChanged
	// Topics lists every published message in order.
	Topics []string
	Err    error
}

func NewMockPublisher() *MockPublisher {
	return &MockPublisher{}
}

func (p *MockPublisher) Publish(_ context.Context, topic, key string, payload []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Err != nil {
		return p.Err
	}
	p.Topics = append(p.Topics, topic)
	if topic == contracts.TopicTreeEvents {
		var ev contracts.TreeChanged
		err := json.Unmarshal(payload, &ev)
		p.Tree = append(p.Tree, ev)
		return err
	}
	if topic == contracts.TopicPartnerEvents {
		var ev contracts.PartnerEvent
		err := json.Unmarshal(payload, &ev)
		p.Partner = append(p.Partner, ev)
		return err
	}
	if topic != contracts.TopicRebateEvents {
		return errors.New("wrong topic " + topic)
	}
	var ev contracts.RebateEvent
	if err := json.Unmarshal(payload, &ev); err != nil {
		return err
	}
	p.Events = append(p.Events, ev)
	p.Keys = append(p.Keys, key)
	return nil
}

func (p *MockPublisher) Close() error { return nil }
