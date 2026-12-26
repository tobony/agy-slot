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

func TestParseUsageBoundaries(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want int // rows; -1 = error
	}{
		{"empty", "", -1},
		{"prose only", "Please sign in to continue\n", -1},
		{"crlf", "G\tWeekly\t10%\t2026-12-31T10:00:00Z\r\n", 1},
		{"dash reset", "G\tWeekly\t10%\t-\n", 1},
		{"over 100", "G\tWeekly\t150%\t-\n", -1},
		{"negative", "G\tWeekly\t-5%\t-\n", -1},
		{"fraction", "G\tWeekly\t5.5%\t-\n", -1},
		{"no percent sign", "G\tWeekly\t5\t-\n", -1},
		{"three columns", "G\tWeekly\t5%\n", -1},
		{"five columns", "G\tWeekly\t5%\t-\textra\n", -1},
		{"zero and hundred", "G\tA\t0%\t-\nG\tB\t100%\t-\n", 2},
		{"bad reset kept without time", "G\tA\t3%\tsoon\n", 1},
	}
	for _, c := range cases {
		rows, err := ParseUsage(c.in)
		if c.want < 0 {
			if err == nil {
				t.Errorf("%s: expected error, got %+v", c.name, rows)
			}
			continue
		}
		if err != nil || len(rows) != c.want {
			t.Errorf("%s: rows=%d err=%v", c.name, len(rows), err)
		}
	}
	rows, _ := ParseUsage("G\tA\t3%\tsoon\n")
	if rows[0].Reset != nil {
		t.Fatal("unparseable reset must be nil")
	}
	rows, _ = ParseUsage("G\tA\t3%\t2026-12-31T10:00:00+09:00\n")
	if rows[0].Reset == nil || rows[0].Reset.UTC().Hour() != 1 {
		t.Fatalf("offset reset not parsed: %+v", rows[0].Reset)
	}
}

func TestIsLowScopeAndThreshold(t *testing.T) {
	rows := []UsageRow{
		{Category: "Gemini Models", Label: "Weekly", Remaining: 0},
		{Category: "Claude Models", Label: "Weekly", Remaining: 0},
		{Category: "Gemini Models", Label: "Five Hour", Remaining: 1},
	}
	if got := IsLow(rows, 0, "gemini"); len(got) != 1 {
		t.Fatalf("threshold 0: %+v", got)
	}
	if got := IsLow(rows, 0, "all"); len(got) != 2 {
		t.Fatalf("scope all: %+v", got)
	}
	if got := IsLow(rows, 0, ""); len(got) != 2 {
		t.Fatalf("empty scope: %+v", got)
	}
	if got := IsLow(rows, 5, "nomatch"); len(got) != 0 {
		t.Fatalf("unknown scope must never be low: %+v", got)
	}
}

func TestValidateAlias(t *testing.T) {
	for _, ok := range []string{"work", "a", "me@example.com", "x_1.y-2+z", "9lives"} {
		if err := ValidateAlias(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	long := make([]byte, 65)
	for i := range long {
		long[i] = 'a'
	}
	for _, bad := range []string{"", "-rf", "--yes", "a b", "a\nb", "a/b", "../x", "a;b", "名前", string(long), ".hidden", "a\x00b"} {
		if err := ValidateAlias(bad); err == nil {
			t.Errorf("%q should be rejected", bad)
		}
	}
}

func TestRedact(t *testing.T) {
	secret := "ya29.A0ARrdaM-abcdefghijklmnopqrstuvwxyz0123456789"
	jwt := "eyJhbGciOiJSUzI1NiJ9." + "eyJlbWFpbCI6InhAeS5jb20ifQ." + "c2lnbmF0dXJl"
	refresh := "1//0gABCDEFGHIJKLMNOP-qrstuvwxyz"
	in := "error: token " + secret + " rejected\nid=" + jwt + "\trefresh=" + refresh + "\x1b[31m"
	out := Redact(in)
	for _, s := range []string{secret, jwt, refresh, "\n", "\t", "\x1b"} {
		if contains(out, s) {
			t.Fatalf("redacted output still contains %q: %q", s, out)
		}
	}
	if !contains(out, "error: token") || !contains(out, "rejected") {
		t.Fatalf("context lost: %q", out)
	}
	long := Redact(string(make([]byte, 0)) + repeat("word ", 200))
	if len(long) > 260 {
		t.Fatalf("not truncated: %d", len(long))
	}
	if Redact("plain message") != "plain message" {
		t.Fatal("plain text must pass through")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func repeat(s string, n int) string {
	out := ""
	for i := 0; i < n; i++ {
		out += s
	}
	return out
}

func TestSameTokenAndNameForEmail(t *testing.T) {
	raw := `{"email":"a@b.c"}`
	if !SameToken(raw, EncodeKeyringValue(raw)) {
		t.Fatal("encoding must not change token identity")
	}
	if SameToken(raw, `{"email":"x@b.c"}`) {
		t.Fatal("different tokens compared equal")
	}
	m := NewMeta()
	m.Accounts["a"] = &Account{Email: "A@B.c"}
	if NameForEmail(m, " a@b.C ") != "a" || NameForEmail(m, "") != "" || NameForEmail(m, "z@z") != "" {
		t.Fatal("NameForEmail")
	}
	if EmailFromToken("go-keyring-base64:!!!") != "" || EmailFromToken("not json") != "" {
		t.Fatal("malformed token must yield no email")
	}
}

func TestSettingsNormalize(t *testing.T) {
	s := Settings{IntervalMin: -3, ThresholdPct: 500, HoldHours: -1, MaxSwitchesPerHour: 0, GuardianMinutes: 99999}
	s.Normalize()
	if s.IntervalMin != 10 || s.ThresholdPct != 99 || s.HoldHours != 0 || s.MaxSwitchesPerHour != 2 || s.GuardianMinutes != 2880 || s.Scope != "Gemini" {
		t.Fatalf("%+v", s)
	}
	if DefaultSettings().AutoSwitch {
		t.Fatal("auto switch must default to off")
	}
}

func TestNextNameEdges(t *testing.T) {
	m := NewMeta()
	if _, err := NextName(m, ""); err == nil {
		t.Fatal("no accounts")
	}
	m.Order = []string{"a", "b"}
	m.Accounts["a"] = &Account{ExpiredAt: "x"}
	m.Accounts["b"] = &Account{ExpiredAt: "x"}
	if _, err := NextName(m, "a"); err != ErrExpired {
		t.Fatalf("all expired: %v", err)
	}
	m.Accounts["a"].ExpiredAt = ""
	if n, err := NextName(m, "unknown"); err != nil || n != "a" {
		t.Fatalf("unknown current: %q %v", n, err)
	}
}
