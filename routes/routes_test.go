package routes

import "testing"

func TestRoutesAndTypoSuggestion(t *testing.T) {
	all, err := ResolvePredefined("all")
	if err != nil || len(all) < 12 {
		t.Fatalf("ResolvePredefined: len=%d err=%v", len(all), err)
	}
	if _, err := ResolvePredefined("bad"); err == nil {
		t.Fatalf("expected error")
	}
	if sug := SuggestClosestPath("/v1/paymnts", []string{PathHealth, PathPayments, PathInvoices}); sug != PathPayments {
		t.Fatalf("expected suggestion %s, got %q", PathPayments, sug)
	}
	if sug := SuggestClosestPath("/totally-unrelated", []string{PathHealth, PathPayments}); sug != "" {
		t.Fatalf("unrelated path must not get a misleading suggestion, got %q", sug)
	}
	if routes, err := ResolvePredefined("mpse"); err != nil || len(routes) == 0 {
		t.Fatalf("provider typo should resolve to the mpesa category: %d routes, %v", len(routes), err)
	}
}
