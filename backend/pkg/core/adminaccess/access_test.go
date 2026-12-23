package adminaccess

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCanAccessTenant(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	scoped := &Access{Role: "OPERATOR", TenantIDs: []uuid.UUID{a}}
	if !scoped.CanAccessTenant(a) || scoped.CanAccessTenant(b) || (*Access)(nil).CanAccessTenant(a) || (&Access{Role: "OPERATOR"}).CanAccessTenant(a) {
		t.Fatal("scope must be an allow list that fails closed")
	}
	if !(&Access{Role: RoleSuperAdmin}).CanAccessTenant(b) || !(&Access{AllTenants: true}).CanAccessTenant(b) {
		t.Fatal("super admins and all-tenant operators see every tenant")
	}
}

func TestTokenRevoked(t *testing.T) {
	cut := time.Date(2026, 12, 22, 10, 0, 0, 500, time.UTC)
	for name, tc := range map[string]struct {
		iat  time.Time
		cut  *time.Time
		want bool
	}{
		"never revoked": {cut, nil, false},
		"missing iat":   {time.Time{}, nil, true},
		"before":        {cut.Add(-time.Second), &cut, true},
		"same second":   {cut.Truncate(time.Second), &cut, true},
		"after":         {cut.Add(time.Second), &cut, false},
	} {
		if got := (&Access{SessionsRevokedAt: tc.cut}).TokenRevoked(tc.iat); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if !(*Access)(nil).TokenRevoked(cut) {
		t.Error("no access must count as revoked")
	}
}
