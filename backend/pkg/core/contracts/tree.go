package contracts

import "github.com/google/uuid"

// TopicTreeEvents tells wallet-svc that a broker's rebate tree has changes to apply, keyed by tenant.
const TopicTreeEvents = "broker.tree-events"

// TreeChanged is the message on TopicTreeEvents. The changes themselves are the pending rows of broker_clients.
type TreeChanged struct {
	SchemaVersion int       `json:"schema_version"`
	TenantID      uuid.UUID `json:"tenant_id"`
}
