package entity

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Where refused data came from. WALLET rows are written and retried by wallet-svc.
const (
	IngestSourceStatement = "STATEMENT"
	IngestSourceWebhook   = "WEBHOOK"
	IngestSourceWallet    = "WALLET"
)

// Line kinds of ingest_failures; broker_statement_lines holds only trades and clawbacks.
const (
	LineClient   = "CLIENT"
	LineAccount  = "ACCOUNT"
	LineTrade    = "TRADE"
	LineClawback = "CLAWBACK"
)

const (
	IngestOpen     = "OPEN"
	IngestResolved = "RESOLVED"
)

// MaxLineRef is the size of the ref columns.
const MaxLineRef = 120

// LineKey identifies a reported line across resends and across webhook and statement.
type LineKey struct {
	Kind string
	Ref  string
}

// StatementLine is an accepted trade or clawback; AmountUSD is positive for both.
type StatementLine struct {
	LineKey
	AmountUSD decimal.Decimal
}

// IngestFailure is a refused line kept with its payload, so it can be processed again.
type IngestFailure struct {
	ID       uuid.UUID
	TenantID uuid.UUID
	Source   string
	LineKey
	// StatementDate is empty for webhooks.
	StatementDate string
	Payload       []byte
	Reason        string
	Status        string
	CreatedAt     time.Time
}

const (
	SubmissionPending  = "PENDING"
	SubmissionApproved = "APPROVED"
	SubmissionRejected = "REJECTED"
)

// Submission is a statement a broker's own account handed in; it moves no money until a super admin approves it.
type Submission struct {
	ID               uuid.UUID       `json:"id"`
	TenantID         uuid.UUID       `json:"-"`
	StatementDate    string          `json:"statement_date"`
	FileName         string          `json:"file_name"`
	TradeCount       int             `json:"trade_count"`
	ClawbackCount    int             `json:"clawback_count"`
	RebateTotalUSD   decimal.Decimal `json:"rebate_total_usd" swaggertype:"string"`
	ClawbackTotalUSD decimal.Decimal `json:"clawback_total_usd" swaggertype:"string"`
	Status           string          `json:"status"`
	RejectReason     string          `json:"reject_reason"`
	SubmittedByEmail string          `json:"submitted_by_email"`
	CreatedAt        time.Time       `json:"created_at"`
	ReviewedAt       *time.Time      `json:"reviewed_at"`
}
