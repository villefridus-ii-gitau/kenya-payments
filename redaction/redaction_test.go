package redaction

import (
	"strings"
	"testing"
)

func TestFinancialPIIRedaction(t *testing.T) {
	in := map[string]any{
		"passkey": "daraja-passkey-123",
		"summary": "STK 0712345678 KRA A001234567B card 4111222233334444",
	}
	out := RedactMap(in)
	if out["passkey"] != "[REDACTED]" {
		t.Fatalf("expected passkey redacted")
	}
	sum := out["summary"].(string)
	if strings.Contains(sum, "0712345678") || strings.Contains(sum, "A001234567B") || strings.Contains(sum, "4111222233334444") {
		t.Fatalf("expected financial PII redacted: %q", sum)
	}
}
