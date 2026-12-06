package store_test

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/villefridus-ii-gitau/kenya-payments/store"
	"github.com/villefridus-ii-gitau/kenya-payments/store/nosql"
)

func FuzzStoreRequests(f *testing.F) {
	for _, seed := range []string{"", "t", "pay_1", "  ", "🤯"} {
		f.Add(seed, seed, int64(100))
	}
	f.Fuzz(func(t *testing.T, tenant, id string, amount int64) {
		ctx := context.Background()
		st := nosql.NewMemoryStore()
		defer st.Close()

		p := &store.PaymentIntent{ID: id, TenantID: tenant, AmountCents: amount, Status: store.StatusSucceeded}
		err := st.SavePayment(ctx, p)
		invalidID := func(s string) bool {
			if s == "" || len(s) > 128 || strings.TrimSpace(s) != s || !utf8.ValidString(s) {
				return true
			}
			for _, r := range s {
				if r < 0x20 || r == 0x7f {
					return true
				}
			}
			return false
		}
		invalid := invalidID(tenant) || invalidID(id)
		if invalid != (err != nil) {
			t.Fatalf("SavePayment validation inconsistent: tenant=%q id=%q err=%v", tenant, id, err)
		}
		if err == nil {
			got, err := st.GetPayment(ctx, tenant, id)
			if err != nil || got == nil || got.ID != id {
				t.Fatalf("saved payment not retrievable: %+v err=%v", got, err)
			}
		}
		_, _ = st.ListPayments(ctx, store.Filter{TenantID: tenant, Status: store.PaymentStatus(strings.ToUpper(tenant))})
		_, _ = st.HasWebhookEvent(ctx, tenant, id)
		_ = st.SaveWebhookEvent(ctx, &store.WebhookRecord{ID: id, TenantID: tenant, Provider: tenant, EventKey: id})
		_, _ = st.HasWebhookEvent(ctx, tenant, id)
		_ = (&store.SplitStore{Primary: st}).DriverInfo()
	})
}
