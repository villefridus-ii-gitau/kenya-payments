package redaction

import (
	"strings"
	"testing"
)

func TestMisuseVariantSensitiveKeysRedacted(t *testing.T) {
	in := map[string]any{
		"consumerSecret": "s1", "api_key": "s2", "access_token": "s3",
		"cardNumber": "4111222233334444", "db_password": "s4",
		"X-API-Key": "s5", "clientSecret": "s6", "note": "hello",
		"monkey": "keep-me", "keyword": "keep-me-too", "author": "nobody-special",
	}
	out := RedactMap(in)
	for _, k := range []string{"consumerSecret", "api_key", "access_token", "cardNumber", "db_password", "X-API-Key", "clientSecret"} {
		if out[k] != "[REDACTED]" {
			t.Errorf("key %q = %v, want [REDACTED]", k, out[k])
		}
	}
	for _, k := range []string{"note", "monkey", "keyword", "author"} {
		if out[k] != in[k] {
			t.Errorf("harmless key %q was over-redacted: %v", k, out[k])
		}
	}
}

func TestMisuseUnhandledContainerTypesRedacted(t *testing.T) {
	in := map[string]any{
		"creds":   map[string]string{"passkey": "p", "user": "u"},
		"batch":   []map[string]any{{"token": "t", "ok": 1}},
		"raw":     []byte("call 0712345678"),
		"vicitim": []string{"0712345678"},
		"nested":  map[string]any{"deep": map[string]any{"password": "pw"}},
	}
	out := RedactMap(in)
	creds, ok := out["creds"].(map[string]any)
	if !ok || creds["passkey"] != "[REDACTED]" || creds["user"] != "u" {
		t.Fatalf("map[string]string not walked: %#v", out["creds"])
	}
	batch, ok := out["batch"].([]any)
	if !ok || batch[0].(map[string]any)["token"] != "[REDACTED]" {
		t.Fatalf("[]map[string]any not walked: %#v", out["batch"])
	}
	if raw, ok := out["raw"].(string); !ok || strings.Contains(raw, "0712345678") {
		t.Fatalf("[]byte not redacted: %#v", out["raw"])
	}
	if strings.Contains(out["vicitim"].([]string)[0], "0712345678") {
		t.Fatal("[]string element not redacted")
	}
	deep := out["nested"].(map[string]any)["deep"].(map[string]any)
	if deep["password"] != "[REDACTED]" {
		t.Fatalf("deeply nested password leaked: %#v", deep)
	}
	// Caller's original containers must not be mutated.
	if in["creds"].(map[string]string)["passkey"] != "p" {
		t.Fatal("redaction mutated the caller's map")
	}
}

func TestMisuseCyclicDetailsDoNotCrash(t *testing.T) {
	m := map[string]any{"name": "loop"}
	m["self"] = m
	out := RedactValue(m) // must terminate with a truncation marker
	s, ok := out.(map[string]any)["self"].(string)
	if !ok || s != "[TRUNCATED]" {
		t.Fatalf("cycle = %#v, want truncation marker", out.(map[string]any)["self"])
	}
	// Deeply nested structures are bounded too.
	deep := map[string]any{}
	cur := deep
	for i := 0; i < 500; i++ {
		next := map[string]any{}
		cur["next"] = next
		cur = next
	}
	cur["passkey"] = "deep-secret"
	outStr := RedactString("x")
	_ = outStr
	rendered := sprintValue(RedactValue(deep))
	if strings.Contains(rendered, "deep-secret") || !strings.Contains(rendered, "[TRUNCATED]") {
		t.Fatalf("deep nesting not bounded: %.80s...", rendered)
	}
}

func sprintValue(v any) string {
	switch x := v.(type) {
	case map[string]any:
		var b strings.Builder
		for k, val := range x {
			b.WriteString(k)
			b.WriteString(sprintValue(val))
		}
		return b.String()
	case []any:
		var b strings.Builder
		for _, e := range x {
			b.WriteString(sprintValue(e))
		}
		return b.String()
	case string:
		return x
	default:
		return ""
	}
}

func TestMisuseFormattedIdentifiersRedacted(t *testing.T) {
	cases := map[string]string{
		"call 0712 345 678":        "0712",
		"call +254 712-345-678":    "712-345",
		"KRA a001234567b":          "a001234567b",
		"card 4111.2222.3333.4444": "4111",
		"trunk +254 (0)712345678":  "712345678",
	}
	for in, leak := range cases {
		if out := RedactString(in); strings.Contains(out, leak) {
			t.Errorf("RedactString(%q) = %q still contains %q", in, out, leak)
		}
	}
	// Non-phone digit runs (dates, amounts) survive the phone pass.
	if out := RedactString("on 2026-12-06 total 1500.50"); strings.Contains(out, "[REDACTED_PHONE]") {
		t.Fatalf("date/amount over-redacted as phone: %q", out)
	}
}

func TestMisuseStructAndPointerWalked(t *testing.T) {
	type creds struct {
		User     string `json:"user"`
		Password string `json:"password"`
		note     string
	}
	out := RedactValue(&creds{User: "0712345678", Password: "pw", note: "hidden"})
	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("struct redaction = %#v", out)
	}
	if m["password"] != "[REDACTED]" {
		t.Errorf("struct password leaked: %#v", m)
	}
	if s, _ := m["user"].(string); strings.Contains(s, "0712") {
		t.Errorf("struct phone field leaked: %q", s)
	}
	if _, present := m["note"]; present {
		t.Errorf("unexported field leaked into redaction output: %#v", m)
	}
}
