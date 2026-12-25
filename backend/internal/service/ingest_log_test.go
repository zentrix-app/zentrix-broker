package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
)

func TestStorableJSON(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"a":"x","n":1.5e3}`: true,
		`{"a":"\\u0000"}`:     true,
		`{"a":"nul\u0000"}`:   false,
		`{"nul\u0000":1}`:     false,
		`{"a":"\ud800"}`:      false,
		`{"n":1e999999}`:      false,
		"{\"a\":\"\xff\"}":    false,
	} {
		if got := storableJSON([]byte(raw)); got != want {
			t.Errorf("%q: %v, want %v", raw, got, want)
		}
		back, err := originalPayload(storedPayload([]byte(raw)))
		if err != nil || string(back) != raw {
			t.Errorf("%q came back as %q, %v", raw, back, err)
		}
	}
}

func TestFailureRefFitsAndStaysDistinct(t *testing.T) {
	seen := map[string]bool{}
	for _, tc := range [][2]string{{"", "a"}, {"", "b"}, {strings.Repeat("9", 300), "c"}, {strings.Repeat("9", 301), "d"}, {"nul\x00", "e"}} {
		ref := failureRef(tc[0], []byte(tc[1]))
		if len(ref) > entity.MaxLineRef || !storableText(ref) || seen[ref] {
			t.Errorf("%q -> %q", tc[0], ref)
		}
		seen[ref] = true
	}
	if failureRef("T-1", nil) != "T-1" {
		t.Error("a good ref must stay as it is, or accepting the line later cannot find it")
	}
}

func TestStatementWithAbsurdNumbersIsRefusedQuickly(t *testing.T) {
	p, _, _ := newTestProcessor()
	huge := trade("T-1", "1", "1", "USD")
	huge.Lots = decimal.New(1, 1_000_000_000)
	st := statement([]entity.TradeLine{huge}, nil)
	if _, err := p.ProcessStatement(context.Background(), exness, st, entity.StatementSourceUpload); err == nil {
		t.Fatal("accepted")
	}
	raw := json.RawMessage(`{"ticket":"T-1","account_number":"1","symbol":"X","lots":"1","close_time":"2026-10-10T09:00:00Z","rebate_amount":"1e1000000000","rebate_currency":"USD"}`)
	res, err := p.ProcessWebhook(context.Background(), exness, &entity.WebhookEnvelope{SchemaVersion: "1.0", Events: []entity.WebhookEvent{{EventID: "e", EventType: entity.EventTradeClosed, Data: raw}}})
	if err != nil || res.Rejected != 1 {
		t.Fatalf("%+v %v", res, err)
	}
}
