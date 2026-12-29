package entity

import (
	"time"

	"github.com/google/uuid"
)

// TradingAccount maps a broker account number to its owner. Owner fields are
// nil until known: ExternalClientID comes from ACCOUNT_UPSERT, TenantUserID once
// that client has a Zentrix membership (tenant_users.external_user_uuid).
type TradingAccount struct {
	ID               uuid.UUID  `json:"id"`
	TenantID         uuid.UUID  `json:"tenant_id"`
	TenantUserID     *uuid.UUID `json:"tenant_user_id,omitempty"`
	ExternalClientID *string    `json:"external_client_id,omitempty"`
	AccountNumber    string     `json:"account_number"`
	Platform         *string    `json:"platform,omitempty"`
	AccountType      string     `json:"account_type"`
	Currency         string     `json:"currency"`
	Status           string     `json:"status"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// BrokerClient is what the broker reports about a client (CLIENT_UPSERT).
type BrokerClient struct {
	TenantID         uuid.UUID `json:"tenant_id"`
	ExternalClientID string    `json:"client_id"`
	IsPartner        bool      `json:"is_partner"`
	PartnerCode      *string   `json:"partner_code,omitempty"`
	ReportedAt       time.Time `json:"reported_at"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
	// The tree fields are those of the highest ranked report that carried a tier.
	DisplayName    string    `json:"display_name,omitempty"`
	Tier           string    `json:"tier,omitempty"`
	ParentClientID string    `json:"parent_client_id,omitempty"`
	TierSince      time.Time `json:"tier_since,omitzero"`
	TierReportedAt time.Time `json:"tier_reported_at,omitzero"`
	TierPending    bool      `json:"tier_pending"` // wallet-svc has yet to apply it
}

// TreeReportRank orders the tree reports of a client. A line cannot have been made before the moment it speaks of, so
// a statement, dated 00:00, still outranks a webhook sent earlier that day when its explicit tier_since is later.
func TreeReportRank(c ClientUpsert, reportedAt time.Time) time.Time {
	if c.TierSince != nil && c.TierSince.After(reportedAt) {
		return *c.TierSince
	}
	return reportedAt
}

// Statement sources and outcomes.
const (
	StatementSourcePull   = "PULL"
	StatementSourceUpload = "UPLOAD"

	StatementProcessed = "PROCESSED"
	StatementPartial   = "PARTIAL"
	StatementFailed    = "FAILED"
)

// StatementRecord audits one received daily statement.
type StatementRecord struct {
	ID            uuid.UUID `json:"id"`
	TenantID      uuid.UUID `json:"tenant_id"`
	StatementDate string    `json:"statement_date"`
	Source        string    `json:"source"`
	Status        string    `json:"status"`
	LinesTotal    int       `json:"lines_total"`
	LinesAccepted int       `json:"lines_accepted"`
	LinesRejected int       `json:"lines_rejected"`
	Error         *string   `json:"error,omitempty"`
	ReceivedAt    time.Time `json:"received_at"`
}
