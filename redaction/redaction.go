// Package redaction recursively masks payment credentials, card PANs, KRA PINs,
// National IDs, and Kenyan phone numbers prior to audit logging.
//
// Redaction is fail-safe by construction: any container type (maps of any
// key/value type, slices, arrays, structs, pointers) is walked, sensitive
// keys are matched after case/separator/camelCase normalization so variants
// like "consumerSecret", "api_key" or "db_password" cannot slip through,
// and traversal is depth-bounded with cycle detection so cyclic or deeply
// nested details cannot crash the process with unbounded recursion.
package redaction

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/villefridus-ii-gitau/kenya-payments/money"
)

var (
	reEmail   = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	reKEPhone = regexp.MustCompile(`(\+?254|0)(7|1)\d{8}\b`)
	reKRAPIN  = regexp.MustCompile(`(?i)\b[AP]\d{9}[A-Z]\b`)
	reCardPAN = regexp.MustCompile(`\b(?:\d[ .-]*?){13,19}\b`)
	reKenID   = regexp.MustCompile(`\b\d{8}\b`)
	// rePhoneCandidate matches separator-formatted digit runs; a candidate
	// is only redacted when its digits really are a Kenyan MSISDN, so dates
	// and amounts inside prose are left alone.
	rePhoneCandidate = regexp.MustCompile(`\+?\d(?:[\s().-]*\d){8,}`)
)

// sensitiveSegments are key segments (after camelCase/separator splitting)
// whose values are always replaced wholesale.
var sensitiveSegments = map[string]bool{
	"passkey": true, "secret": true, "password": true, "passwd": true,
	"token": true, "apikey": true, "auth": true, "authorization": true,
	"credential": true, "credentials": true, "key": true,
	"cvv": true, "pan": true, "pin": true,
	"otp": true, "ssn": true, "privatekey": true,
	"phone": true, "msisdn": true, "telephone": true, "mobile": true,
	"email": true, "nationalid": true, "krapin": true,
}

// sensitiveStripped are separator-free key forms matched exactly.
var sensitiveStripped = map[string]bool{
	"passkey": true, "consumersecret": true, "consumerkey": true,
	"securitycredential": true, "secret": true, "token": true,
	"password": true, "cardnumber": true, "cvv": true, "pan": true,
	"pin": true, "nationalid": true, "krapin": true, "phone": true,
	"email": true, "apikey": true, "accesstoken": true, "refreshtoken": true,
	"privatekey": true, "clientsecret": true, "webhooksecret": true,
	"secretkey": true, "msisdn": true,
}

// sensitiveSubstrings catch compound keys with no separators at all
// ("dbpassword", "mysecretkey") that segment splitting cannot separate.
var sensitiveSubstrings = []string{
	"password", "passwd", "secret", "apikey", "accesstoken", "passkey", "privatekey",
}

// keySegments splits a key on non-alphanumerics and camelCase boundaries,
// lower-casing each segment: "consumerSecret" -> [consumer secret],
// "db_password" -> [db password], "X-API-Key" -> [x api key].
func keySegments(key string) []string {
	var segments []string
	var cur strings.Builder
	runes := []rune(key)
	flush := func() {
		if cur.Len() > 0 {
			segments = append(segments, strings.ToLower(cur.String()))
			cur.Reset()
		}
	}
	for i, r := range runes {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			cur.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			// Lower->upper boundary, or an acronym followed by a new
			// word ("APIKey" -> "api", "key").
			if cur.Len() > 0 {
				prev := runes[i-1]
				nextIsLower := i+1 < len(runes) && runes[i+1] >= 'a' && runes[i+1] <= 'z'
				if (prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9') || nextIsLower {
					if prev >= 'A' && prev <= 'Z' && nextIsLower {
						// cur holds the acronym; keep it whole and let
						// the upper-case rune start the next segment.
					}
					flush()
				}
			}
			cur.WriteRune(r + ('a' - 'A'))
		default:
			flush()
		}
	}
	flush()
	return segments
}

func sensitiveKey(key string) bool {
	strippedBuilder := strings.Builder{}
	for _, r := range strings.ToLower(key) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			strippedBuilder.WriteRune(r)
		}
	}
	stripped := strippedBuilder.String()
	if sensitiveStripped[stripped] {
		return true
	}
	for _, seg := range keySegments(key) {
		if sensitiveSegments[seg] {
			return true
		}
	}
	for _, sub := range sensitiveSubstrings {
		if strings.Contains(stripped, sub) {
			return true
		}
	}
	return false
}

func RedactString(s string) string {
	out := reEmail.ReplaceAllString(s, "[REDACTED_EMAIL]")
	out = rePhoneCandidate.ReplaceAllStringFunc(out, func(candidate string) string {
		var digits strings.Builder
		for _, r := range candidate {
			if r >= '0' && r <= '9' {
				digits.WriteRune(r)
			}
		}
		if _, err := money.NormalizeKenyanMSISDN(digits.String()); err == nil {
			return "[REDACTED_PHONE]"
		}
		return candidate
	})
	out = reKEPhone.ReplaceAllString(out, "[REDACTED_PHONE]")
	out = reKRAPIN.ReplaceAllString(out, "[REDACTED_KRA_PIN]")
	out = reCardPAN.ReplaceAllString(out, "[REDACTED_PAN]")
	out = reKenID.ReplaceAllString(out, "[REDACTED_ID]")
	return out
}

// maxRedactDepth bounds recursion; deeper containers are replaced with a
// truncation marker instead of being walked.
const maxRedactDepth = 64

const (
	redactedMarker    = "[REDACTED]"
	truncatedMarker   = "[TRUNCATED]"
	unsupportedMarker = "[REDACTED_UNSUPPORTED]"
)

func RedactValue(v any) any {
	return redactValue(reflect.ValueOf(v), 0, map[uintptr]bool{})
}

func RedactMap(m map[string]any) map[string]any {
	if len(m) == 0 {
		return nil
	}
	out, _ := redactValue(reflect.ValueOf(m), 0, map[uintptr]bool{}).(map[string]any)
	return out
}

func redactValue(rv reflect.Value, depth int, visiting map[uintptr]bool) any {
	if !rv.IsValid() {
		return nil
	}
	if depth > maxRedactDepth {
		return truncatedMarker
	}
	switch rv.Kind() {
	case reflect.String:
		return RedactString(rv.String())
	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return rv.Interface()
	case reflect.Interface:
		if rv.IsNil() {
			return nil
		}
		return redactValue(rv.Elem(), depth, visiting)
	case reflect.Pointer:
		if rv.IsNil() {
			return nil
		}
		ptr := rv.Pointer()
		if visiting[ptr] {
			return truncatedMarker
		}
		visiting[ptr] = true
		defer delete(visiting, ptr)
		return redactValue(rv.Elem(), depth+1, visiting)
	case reflect.Map:
		if rv.IsNil() {
			return nil
		}
		ptr := rv.Pointer()
		if visiting[ptr] {
			return truncatedMarker
		}
		visiting[ptr] = true
		defer delete(visiting, ptr)
		out := make(map[string]any, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			k := iter.Key()
			key := fmt.Sprint(k.Interface())
			if k.Kind() == reflect.String && sensitiveKey(k.String()) {
				out[key] = redactedMarker
				continue
			}
			out[key] = redactValue(iter.Value(), depth+1, visiting)
		}
		return out
	case reflect.Slice, reflect.Array:
		if rv.Kind() == reflect.Slice {
			if rv.IsNil() {
				return nil
			}
			if rv.Type().Elem().Kind() == reflect.Uint8 {
				return RedactString(string(rv.Bytes()))
			}
			if rv.Len() > 0 {
				ptr := rv.Pointer()
				if visiting[ptr] {
					return truncatedMarker
				}
				visiting[ptr] = true
				defer delete(visiting, ptr)
			}
		}
		// Preserve the []string shape callers have historically received.
		if rv.Type().Elem().Kind() == reflect.String {
			out := make([]string, rv.Len())
			for i := range out {
				out[i] = RedactString(rv.Index(i).String())
			}
			return out
		}
		out := make([]any, rv.Len())
		for i := range out {
			out[i] = redactValue(rv.Index(i), depth+1, visiting)
		}
		return out
	case reflect.Struct:
		out := make(map[string]any, rv.NumField())
		t := rv.Type()
		for i := 0; i < rv.NumField(); i++ {
			field := t.Field(i)
			if field.PkgPath != "" { // unexported: cannot read safely
				continue
			}
			name := field.Name
			if tag := field.Tag.Get("json"); tag != "" && tag != "-" {
				if n, _, _ := strings.Cut(tag, ","); n != "" {
					name = n
				}
			}
			if sensitiveKey(field.Name) || sensitiveKey(name) {
				out[name] = redactedMarker
				continue
			}
			out[name] = redactValue(rv.Field(i), depth+1, visiting)
		}
		return out
	default:
		// funcs, chans, complex numbers and other non-serializable values
		// must not pass through verbatim into audit records.
		return unsupportedMarker
	}
}
