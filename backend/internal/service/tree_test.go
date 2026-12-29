package service

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts"
)

func clientEvent(t *testing.T, at time.Time, c entity.ClientUpsert) entity.WebhookEvent {
	t.Helper()
	ev := event(t, entity.EventClientUpsert, c)
	ev.OccurredAt = at
	return ev
}

func webhook(events ...entity.WebhookEvent) *entity.WebhookEnvelope {
	return &entity.WebhookEnvelope{SchemaVersion: "1.0", Events: events}
}

func TestWebhookStoresTheTreeBeforeItsTrades(t *testing.T) {
	p, store, pub := newTestProcessor()
	env := webhook(
		event(t, entity.EventTradeClosed, trade("T-1", "1", "10", "USD")),
		clientEvent(t, closeAt, entity.ClientUpsert{ClientID: "minh", Tier: "F0"}),
		clientEvent(t, closeAt, entity.ClientUpsert{ClientID: "lan", Tier: "F1", ParentClientID: "minh"}),
		clientEvent(t, closeAt, entity.ClientUpsert{ClientID: "bad", Tier: "F1"}),
		event(t, entity.EventTradeClosed, trade("T-2", "1", "10", "USD")),
	)
	res, err := p.ProcessWebhook(context.Background(), exness, env)
	if err != nil || res.Accepted != 4 || res.Rejected != 1 {
		t.Fatalf("res %+v err %v", res, err)
	}
	if want := []string{contracts.TopicTreeEvents, contracts.TopicRebateEvents, contracts.TopicRebateEvents}; !slices.Equal(pub.Topics, want) {
		t.Fatalf("messages %v, want %v", pub.Topics, want)
	}
	if ev := pub.Tree[0]; ev.TenantID != exness || ev.SchemaVersion != 1 {
		t.Fatalf("event %+v", ev)
	}
	if c := store.Client(exness, "lan"); c.Tier != "F1" || c.ParentClientID != "minh" || !c.TierPending || !c.TierSince.Equal(closeAt) {
		t.Fatalf("lan %+v", c)
	}

	// Resending the batch changes nothing in the tree.
	if _, err := p.ProcessWebhook(context.Background(), exness, env); err != nil || len(pub.Tree) != 1 {
		t.Fatalf("tree events %d, err %v", len(pub.Tree), err)
	}
}

func TestTierReportFromTheFutureIsRejected(t *testing.T) {
	p, store, pub := newTestProcessor()
	future := time.Now().Add(time.Hour)
	res, err := p.ProcessWebhook(context.Background(), exness, webhook(
		clientEvent(t, future, entity.ClientUpsert{ClientID: "minh", Tier: "F0", TierSince: &closeAt}),
	))
	if err != nil || res.Rejected != 1 || len(pub.Tree) != 0 || store.Client(exness, "minh").Tier != "" {
		t.Fatalf("res %+v err %v", res, err)
	}
}

func TestFailedTreeEventKeepsNoClient(t *testing.T) {
	p, store, pub := newTestProcessor()
	pub.Err = errors.New("bus down")
	_, err := p.ProcessWebhook(context.Background(), exness, webhook(clientEvent(t, closeAt, entity.ClientUpsert{ClientID: "minh", Tier: "F0"})))
	if !isInfra(err) || store.Client(exness, "minh").Tier != "" {
		t.Fatalf("err %v, stored %+v", err, store.Client(exness, "minh"))
	}
}
