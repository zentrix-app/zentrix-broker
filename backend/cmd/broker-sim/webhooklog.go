package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
)

// maxDeliveries is how many webhook attempts the in-memory log keeps.
const maxDeliveries = 200

// Delivery outcomes in the log; DROPPED means the simulator chose not to send.
const (
	DeliveryOK      = "DELIVERED"
	DeliveryFailed  = "FAILED"
	DeliveryDropped = "DROPPED"
)

// Delivery is one webhook attempt as Zentrix saw it (or would have).
type Delivery struct {
	ID         string          `json:"id"`
	Time       time.Time       `json:"time"`
	Source     string          `json:"source"`
	URL        string          `json:"url"`
	EventTypes []string        `json:"event_types"`
	Tickets    []string        `json:"tickets,omitempty"`
	Outcome    string          `json:"outcome"`
	Timestamp  string          `json:"timestamp,omitempty"` // X-Zentrix-Timestamp
	Signature  string          `json:"signature,omitempty"` // X-Zentrix-Signature
	Request    json.RawMessage `json:"request"`
	RequestRaw string          `json:"request_raw"` // exact signed bytes, for replaying with curl
	Status     int             `json:"status,omitempty"`
	Response   json.RawMessage `json:"response,omitempty"`
	Error      string          `json:"error,omitempty"`
	DurationMS int64           `json:"duration_ms"`
}

// deliveryLog is a ring of the latest attempts; it is not persisted.
type deliveryLog struct {
	mu    sync.Mutex
	items []Delivery
}

func (l *deliveryLog) add(d Delivery) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.items = append(l.items, d)
	if over := len(l.items) - maxDeliveries; over > 0 {
		l.items = append([]Delivery(nil), l.items[over:]...)
	}
}

// latest returns up to limit attempts, newest first.
func (l *deliveryLog) latest(limit int) []Delivery {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Delivery, 0, min(limit, len(l.items)))
	for i := len(l.items) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, l.items[i])
	}
	return out
}

type sourceKey struct{}

// withSource labels the webhooks sent under ctx (terminal, bot, resend…).
func withSource(ctx context.Context, source string) context.Context {
	return context.WithValue(ctx, sourceKey{}, source)
}

func sourceOf(ctx context.Context) string {
	if s, ok := ctx.Value(sourceKey{}).(string); ok {
		return s
	}
	return "other"
}

// closeSource names who closed a trade, for the log.
func closeSource(reason string) string {
	switch reason {
	case CloseBot:
		return "bot"
	case CloseSL:
		return "sl"
	case CloseTP:
		return "tp"
	default:
		return "terminal"
	}
}

// subject is what a webhook event is about.
type subject struct {
	Ticket        string `json:"ticket"`
	ClientID      string `json:"client_id"`
	AccountNumber string `json:"account_number"`
}

func subjectOf(e brokerv1.WebhookEvent) (s subject) {
	_ = json.Unmarshal(e.Data, &s)
	return s
}

// describe lists event types and trade tickets of a batch.
func describe(events []brokerv1.WebhookEvent) (types, tickets []string) {
	seen := map[string]bool{}
	for _, e := range events {
		if !seen[e.EventType] {
			seen[e.EventType] = true
			types = append(types, e.EventType)
		}
		if e.EventType == brokerv1.EventTradeClosed {
			tickets = append(tickets, subjectOf(e).Ticket)
		}
	}
	return types, tickets
}

func (b *Broker) deliveries() *deliveryLog {
	if b.log == nil {
		b.log = &deliveryLog{}
	}
	return b.log
}

// recordDropped logs events the simulator deliberately did not send.
func (b *Broker) recordDropped(ctx context.Context, events []brokerv1.WebhookEvent) {
	body, _ := json.Marshal(brokerv1.WebhookEnvelope{SchemaVersion: brokerv1.SchemaVersion, Events: events})
	types, tickets := describe(events)
	b.deliveries().add(Delivery{
		ID: "wh-" + randomID(8), Time: b.now().UTC(), Source: sourceOf(ctx), URL: b.hookURL(),
		EventTypes: types, Tickets: tickets, Outcome: DeliveryDropped, Request: body, RequestRaw: string(body),
	})
}

// hookURL is the runtime override from the UI, else the SIM_WEBHOOK_URL default.
func (b *Broker) hookURL() string {
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	if b.state.WebhookURL != "" {
		return b.state.WebhookURL
	}
	return b.webhookURL
}

// SetWebhookURL stores an override; empty goes back to the default.
func (s *State) SetWebhookURL(u string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.WebhookURL = u
	return s.save()
}

// --- HTTP ---

type simConfig struct {
	WebhookURL        string `json:"webhook_url"`
	DefaultWebhookURL string `json:"default_webhook_url"`
}

func (b *Broker) config() simConfig {
	return simConfig{WebhookURL: b.hookURL(), DefaultWebhookURL: b.webhookURL}
}

func (b *Broker) getConfig(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, b.config())
}

func (b *Broker) putConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WebhookURL string `json:"webhook_url"`
	}
	if !decode(w, r, &req) {
		return
	}
	u := strings.TrimSpace(req.WebhookURL)
	if u == b.webhookURL {
		u = ""
	}
	if u != "" {
		parsed, err := url.Parse(u)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "webhook_url must be an http(s) URL", "code": "INVALID_URL"})
			return
		}
	}
	if err := b.state.SetWebhookURL(u); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, b.config())
}

func (b *Broker) listWebhooks(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > maxDeliveries {
		limit = maxDeliveries
	}
	cfg := b.config()
	writeJSON(w, http.StatusOK, map[string]any{
		"webhook_url": cfg.WebhookURL, "default_webhook_url": cfg.DefaultWebhookURL, "deliveries": b.deliveries().latest(limit),
	})
}
