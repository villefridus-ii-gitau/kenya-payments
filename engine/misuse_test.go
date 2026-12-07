package engine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/audit"
	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/money"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
	"github.com/villefridus-ii-gitau/kenya-payments/store/nosql"
	sqlstore "github.com/villefridus-ii-gitau/kenya-payments/store/sql"
	_ "github.com/villefridus-ii-gitau/kenya-payments/store/sql/drivers"
)

func TestEngineRejectsMisusedRequests(t *testing.T) {
	ctx := context.Background()
	e := New(nil, nil, nil, nil, nil, nil)
	base := STKPushRequest{
		TenantID: "tenant", OrderReference: "ORD-1", Phone: "0712345678", AmountCents: 100000,
	}
	cases := []struct {
		name string
		mut  func(*STKPushRequest)
	}{
		{"blank tenant", func(r *STKPushRequest) { r.TenantID = "  " }},
		{"blank order", func(r *STKPushRequest) { r.OrderReference = " " }},
		{"bad phone", func(r *STKPushRequest) { r.Phone = "not-a-phone" }},
		{"negative fee", func(r *STKPushRequest) { r.PlatformFeeBps = -5 }},
		{"fee over 100%", func(r *STKPushRequest) { r.PlatformFeeBps = 50000 }},
		{"unknown rail", func(r *STKPushRequest) { r.Rail = store.PaymentRail("nonsense") }},
		{"unsupported bank rail", func(r *STKPushRequest) { r.Rail = store.RailBank }},
	}
	for _, tc := range cases {
		req := base
		tc.mut(&req)
		if _, err := e.InitiateSTKPush(ctx, req); err == nil {
			t.Errorf("%s: expected an error", tc.name)
		}
	}

	// Aliases and case variants of known rails must work, not silently route
	// to M-Pesa.
	for _, rail := range []store.PaymentRail{"", "mpesa_stk", "MPESA_STK", "mpesa-stk", "Mpesa"} {
		req := base
		req.OrderReference = "ORD-" + string(rail)
		req.Rail = rail
		pi, err := e.InitiateSTKPush(ctx, req)
		if err != nil || pi.Rail != store.RailMpesaSTK {
			t.Errorf("rail %q: %+v err=%v", rail, pi, err)
		}
	}
	if _, err := e.CreateInvoice(ctx, CreateInvoiceRequest{
		TenantID: "tenant", CustomerID: "C1",
		Lines: []store.InvoiceLine{{Description: "bad", Quantity: 1, UnitPriceCents: -100}},
	}); err == nil {
		t.Error("negative invoice lines must be rejected")
	}
	if _, err := e.CreateInvoice(ctx, CreateInvoiceRequest{
		TenantID: "tenant", CustomerID: "C1",
		Lines: []store.InvoiceLine{{Description: "bad", Quantity: -5, UnitPriceCents: 10000}},
	}); err == nil {
		t.Error("negative invoice quantity must be rejected")
	}
	if _, err := e.CreateInvoice(ctx, CreateInvoiceRequest{
		TenantID: "tenant", CustomerID: "C1", DueInDays: -1,
		Lines: []store.InvoiceLine{{Description: "care", Quantity: 1, UnitPriceCents: 10000}},
	}); err == nil {
		t.Error("negative due_in_days must be rejected")
	}
	if err := e.store.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLateCallbackCannotResettleRefundedPayment(t *testing.T) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	e := New(st, nil, nil, nil, nil, nil)
	pi, err := e.InitiateSTKPush(ctx, STKPushRequest{
		TenantID: "t", OrderReference: "ORD-LATE", Phone: "0712345678", AmountCents: 100000,
	})
	if err != nil {
		t.Fatal(err)
	}
	callback := func(receipt string) []byte {
		raw, _ := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
			"CheckoutRequestID": pi.CheckoutRequestID, "ResultCode": 0,
			"CallbackMetadata": map[string]any{"Item": []map[string]any{
				{"Name": "Amount", "Value": 1000},
				{"Name": "MpesaReceiptNumber", "Value": receipt},
			}},
		}}})
		return raw
	}
	if _, _, err := e.HandleMpesaSTKCallback(ctx, callback("RCPT-1")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.RefundPayment(ctx, "t", pi.ID, "customer request"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.HandleMpesaSTKCallback(ctx, callback("RCPT-2")); err == nil {
		t.Fatal("late callback must not settle an already refunded payment")
	}
	got, err := e.store.GetPayment(ctx, "t", pi.ID)
	if err != nil || got.Status != store.StatusRefunded {
		t.Fatalf("payment state changed after refund: %+v err=%v", got, err)
	}
	journals, err := e.store.ListJournals(ctx, store.Filter{TenantID: "t"})
	if err != nil || len(journals) != 2 {
		t.Fatalf("expected 2 journals (settlement + refund), got %d err=%v", len(journals), err)
	}
}

func TestFractionalAmountsCannotDriftBetweenProviderAndLedger(t *testing.T) {
	ctx := context.Background()
	e := New(nil, nil, nil, nil, nil, nil)

	if _, err := e.InitiateSTKPush(ctx, STKPushRequest{
		TenantID: "t", OrderReference: "ORD-F", Phone: "0712345678", AmountCents: 150050,
	}); !errors.Is(err, money.ErrNonWholeShilling) {
		t.Fatalf("fractional STK amount must be rejected, got %v", err)
	}
	if _, err := e.InitiateB2CPayout(ctx, PayoutRequest{
		TenantID: "t", RecipientID: "CG-1", Phone: "0712345678", AmountCents: 150050,
	}); !errors.Is(err, money.ErrNonWholeShilling) {
		t.Fatalf("fractional B2C amount must be rejected, got %v", err)
	}
	if _, err := e.SimulateC2B(ctx, gateway.C2BSimulateRequest{
		TenantID: "t", MSISDN: "0712345678", AmountCents: 150050,
	}); !errors.Is(err, money.ErrNonWholeShilling) {
		t.Fatalf("fractional C2B simulation must be rejected, got %v", err)
	}
	if _, err := e.InitiateB2B(ctx, gateway.B2BRequest{
		TenantID: "t", RecipientShortCode: "600000", AmountCents: 150050,
	}); !errors.Is(err, money.ErrNonWholeShilling) {
		t.Fatalf("fractional B2B amount must be rejected, got %v", err)
	}
	if _, err := e.InitiateAirtelPayout(ctx, gateway.AirtelPayoutRequest{
		TenantID: "t", RecipientID: "CG-1", MSISDN: "0712345678", AmountCents: 150050,
	}); !errors.Is(err, money.ErrNonWholeShilling) {
		t.Fatalf("fractional Airtel amount must be rejected, got %v", err)
	}
}

func TestCallbackAmountMismatchDoesNotSettle(t *testing.T) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	e := New(st, nil, nil, nil, nil, nil)
	pi, err := e.InitiateSTKPush(ctx, STKPushRequest{
		TenantID: "t", OrderReference: "ORD-AMT", Phone: "0712345678", AmountCents: 150000,
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
		"CheckoutRequestID": pi.CheckoutRequestID, "ResultCode": 0,
		"CallbackMetadata": map[string]any{"Item": []map[string]any{
			{"Name": "Amount", "Value": 1500.50},
			{"Name": "MpesaReceiptNumber", "Value": "RCPT-AMT"},
		}},
	}}})
	if _, _, err := e.HandleMpesaSTKCallback(ctx, raw); !errors.Is(err, money.ErrAmountMismatch) {
		t.Fatalf("mismatched callback must be rejected, got %v", err)
	}
	got, err := st.GetPayment(ctx, "t", pi.ID)
	if err != nil || got.Status != store.StatusFailed {
		t.Fatalf("payment should be failed after mismatch: %+v err=%v", got, err)
	}
	journals, err := st.ListJournals(ctx, store.Filter{TenantID: "t"})
	if err != nil || len(journals) != 0 {
		t.Fatalf("mismatched callback must not post a journal: %d err=%v", len(journals), err)
	}
}

type failingWritesStore struct {
	store.Store
	failInvoice bool
	failAudit   bool
}

func (s *failingWritesStore) SaveInvoice(ctx context.Context, inv *store.Invoice) error {
	if s.failInvoice {
		return errors.New("invoice write failed")
	}
	return s.Store.SaveInvoice(ctx, inv)
}

func (s *failingWritesStore) AppendAudit(ctx context.Context, entry *store.AuditEntry) error {
	if s.failAudit {
		return errors.New("audit write failed")
	}
	return s.Store.AppendAudit(ctx, entry)
}

func TestAccessorsFailClosedWithoutServices(t *testing.T) {
	e := &Engine{}
	if _, err := e.GetLedgerTrialBalance(context.Background(), "t"); err == nil {
		t.Error("nil ledger must return an error")
	}
	if _, err := e.GetAuditVerifier(context.Background(), "t"); err == nil {
		t.Error("nil audit logger must return an error")
	}
}

func TestNilAndZeroEngineNeverPanic(t *testing.T) {
	ctx := context.Background()
	var e *Engine
	validSTK := STKPushRequest{TenantID: "t", OrderReference: "o", Phone: "0712345678", AmountCents: 100000}
	if _, err := e.InitiateSTKPush(ctx, validSTK); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("nil engine STKPush = %v, want ErrNotConfigured", err)
	}
	if _, err := e.CreateInvoice(ctx, CreateInvoiceRequest{}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("nil engine CreateInvoice = %v", err)
	}
	if _, _, err := e.HandleMpesaSTKCallback(ctx, []byte(`{}`)); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("nil engine callback = %v", err)
	}
	if _, err := e.QuerySTKPush(ctx, "t", "ws_1"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("nil engine QuerySTKPush = %v", err)
	}
	if _, err := e.B2CHakikisha(ctx, gateway.B2CHakikishaRequest{TenantID: "t"}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("nil engine Hakikisha = %v", err)
	}
	zero := &Engine{}
	if _, err := zero.InitiateSTKPush(ctx, validSTK); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("zero engine STKPush = %v, want ErrNotConfigured", err)
	}
	if _, err := zero.InitiateCardCheckout(ctx, CardInitRequest{TenantID: "t", Email: "a@b.co", AmountCents: 1000}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("zero engine card checkout = %v", err)
	}
	// Typed-nil pending error values must not panic.
	var pending *OperationPendingError
	if pending.Error() == "" || pending.Unwrap() != nil {
		t.Fatal("nil OperationPendingError must be safe")
	}
	if !errors.Is(pending, ErrOperationPending) {
		t.Fatal("nil OperationPendingError must.Is ErrOperationPending")
	}
	// Nil context on a properly built engine must not panic (normalized).
	built := New(nil, nil, nil, nil, nil, nil)
	if _, err := built.InitiateSTKPush(nil, validSTK); err != nil {
		t.Fatalf("nil-ctx STKPush on built engine should succeed via mock: %v", err)
	}
}

func TestSuccessCallbacksRequireAmountReceiptAndPhone(t *testing.T) {
	ctx := context.Background()
	mk := func(t *testing.T) (*Engine, *store.PaymentIntent) {
		t.Helper()
		e := New(nosql.NewMemoryStore(), nil, nil, nil, nil, nil)
		pi, err := e.InitiateSTKPush(ctx, STKPushRequest{
			TenantID: "t", OrderReference: "ORD-CB", Phone: "0712345678", AmountCents: 100000,
		})
		if err != nil {
			t.Fatal(err)
		}
		return e, pi
	}
	stk := func(checkout string, items []map[string]any) []byte {
		raw, _ := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
			"CheckoutRequestID": checkout, "ResultCode": 0,
			"CallbackMetadata": map[string]any{"Item": items},
		}}})
		return raw
	}
	base := []map[string]any{{"Name": "Amount", "Value": 1000}, {"Name": "MpesaReceiptNumber", "Value": "R1"}}

	// Missing Amount: must fail the payment, not settle it.
	e, pi := mk(t)
	noAmount := []map[string]any{{"Name": "MpesaReceiptNumber", "Value": "R1"}}
	if _, _, err := e.HandleMpesaSTKCallback(ctx, stk(pi.CheckoutRequestID, noAmount)); !errors.Is(err, money.ErrAmountMismatch) {
		t.Fatalf("missing-amount success err = %v", err)
	}
	got, _ := e.store.GetPayment(ctx, "t", pi.ID)
	if got.Status != store.StatusFailed {
		t.Fatalf("missing-amount callback must fail the payment, got %s", got.Status)
	}

	// Missing receipt.
	e, pi = mk(t)
	noReceipt := []map[string]any{{"Name": "Amount", "Value": 1000}}
	if _, _, err := e.HandleMpesaSTKCallback(ctx, stk(pi.CheckoutRequestID, noReceipt)); !errors.Is(err, money.ErrAmountMismatch) {
		t.Fatalf("missing-receipt success err = %v", err)
	}

	// Wrong payer phone.
	e, pi = mk(t)
	wrongPhone := append(append([]map[string]any{}, base...), map[string]any{"Name": "PhoneNumber", "Value": 254700000000})
	if _, _, err := e.HandleMpesaSTKCallback(ctx, stk(pi.CheckoutRequestID, wrongPhone)); !errors.Is(err, money.ErrAmountMismatch) {
		t.Fatalf("wrong-phone success err = %v", err)
	}

	// Correct phone settles.
	e, pi = mk(t)
	withPhone := append(append([]map[string]any{}, base...), map[string]any{"Name": "PhoneNumber", "Value": 254712345678})
	settled, _, err := e.HandleMpesaSTKCallback(ctx, stk(pi.CheckoutRequestID, withPhone))
	if err != nil || settled.Status != store.StatusSucceeded {
		t.Fatalf("correct phone should settle: %+v err=%v", settled, err)
	}
}

func TestAirtelCallbackRequiresAmountAndRecognizedStatus(t *testing.T) {
	ctx := context.Background()
	mk := func(t *testing.T) (*Engine, *store.PaymentIntent) {
		t.Helper()
		e := New(nosql.NewMemoryStore(), nil, nil, nil, nil, nil)
		pi, err := e.InitiateSTKPush(ctx, STKPushRequest{
			TenantID: "t", OrderReference: "ORD-AIR", Phone: "0712345678", AmountCents: 150000, Rail: store.RailAirtelMoney,
		})
		if err != nil {
			t.Fatal(err)
		}
		return e, pi
	}
	cbFor := func(pi *store.PaymentIntent, id string, extra map[string]any) []byte {
		tx := map[string]any{"id": id, "currency": "KES", "X-Reference-Id": pi.CheckoutRequestID}
		for k, v := range extra {
			tx[k] = v
		}
		raw, _ := json.Marshal(map[string]any{"transaction": tx})
		return raw
	}

	// Success with no amount field must not settle.
	e, pi := mk(t)
	if _, _, err := e.HandleAirtelCallback(ctx, "t", cbFor(pi, "AT-NOAMT", map[string]any{"status": "SUCCESSFUL"})); !errors.Is(err, money.ErrAmountMismatch) {
		t.Fatalf("amount-less Airtel success err = %v", err)
	}

	// Unknown status must error and leave the payment pending.
	e, pi = mk(t)
	if _, _, err := e.HandleAirtelCallback(ctx, "t", cbFor(pi, "AT-UNK", map[string]any{"status": "SUCCESFUL", "amount": "1500.00"})); err == nil {
		t.Fatal("unknown Airtel status must error")
	}
	got, _ := e.store.GetPayment(ctx, "t", pi.ID)
	if got.Status == store.StatusFailed || got.Status == store.StatusSucceeded {
		t.Fatalf("unknown status changed payment state to %s", got.Status)
	}

	// Recognized success with matching amount settles.
	e, pi = mk(t)
	settled, _, err := e.HandleAirtelCallback(ctx, "t", cbFor(pi, "AT-OK", map[string]any{"status": "SUCCESSFUL", "amount": "1500.00"}))
	if err != nil || settled.Status != store.StatusSucceeded {
		t.Fatalf("valid Airtel callback: %+v err=%v", settled, err)
	}
}

func TestCardCheckoutValidatesBeforeReservation(t *testing.T) {
	ctx := context.Background()
	e := New(nosql.NewMemoryStore(), nil, nil, nil, nil, nil)
	base := CardInitRequest{
		TenantID: "t", OrderReference: "ORD-1", Email: "buyer@example.com", AmountCents: 100000, IdempotencyKey: "card-key-1",
	}
	bads := []CardInitRequest{
		{Email: "@", TenantID: "t", AmountCents: 100000},
		{Email: "a@b", TenantID: "t", AmountCents: 100000},
		{Email: "a b@c.com", TenantID: "t", AmountCents: 100000},
		{Email: "a@@b.com", TenantID: "t", AmountCents: 100000},
		{Email: "buyer@example.com", TenantID: "t", AmountCents: 25000100},
		{Email: "buyer@example.com", TenantID: "t", AmountCents: 100000, Currency: "KESX"},
		{Email: "buyer@example.com", TenantID: "t", AmountCents: 100000, CallbackURL: "http://evil.example.com/cb"},
		{Email: "buyer@example.com", TenantID: "t", AmountCents: 100000, CallbackURL: "javascript:alert(1)"},
	}
	for i, bad := range bads {
		bad.OrderReference = base.OrderReference
		bad.IdempotencyKey = "card-key-bad"
		if _, err := e.InitiateCardCheckout(ctx, bad); err == nil {
			t.Fatalf("bad card request %d (%+v) must be rejected", i, bad)
		}
	}
	list, err := e.store.ListPayments(ctx, store.Filter{TenantID: "t"})
	if err != nil || len(list) != 0 {
		t.Fatalf("rejected card requests must not create payments: %d err=%v", len(list), err)
	}
	if _, err := e.InitiateCardCheckout(ctx, base); err != nil {
		t.Fatalf("valid card request rejected: %v", err)
	}
}

// The single-transaction ceiling is KES-denominated: a large UGX card
// checkout (regional wholesale) must not be rejected by comparing UGX
// cents against the KES cap, while the same amount in KES still is.
func TestCardCheckoutCapIsKESOnly(t *testing.T) {
	ctx := context.Background()
	e := New(nosql.NewMemoryStore(), nil, nil, nil, nil, nil)

	ugx := CardInitRequest{
		TenantID: "t", OrderReference: "ORD-UGX", Email: "buyer@example.com",
		AmountCents: 364000000, Currency: "UGX", IdempotencyKey: "card-key-ugx",
	}
	if _, err := e.InitiateCardCheckout(ctx, ugx); err != nil {
		t.Fatalf("large UGX card checkout rejected: %v", err)
	}

	kes := ugx
	kes.Currency = "KES"
	kes.OrderReference = "ORD-KES"
	kes.IdempotencyKey = "card-key-kes"
	if _, err := e.InitiateCardCheckout(ctx, kes); err == nil {
		t.Fatal("large KES card checkout must still be rejected by the ceiling")
	}
}

func TestB2BAndAirtelRefundValidateBeforeReserving(t *testing.T) {
	ctx := context.Background()
	e := New(nosql.NewMemoryStore(), nil, nil, nil, nil, nil)
	_, err := e.InitiateB2B(ctx, gateway.B2BRequest{
		TenantID: "t", RecipientShortCode: "600000", AmountCents: 100000, CommandID: "BusinessPaymen",
	})
	if err == nil || !strings.Contains(err.Error(), "invalid B2B command_id") {
		t.Fatalf("typo B2B command err = %v", err)
	}
	if errors.Is(err, ErrOperationPending) {
		t.Fatal("locally detectable B2B error must not be pending")
	}
	_, err = e.RefundAirtel(ctx, gateway.AirtelRefundRequest{
		TenantID: "t", OriginalTransactionID: "AT1", MSISDN: "123", AmountCents: 1000,
	})
	if !errors.Is(err, money.ErrInvalidKenyanPhone) {
		t.Fatalf("invalid Airtel refund MSISDN err = %v, want phone validation before reserve", err)
	}
}

func TestRefundRequiresReason(t *testing.T) {
	ctx := context.Background()
	e := New(nosql.NewMemoryStore(), nil, nil, nil, nil, nil)
	pi, err := e.InitiateSTKPush(ctx, STKPushRequest{TenantID: "t", OrderReference: "ORD-R", Phone: "0712345678", AmountCents: 100000})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
		"CheckoutRequestID": pi.CheckoutRequestID, "ResultCode": 0,
		"CallbackMetadata": map[string]any{"Item": []map[string]any{
			{"Name": "Amount", "Value": 1000}, {"Name": "MpesaReceiptNumber", "Value": "R-RF"},
		}},
	}}})
	if _, _, err := e.HandleMpesaSTKCallback(ctx, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := e.RefundPayment(ctx, "t", pi.ID, "  "); err == nil {
		t.Fatal("refund without a reason must be rejected")
	}
	got, _ := e.store.GetPayment(ctx, "t", pi.ID)
	if got.Status != store.StatusSucceeded {
		t.Fatalf("rejected refund changed state to %s", got.Status)
	}
}

type blankSTKProvider struct{}

func (blankSTKProvider) Name() string { return "blank" }
func (blankSTKProvider) InitiateSTKPush(context.Context, gateway.STKRequest) (*gateway.STKResponse, error) {
	return &gateway.STKResponse{Provider: "blank", CheckoutRequestID: " "}, nil
}

func TestBlankProviderIDTerminalizesReservation(t *testing.T) {
	ctx := context.Background()
	st, err := sqlstore.Open(sqlstore.DialectSQLite, ":memory:", sqlstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	e := New(st, nil, nil, blankSTKProvider{}, nil, nil)
	req := STKPushRequest{
		TenantID: "t", OrderReference: "ORD-BLANK", Phone: "0712345678", AmountCents: 100000, IdempotencyKey: "blank-key",
	}
	if _, err := e.InitiateSTKPush(ctx, req); err == nil {
		t.Fatal("blank checkout ID must error")
	}
	got, err := st.GetPaymentByIdempotencyKey(ctx, "t", "blank-key")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.StatusFailed {
		t.Fatalf("blank provider response must terminally fail the reservation, got %s", got.Status)
	}
}

type settledOtherSTKQuery struct{}

func (settledOtherSTKQuery) Name() string { return "stub" }
func (settledOtherSTKQuery) QuerySTKPush(_ context.Context, _ string) (*gateway.STKQueryResponse, error) {
	return &gateway.STKQueryResponse{CheckoutRequestID: "ws_SOMEONE_ELSE", ResultCode: 0, Settled: true}, nil
}

func TestQuerySTKPushRejectsMismatchedEcho(t *testing.T) {
	ctx := context.Background()
	e := NewWithCapabilities(nosql.NewMemoryStore(), nil, nil, nil, nil, nil, Capabilities{STKQuery: settledOtherSTKQuery{}})
	pi, err := e.InitiateSTKPush(ctx, STKPushRequest{TenantID: "t", OrderReference: "ORD-Q", Phone: "0712345678", AmountCents: 100000})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.QuerySTKPush(ctx, "t", pi.CheckoutRequestID); err == nil {
		t.Fatal("query response for a different checkout must not settle ours")
	}
	got, _ := e.store.GetPayment(ctx, "t", pi.ID)
	if got.Status == store.StatusSucceeded {
		t.Fatal("mismatched query echo settled the payment")
	}
}

func TestContradictoryTerminalResultIsConflictNotReplay(t *testing.T) {
	ctx := context.Background()
	e := New(nosql.NewMemoryStore(), nil, nil, nil, nil, nil)
	res, err := e.InitiateB2B(ctx, gateway.B2BRequest{
		TenantID: "t", RecipientShortCode: "600000", AmountCents: 100000,
		OriginatorConversationID: "b2b-conflict-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != string(store.StatusSucceeded) {
		t.Fatalf("mock B2B should confirm succeeded, got %s", res.Status)
	}
	failResult := []byte(`{"Result":{"OriginatorConversationID":"b2b-conflict-1","ConversationID":"AG_B2B_000001","TransactionID":"T-CONFLICT","ResultCode":1,"ResultDesc":"failed","ResultParameters":{"ResultParameter":[]}}}`)
	if _, _, err := e.HandleB2BResult(ctx, "t", failResult); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("contradictory terminal result err = %v, want ErrIdempotencyConflict", err)
	}
	okResult := []byte(`{"Result":{"OriginatorConversationID":"b2b-conflict-1","ConversationID":"AG_B2B_000001","TransactionID":"T-CONFLICT","ResultCode":0,"ResultDesc":"ok","ResultParameters":{"ResultParameter":[{"Key":"TransactionAmount","Value":"1000.00"}]}}}`)
	if _, replay, err := e.HandleB2BResult(ctx, "t", okResult); err != nil || !replay {
		t.Fatalf("matching terminal redelivery = replay=%v err=%v, want replay", replay, err)
	}
}

func TestTypedNilDependenciesFallBackToMocks(t *testing.T) {
	ctx := context.Background()
	e := New((*nosql.Store)(nil), nil, nil, (*gateway.MockGateway)(nil), nil, nil)
	pi, err := e.InitiateSTKPush(ctx, STKPushRequest{
		TenantID: "t", OrderReference: "ORD-TYPED-NIL", Phone: "0712345678", AmountCents: 100000,
	})
	if err != nil || pi == nil {
		t.Fatalf("typed-nil dependencies must default safely: %+v err=%v", pi, err)
	}
}

func TestPartialReversalBooksOnlyRequestedAmount(t *testing.T) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	e := New(st, nil, nil, nil, nil, nil)
	pi, err := e.InitiateSTKPush(ctx, STKPushRequest{
		TenantID: "t", OrderReference: "ORD-PARTIAL", Phone: "0712345678", AmountCents: 100000, PlatformFeeBps: 500,
	})
	if err != nil {
		t.Fatal(err)
	}
	cb, _ := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
		"CheckoutRequestID": pi.CheckoutRequestID, "ResultCode": 0,
		"CallbackMetadata": map[string]any{"Item": []map[string]any{
			{"Name": "Amount", "Value": 1000}, {"Name": "MpesaReceiptNumber", "Value": "R-PARTIAL"},
		}},
	}}})
	if _, _, err := e.HandleMpesaSTKCallback(ctx, cb); err != nil {
		t.Fatal(err)
	}
	partial, err := e.ReversePayment(ctx, gateway.ReversalRequest{
		TenantID: "t", TransactionID: "R-PARTIAL", ReversalType: gateway.ReversalPartial, AmountCents: 50000,
	})
	if err != nil || partial.ReversedCents != 50000 || partial.Status != store.StatusSucceeded {
		t.Fatalf("partial reversal = %+v err=%v", partial, err)
	}
	journals, err := st.ListJournals(ctx, store.Filter{TenantID: "t"})
	if err != nil || len(journals) != 2 {
		t.Fatalf("expected settlement + partial reversal journals, got %d err=%v", len(journals), err)
	}
	if journals[1].TotalDebits != 50000 {
		t.Fatalf("partial reversal journal = %d cents, want 50000", journals[1].TotalDebits)
	}
	if _, err := e.ReversePayment(ctx, gateway.ReversalRequest{
		TenantID: "t", TransactionID: "R-PARTIAL", AmountCents: 50001,
	}); !errors.Is(err, money.ErrInvalidAmount) {
		t.Fatalf("over-reversal must be rejected, got %v", err)
	}
	full, err := e.ReversePayment(ctx, gateway.ReversalRequest{
		TenantID: "t", TransactionID: "R-PARTIAL", ReversalType: gateway.ReversalFull, AmountCents: 0,
	})
	if err != nil || full.Status != store.StatusReversed || full.ReversedCents != 100000 {
		t.Fatalf("final reversal = %+v err=%v", full, err)
	}
}

func TestNonFiniteCallbackAmountIsRejected(t *testing.T) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	e := New(st, nil, nil, nil, nil, nil)
	pi, err := e.InitiateSTKPush(ctx, STKPushRequest{
		TenantID: "t", OrderReference: "ORD-NAN", Phone: "0712345678", AmountCents: 100000,
	})
	if err != nil {
		t.Fatal(err)
	}
	cb, _ := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
		"CheckoutRequestID": pi.CheckoutRequestID, "ResultCode": 0,
		"CallbackMetadata": map[string]any{"Item": []map[string]any{
			{"Name": "Amount", "Value": "NaN"}, {"Name": "MpesaReceiptNumber", "Value": "R-NAN"},
		}},
	}}})
	if _, _, err := e.HandleMpesaSTKCallback(ctx, cb); !errors.Is(err, money.ErrAmountMismatch) {
		t.Fatalf("NaN callback amount must be rejected, got %v", err)
	}
}

type toggleFailStore struct {
	store.Store
	fail atomic.Bool
}

func (s *toggleFailStore) SaveJournal(ctx context.Context, j *store.JournalEntry) error {
	if s.fail.Load() {
		return errors.New("transient journal failure")
	}
	return s.Store.SaveJournal(ctx, j)
}

func TestFailedWebhookIsNotPoisonedAsReplay(t *testing.T) {
	ctx := context.Background()
	base := nosql.NewMemoryStore()
	wrapped := &toggleFailStore{Store: base}
	wrapped.fail.Store(true)
	e := New(wrapped, nil, nil, nil, nil, nil)
	cb, _ := json.Marshal(map[string]any{
		"TransactionType": "CustomerPayBillOnline", "TransID": "C2B-TOGGLE",
		"TransAmount": "1000.00", "BillRefNumber": "ORD-TOGGLE",
	})
	if _, _, err := e.HandleC2BCallback(ctx, "t", cb); err == nil {
		t.Fatal("expected transient journal failure")
	}
	wrapped.fail.Store(false)
	pi, replayed, err := e.HandleC2BCallback(ctx, "t", cb)
	if err != nil || replayed || pi == nil || pi.Status != store.StatusSucceeded {
		t.Fatalf("retry must settle, not replay: %+v replayed=%v err=%v", pi, replayed, err)
	}
	journals, err := base.ListJournals(ctx, store.Filter{TenantID: "t"})
	if err != nil || len(journals) != 1 {
		t.Fatalf("expected exactly one journal after retry, got %d err=%v", len(journals), err)
	}
}

func TestOverpaymentIsRejectedBeforeSettlement(t *testing.T) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	e := New(st, nil, nil, nil, nil, nil)
	inv, err := e.CreateInvoice(ctx, CreateInvoiceRequest{
		TenantID: "t", CustomerID: "C1",
		Lines: []store.InvoiceLine{{Description: "care", Quantity: 1, AmountCents: 100000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	pi, err := e.InitiateSTKPush(ctx, STKPushRequest{
		TenantID: "t", OrderReference: "ORD-OVERPAY", InvoiceID: inv.ID, Phone: "0712345678", AmountCents: 200000,
	})
	if err != nil {
		t.Fatal(err)
	}
	cb, _ := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
		"CheckoutRequestID": pi.CheckoutRequestID, "ResultCode": 0,
		"CallbackMetadata": map[string]any{"Item": []map[string]any{{"Name": "Amount", "Value": 2000}, {"Name": "MpesaReceiptNumber", "Value": "R-OVER"}}},
	}}})
	if _, _, err := e.HandleMpesaSTKCallback(ctx, cb); !errors.Is(err, money.ErrAmountMismatch) {
		t.Fatalf("overpayment must be rejected before settlement, got %v", err)
	}
	stored, _ := st.GetPayment(ctx, "t", pi.ID)
	if stored.Status != store.StatusPending {
		t.Fatalf("overpaid payment must stay pending, got %s", stored.Status)
	}
	journals, _ := st.ListJournals(ctx, store.Filter{TenantID: "t"})
	if len(journals) != 0 {
		t.Fatalf("overpaid payment must not post a journal, got %d", len(journals))
	}
}

func TestPersistenceFailuresArePropagated(t *testing.T) {
	ctx := context.Background()
	base := nosql.NewMemoryStore()

	auditFailing := &failingWritesStore{Store: base, failAudit: true}
	e := New(auditFailing, nil, audit.NewLogger(auditFailing), nil, nil, nil)
	if _, err := e.InitiateSTKPush(ctx, STKPushRequest{
		TenantID: "t", OrderReference: "ORD-AUDIT", Phone: "0712345678", AmountCents: 100000,
	}); err == nil {
		t.Fatal("failed audit append must be reported")
	}

	// Build a real invoice first, then make only the settlement update fail.
	good := New(base, nil, nil, nil, nil, nil)
	inv, err := good.CreateInvoice(ctx, CreateInvoiceRequest{
		TenantID: "t", CustomerID: "C1",
		Lines: []store.InvoiceLine{{Description: "care", Quantity: 1, AmountCents: 100000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	pi, err := good.InitiateSTKPush(ctx, STKPushRequest{
		TenantID: "t", OrderReference: "ORD-INV", InvoiceID: inv.ID, Phone: "0712345678", AmountCents: 100000,
	})
	if err != nil {
		t.Fatal(err)
	}
	invoiceFailing := &failingWritesStore{Store: base, failInvoice: true}
	e2 := New(invoiceFailing, nil, nil, nil, nil, nil)
	raw, _ := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
		"CheckoutRequestID": pi.CheckoutRequestID, "ResultCode": 0,
		"CallbackMetadata": map[string]any{"Item": []map[string]any{{"Name": "Amount", "Value": 1000}, {"Name": "MpesaReceiptNumber", "Value": "RCPT-INV"}}},
	}}})
	if _, _, err := e2.HandleMpesaSTKCallback(ctx, raw); err == nil {
		t.Fatal("failed invoice update must be reported")
	}
	stored, err := base.GetInvoice(ctx, "t", inv.ID)
	if err != nil || stored.PaidCents != 0 {
		t.Fatalf("invoice incorrectly updated: %+v err=%v", stored, err)
	}
}

func TestEnumTyposAreRejectedBeforeProviderCall(t *testing.T) {
	ctx := context.Background()
	e := New(nil, nil, nil, nil, nil, nil)
	if _, err := e.SimulateC2B(ctx, gateway.C2BSimulateRequest{
		TenantID: "t", MSISDN: "0712345678", AmountCents: 10000, CommandID: "PayBillTypo",
	}); err == nil {
		t.Error("misspelled C2B command must be rejected")
	}
	if _, err := e.RegisterC2BURLs(ctx, gateway.C2BRegisterRequest{
		TenantID: "t", ShortCode: "174379", ConfirmationURL: "https://cb.ke", ResponseType: "Bogus",
	}); err == nil || !strings.Contains(err.Error(), "response type") {
		t.Errorf("misspelled response type must be rejected, got %v", err)
	}
}
