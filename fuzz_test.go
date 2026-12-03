package kenyapayments_test

import (
	"testing"

	kp "github.com/villefridus-ii-gitau/kenya-payments"
)

func FuzzPublicHelpers(f *testing.F) {
	for _, seed := range []string{"", "0712345678", "not-a-phone", "mpesa", "mpsea", "nonsense", "{}", "🤯"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		phone, err := kp.NormalizePhone(raw)
		if err == nil && (len(phone) != 12 || phone[:3] != "254") {
			t.Fatalf("bad normalized phone %q from %q", phone, raw)
		}
		provider, err := kp.NormalizeProvider(raw)
		if err == nil {
			switch provider {
			case "mpesa", "airtel", "card", "bank":
			default:
				t.Fatalf("unexpected provider family %q", provider)
			}
		}
		_, _ = kp.NormalizeProviderLabel(raw)
		_, _ = kp.NormalizeRail(raw)
		_, _ = kp.NormalizeStatus(raw)
		_, _ = kp.ResolveRoutes(raw)
		_ = kp.NormalizePrefix(raw)
		_ = kp.Redact(raw)
		_ = kp.SignWebhook("secret", []byte(raw))
		_ = kp.VerifyWebhookSignature("secret", []byte(raw), raw)
		_, _ = kp.ParseSTKCallback([]byte(raw))
		_, _ = kp.ParseC2BCallback([]byte(raw))
		_, _ = kp.ParseResultCallback([]byte(raw))
		_, _ = kp.ParseAirtelCallback([]byte(raw))
	})
}
