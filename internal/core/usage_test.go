package core

import (
	"encoding/base64"
	"testing"
)

func TestParseUsage(t *testing.T) {
	out := "Gemini Models\tWeekly Limit Remaining\t57%\t2026-12-31T10:00:00Z\n" +
		"Gemini Models\tFive Hour Limit Remaining\t0%\t2026-12-26T22:00:00Z\n" +
		"bad line\n"
	rows, err := ParseUsage(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Remaining != 57 || rows[1].Remaining != 0 {
		t.Fatalf("unexpected rows: %+v", rows)
	}
	if rows[0].Reset == nil {
		t.Fatal("expected reset time")
	}
	low := IsLow(rows, 5, "Gemini")
	if len(low) != 1 || low[0].Remaining != 0 {
		t.Fatalf("unexpected low rows: %+v", low)
	}
	if len(IsLow(rows, 5, "Claude")) != 0 {
		t.Fatal("claude scope should not match gemini")
	}
}

func TestEmailAndKeyringEncoding(t *testing.T) {
	tok := `{"id_token_email":"User@Example.com","access_token":"secret"}`
	enc := EncodeKeyringValue(tok)
	if enc == tok {
		t.Fatal("expected encoded value")
	}
	if got := EmailFromToken(enc); got != "user@example.com" {
		t.Fatalf("got %q", got)
	}
	if TokenFingerprint(enc) != TokenFingerprint(tok) {
		t.Fatal("fingerprint should be stable across keyring encoding")
	}
	raw := `{"id_token_email":"x@y.com"}`
	if got := EmailFromToken("go-keyring-base64:" + base64.StdEncoding.EncodeToString([]byte(raw))); got != "x@y.com" {
		t.Fatalf("got %q", got)
	}
}

func TestNextNameSkipsExpired(t *testing.T) {
	m := NewMeta()
	m.Order = []string{"a", "b", "c"}
	m.Accounts["a"] = &Account{Alias: "a"}
	m.Accounts["b"] = &Account{Alias: "b", ExpiredAt: "2026-01-01T00:00:00Z"}
	m.Accounts["c"] = &Account{Alias: "c"}
	n, err := NextName(m, "a")
	if err != nil || n != "c" {
		t.Fatalf("got %q %v", n, err)
	}
}
