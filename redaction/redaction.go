// Package redaction recursively masks payment credentials, card PANs, KRA PINs,
// National IDs, and Kenyan phone numbers prior to audit logging.
package redaction

import (
	"regexp"
	"strings"
)

var (
	reEmail   = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	reKEPhone = regexp.MustCompile(`(\+?254|0)(7|1)\d{8}\b`)
	reKRAPIN  = regexp.MustCompile(`\b[AP]\d{9}[A-Z]\b`)
	reCardPAN = regexp.MustCompile(`\b(?:\d[ -]*?){13,19}\b`)
	reKenID   = regexp.MustCompile(`\b\d{8}\b`)
)

var sensitiveKeys = map[string]bool{
	"passkey": true, "consumer_secret": true, "consumer_key": true, "security_credential": true,
	"secret": true, "token": true, "password": true, "card_number": true, "cvv": true,
	"pan": true, "pin": true, "national_id": true, "kra_pin": true, "phone": true, "email": true,
}

func RedactString(s string) string {
	out := reEmail.ReplaceAllString(s, "[REDACTED_EMAIL]")
	out = reKEPhone.ReplaceAllString(out, "[REDACTED_PHONE]")
	out = reKRAPIN.ReplaceAllString(out, "[REDACTED_KRA_PIN]")
	out = reCardPAN.ReplaceAllString(out, "[REDACTED_PAN]")
	out = reKenID.ReplaceAllString(out, "[REDACTED_ID]")
	return out
}

func RedactValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return RedactMap(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = RedactValue(item)
		}
		return out
	case []string:
		out := make([]string, len(x))
		for i, item := range x {
			out[i] = RedactString(item)
		}
		return out
	case string:
		return RedactString(x)
	default:
		return v
	}
}

func RedactMap(m map[string]any) map[string]any {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		if sensitiveKeys[strings.ToLower(strings.TrimSpace(k))] {
			out[k] = "[REDACTED]"
			continue
		}
		out[k] = RedactValue(v)
	}
	return out
}
