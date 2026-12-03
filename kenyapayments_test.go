package kenyapayments_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	kp "github.com/villefridus-ii-gitau/kenya-payments"
)

// TestPublicPackageAPI proves the module can be consumed from a single import.
func TestPublicPackageAPI(t *testing.T) {
	// Pure helpers.
	if got, err := kp.NormalizePhone("+254 712-345-678"); err != nil || got != "254712345678" {
		t.Fatalf("NormalizePhone = %q, %v", got, err)
	}
	if _, err := kp.NormalizePhone("12345"); !errors.Is(err, kp.ErrInvalidKenyanPhone) {
		t.Fatalf("expected ErrInvalidKenyanPhone, got %v", err)
	}
	if got := kp.FromMajor(1500.50); got != 150050 {
		t.Fatalf("FromMajor = %d", got)
	}
	if got := kp.ToMajor(150050); got != 1500.50 {
		t.Fatalf("ToMajor = %v", got)
	}
	if got := kp.Format(150050, ""); got != "KES 1500.50" {
		t.Fatalf("Format = %q", got)
	}
	if err := kp.ValidateAmount(kp.MaxAmountCents + 1); !errors.Is(err, kp.ErrInvalidAmount) {
		t.Fatalf("expected ErrInvalidAmount, got %v", err)
	}
	vat, total := kp.CalculateVAT(100000, false)
	if vat != 16000 || total != 116000 {
		t.Fatalf("CalculateVAT = %d, %d", vat, total)
	}
	fee, ben := kp.SplitAmount(100001, 500)
	if fee+ben != 100001 {
		t.Fatalf("SplitAmount did not reconcile: %d + %d", fee, ben)
	}
	if got := kp.Redact("call 0712345678 or jane@example.co.ke"); got != "call [REDACTED_PHONE] or [REDACTED_EMAIL]" {
		t.Fatalf("Redact = %q", got)
	}
	sig := kp.SignWebhook("secret", []byte(`{"event":"charge.success"}`))
	if !kp.VerifyWebhookSignature("secret", []byte(`{"event":"charge.success"}`), sig) {
		t.Fatal("VerifyWebhookSignature rejected a valid signature")
	}
	if kp.VerifyWebhookSignature("", []byte(`{}`), sig) {
		t.Fatal("VerifyWebhookSignature must fail closed with an empty secret")
	}
	if len(kp.Routes()) == 0 || len(kp.NormalizePrefix("api//")) == 0 {
		t.Fatal("route helpers returned unexpected values")
	}
}

// TestClientFromSingleImport exercises a full payment lifecycle using only the
// root package: create client, STK push, settle, reconcile and verify audit.
func TestClientFromSingleImport(t *testing.T) {
	ctx := context.Background()
	client, err := kp.NewMemoryClient()
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	pay, err := client.STKPush(ctx, kp.STKPushRequest{
		TenantID: "root-pkg", OrderReference: "ORD-ROOT-1", Phone: "0712345678",
		AmountCents: 150000, PlatformFeeBps: 500, BeneficiaryAccount: "escrow:CG-1",
		IdempotencyKey: "root-idk-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if pay.Status != kp.StatusPending {
		t.Fatalf("status = %s", pay.Status)
	}

	raw, _ := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
		"CheckoutRequestID": pay.CheckoutRequestID, "ResultCode": 0,
		"CallbackMetadata": map[string]any{"Item": []map[string]any{
			{"Name": "Amount", "Value": 1500},
			{"Name": "MpesaReceiptNumber", "Value": "ROOTRCPT1"},
		}},
	}}})

	cb, err := kp.ParseSTKCallback(raw)
	if err != nil || cb.MpesaReceipt != "ROOTRCPT1" {
		t.Fatalf("ParseSTKCallback: %+v err=%v", cb, err)
	}
	settled, replayed, err := client.HandleCallback(ctx, raw)
	if err != nil || replayed || settled.Status != kp.StatusSucceeded {
		t.Fatalf("HandleCallback: %+v replay=%v err=%v", settled, replayed, err)
	}
	_, replayed, err = client.HandleCallback(ctx, raw)
	if err != nil || !replayed {
		t.Fatalf("expected replay, got %v err=%v", replayed, err)
	}

	tb, err := client.TrialBalance(ctx, "root-pkg", "KES")
	if err != nil || !tb.Balanced || tb.TotalDebits != 150000 {
		t.Fatalf("TrialBalance: %+v err=%v", tb, err)
	}
	bal, err := client.Balance(ctx, "root-pkg", "platform_fee_revenue", "KES")
	if err != nil || bal.CreditsCents != 7500 {
		t.Fatalf("Balance: %+v err=%v", bal, err)
	}
	rep, err := client.Reconcile(ctx, "root-pkg", "mpesa", []kp.StatementLine{
		{ExternalRef: "ROOTRCPT1", AmountCents: 150000},
	})
	if err != nil || rep.MatchedCount != 1 {
		t.Fatalf("Reconcile: %+v err=%v", rep, err)
	}
	chain, err := client.VerifyAuditChain(ctx, "root-pkg")
	if err != nil || !chain.Valid {
		t.Fatalf("VerifyAuditChain: %+v err=%v", chain, err)
	}
}

// TestMountFromSingleImport shows one-line mounting using only the root import.
func TestMountFromSingleImport(t *testing.T) {
	client, err := kp.NewMemoryClient()
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	mux := http.NewServeMux()
	if _, err := kp.Mount(mux, client.Hub, kp.MountOptions{Prefix: "/api/payments"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := srv.Client().Get(srv.URL + "/api/payments/health")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d", resp.StatusCode)
	}
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body["status"] != "ok" {
		t.Fatalf("health body = %v err=%v", body, err)
	}
}
