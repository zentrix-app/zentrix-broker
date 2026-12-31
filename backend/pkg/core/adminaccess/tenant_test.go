package adminaccess

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestTenantRoleIsClosedByDefault(t *testing.T) {
	own := uuid.New()
	tenant := &Access{Role: RoleTenant, TenantIDs: []uuid.UUID{own}}
	require.True(t, tenant.MayCall(http.MethodPost, "/api/v1/brokers/:broker/submissions"))
	require.True(t, tenant.MayCall(http.MethodGet, "/api/v1/brokers/statements/schedule"))
	for _, r := range [][2]string{
		{http.MethodPost, "/api/v1/brokers/:broker/statements"},
		{http.MethodPost, "/api/v1/brokers/submissions/:id/approve"},
		{http.MethodPost, "/api/v1/brokers/ingest-failures/:id/retry"},
		{http.MethodGet, "/api/v1/some/new/route"},
	} {
		require.False(t, tenant.MayCall(r[0], r[1]), r)
		require.True(t, (&Access{Role: RoleOperator}).MayCall(r[0], r[1]), r)
	}
	require.False(t, (*Access)(nil).MayCall(http.MethodPost, "/api/v1/brokers/:broker/submissions"))

	// A stray all_tenants never widens a broker's account.
	wide := &Access{Role: RoleTenant, AllTenants: true, TenantIDs: []uuid.UUID{own}}
	require.True(t, wide.CanAccessTenant(own))
	require.False(t, wide.CanAccessTenant(uuid.New()))
}
