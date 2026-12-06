package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/audit"
	"github.com/villefridus-ii-gitau/kenya-payments/engine"
	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/ledger"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
	"github.com/villefridus-ii-gitau/kenya-payments/store/nosql"
)

func newTestEngine() *engine.Engine {
	st := nosql.NewMemoryStore()
	_ = st.Migrate(context.Background())
	aud := audit.NewLogger(st)
	return engine.New(st, ledger.NewService(st), aud, nil, nil, nil)
}

func TestC2BCallbackSettlesAndDeduplicates(t *testing.T) {
	ctx := context.Background()
	e := newTestEngine()
	tenant := "c2b-tenant"
	raw, _ := json.Marshal(map[string]any{
		"TransactionType": "CustomerPayBillOnline", "TransID": "RKT-C2B-1",
		"TransAmount": "1500.50", "BillRefNumber": "INV-C2B-1", "MSISDN": "254712345678",
	})
	pi, replay, err := e.HandleC2BCallback(ctx, tenant, raw)
	if err != nil || replay || pi.Status != store.StatusSucceeded || pi.AmountCents != 150050 {
		t.Fatalf("C2B callback: %+v replay=%v err=%v", pi, replay, err)
	}
	pi2, replay2, err := e.HandleC2BCallback(ctx, tenant, raw)
	if err != nil || !replay2 || pi2.ID != pi.ID {
		t.Fatalf("C2B replay: %+v replay=%v err=%v", pi2, replay2, err)
	}
	tb, err := e.GetLedgerTrialBalance(ctx, tenant)
	if err != nil || !tb.Balanced || tb.TotalDebits != 150050 {
		t.Fatalf("trial balance: %+v err=%v", tb, err)
	}
}

func TestB2CResultAndReversalResults(t *testing.T) {
	ctx := context.Background()
	e := newTestEngine()
	tenant := "result-tenant"
	payout, err := e.InitiateB2CPayout(ctx, engine.PayoutRequest{
		TenantID: tenant, RecipientID: "CG-1", Phone: "0722112233", SourceAccount: "escrow:CG-1", AmountCents: 50000,
	})
	if err != nil {
		t.Fatal(err)
	}
	res, _ := json.Marshal(map[string]any{"Result": map[string]any{
		"OriginatorConversationID": payout.OriginatorConversationID, "ConversationID": payout.ExternalRef,
		"TransactionID": "B2C-T1", "ResultCode": 0, "ResultDesc": "Success",
	}})
	updated, replay, err := e.HandleB2CResult(ctx, tenant, res)
	if err != nil || replay || updated.Status != store.StatusSucceeded || updated.ExternalRef != "B2C-T1" {
		t.Fatalf("B2C result: %+v replay=%v err=%v", updated, replay, err)
	}
	_, replay2, err := e.HandleB2CResult(ctx, tenant, res)
	if err != nil || !replay2 {
		t.Fatalf("expected B2C replay, got %v %v", replay2, err)
	}

	pay, err := e.InitiateSTKPush(ctx, engine.STKPushRequest{
		TenantID: tenant, OrderReference: "ORD-REV", Phone: "0712345678", AmountCents: 10000,
	})
	if err != nil {
		t.Fatal(err)
	}
	cb, _ := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
		"CheckoutRequestID": pay.CheckoutRequestID, "ResultCode": 0,
		"CallbackMetadata": map[string]any{"Item": []map[string]any{{"Name": "Amount", "Value": 100}, {"Name": "MpesaReceiptNumber", "Value": "RKT-REV-1"}}},
	}}})
	if _, _, err := e.HandleMpesaSTKCallback(ctx, cb); err != nil {
		t.Fatal(err)
	}
	revReq := gateway.ReversalRequest{TenantID: tenant, TransactionID: "RKT-REV-1", ReversalType: gateway.ReversalFull}
	rev, err := e.ReversePayment(ctx, revReq)
	if err != nil || rev.Status != store.StatusReversed {
		t.Fatalf("ReversePayment: %+v err=%v", rev, err)
	}
	if again, err := e.ReversePayment(ctx, revReq); err != nil || again.Status != store.StatusReversed {
		t.Fatalf("idempotent reversal: %+v err=%v", again, err)
	}
	if _, err := e.RefundPayment(ctx, tenant, pay.ID, "post-reversal"); err == nil {
		t.Fatal("refund after reversal must fail")
	}
}

func TestExtendedCapabilities(t *testing.T) {
	ctx := context.Background()
	e := newTestEngine()
	tenant := "ext-tenant"

	q, err := e.QuerySTKPush(ctx, tenant, "ws_CO_1")
	if err != nil || !q.Settled {
		t.Fatalf("QuerySTKPush: %+v err=%v", q, err)
	}
	reg, err := e.RegisterC2BURLs(ctx, gateway.C2BRegisterRequest{TenantID: tenant, ShortCode: "174379", ConfirmationURL: "https://cb.ke"})
	if err != nil || reg.ResponseCode != "0" {
		t.Fatalf("RegisterC2BURLs: %+v err=%v", reg, err)
	}
	sim, err := e.SimulateC2B(ctx, gateway.C2BSimulateRequest{TenantID: tenant, MSISDN: "0712345678", AmountCents: 10000})
	if err != nil || sim.ResponseCode != "0" {
		t.Fatalf("SimulateC2B: %+v err=%v", sim, err)
	}
	b2b, err := e.InitiateB2B(ctx, gateway.B2BRequest{TenantID: tenant, RecipientShortCode: "600000", AmountCents: 20000})
	if err != nil || b2b.ResponseCode != "0" {
		t.Fatalf("InitiateB2B: %+v err=%v", b2b, err)
	}
	sts, err := e.TransactionStatus(ctx, gateway.TransactionStatusRequest{TenantID: tenant, TransactionID: "T1"})
	if err != nil || sts.ResponseCode != "0" {
		t.Fatalf("TransactionStatus: %+v err=%v", sts, err)
	}
	bal, err := e.AccountBalance(ctx, gateway.AccountBalanceRequest{TenantID: tenant})
	if err != nil || bal.ResponseCode != "0" {
		t.Fatalf("AccountBalance: %+v err=%v", bal, err)
	}

	// Every extended operation must keep the ledger balanced.
	tb, err := e.GetLedgerTrialBalance(ctx, tenant)
	if err != nil || !tb.Balanced || tb.TotalDebits != 20000 {
		t.Fatalf("trial balance after extended ops: %+v err=%v", tb, err)
	}
}

func TestAirtelEngineFlow(t *testing.T) {
	ctx := context.Background()
	e := newTestEngine()
	tenant := "airtel-tenant"

	pi, err := e.InitiateSTKPush(ctx, engine.STKPushRequest{
		TenantID: tenant, OrderReference: "ORD-AIR-1", Phone: "0712345678",
		AmountCents: 150000, Rail: store.RailAirtelMoney,
	})
	if err != nil {
		t.Fatal(err)
	}
	if pi.Rail != store.RailAirtelMoney || pi.Provider != "airtel_money_ke" {
		t.Fatalf("expected Airtel rail/provider tag, got %+v", pi)
	}
	cb, _ := json.Marshal(map[string]any{"transaction": map[string]any{
		"id": "AT-CB-1", "status": "SUCCESSFUL", "amount": "1500.00", "currency": "KES",
		"X-Reference-Id": pi.CheckoutRequestID,
	}})
	settled, replay, err := e.HandleAirtelCallback(ctx, tenant, cb)
	if err != nil || replay || settled.Status != store.StatusSucceeded {
		t.Fatalf("Airtel callback: %+v replay=%v err=%v", settled, replay, err)
	}
	_, replay2, err := e.HandleAirtelCallback(ctx, tenant, cb)
	if err != nil || !replay2 {
		t.Fatalf("expected Airtel replay, got %v %v", replay2, err)
	}

	po, err := e.InitiateAirtelPayout(ctx, gateway.AirtelPayoutRequest{
		TenantID: tenant, PayoutID: "po-air-1", RecipientID: "CG-1", MSISDN: "0722112233",
		AmountCents: 50000, IdempotencyKey: "air-idk-1",
	})
	if err != nil || po.Rail != store.RailAirtelMoney || po.Status != store.StatusSucceeded {
		t.Fatalf("Airtel payout: %+v err=%v", po, err)
	}
	po2, err := e.InitiateAirtelPayout(ctx, gateway.AirtelPayoutRequest{
		TenantID: tenant, PayoutID: "po-air-2", RecipientID: "CG-1", MSISDN: "0722112233", AmountCents: 50000,
		IdempotencyKey: "air-idk-1",
	})
	if err != nil || po2.ID != po.ID {
		t.Fatalf("Airtel payout idempotency failed: %+v err=%v", po2, err)
	}

	refunded, err := e.RefundAirtel(ctx, gateway.AirtelRefundRequest{
		TenantID: tenant, OriginalTransactionID: "AT-CB-1", AmountCents: 150000,
	})
	if err != nil || refunded.Status != store.StatusRefunded {
		t.Fatalf("RefundAirtel: %+v err=%v", refunded, err)
	}

	st, err := e.QueryAirtelTransaction(ctx, tenant, "0712345678", "AT-CB-1")
	if err != nil || st.Status != "SUCCESSFUL" {
		t.Fatalf("Airtel status: %+v err=%v", st, err)
	}
	ab, err := e.QueryAirtelBalance(ctx, tenant, "0712345678")
	if err != nil || ab.Currency != "KES" {
		t.Fatalf("Airtel balance: %+v err=%v", ab, err)
	}

	tb, err := e.GetLedgerTrialBalance(ctx, tenant)
	if err != nil || !tb.Balanced || tb.TotalDebits != 350000 {
		t.Fatalf("trial balance: %+v err=%v", tb, err)
	}
	chain, err := e.GetAuditVerifier(ctx, tenant)
	if err != nil || !chain.Valid {
		t.Fatalf("audit chain: %+v err=%v", chain, err)
	}
}

func TestValidationErrors(t *testing.T) {
	ctx := context.Background()
	e := newTestEngine()
	if _, err := e.SimulateC2B(ctx, gateway.C2BSimulateRequest{TenantID: "t", AmountCents: 30000000}); err == nil {
		t.Fatal("expected over-limit C2B error")
	}
	if _, err := e.InitiateAirtelPayout(ctx, gateway.AirtelPayoutRequest{TenantID: "t", MSISDN: "0722112233", AmountCents: 100}); err == nil {
		t.Fatal("expected below-minimum payout error")
	}
	if _, err := e.RefundAirtel(ctx, gateway.AirtelRefundRequest{TenantID: "t", OriginalTransactionID: "UNKNOWN"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unknown refund, got %v", err)
	}
	if _, err := e.InitiateB2B(ctx, gateway.B2BRequest{TenantID: "t", RecipientShortCode: "1", AmountCents: 99}); err == nil {
		t.Fatal("expected below-minimum B2B error")
	}
	_ = fmt.Sprint(ctx)
}
