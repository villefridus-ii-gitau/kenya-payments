package normalize

import "testing"

func FuzzNormalizers(f *testing.F) {
	for _, seed := range []string{"", "mpesa", "M-Pesa", "mpsea", "airtel_money_ke", "nonsense", "🤯"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		family := ProviderFamily(raw)
		if family != "" && ProviderFamily(family) != family {
			t.Fatalf("provider family not canonical: %q -> %q -> %q", raw, family, ProviderFamily(family))
		}
		rail := CanonicalRail(raw)
		if rail != "" && CanonicalRail(rail) != rail {
			t.Fatalf("rail not canonical: %q -> %q -> %q", raw, rail, CanonicalRail(rail))
		}
		status := CanonicalStatus(raw)
		if status != "" && CanonicalStatus(status) != status {
			t.Fatalf("status not canonical: %q -> %q -> %q", raw, status, CanonicalStatus(status))
		}
		cat := Category(raw)
		if cat != "" && Category(cat) != cat {
			t.Fatalf("category not canonical: %q -> %q -> %q", raw, cat, Category(cat))
		}
		_ = SameProvider(raw, "mpesa")
		_ = Token(raw)
		_ = Closest(raw, []string{"mpesa", "airtel", "card", "bank"})
	})
}
