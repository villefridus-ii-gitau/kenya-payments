// Package api exposes Kenya Payments over HTTP/JSON alongside the embedded Studio UI
// and one-line Mount onto any host *http.ServeMux.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/kenya-payments/kenya-payments/engine"
	"github.com/kenya-payments/kenya-payments/gateway"
	"github.com/kenya-payments/kenya-payments/money"
	"github.com/kenya-payments/kenya-payments/payments"
	"github.com/kenya-payments/kenya-payments/reconcile"
	"github.com/kenya-payments/kenya-payments/routes"
	"github.com/kenya-payments/kenya-payments/store"
	"github.com/kenya-payments/kenya-payments/ui"
	"github.com/kenya-payments/kenya-payments/verify"
)

// defaultMaxRequestBodyBytes bounds request bodies (1 MiB). A generous limit
// still accommodates batched reconciliation statements while preventing a
// single request from exhausting memory.
const defaultMaxRequestBodyBytes int64 = 1 << 20

// MountOptions controls how the API is attached to a host mux.
type MountOptions struct {
	Prefix string
	// Middleware is applied inside the prefix and runs before every handler.
	// Use it for authentication, rate limiting, CORS or request logging; the
	// core API deliberately performs no authentication of its own.
	Middleware func(http.Handler) http.Handler
}

// ServerOptions configures a Server created with NewServerWithOptions.
type ServerOptions struct {
	// MaxRequestBodyBytes overrides the 1 MiB default when positive.
	MaxRequestBodyBytes int64
	Middleware          func(http.Handler) http.Handler
}

type Server struct {
	Hub     *payments.PaymentHub
	mux     *http.ServeMux
	handler http.Handler
	opts    ServerOptions
}

func NewServer(hub *payments.PaymentHub) *Server {
	return NewServerWithOptions(hub, ServerOptions{})
}

// NewServerWithOptions builds a server with request size and middleware controls.
func NewServerWithOptions(hub *payments.PaymentHub, opts ServerOptions) *Server {
	if opts.MaxRequestBodyBytes <= 0 {
		opts.MaxRequestBodyBytes = defaultMaxRequestBodyBytes
	}
	s := &Server{Hub: hub, mux: http.NewServeMux(), opts: opts}
	s.registerRoutes()
	var h http.Handler = s.mux
	if opts.Middleware != nil {
		h = opts.Middleware(h)
	}
	s.handler = h
	return s
}

func Mount(mux *http.ServeMux, hub *payments.PaymentHub, opts MountOptions) (*Server, error) {
	if mux == nil || hub == nil {
		return nil, fmt.Errorf("mux and hub are required")
	}
	srv := NewServerWithOptions(hub, ServerOptions{Middleware: opts.Middleware})
	prefix := routes.NormalizePrefix(opts.Prefix)
	if prefix == "" {
		mux.Handle("/", srv)
	} else {
		mux.Handle(prefix+"/", http.StripPrefix(prefix, srv))
	}
	return srv, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Financial responses must never be cached; nosniff prevents MIME confusion.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	s.handler.ServeHTTP(w, r)
}

// decodeJSON decodes a bounded JSON request body. It writes the error response
// itself and reports whether decoding succeeded.
func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, s.opts.MaxRequestBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		writeDecodeError(w, err)
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			writeError(w, http.StatusBadRequest, "multiple JSON values in request body")
		} else {
			writeDecodeError(w, err)
		}
		return false
	}
	return true
}

// readWebhookBody reads a bounded raw webhook body for signature verification.
func (s *Server) readWebhookBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, s.opts.MaxRequestBodyBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	if int64(len(raw)) > s.opts.MaxRequestBodyBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return nil, false
	}
	return raw, true
}

func writeDecodeError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	writeError(w, http.StatusBadRequest, err.Error())
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc(routes.PathHealth, s.handleHealth)
	s.mux.HandleFunc(routes.PathRoutes, s.handleRoutes)
	s.mux.HandleFunc(routes.PathPaymentsSTK, s.handleSTKPush)
	s.mux.HandleFunc(routes.PathPaymentsCard, s.handleCardInit)
	s.mux.HandleFunc(routes.PathPayments, s.handlePaymentsList)
	s.mux.HandleFunc(routes.PathPayments+"/", s.handlePaymentItem)

	s.mux.HandleFunc(routes.PathInvoices, s.handleInvoices)
	s.mux.HandleFunc(routes.PathInvoices+"/", s.handleInvoiceItem)

	s.mux.HandleFunc(routes.PathPayoutsB2C, s.handleB2CPayout)
	s.mux.HandleFunc(routes.PathPayouts, s.handlePayoutsList)

	s.mux.HandleFunc(routes.PathLedgerJournals, s.handleLedgerJournals)
	s.mux.HandleFunc(routes.PathLedgerBalance, s.handleLedgerBalance)
	s.mux.HandleFunc(routes.PathLedgerTrialBal, s.handleLedgerTrialBalance)

	s.mux.HandleFunc(routes.PathReconcile, s.handleReconcile)
	s.mux.HandleFunc(routes.PathWebhookMpesaSTK, s.handleMpesaSTKWebhook)
	s.mux.HandleFunc(routes.PathWebhookCard, s.handleCardWebhook)

	s.mux.HandleFunc(routes.PathAudit, s.handleAuditList)
	s.mux.HandleFunc(routes.PathAuditVerify, s.handleAuditVerify)
	s.mux.HandleFunc(routes.PathVerifyRun, s.handleVerifyRun)

	s.mux.HandleFunc(routes.PathUI, s.handleUI)
	s.registerRailRoutes()
	s.mux.HandleFunc("/", s.handleFallback)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok", "service": "kenya-payments", "store": s.Hub.Store.DriverInfo(),
	})
}

func (s *Server) handleRoutes(w http.ResponseWriter, r *http.Request) {
	list, err := routes.ResolvePredefined(r.URL.Query().Get("category"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"routes": list})
}

func (s *Server) handleSTKPush(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req engine.STKPushRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	pi, err := s.Hub.Engine.InitiateSTKPush(r.Context(), req)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, money.ErrInvalidAmount) || errors.Is(err, money.ErrInvalidKenyanPhone) {
			status = http.StatusUnprocessableEntity
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, pi)
}

func (s *Server) handleCardInit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req engine.CardInitRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	pi, err := s.Hub.Engine.InitiateCardCheckout(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, pi)
}

func (s *Server) handlePaymentsList(w http.ResponseWriter, r *http.Request) {
	list, err := s.Hub.Store.ListPayments(r.Context(), store.Filter{
		TenantID: r.URL.Query().Get("tenant_id"),
		Status:   store.PaymentStatus(r.URL.Query().Get("status")),
		Rail:     store.PaymentRail(r.URL.Query().Get("rail")),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"payments": list})
}

func (s *Server) handlePaymentItem(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, routes.PathPayments+"/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		writeError(w, http.StatusBadRequest, "payment id required")
		return
	}
	tenantID := r.URL.Query().Get("tenant_id")
	if len(parts) == 1 && r.Method == http.MethodGet {
		pi, err := s.Hub.Store.GetPayment(r.Context(), tenantID, parts[0])
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, pi)
		return
	}
	if len(parts) == 2 && parts[1] == "refund" && r.Method == http.MethodPost {
		var body struct {
			TenantID string `json:"tenant_id"`
			Reason   string `json:"reason"`
		}
		if !s.decodeJSON(w, r, &body) {
			return
		}
		if body.TenantID != "" {
			tenantID = body.TenantID
		}
		pi, err := s.Hub.Engine.RefundPayment(r.Context(), tenantID, parts[0], body.Reason)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, pi)
		return
	}
	writeError(w, http.StatusNotFound, "unknown payment operation")
}

func (s *Server) handleInvoices(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := s.Hub.Store.ListInvoices(r.Context(), store.Filter{TenantID: r.URL.Query().Get("tenant_id")})
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"invoices": list})
	case http.MethodPost:
		var req engine.CreateInvoiceRequest
		if !s.decodeJSON(w, r, &req) {
			return
		}
		inv, err := s.Hub.Engine.CreateInvoice(r.Context(), req)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, inv)
	default:
		writeError(w, http.StatusMethodNotAllowed, "GET or POST required")
	}
}

func (s *Server) handleInvoiceItem(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, routes.PathInvoices+"/"), "/")
	inv, err := s.Hub.Store.GetInvoice(r.Context(), r.URL.Query().Get("tenant_id"), id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, inv)
}

func (s *Server) handleB2CPayout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req engine.PayoutRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	po, err := s.Hub.Engine.InitiateB2CPayout(r.Context(), req)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, money.ErrInvalidAmount) || errors.Is(err, money.ErrInvalidKenyanPhone) {
			status = http.StatusUnprocessableEntity
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, po)
}

func (s *Server) handlePayoutsList(w http.ResponseWriter, r *http.Request) {
	list, err := s.Hub.Store.ListPayouts(r.Context(), store.Filter{TenantID: r.URL.Query().Get("tenant_id")})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"payouts": list})
}

func (s *Server) handleLedgerJournals(w http.ResponseWriter, r *http.Request) {
	list, err := s.Hub.Store.ListJournals(r.Context(), store.Filter{
		TenantID: r.URL.Query().Get("tenant_id"), RefID: r.URL.Query().Get("ref_id"),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"journals": list})
}

func (s *Server) handleLedgerBalance(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ab, err := s.Hub.Ledger.GetAccountBalance(r.Context(), q.Get("tenant_id"), q.Get("account"), q.Get("currency"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ab)
}

func (s *Server) handleLedgerTrialBalance(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	tb, err := s.Hub.Ledger.GetTrialBalance(r.Context(), q.Get("tenant_id"), q.Get("currency"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, tb)
}

func (s *Server) handleReconcile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var body struct {
		TenantID string                    `json:"tenant_id"`
		Provider string                    `json:"provider"`
		Lines    []reconcile.StatementLine `json:"lines"`
	}
	if !s.decodeJSON(w, r, &body) {
		return
	}
	rep, err := s.Hub.Reconcile.Reconcile(r.Context(), body.TenantID, body.Provider, body.Lines)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleMpesaSTKWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	raw, ok := s.readWebhookBody(w, r)
	if !ok {
		return
	}
	if !s.authorizedMpesa(w, r, raw) {
		return
	}
	pi, replayed, err := s.Hub.Engine.HandleMpesaSTKCallback(r.Context(), raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"payment": pi, "replayed": replayed})
}

func (s *Server) handleCardWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	raw, ok := s.readWebhookBody(w, r)
	if !ok {
		return
	}
	sig := r.Header.Get("X-Paystack-Signature")
	if sig == "" {
		sig = r.Header.Get("X-Webhook-Signature")
	}
	if !gateway.VerifyCardWebhookSignature(s.Hub.CardSecret, raw, sig) {
		writeError(w, http.StatusUnauthorized, "invalid webhook HMAC signature")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"received": true, "at": time.Now().UTC()})
}

func (s *Server) handleAuditList(w http.ResponseWriter, r *http.Request) {
	list, err := s.Hub.Audit.List(r.Context(), store.Filter{TenantID: r.URL.Query().Get("tenant_id")})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": list})
}

func (s *Server) handleAuditVerify(w http.ResponseWriter, r *http.Request) {
	ver, err := s.Hub.Audit.VerifyChain(r.Context(), r.URL.Query().Get("tenant_id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ver)
}

func (s *Server) handleVerifyRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var body struct {
		TenantID string `json:"tenant_id"`
	}
	if !s.decodeJSON(w, r, &body) {
		return
	}
	rep, err := verify.NewRunner(verify.Options{Handler: s, Hub: s.Hub, TenantID: body.TenantID}).RunAll(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleUI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(ui.IndexHTML))
}

func (s *Server) handleFallback(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/" || strings.HasPrefix(r.URL.Path, routes.PathUI) {
		s.handleUI(w, r)
		return
	}
	all := routes.AllRoutes()
	candidates := make([]string, 0, len(all))
	for _, rt := range all {
		candidates = append(candidates, rt.Path)
	}
	resp := map[string]any{
		"error":                     fmt.Sprintf("route not found: %s %s", r.Method, r.URL.Path),
		"available_routes_endpoint": routes.PathRoutes,
	}
	if sug := routes.SuggestClosestPath(r.URL.Path, candidates); sug != "" {
		resp["suggestion"] = sug
	}
	writeJSON(w, http.StatusNotFound, resp)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// Compact JSON: less CPU and bandwidth, and no pretty-print allocation.
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}
