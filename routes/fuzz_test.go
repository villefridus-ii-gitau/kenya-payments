package routes

import (
	"strings"
	"testing"
)

func FuzzRouteHelpers(f *testing.F) {
	for _, seed := range []string{"", "/", "api//", "//api/{x}", "/v1/paymnts", "mpse", "nonsense", "../etc"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		_ = NormalizePrefix(raw)
		_ = ValidatePrefix(raw)
		_, _ = ResolvePredefined(raw)
		s := SuggestClosestPath(raw, []string{PathHealth, PathPayments, PathInvoices, PathMpesaSTKQuery})
		if s != "" {
			if firstSegment(strings.ToLower(raw)) != firstSegment(strings.ToLower(s)) {
				t.Fatalf("suggestion %q crossed namespaces from %q", s, raw)
			}
		}
	})
}
