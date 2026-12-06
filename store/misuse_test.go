package store_test

import (
	"context"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/store"
	"github.com/villefridus-ii-gitau/kenya-payments/store/nosql"
)

func TestNilAndZeroStoresNeverPanic(t *testing.T) {
	ctx := context.Background()
	var ns *nosql.Store
	if err := ns.SavePayment(ctx, &store.PaymentIntent{TenantID: "t", ID: "p1"}); err == nil {
		t.Error("nil nosql store SavePayment must error")
	}
	if err := ns.Close(); err == nil {
		t.Error("nil nosql store Close must error")
	}
	if got := ns.DriverInfo(); got != "nosql:nil" {
		t.Errorf("nil nosql DriverInfo = %q", got)
	}
	if _, err := ns.GetPayment(ctx, "t", "p1"); err == nil {
		t.Error("nil nosql GetPayment must error")
	}
	zero := &nosql.Store{}
	if err := zero.SavePayment(ctx, &store.PaymentIntent{TenantID: "t", ID: "p1"}); err == nil {
		t.Error("zero nosql store must error")
	}
	if got := zero.DriverInfo(); got != "nosql:nil" {
		t.Errorf("zero nosql DriverInfo = %q", got)
	}
	// Typed-nil collection store falls back to memory instead of panicking.
	var nilCol *fakeCol
	typedNil := nosql.New(nilCol)
	if err := typedNil.SavePayment(ctx, &store.PaymentIntent{TenantID: "t", ID: "p1"}); err != nil {
		t.Errorf("typed-nil collection should default to memory: %v", err)
	}
	if _, err := typedNil.GetPayment(ctx, "t", "p1"); err != nil {
		t.Errorf("typed-nil collection fallback should serve reads: %v", err)
	}
	// Nil context must not panic.
	st := nosql.NewMemoryStore()
	defer st.Close()
	if err := st.SavePayment(nil, &store.PaymentIntent{TenantID: "t", ID: "p1"}); err != nil {
		t.Errorf("nil ctx SavePayment = %v", err)
	}
	if _, err := st.GetPayment(nil, "t", "p1"); err != nil {
		t.Errorf("nil ctx GetPayment = %v", err)
	}
	// Use after close errors instead of silently succeeding.
	mem := nosql.NewMemoryStore()
	if err := mem.Close(); err != nil {
		t.Fatal(err)
	}
	if err := mem.SavePayment(ctx, &store.PaymentIntent{TenantID: "t", ID: "p2"}); err == nil {
		t.Error("save after close must error")
	}
	if err := mem.Close(); err != nil {
		t.Errorf("second Close must be idempotent: %v", err)
	}
	// Nil provider operation references.
	var op *store.ProviderOperation
	if op.References() != nil {
		t.Error("nil ProviderOperation.References must be nil, not panic")
	}
}

func TestSplitStoreDelegatesCapabilitiesAndDoesNotMutate(t *testing.T) {
	ctx := context.Background()
	auditOnly := &store.SplitStore{Audit: nosql.NewMemoryStore()}
	if err := auditOnly.SavePayment(ctx, &store.PaymentIntent{TenantID: "t", ID: "p1"}); err != nil {
		t.Fatal(err)
	}
	if auditOnly.Primary != nil {
		t.Fatal("primary() must not mutate the SplitStore (data race)")
	}
	withSQL := &store.SplitStore{Primary: nosql.NewMemoryStore()}
	// nosql memory does not implement OperationReserver; the delegation
	// must fail with an error, not a panic or a false capability claim.
	if _, ok := any(withSQL).(store.OperationReserver); !ok {
		t.Fatal("SplitStore must structurally implement OperationReserver")
	}
	if err := withSQL.ReservePayment(ctx, &store.PaymentIntent{TenantID: "t", ID: "p1"}); err == nil {
		t.Fatal("memory primary does not support reservations; must error")
	}
}

func TestStoreRejectsPaddedAndControlCharacterIDs(t *testing.T) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	defer st.Close()
	for _, tc := range []store.PaymentIntent{
		{TenantID: " gck", ID: "p1"},
		{TenantID: "gck", ID: " p1"},
		{TenantID: "gck\x00x", ID: "p1"},
		{TenantID: "gck", ID: "p\x01"},
		{TenantID: "gck", ID: string(make([]byte, 200))},
	} {
		p := tc
		if err := st.SavePayment(ctx, &p); err == nil {
			t.Errorf("payment %+q must be rejected", p.TenantID+"|"+p.ID[:min(8, len(p.ID))])
		}
	}
	// Empty-tenant point lookups must not leak another tenant's record.
	if err := st.SavePayment(ctx, &store.PaymentIntent{TenantID: "victim", ID: "p1", IdempotencyKey: "K1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetPaymentByIdempotencyKey(ctx, "", "K1"); err == nil {
		t.Fatal("empty-tenant idempotency lookup must not return another tenant's payment")
	}
	if _, err := st.GetPaymentByIdempotencyKey(ctx, "victim", "K1"); err != nil {
		t.Fatalf("own-tenant lookup failed: %v", err)
	}
}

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

type fakeCol struct{}

func (*fakeCol) Put(context.Context, string, string, []byte) error   { return nil }
func (*fakeCol) Get(context.Context, string, string) ([]byte, error) { return nil, store.ErrNotFound }
func (*fakeCol) List(context.Context, string) ([][]byte, error)      { return nil, nil }
func (*fakeCol) Close() error                                        { return nil }
func (*fakeCol) Name() string                                        { return "fake" }
