package tests

import (
	"context"
	stdsql "database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/api"
	"github.com/villefridus-ii-gitau/kenya-payments/engine"
	"github.com/villefridus-ii-gitau/kenya-payments/payments"
	"github.com/villefridus-ii-gitau/kenya-payments/reconcile"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
	sqlstore "github.com/villefridus-ii-gitau/kenya-payments/store/sql"
	_ "github.com/villefridus-ii-gitau/kenya-payments/store/sql/drivers"
	"github.com/villefridus-ii-gitau/kenya-payments/verify"
)

func TestFullScaleMultiDatabaseKenyaPayments(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	appDBPath := filepath.Join(tmp, "orders_app.db")
	auditDBPath := filepath.Join(tmp, "finance_audit.db")

	hostDB, err := stdsql.Open("sqlite", appDBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer hostDB.Close()
	if _, err := hostDB.ExecContext(ctx, `
		CREATE TABLE orders (id TEXT PRIMARY KEY, amount_cents INTEGER);
		CREATE TABLE caregivers (id TEXT PRIMARY KEY, name TEXT);
		INSERT INTO orders VALUES ('HOST-ORD-1', 150000);
	`); err != nil {
		t.Fatal(err)
	}

	hub, err := payments.New(payments.Config{AllowUnauthenticatedMutations: true,
		SharedSQLDB:                  hostDB,
		Dialect:                      sqlstore.DialectSQLite,
		TablePrefix:                  "kp_",
		AuditDBDialect:               sqlstore.DialectSQLite,
		AuditDBDSN:                   auditDBPath,
		AutoMigrate:                  true,
		AllowUnauthenticatedWebhooks: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()

	tenant := "nairobi-care"
	var stmtLines []reconcile.StatementLine

	// 1. Seed 50 M-Pesa STK Push -> Daraja callback settlements + duplicate replay checks
	for i := 0; i < 50; i++ {
		amt := int64(100000 + i*1000)
		pi, err := hub.Engine.InitiateSTKPush(ctx, engine.STKPushRequest{
			TenantID: tenant, OrderReference: fmt.Sprintf("ORD-%03d", i),
			Phone: fmt.Sprintf("0712%06d", i), AmountCents: amt,
			PlatformFeeBps: 500, BeneficiaryAccount: fmt.Sprintf("escrow:CG-%02d", i%10),
			IdempotencyKey: fmt.Sprintf("stk-idk-%d", i),
		})
		if err != nil {
			t.Fatalf("STK %d failed: %v", i, err)
		}
		receipt := fmt.Sprintf("RKT%05d", i)
		cb, _ := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
			"CheckoutRequestID": pi.CheckoutRequestID, "ResultCode": 0,
			"CallbackMetadata": map[string]any{"Item": []map[string]any{{"Name": "Amount", "Value": amt / 100}, {"Name": "MpesaReceiptNumber", "Value": receipt}}},
		}}})
		if _, rep, err := hub.Engine.HandleMpesaSTKCallback(ctx, cb); err != nil || rep {
			t.Fatalf("callback %d failed: rep=%v err=%v", i, rep, err)
		}
		if _, rep2, err := hub.Engine.HandleMpesaSTKCallback(ctx, cb); err != nil || !rep2 {
			t.Fatalf("expected replay=true on duplicate callback %d", i)
		}
		stmtLines = append(stmtLines, reconcile.StatementLine{ExternalRef: receipt, AmountCents: amt})
	}

	// 2. Seed 20 KRA VAT / Exempt invoices & 20 B2C payouts
	for i := 0; i < 20; i++ {
		_, err := hub.Engine.CreateInvoice(ctx, engine.CreateInvoiceRequest{
			TenantID: tenant, CustomerID: fmt.Sprintf("P-%03d", i), CustomerName: "Patient",
			Lines: []store.InvoiceLine{{Description: "Care visit", Quantity: 1, UnitPriceCents: 100000, VATExempt: i%2 == 0}},
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = hub.Engine.InitiateB2CPayout(ctx, engine.PayoutRequest{
			TenantID: tenant, RecipientID: fmt.Sprintf("CG-%02d", i%10), RecipientName: "Caregiver",
			Phone: fmt.Sprintf("0722%06d", i), SourceAccount: fmt.Sprintf("escrow:CG-%02d", i%10),
			AmountCents: 50000, Remarks: "Shift payout",
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	// 3. Double-entry Trial Balance strictly balanced
	tb, err := hub.Ledger.GetTrialBalance(ctx, tenant, "KES")
	if err != nil || !tb.Balanced || tb.TotalDebits == 0 || tb.TotalDebits != tb.TotalCredits {
		t.Fatalf("expected strictly balanced trial balance, got %+v err=%v", tb, err)
	}

	// 4. Reconciliation detects injected statement anomaly cleanly
	stmtLines[0].AmountCents += 500
	recRep, err := hub.Reconcile.Reconcile(ctx, tenant, "mpesa", stmtLines)
	if err != nil || recRep.MatchedCount != 49 || recRep.MismatchCount != 1 {
		t.Fatalf("expected 49 matched & 1 mismatch, got %+v err=%v", recRep, err)
	}

	// 5. Mounted HTTP API + verify.Runner
	mux := http.NewServeMux()
	if _, err := api.Mount(mux, hub, api.MountOptions{Prefix: "/api/payments"}); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(mux)
	defer ts.Close()

	rep, err := verify.NewRunner(verify.Options{
		BaseURL: ts.URL + "/api/payments", Hub: hub, TenantID: tenant,
	}).RunAll(ctx)
	if err != nil || !rep.Passed {
		t.Fatalf("verify runner failed: err=%v\n%s", err, rep.FormatText())
	}

	// Host orders table intact
	var ordCnt int
	if err := hostDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders`).Scan(&ordCnt); err != nil || ordCnt != 1 {
		t.Fatalf("expected untouched orders table count=1, got %d err=%v", ordCnt, err)
	}

	// SQL tamper detection on split audit_audit_log
	audSQL, err := stdsql.Open("sqlite", auditDBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer audSQL.Close()
	if _, err := audSQL.ExecContext(ctx, `UPDATE audit_audit_log SET payload = replace(payload, 'payment.stk.initiated', 'forged') WHERE seq = 1`); err != nil {
		t.Fatal(err)
	}
	tampered, err := hub.Audit.VerifyChain(ctx, tenant)
	if err != nil || tampered.Valid {
		t.Fatalf("expected SQL audit tamper detection, got %+v err=%v", tampered, err)
	}
}
