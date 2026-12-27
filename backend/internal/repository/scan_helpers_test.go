package repository

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
)

// mockRowScanner is a test double implementing rowScanner.
type mockRowScanner struct {
	scanFn func(dest ...any) error
}

func (m *mockRowScanner) Scan(dest ...any) error {
	if m.scanFn != nil {
		return m.scanFn(dest...)
	}
	return nil
}

func TestScanTradingAccount_Success(t *testing.T) {
	expectedID := uuid.New()
	expectedTenantID := uuid.New()
	expectedTenantUserID := uuid.New()
	expectedExternalClientID := "client-99"
	expectedPlatform := "MT5"
	now := time.Now().UTC().Truncate(time.Second)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 11 {
				t.Fatalf("expected 11 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = expectedID
			*(dest[1].(*uuid.UUID)) = expectedTenantID
			*(dest[2].(**uuid.UUID)) = &expectedTenantUserID
			*(dest[3].(**string)) = &expectedExternalClientID
			*(dest[4].(*string)) = "10023456"
			*(dest[5].(**string)) = &expectedPlatform
			*(dest[6].(*string)) = entity.AccountTypeStandard
			*(dest[7].(*string)) = "USD"
			*(dest[8].(*string)) = entity.AccountStatusActive
			*(dest[9].(*time.Time)) = now
			*(dest[10].(*time.Time)) = now
			return nil
		},
	}

	acc, err := scanTradingAccount(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if acc == nil {
		t.Fatal("expected non-nil trading account")
	}
	if acc.ID != expectedID || acc.TenantID != expectedTenantID {
		t.Errorf("IDs do not match: %+v", acc)
	}
	if acc.TenantUserID == nil || *acc.TenantUserID != expectedTenantUserID {
		t.Errorf("tenant user id mismatch: %+v", acc.TenantUserID)
	}
	if acc.ExternalClientID == nil || *acc.ExternalClientID != expectedExternalClientID {
		t.Errorf("external client id mismatch: %+v", acc.ExternalClientID)
	}
	if acc.Platform == nil || *acc.Platform != expectedPlatform {
		t.Errorf("platform mismatch: %+v", acc.Platform)
	}
	if acc.AccountNumber != "10023456" || acc.AccountType != entity.AccountTypeStandard || acc.Currency != "USD" {
		t.Errorf("account details mismatch: %+v", acc)
	}
}

func TestScanTradingAccount_NullableFields(t *testing.T) {
	expectedID := uuid.New()
	expectedTenantID := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 11 {
				t.Fatalf("expected 11 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = expectedID
			*(dest[1].(*uuid.UUID)) = expectedTenantID
			*(dest[2].(**uuid.UUID)) = nil
			*(dest[3].(**string)) = nil
			*(dest[4].(*string)) = "10023457"
			*(dest[5].(**string)) = nil
			*(dest[6].(*string)) = entity.AccountTypeCent
			*(dest[7].(*string)) = "USC"
			*(dest[8].(*string)) = entity.AccountStatusActive
			*(dest[9].(*time.Time)) = now
			*(dest[10].(*time.Time)) = now
			return nil
		},
	}

	acc, err := scanTradingAccount(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if acc == nil {
		t.Fatal("expected non-nil trading account")
	}
	if acc.TenantUserID != nil {
		t.Errorf("expected nil TenantUserID, got %v", acc.TenantUserID)
	}
	if acc.ExternalClientID != nil {
		t.Errorf("expected nil ExternalClientID, got %v", acc.ExternalClientID)
	}
	if acc.Platform != nil {
		t.Errorf("expected nil Platform, got %v", acc.Platform)
	}
}

func TestScanTradingAccount_ErrNoRows(t *testing.T) {
	scanner := &mockRowScanner{scanFn: func(dest ...any) error { return pgx.ErrNoRows }}
	acc, err := scanTradingAccount(scanner)
	if !errors.Is(err, pgx.ErrNoRows) || acc != nil {
		t.Fatalf("expected pgx.ErrNoRows and nil account, got %+v, %v", acc, err)
	}
}

func TestScanTradingAccount_OtherError(t *testing.T) {
	customErr := errors.New("connection reset by peer")
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return customErr
		},
	}

	acc, err := scanTradingAccount(scanner)
	if !errors.Is(err, customErr) {
		t.Fatalf("expected original error %v, got %v", customErr, err)
	}
	if acc != nil {
		t.Fatalf("expected nil account on error, got %+v", acc)
	}
}
