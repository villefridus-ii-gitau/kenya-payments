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
}
