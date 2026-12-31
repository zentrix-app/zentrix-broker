package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func envFile(t *testing.T, dir string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, ".sim.env"))
	if err != nil {
		t.Fatal(err)
	}
	return parseEnv(string(raw))
}

func TestSetupWritesOperatorAccess(t *testing.T) {
	t.Setenv("SIM_OPERATOR_EMAILS", "ops@example.com")
	dir := t.TempDir()
	if err := setup([]string{"-dir", dir}); err != nil {
		t.Fatal(err)
	}
	first := envFile(t, dir)
	if first["SIM_OPERATOR_EMAILS"] != "ops@example.com" || checkAdminToken(first["SIM_ADMIN_TOKEN"]) != nil || first["SIM_ADMIN_TOKEN"] == "" {
		t.Fatal("no operator access")
	}
	if first["SIM_INSECURE_LOGIN"] != "false" || first["SIM_WEBHOOK_URL"] != defaultWebhookURL {
		t.Fatalf("login %q, webhook %q", first["SIM_INSECURE_LOGIN"], first["SIM_WEBHOOK_URL"])
	}

	// Without new emails the old ones stay; the flag wins over the environment.
	t.Setenv("SIM_OPERATOR_EMAILS", "")
	if err := setup([]string{"-dir", dir}); err != nil {
		t.Fatal(err)
	}
	if got := envFile(t, dir); got["SIM_OPERATOR_EMAILS"] != "ops@example.com" || got["SIM_ADMIN_TOKEN"] != first["SIM_ADMIN_TOKEN"] {
		t.Fatal("re-running setup lost the operator access")
	}
	t.Setenv("SIM_OPERATOR_EMAILS", "env@example.com")
	if err := setup([]string{"-dir", dir, "-operators", "a@example.com,b@example.com"}); err != nil {
		t.Fatal(err)
	}
	if got := envFile(t, dir)["SIM_OPERATOR_EMAILS"]; got != "a@example.com,b@example.com" {
		t.Fatalf("operators %q", got)
	}
	for _, bad := range []string{"nope", "$x@example.com"} {
		if err := setup([]string{"-dir", dir, "-operators", bad}); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestSetupKeepsWhatItDoesNotManage(t *testing.T) {
	t.Setenv("SIM_OPERATOR_EMAILS", "")
	dir := t.TempDir()
	path := filepath.Join(dir, ".sim.env")
	secret := strings.Repeat("ab", 32)
	kept := []string{
		"# my notes",
		`SIM_SEED_EMAILS=sim-minh=a@example.com,sim-lan=b@example.com`,
		`SIM_PAYOUT_RPC_URL='https://rpc.example/?a=1&b="2"'`,
		`export SIM_PAYOUT_VAULT="0x01" # testnet`,
		`SIM_OPERATOR_EMAILS='ops@example.com'`,
		`export SIM_WEBHOOK_SECRET='` + secret + `'`,
		`SIM_NOTE="first`,
		`second"`,
	}
	old := strings.Join(append(kept, `SIM_WEBHOOK_URL="`+oldWebhookURL+`"`), "\n") // no newline at the end
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := setup([]string{"-dir", dir}); err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(path)
	if want := strings.Join(kept, "\n") + "\n" + `SIM_WEBHOOK_URL="` + defaultWebhookURL + `"` + "\n"; !strings.HasPrefix(string(first), want) {
		t.Fatalf("got\n%s", first)
	}
	vals := envFile(t, dir)
	if vals["SIM_ADMIN_TOKEN"] == "" || vals["BROKER_WEBHOOK_SECRETS"] != "sim:"+simTenantID+":"+secret {
		t.Fatalf("missing or wrong managed keys in\n%s", first)
	}
	if err := setup([]string{"-dir", dir}); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(path); string(again) != string(first) {
		t.Fatalf("a second run changed\n%s\nto\n%s", first, again)
	}
}

func TestSetupKeepsACustomWebhookURL(t *testing.T) {
	t.Setenv("SIM_OPERATOR_EMAILS", "")
	dir := t.TempDir()
	custom := "http://localhost:8000/other/webhooks/sim"
	if err := os.WriteFile(filepath.Join(dir, ".sim.env"), []byte("SIM_WEBHOOK_URL="+custom+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := setup([]string{"-dir", dir}); err != nil {
		t.Fatal(err)
	}
	if got := envFile(t, dir)["SIM_WEBHOOK_URL"]; got != custom {
		t.Fatalf("webhook url %q", got)
	}
}
