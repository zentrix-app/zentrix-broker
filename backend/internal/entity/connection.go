package entity

import "github.com/google/uuid"

// TenantStatusActive is the only tenant status that may exchange data with Zentrix.
const TenantStatusActive = "ACTIVE"

// BrokerConnectionRow is one tenant with its broker_connections row, if any.
type BrokerConnectionRow struct {
	TenantID          uuid.UUID
	Code              string
	Status            string
	HasConnection     bool
	Enabled           bool
	WebhookSecretEnc  string
	StatementURL      string
	StatementTokenEnc string
}
