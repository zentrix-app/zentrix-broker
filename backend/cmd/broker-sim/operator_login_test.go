package main

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
)

func TestOperatorSignsInWithHisEmail(t *testing.T) {
	h := newEmailHarness(t)
	h.broker.openControls = false
	h.broker.idp = h.idp
	h.broker.operators = map[string]bool{"boss@example.com": true}
	mux := http.NewServeMux()
	h.idp.Register(mux)
	h.broker.Register(mux)
	h.sim.Config.Handler = mux

	boss := h.visitor()
	if status, _ := boss.api(t, http.MethodGet, "/sim/state", nil); status != http.StatusUnauthorized {
		t.Fatalf("signed out: %d, want 401", status)
	}
	id, _, body, _ := boss.codeStep(t, "/login?to=ops", nil, "Boss@example.com")
	if !strings.Contains(body, `action="/login?to=ops"`) {
		t.Fatal("the sign-in forgets that he wants the console")
	}
	if status, _, loc := boss.form(t, "/login?to=ops", url.Values{"login_id": {id}, "name": {"Boss"}}); status != http.StatusSeeOther || loc != "/ops" {
		t.Fatalf("after the sign-in: %d %q, want /ops", status, loc)
	}
	if status, _ := boss.api(t, http.MethodGet, "/sim/state", nil); status != http.StatusOK {
		t.Fatalf("operator: %d, want 200", status)
	}

	customer := h.visitor()
	if _, status, _, _ := customer.codeStep(t, "/login", nil, "lan@example.com"); status != http.StatusSeeOther {
		t.Fatalf("customer sign-in: %d", status)
	}
	if status, out := customer.api(t, http.MethodPost, "/sim/clients", map[string]any{"tier": "F0"}); status != http.StatusForbidden || out["code"] != "SIM_NOT_OPERATOR" {
		t.Fatalf("customer: %d %v, want 403", status, out)
	}

	// Another site cannot use the operator's cookie, and a wrong token does not fall back to it.
	for header, value := range map[string]string{"Origin": "https://evil.example", "Authorization": "Bearer "} {
		req, _ := http.NewRequest(http.MethodPost, h.sim.URL+"/sim/clients", strings.NewReader(`{"tier":"F0"}`))
		req.Header.Set(header, value)
		resp, err := boss.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %q: %d, want a refusal", header, value, resp.StatusCode)
		}
	}
	if status, _, _ := boss.form(t, "/logout", nil); status != http.StatusNoContent {
		t.Fatalf("sign-out: %d", status)
	}
	if status, _ := boss.api(t, http.MethodGet, "/sim/state", nil); status != http.StatusUnauthorized {
		t.Fatalf("after the sign-out: %d, want 401", status)
	}
}

func TestOperatorEmails(t *testing.T) {
	got, err := parseOperators(" A@Example.com, ,b@example.com ")
	if err != nil || len(got) != 2 || !got["a@example.com"] || !got["b@example.com"] {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := parseOperators("Boss <a@example.com>"); err == nil {
		t.Fatal("a name with an address was accepted")
	}
}

// Every place under every tier: only those of the tree are stored, and a refused one leaves nothing behind.
func TestPeopleAreCreatedUnderAnybodyWhoMayHaveThem(t *testing.T) {
	h := newHarness(t)
	create := func(tier, parent string) (string, string) {
		before := h.state.ClientList()
		if _, err := h.broker.addClient(t.Context(), clientRequest{Name: "Demo", Tier: tier, ParentClientID: parent}); err != nil {
			return "", err.Error()
		}
		for _, c := range h.state.ClientList() {
			if !slices.ContainsFunc(before, func(old Client) bool { return old.ClientID == c.ClientID }) {
				return c.ClientID, ""
			}
		}
		return "", "nobody was created"
	}
	must := func(tier, parent string) string {
		id, problem := create(tier, parent)
		if problem != "" {
			t.Fatalf("%s under %q: %s", tier, parent, problem)
		}
		c, _ := h.state.Client(id)
		if c.Tier != tier || c.ParentClientID != parent || c.Email != id+"@"+noInboxDomain {
			t.Fatalf("stored %+v", c)
		}
		return id
	}
	a, b := must("F0", ""), must("F0", "")
	a1, b1 := must("F1", a), must("F1", b)
	must("F2", a1)
	must("F2", b1)
	direct := must("F2", b)

	before := len(h.state.ClientList())
	for name, c := range map[string][2]string{
		"F1 under an F1": {"F1", a1}, "F1 under an F2": {"F1", direct}, "F2 under an F2": {"F2", direct},
		"F2 under nobody known": {"F2", "nobody"}, "F0 under an F0": {"F0", a}, "F1 without an F0": {"F1", ""},
	} {
		if _, problem := create(c[0], c[1]); problem == "" {
			t.Errorf("%s was accepted", name)
		}
	}
	if after := len(h.state.ClientList()); after != before {
		t.Errorf("refused clients were stored: %d, want %d", after, before)
	}
	if _, _, err := h.state.PlaceClient(a1, brokerv1.TierF2, a, h.broker.now()); err == nil {
		t.Error("an F1 stepped down and left his F2 behind")
	}
}
