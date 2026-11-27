package normalize

import "testing"

func TestProviderAliasesAndTypos(t *testing.T) {
	cases := map[string]string{
		"mpesa": ProviderMpesa, "MPESA": ProviderMpesa, "M-Pesa": ProviderMpesa,
		"m-pesa stk": ProviderMpesa, "mpesa_daraja": ProviderMpesa,
		"mpesa_b2c": ProviderMpesa, "safaricom": ProviderMpesa,
		"mpsea": ProviderMpesa, "mepsa": ProviderMpesa,
		"airtel": ProviderAirtel, "Airtel Money": ProviderAirtel,
		"airtel_money_ke": ProviderAirtel, "airtl": ProviderAirtel,
		"card": ProviderCard, "CARD_GATEWAY": ProviderCard,
		"bank": ProviderBank, "bank_pesalink": ProviderBank, "PesaLink": ProviderBank,
	}
	for raw, want := range cases {
		if got := ProviderFamily(raw); got != want {
			t.Errorf("ProviderFamily(%q) = %q, want %q", raw, got, want)
		}
	}
	if ProviderFamily("stripe") != "" {
		t.Error("unexpected provider family for unknown label")
	}
	if !SameProvider("Mpesa", "mpesa_daraja") || !SameProvider("mpsea", "mpesa_b2c") {
		t.Error("provider aliases must compare equal")
	}
	if SameProvider("mpesa", "airtel") {
		t.Error("different providers must not compare equal")
	}
}

func TestRailStatusAndCategoryNormalization(t *testing.T) {
	rails := map[string]string{
		"mpesa_stk": "mpesa_stk", "MPESA_STK": "mpesa_stk", "mpesa-stk": "mpesa_stk",
		"mpesa": "mpesa_stk", "airtel": "airtel_money", "AIRTEL_MONEY": "airtel_money",
		"airtel_money_ke": "airtel_money", "card": "card", "bank": "bank_pesalink",
		"pesalink": "bank_pesalink", "mpesa_c2b": "mpesa_c2b",
	}
	for raw, want := range rails {
		if got := CanonicalRail(raw); got != want {
			t.Errorf("CanonicalRail(%q) = %q, want %q", raw, got, want)
		}
	}
	if CanonicalRail("nonsense") != "" {
		t.Error("unknown rail must not silently become a known rail")
	}

	statuses := map[string]string{
		"pending": "pending", "PENDING": "pending", "success": "succeeded",
		"Succeeded": "succeeded", "completed": "succeeded", "failed": "failed",
		"refunded": "refunded", "reversed": "reversed", "cancelled": "failed",
	}
	for raw, want := range statuses {
		if got := CanonicalStatus(raw); got != want {
			t.Errorf("CanonicalStatus(%q) = %q, want %q", raw, got, want)
		}
	}

	categories := map[string]string{
		"": "all", "MPESA": "mpesa", "M-Pesa": "mpesa", "mpse": "mpesa",
		"airtl": "airtel", "webhook": "webhooks", "payments": "payments",
	}
	for raw, want := range categories {
		if got := Category(raw); got != want {
			t.Errorf("Category(%q) = %q, want %q", raw, got, want)
		}
	}
	if Category("nonsense") != "" {
		t.Error("unknown category must not resolve to all")
	}
}

func TestClosestIsConservative(t *testing.T) {
	if got := Closest("mpsea", []string{"mpesa", "airtel"}); got != "mpesa" {
		t.Fatalf("Closest(mpsea) = %q", got)
	}
	if got := Closest("totally-different", []string{"mpesa", "airtel"}); got != "" {
		t.Fatalf("unrelated input must not suggest a match, got %q", got)
	}
}
