package brokerv1

import "errors"

// PurgeRequest asks Zentrix to forget test data: a whole client, or only the trades of one account. It is signed like a
// webhook and served only for brokers named in BROKER_TEST_CODES.
type PurgeRequest struct {
	SchemaVersion string `json:"schema_version"`
	ClientID      string `json:"client_id,omitempty"`
	AccountNumber string `json:"account_number,omitempty"`
}

func (r PurgeRequest) Validate() error {
	switch {
	case r.SchemaVersion != SchemaVersion:
		return errors.New("unsupported schema_version")
	case (r.ClientID == "") == (r.AccountNumber == ""):
		return errors.New("exactly one of client_id and account_number is required")
	}
	return nil
}

// Why Zentrix refuses a purge.
const (
	PurgeDisabled    = "PURGE_DISABLED"     // not a test broker
	PurgeHasDownline = "HAS_DOWNLINE"       // others stand under the client
	PurgeEarned      = "EARNED_FROM_OTHERS" // the client has a share of somebody else's trades
	PurgeReleased    = "ALREADY_RELEASED"   // commission of the trades was paid out by a settlement
	PurgeWithdrawn   = "HAS_WITHDRAWAL"     // money left, or is leaving, the client's wallet
	PurgeProcessing  = "STILL_PROCESSING"   // trades are on their way to the wallets; try again shortly
)
