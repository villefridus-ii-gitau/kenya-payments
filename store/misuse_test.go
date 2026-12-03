package store_test

import (
	"context"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/store"
	"github.com/villefridus-ii-gitau/kenya-payments/store/nosql"
)

func TestStoresRejectNilAndUnidentifiedRecords(t *testing.T) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	defer st.Close()

	if err := st.SavePayment(ctx, nil); err == nil {
		t.Error("SavePayment(nil) must return an error")
	}
	if err := st.SaveInvoice(ctx, nil); err == nil {
		t.Error("SaveInvoice(nil) must return an error")
	}
	if err := st.SavePayout(ctx, nil); err == nil {
		t.Error("SavePayout(nil) must return an error")
	}
	if err := st.SaveJournal(ctx, nil); err == nil {
		t.Error("SaveJournal(nil) must return an error")
	}
	if err := st.SaveWebhookEvent(ctx, nil); err == nil {
		t.Error("SaveWebhookEvent(nil) must return an error")
	}
	if err := st.SaveReconciliation(ctx, nil); err == nil {
		t.Error("SaveReconciliation(nil) must return an error")
	}
	if err := st.AppendAudit(ctx, nil); err == nil {
		t.Error("AppendAudit(nil) must return an error")
	}
	if err := st.SavePayment(ctx, &store.PaymentIntent{TenantID: "t"}); err == nil {
		t.Error("empty payment id must be rejected")
	}
	if err := st.SavePayment(ctx, &store.PaymentIntent{ID: "\xf0", TenantID: "t"}); err == nil {
		t.Error("invalid UTF-8 id must be rejected")
	}
}

type nilOnMissingCollection struct {
	docs map[string][]byte
}

func (c *nilOnMissingCollection) Put(_ context.Context, collection, id string, doc []byte) error {
	if c.docs == nil {
		c.docs = map[string][]byte{}
	}
	c.docs[collection+"::"+id] = append([]byte(nil), doc...)
	return nil
}

func (c *nilOnMissingCollection) Get(_ context.Context, collection, id string) ([]byte, error) {
	return c.docs[collection+"::"+id], nil // (nil, nil) for a missing key
}

func (c *nilOnMissingCollection) List(context.Context, string) ([][]byte, error) { return nil, nil }
func (c *nilOnMissingCollection) Name() string                                   { return "nil-on-missing" }
func (c *nilOnMissingCollection) Close() error                                   { return nil }

func TestWebhookDedupeHandlesMissingNilDocument(t *testing.T) {
	ctx := context.Background()
	st := nosql.New(&nilOnMissingCollection{})
	dup, err := st.HasWebhookEvent(ctx, "mpesa_stk", "checkout::receipt")
	if err != nil || dup {
		t.Fatalf("missing event treated as duplicate: dup=%v err=%v", dup, err)
	}
	st.SaveWebhookEvent(ctx, &store.WebhookRecord{ID: "wh1", TenantID: "t", Provider: "mpesa_stk", EventKey: "checkout::receipt"})
	dup, err = st.HasWebhookEvent(ctx, "mpesa_stk", "checkout::receipt")
	if err != nil || !dup {
		t.Fatalf("stored event not detected: dup=%v err=%v", dup, err)
	}
}

func TestStoreConstructorsWithNilDependencies(t *testing.T) {
	if got := (&store.SplitStore{}).DriverInfo(); got == "" {
		t.Fatal("unconfigured SplitStore must report a safe driver string")
	}
	st := nosql.New(nil)
	if st == nil || st.DriverInfo() == "" {
		t.Fatal("nosql.New(nil) must fall back to the memory adapter")
	}
	_ = st.Close()
}

func TestSplitStoreWithoutPrimaryDoesNotPanic(t *testing.T) {
	ctx := context.Background()
	split := &store.SplitStore{}
	if err := split.SavePayment(ctx, &store.PaymentIntent{ID: "p1", TenantID: "t"}); err == nil {
		t.Error("unconfigured SplitStore must return an error")
	}
	if err := split.Close(); err == nil {
		t.Error("unconfigured SplitStore Close must return an error")
	}

	// A single configured store is enough: fall back instead of panicking.
	backup := nosql.NewMemoryStore()
	defer backup.Close()
	split = &store.SplitStore{Audit: backup}
	if err := split.SavePayment(ctx, &store.PaymentIntent{ID: "p1", TenantID: "t"}); err != nil {
		t.Fatalf("fallback to audit store failed: %v", err)
	}
}
