// Package verify executes end-to-end HTTP and database verification checks
// against Kenya Payments: CBK M-Pesa limit enforcement, KRA VAT/exempt invoice creation,
// STK Push idempotency, Daraja STK callback settlement & replay safety, double-entry
// trial balance, B2C disbursement, reconciliation, audit chain, and SQL table discovery.
package verify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/payments"
	"github.com/villefridus-ii-gitau/kenya-payments/routes"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
	sqlstore "github.com/villefridus-ii-gitau/kenya-payments/store/sql"
)

type CheckResult struct {
	Name    string `json:"name"`
	Passed  bool   `json:"passed"`
	Details string `json:"details,omitempty"`
	Error   string `json:"error,omitempty"`
}

type VerificationReport struct {
	TenantID  string        `json:"tenant_id"`
	Passed    bool          `json:"passed"`
	Total     int           `json:"total"`
	PassedCnt int           `json:"passed_count"`
	FailedCnt int           `json:"failed_count"`
	StoreInfo string        `json:"store_info"`
	Tables    []string      `json:"tables,omitempty"`
	Checks    []CheckResult `json:"checks"`
}

func (r *VerificationReport) FormatText() string {
	if r == nil {
		return "=== Kenya Payments Verification [FAIL] (no report) ===\n"
	}
	var sb strings.Builder
	status := "PASS"
	if !r.Passed {
		status = "FAIL"
	}
	fmt.Fprintf(&sb, "=== Kenya Payments Verification [%s] (tenant=%s store=%s) ===\n", status, r.TenantID, r.StoreInfo)
	fmt.Fprintf(&sb, "Checks: %d total (%d passed, %d failed)\n", r.Total, r.PassedCnt, r.FailedCnt)
	if len(r.Tables) > 0 {
		fmt.Fprintf(&sb, "DB Tables (%d): %s\n", len(r.Tables), strings.Join(r.Tables, ", "))
	}
	sb.WriteString("\n")
	for _, c := range r.Checks {
		tag := "PASS"
		if !c.Passed {
			tag = "FAIL"
		}
		fmt.Fprintf(&sb, "[%s] %s", tag, c.Name)
		if c.Details != "" {
			fmt.Fprintf(&sb, " — %s", c.Details)
		}
		sb.WriteByte('\n')
		if c.Error != "" {
			fmt.Fprintf(&sb, "  x ERROR: %s\n", c.Error)
		}
	}
	return sb.String()
}

type Options struct {
	// BaseURL runs read-only HTTP checks against a running server.
	BaseURL string
	// Handler runs the full suite and must use mock providers and disposable data.
	Handler    http.Handler
	Hub        *payments.PaymentHub
	TenantID   string
	HTTPClient *http.Client
}

type Runner struct {
	opts Options
}

func isNilValue(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

func NewRunner(opts Options) *Runner {
	opts.BaseURL = strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if isNilValue(opts.Handler) {
		opts.Handler = nil
	}
	if isNilValue(opts.Hub) {
		opts.Hub = nil
	}
	opts.TenantID = strings.TrimSpace(opts.TenantID)
	if opts.TenantID == "" {
		opts.TenantID = "verify-pay"
	}
	if isNilValue(opts.HTTPClient) {
		opts.HTTPClient = &http.Client{
			Timeout:       15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	return &Runner{opts: opts}
}

// RunMock exercises HTTP and financial flows with an isolated in-memory hub.
// inspectedHub, if given, is used only for SQL table discovery.
func RunMock(ctx context.Context, tenantID string, inspectedHub *payments.PaymentHub, handler func(*payments.PaymentHub) http.Handler) (*VerificationReport, error) {
	if handler == nil {
		return nil, fmt.Errorf("verify.RunMock requires a handler factory")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	hub, err := payments.New(payments.Config{AllowUnauthenticatedMutations: true, AllowUnauthenticatedWebhooks: true})
	if err != nil {
		return nil, err
	}
	defer hub.Close()
	if inspectedHub == nil {
		inspectedHub = hub
	}
	return NewRunner(Options{Handler: handler(hub), Hub: inspectedHub, TenantID: tenantID}).RunAll(ctx)
}

func (r *Runner) RunAll(ctx context.Context) (*VerificationReport, error) {
	if r == nil {
		return nil, fmt.Errorf("verify.Runner is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	baseURL := r.opts.BaseURL
	if baseURL == "" && r.opts.Handler == nil {
		return nil, fmt.Errorf("verify.Runner requires BaseURL or Handler")
	}

	rep := &VerificationReport{TenantID: r.opts.TenantID, Passed: true}
	var discoveryErr error
	if r.opts.Hub != nil && !isNilValue(r.opts.Hub.Store) {
		rep.StoreInfo = r.opts.Hub.Store.DriverInfo()
		if sqlSt, ok := extractSQLStore(r.opts.Hub.Store); ok {
			tables, err := sqlSt.DiscoverTables(ctx)
			if err != nil {
				discoveryErr = fmt.Errorf("table discovery: %w", err)
			} else {
				rep.Tables = tables
			}
		}
	}

	record := func(name string, err error, details string) {
		cr := CheckResult{Name: name, Passed: err == nil, Details: details}
		if err != nil {
			cr.Error = err.Error()
			rep.Passed = false
			rep.FailedCnt++
		} else {
			rep.PassedCnt++
		}
		rep.Total++
		rep.Checks = append(rep.Checks, cr)
	}
	record("SQL table discovery", discoveryErr, fmt.Sprintf("%d tables", len(rep.Tables)))

	// 1. Health endpoint
	code, body, err := r.call(ctx, http.MethodGet, baseURL+routes.PathHealth, nil)
	if err == nil && code != 200 {
		err = fmt.Errorf("expected 200, got %d (%s)", code, string(body))
	}
	record("Health endpoint", err, routes.PathHealth)

	// 2. Smart 404 typo suggestion
	code, body, err = r.call(ctx, http.MethodGet, baseURL+"/v1/paymnts", nil)
	if err == nil && (code != 404 || !strings.Contains(string(body), routes.PathPayments)) {
		err = fmt.Errorf("expected 404 suggesting %s, got %d (%s)", routes.PathPayments, code, string(body))
	}
	record("Smart 404 route typo suggestion", err, "/v1/paymnts -> "+routes.PathPayments)
	if baseURL != "" {
		return rep, nil
	}

	// 3. CBK M-Pesa single tx ceiling (> KES 250,000 blocked with 422)
	code, _, err = r.call(ctx, http.MethodPost, baseURL+routes.PathPaymentsSTK, map[string]any{
		"tenant_id": r.opts.TenantID, "order_reference": "ORD-BIG", "phone": "0712345678", "amount_cents": 26000000,
	})
	if err == nil && code != 422 {
		err = fmt.Errorf("expected 422 blocking > KES 250,000 STK push, got %d", code)
	}
	record("CBK / M-Pesa ceiling guard (>KES 250,000)", err, "blocked over-limit STK")

	// 4. Create KRA medical VAT-exempt invoice + idempotent STK Push
	code, body, err = r.call(ctx, http.MethodPost, baseURL+routes.PathInvoices, map[string]any{
		"tenant_id": r.opts.TenantID, "customer_id": "P100", "customer_name": "Jane Wanjiku",
		"lines": []map[string]any{{"description": "Home nursing shift", "quantity": 1, "unit_price_cents": 150000, "vat_exempt": true}},
	})
	var invID string
	if err == nil && code == 201 {
		invID = jsonStringField(body, "id")
	} else if err == nil {
		err = fmt.Errorf("invoice failed: %d %s", code, string(body))
	}
	record("KRA / medical VAT-exempt invoice creation", err, invID)

	idk := fmt.Sprintf("ver-stk-%d", time.Now().UnixNano())
	code, body, err = r.call(ctx, http.MethodPost, baseURL+routes.PathPaymentsSTK, map[string]any{
		"tenant_id": r.opts.TenantID, "order_reference": "ORD-VER-1", "invoice_id": invID,
		"phone": "0712345678", "amount_cents": 150000, "platform_fee_bps": 500,
		"beneficiary_account": "escrow:CG-VER", "idempotency_key": idk,
	})
	var payID, checkoutID, merchID string
	if err == nil && code == 201 {
		payID = jsonStringField(body, "id")
		checkoutID = jsonStringField(body, "checkout_request_id")
		merchID = jsonStringField(body, "merchant_request_id")
		code2, body2, err2 := r.call(ctx, http.MethodPost, baseURL+routes.PathPaymentsSTK, map[string]any{
			"tenant_id": r.opts.TenantID, "order_reference": "ORD-VER-1", "phone": "0712345678", "amount_cents": 150000, "idempotency_key": idk,
		})
		if err2 != nil || code2 != 201 || jsonStringField(body2, "id") != payID {
			err = fmt.Errorf("STK idempotency mismatch: id1=%s id2=%s err=%v", payID, jsonStringField(body2, "id"), err2)
		}
	} else if err == nil {
		err = fmt.Errorf("STK push failed: %d %s", code, string(body))
	}
	record("Idempotent M-Pesa STK Push initiation", err, payID)

	// 5. Daraja STK Callback settlement + replay idempotency check
	receipt := fmt.Sprintf("VER%d", time.Now().UnixNano()%1000000)
	cbPayload := map[string]any{
		"Body": map[string]any{"stkCallback": map[string]any{
			"MerchantRequestID": merchID, "CheckoutRequestID": checkoutID,
			"ResultCode": 0, "ResultDesc": "The service request is processed successfully.",
			"CallbackMetadata": map[string]any{"Item": []map[string]any{
				{"Name": "Amount", "Value": 1500},
				{"Name": "MpesaReceiptNumber", "Value": receipt},
			}},
		}},
	}
	code, body, err = r.call(ctx, http.MethodPost, baseURL+routes.PathWebhookMpesaSTK, cbPayload)
	if err == nil && code == 200 {
		code2, body2, err2 := r.call(ctx, http.MethodPost, baseURL+routes.PathWebhookMpesaSTK, cbPayload)
		if err2 != nil || code2 != 200 || !jsonBoolField(body2, "replayed") {
			err = fmt.Errorf("expected replayed=true on duplicate callback, got %d %s err=%v", code2, string(body2), err2)
		}
	} else if err == nil {
		err = fmt.Errorf("callback failed: %d %s", code, string(body))
	}
	record("Daraja STK callback settlement & replay guard", err, receipt)

	// 6. B2C payout + Double-Entry Trial Balance
	code, body, err = r.call(ctx, http.MethodPost, baseURL+routes.PathPayoutsB2C, map[string]any{
		"tenant_id": r.opts.TenantID, "recipient_id": "CG-VER", "recipient_name": "Nurse Grace",
		"phone": "0722112233", "source_account": "escrow:CG-VER", "amount_cents": 142500, "remarks": "Verify payout",
	})
	if err == nil && code != 201 {
		err = fmt.Errorf("B2C payout failed: %d %s", code, string(body))
	}
	record("M-Pesa B2C disbursement & split ledger", err, "KES 1425.00")

	code, body, err = r.call(ctx, http.MethodGet, baseURL+routes.PathLedgerTrialBal+"?tenant_id="+url.QueryEscape(r.opts.TenantID)+"&currency=KES", nil)
	if err == nil && (code != 200 || !jsonBoolField(body, "balanced")) {
		err = fmt.Errorf("trial balance check failed: %d %s", code, string(body))
	}
	record("Double-entry ledger Trial Balance (Debits == Credits)", err, "balanced=true")

	// 7. Settlement Reconciliation
	code, body, err = r.call(ctx, http.MethodPost, baseURL+routes.PathReconcile, map[string]any{
		"tenant_id": r.opts.TenantID, "provider": "mpesa",
		"lines": []map[string]any{{"external_ref": receipt, "amount_cents": 150000}},
	})
	if err == nil && (code != 200 || jsonIntField(body, "matched_count") < 1 || jsonIntField(body, "missing_in_vault") > 0) {
		err = fmt.Errorf("reconcile did not match the receipt: %d %s", code, string(body))
	}
	record("Settlement statement reconciliation", err, receipt+" matched")

	// 8. Hash-chained financial audit integrity
	code, body, err = r.call(ctx, http.MethodGet, baseURL+routes.PathAuditVerify+"?tenant_id="+url.QueryEscape(r.opts.TenantID), nil)
	if err == nil && (code != 200 || !jsonBoolField(body, "valid")) {
		err = fmt.Errorf("audit verify failed: %d %s", code, string(body))
	}
	record("Hash-chained financial audit integrity", err, "SHA-256 chain valid")

	// 9. Daraja C2B URL registration and STK Push query (mock provider by default).
	code, _, err = r.call(ctx, http.MethodPost, baseURL+routes.PathMpesaC2BRegister, map[string]any{
		"tenant_id": r.opts.TenantID, "short_code": "174379", "confirmation_url": "https://cb.ke/confirm",
	})
	if err == nil && code != 201 {
		err = fmt.Errorf("C2B registration failed: %d", code)
	}
	record("Daraja C2B URL registration", err, "confirmation URL registered")

	code, body, err = r.call(ctx, http.MethodPost, baseURL+routes.PathMpesaSTKQuery, map[string]any{
		"tenant_id": r.opts.TenantID, "checkout_request_id": "ws_CO_VERIFY",
	})
	if err == nil && (code != 200 || !jsonBoolField(body, "settled")) {
		err = fmt.Errorf("STK query failed: %d %s", code, string(body))
	}
	record("Daraja STK Push query", err, "settled=true")

	// 10. Airtel Money collection, transaction status and wallet balance.
	code, body, err = r.call(ctx, http.MethodPost, baseURL+routes.PathAirtelSTK, map[string]any{
		"tenant_id": r.opts.TenantID, "order_reference": "AIR-VER-1", "phone": "0712345678", "amount_cents": 10000,
	})
	if err == nil && code != 201 {
		err = fmt.Errorf("Airtel STK failed: %d %s", code, string(body))
	}
	record("Airtel Money collection", err, "STK prompt sent")

	code, body, err = r.call(ctx, http.MethodPost, baseURL+routes.PathAirtelStatus, map[string]any{
		"tenant_id": r.opts.TenantID, "msisdn": "0712345678", "transaction_id": "AIR-VER-1",
	})
	if err == nil && (code != 200 || jsonStringField(body, "status") == "") {
		err = fmt.Errorf("Airtel status failed: %d %s", code, string(body))
	}
	record("Airtel Money transaction status", err, "queried")

	code, body, err = r.call(ctx, http.MethodPost, baseURL+routes.PathAirtelBalance, map[string]any{
		"tenant_id": r.opts.TenantID, "msisdn": "0712345678",
	})
	if err == nil && (code != 200 || jsonStringField(body, "currency") != "KES") {
		err = fmt.Errorf("Airtel balance failed: %d %s", code, string(body))
	}
	record("Airtel Money wallet balance", err, "KES")

	return rep, nil
}

func (r *Runner) call(ctx context.Context, method, endpoint string, payload any) (int, []byte, error) {
	var bodyReader io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	var resp *http.Response
	if r.opts.BaseURL == "" {
		if err := ctx.Err(); err != nil {
			return 0, nil, err
		}
		rec := httptest.NewRecorder()
		r.opts.Handler.ServeHTTP(rec, req)
		resp = rec.Result()
	} else {
		resp, err = r.opts.HTTPClient.Do(req)
		if err != nil {
			return 0, nil, err
		}
	}
	defer resp.Body.Close()
	const maxResponseBytes = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if len(raw) > maxResponseBytes {
		return resp.StatusCode, nil, fmt.Errorf("verification response exceeds %d bytes", maxResponseBytes)
	}
	return resp.StatusCode, raw, err
}

func jsonIntField(body []byte, field string) int {
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return 0
	}
	v, _ := m[field].(float64)
	return int(v)
}

func jsonBoolField(body []byte, field string) bool {
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return false
	}
	v, _ := m[field].(bool)
	return v
}

func jsonStringField(body []byte, field string) string {
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return ""
	}
	v, _ := m[field].(string)
	return v
}

func extractSQLStore(st store.Store) (*sqlstore.Store, bool) {
	if s, ok := st.(*sqlstore.Store); ok {
		return s, true
	}
	if sp, ok := st.(*store.SplitStore); ok {
		if s, ok := sp.Primary.(*sqlstore.Store); ok {
			return s, true
		}
	}
	return nil, false
}
