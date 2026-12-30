"""Builds the demo rebate trees on a running broker site, or closes a few trades on them.

    SIM_ADMIN_TOKEN=... DEMO_F0_EMAILS=a@x.com,b@x.com python3 scripts/seed_demo_tree.py tree|trades [url]

Each email becomes an F0 with two F1s and two F2s under each. Those people are made up; they get the F0's own inbox as
a+name@x.com, so whoever reads it can sign in as any of them. Nothing here prints an address: the log is public.
"""
import json
import os
import sys
import urllib.error
import urllib.request

# F1 -> his F2s, one set per F0
PEOPLE = [
    {"An": ["Hung", "Mai"], "Binh": ["Khoa", "Linh"]},
    {"Chi": ["Nam", "Oanh"], "Duy": ["Phuc", "Quyen"]},
]
TRADES = [("XAUUSD", "1.50"), ("EURUSD", "2.00"), ("XAUUSD", "0.33")]


def main():
    action, url = sys.argv[1], (sys.argv[2:] or ["https://broker.zentrix.cash"])[0].rstrip("/")
    emails = [e.strip().lower() for e in os.environ["DEMO_F0_EMAILS"].split(",") if e.strip()]
    if len(emails) != len(PEOPLE):
        sys.exit(f"DEMO_F0_EMAILS needs {len(PEOPLE)} addresses, got {len(emails)}")

    def call(method, path, body=None):
        request = urllib.request.Request(url + path, method=method, data=None if body is None else json.dumps(body).encode(), headers={
            "Authorization": "Bearer " + os.environ["SIM_ADMIN_TOKEN"], "Content-Type": "application/json", "User-Agent": "zentrix-demo-seed"})
        try:
            with urllib.request.urlopen(request, timeout=60) as response:
                return json.load(response)
        except urllib.error.HTTPError as e:
            sys.exit(f"{method} {path}: {e.code}")  # the body may repeat an address

    def account_of(client_id):
        accounts = call("GET", "/sim/state")["accounts"].values()
        return next((a["account_number"] for a in accounts if a["client_id"] == client_id), None)

    def place(client_id, email, name, tier, parent=""):
        body = {"client_id": client_id, "email": email, "name": name, "tier": tier, "parent_client_id": parent}
        if not account_of(client_id):
            body["open_account"] = "USD"
        webhook = call("POST", "/sim/clients", body)["webhook"]
        print(f"{tier} {name}: Zentrix answered {webhook['status']}")
        if not webhook["delivered"]:
            sys.exit("Zentrix did not take the client; run this again once it does")

    for number, (email, branches) in enumerate(zip(emails, PEOPLE), start=1):
        local, domain = email.split("@")
        f0 = f"demo-f0-{number}"
        ids = lambda name: f"demo-{number}-{name.lower()}"
        inbox = lambda name: f"{local}+{name.lower()}@{domain}"
        if action == "tree":
            place(f0, email, f"F0 {number}", "F0")
            for f1, traders in branches.items():
                place(ids(f1), inbox(f1), f1, "F1", f0)
                for f2 in traders:
                    place(ids(f2), inbox(f2), f2, "F2", ids(f1))
            continue
        for f2 in [name for traders in branches.values() for name in traders]:
            account = account_of(ids(f2)) or sys.exit(f"{f2} has no account; run 'tree' first")
            for symbol, lots in TRADES:
                call("POST", "/sim/trades", {"account_number": account, "count": 1, "lots": lots, "rebate_per_lot": "8", "symbol": symbol})
            print(f"{f2}: {len(TRADES)} trades")


if __name__ == "__main__":
    if len(sys.argv) < 2 or sys.argv[1] not in ("tree", "trades"):
        sys.exit(__doc__)
    main()
