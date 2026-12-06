// Package api exposes Kenya Payments over HTTP/JSON alongside the embedded Studio UI
// and one-line Mount onto any host *http.ServeMux.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/engine"
	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/money"
	"github.com/villefridus-ii-gitau/kenya-payments/normalize"
	"github.com/villefridus-ii-gitau/kenya-payments/payments"
	"github.com/villefridus-ii-gitau/kenya-payments/reconcile"
	"github.com/villefridus-ii-gitau/kenya-payments/routes"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
	"github.com/villefridus-ii-gitau/kenya-payments/ui"
	"github.com/villefridus-ii-gitau/kenya-payments/verify"
)

// defaultMaxRequestBodyBytes bounds request bodies (1 MiB). A generous limit
// still accommodates batched reconciliation statements while preventing a
// single request from exhausting memory.
const defaultMaxRequestBodyBytes int64 = 1 << 20

// maxSafeRequestBodyBytes keeps maxBody+1 from overflowing int64.
const maxSafeRequestBodyBytes int64 = math.MaxInt64 - 1

// MountOptions controls how the API is attached to a host mux.
type MountOptions struct {
	Prefix string
	// WebhookTenantID assigns provider callbacks on this mount to a tenant.
	WebhookTenantID string
	// Middleware is applied inside the prefix and runs before every handler.
	// Use it for authentication, rate limiting, CORS or request logging.
	Middleware func(http.Handler) http.Handler
	// MaxRequestBodyBytes overrides the 1 MiB default when positive.
	MaxRequestBodyBytes int64
}

// ServerOptions configures a Server created with NewServerWithOptions.
type ServerOptions struct {
	// MaxRequestBodyBytes overrides the 1 MiB default when positive.
	MaxRequestBodyBytes int64
	Middleware          func(http.Handler) http.Handler
	// WebhookTenantID binds C2B, B2C, reversal and Airtel callbacks to a tenant.
	WebhookTenantID string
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
	// Guard against overflow in the LimitReader used for webhook bodies.
	if opts.MaxRequestBodyBytes > maxSafeRequestBodyBytes {
		opts.MaxRequestBodyBytes = maxSafeRequestBodyBytes
	}
	s := &Server{Hub: hub, mux: http.NewServeMux(), opts: opts}
	s.registerRoutes()
	var h http.Handler = s.mux
	if opts.Middleware != nil {
		// A middleware returning a nil (or typed-nil) handler must not
		// turn every request into a nil-handler panic; fall back to the
		// unfiltered mux.
		if wrapped := opts.Middleware(h); !isNilHandler(wrapped) {
			h = wrapped
		}
	}
	s.handler = h
	return s
}

func isNilHandler(h any) bool {
	if h == nil {
		return true
	}
	rv := reflect.ValueOf(h)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

func Mount(mux *http.ServeMux, hub *payments.PaymentHub, opts MountOptions) (srv *Server, err error) {
	if mux == nil {
		return nil, fmt.Errorf("mux is required")
	}
	if hub == nil {
		return nil, fmt.Errorf("hub is required")
	}
	if err := routes.ValidatePrefix(opts.Prefix); err != nil {
		return nil, err
	}
	srv = NewServerWithOptions(hub, ServerOptions{
		Middleware: opts.Middleware, MaxRequestBodyBytes: opts.MaxRequestBodyBytes,
		WebhookTenantID: opts.WebhookTenantID,
	})
	prefix := routes.NormalizePrefix(opts.Prefix)
	// ServeMux panics on duplicate/conflicting patterns. Mount returns an error
	// deliberately, so convert that panic instead of taking down the host app.
	defer func() {
		if rec := recover(); rec != nil {
			srv, err = nil, fmt.Errorf("mount prefix %q failed: %v", prefix, rec)
		}
	}()
	if prefix == "" {
		mux.Handle("/", srv)
	} else {
		mux.Handle(prefix+"/", http.StripPrefix(prefix, srv))
	}
	return srv, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if w == nil || r == nil {
		return
	}
	if r.URL == nil {
		r.URL = &url.URL{}
	}
	if s == nil || s.Hub == nil || isNilHandler(s.Hub.Store) || s.Hub.Engine == nil ||
		s.Hub.Ledger == nil || s.Hub.Audit == nil || s.Hub.Reconcile == nil {
		writeError(w, http.StatusServiceUnavailable, "payment server is not configured")
		return
	}
	// Financial responses must never be cached; nosniff prevents MIME confusion.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	handler := s.handler
	if handler == nil {
		handler = s.mux
	}
	if handler == nil {
		writeError(w, http.StatusServiceUnavailable, "payment server is not configured")
		return
	}
	handler.ServeHTTP(w, r)
}

// decodeJSON decodes a bounded JSON request body. It writes the error response
// itself and reports whether decoding succeeded.
func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		writeError(w, http.StatusBadRequest, "JSON body required")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.opts.MaxRequestBodyBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeDecodeError(w, err)
		return false
	}
	// Duplicate object keys (compared case-insensitively, matching Go's
	// field folding) are ambiguous for financial fields: proxies and the
	// decoder can disagree on which value won. Reject them outright.
	if err := rejectDuplicateKeys(raw); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	// Unknown fields are almost always a misspelled field name; accepting them
	// would turn a payment request into a valid-looking zero-value operation.
	dec.DisallowUnknownFields()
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

// rejectDuplicateKeys scans JSON tokens iteratively for duplicate keys
// within any one object. Syntax errors are ignored here (the strict decode
// that follows reports them); token count and nesting depth are bounded so
// a payload of 500k '[' cannot exhaust the stack or loop forever.
func rejectDuplicateKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	type frame struct {
		object       bool
		expectingKey bool
		keys         map[string]bool
	}
	var stack []frame
	steps := 0
	valueDone := func() {
		if len(stack) > 0 && stack[len(stack)-1].object {
			stack[len(stack)-1].expectingKey = true
		}
	}
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil // the real decode below reports syntax errors
		}
		steps++
		if steps > 1_000_000 {
			return errors.New("invalid JSON body: too many tokens")
		}
		switch t := tok.(type) {
		case json.Delim:
			switch t {
			case '{':
				if len(stack) > 10000 {
					return errors.New("invalid JSON body: nesting too deep")
				}
				stack = append(stack, frame{object: true, expectingKey: true, keys: map[string]bool{}})
			case '[':
				if len(stack) > 10000 {
					return errors.New("invalid JSON body: nesting too deep")
				}
				stack = append(stack, frame{})
			case '}', ']':
				if len(stack) == 0 {
					return nil
				}
				stack = stack[:len(stack)-1]
				valueDone()
			}
		case string:
			if len(stack) > 0 && stack[len(stack)-1].object && stack[len(stack)-1].expectingKey {
				top := &stack[len(stack)-1]
				lower := strings.ToLower(t)
				if top.keys[lower] {
					return fmt.Errorf("invalid JSON body: duplicate key %q", t)
				}
				top.keys[lower] = true
				top.expectingKey = false
			} else {
				valueDone()
			}
		default:
			valueDone()
		}
	}
}

// readWebhookBody reads a bounded raw webhook body for signature verification.
func (s *Server) readWebhookBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if r.Body == nil {
		writeError(w, http.StatusBadRequest, "request body required")
		return nil, false
	}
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
	if errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "JSON body required")
		return
	}
	writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
}

// providerStatus maps upstream failures to gateway status codes so callers can
// distinguish "your request was invalid" from "the payment provider failed".
func providerStatus(err error) int {
	if errors.Is(err, engine.ErrProviderUnavailable) {
		return http.StatusServiceUnavailable
	}
	if errors.Is(err, engine.ErrOperationPending) || errors.Is(err, engine.ErrIdempotencyConflict) {
		return http.StatusConflict
	}
	var pe *gateway.ProviderError
	if !errors.As(err, &pe) {
		var transportErr *url.Error
		if errors.As(err, &transportErr) {
			if transportErr.Timeout() {
				return http.StatusGatewayTimeout
			}
			return http.StatusBadGateway
		}
		return 0
	}
	if pe.StatusCode == http.StatusRequestTimeout || pe.StatusCode == http.StatusGatewayTimeout {
		return http.StatusGatewayTimeout
	}
	return http.StatusBadGateway
}

type authenticatedKey struct{}

type principal struct {
	tenantID   string
	allTenants bool
}

// WithAuthenticated grants access to all tenants. Use it from trusted middleware
// after authenticating an administrator or a service with equivalent privileges.
func WithAuthenticated(r *http.Request) *http.Request {
	if r == nil {
		return nil
	}
	return r.WithContext(context.WithValue(r.Context(), authenticatedKey{}, principal{allTenants: true}))
}

// WithAuthenticatedTenant grants access only to the authenticated tenant.
// Middleware must derive the tenant from a trusted identity.
func WithAuthenticatedTenant(r *http.Request, tenantID string) *http.Request {
	if r == nil {
		return nil
	}
	return r.WithContext(context.WithValue(r.Context(), authenticatedKey{}, principal{tenantID: strings.TrimSpace(tenantID)}))
}

// strictQuery validates a request's query parameters against an allowlist:
// unknown keys (the classic ?statsu= typo that silently drops a filter),
// duplicate keys, are 400s with the closest known key suggested. Returned
// values are trimmed.
func strictQuery(w http.ResponseWriter, r *http.Request, allowed ...string) (url.Values, bool) {
	raw := r.URL.Query()
	allowedSet := make(map[string]bool, len(allowed))
	sorted := make([]string, 0, len(allowed))
	for _, name := range allowed {
		if !allowedSet[name] {
			allowedSet[name] = true
			sorted = append(sorted, name)
		}
	}
	for key, vals := range raw {
		if len(vals) > 1 {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("duplicate query parameter %q", key))
			return nil, false
		}
		if !allowedSet[key] {
			msg := fmt.Sprintf("unknown query parameter %q", key)
			if suggestion := normalize.Closest(key, sorted); suggestion != "" {
				msg += fmt.Sprintf(" (did you mean %q?)", suggestion)
			}
			writeError(w, http.StatusBadRequest, msg)
			return nil, false
		}
	}
	trimmed := make(url.Values, len(raw))
	for key, vals := range raw {
		trimmed.Set(key, strings.TrimSpace(vals[0]))
	}
	return trimmed, true
}

// List pagination bounds: list endpoints used to dump entire tables.
const (
	defaultListLimit = 100
	maxListLimit     = 1000
)

// pageParams parses and validates ?limit=&offset= against the list bounds.
func pageParams(w http.ResponseWriter, q url.Values) (limit, offset int, ok bool) {
	limit = defaultListLimit
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxListLimit {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("limit must be an integer between 1 and %d", maxListLimit))
			return 0, 0, false
		}
		limit = n
	}
	if raw := q.Get("offset"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "offset must be a non-negative integer")
			return 0, 0, false
		}
		offset = n
	}
	return limit, offset, true
}

// validCurrencyParam canonicalizes a currency query value: empty means KES,
// anything else must be a three-letter code, so a typo like USDD is a 400
// instead of a vacuous balanced trial balance.
func validCurrencyParam(raw string) (string, bool) {
	cur := strings.ToUpper(strings.TrimSpace(raw))
	if cur == "" {
		return "KES", true
	}
	if len(cur) != 3 {
		return "", false
	}
	for _, r := range cur {
		if r < 'A' || r > 'Z' {
			return "", false
		}
	}
	return cur, true
}

func (s *Server) authorizeAPI(w http.ResponseWriter, r *http.Request) bool {
	if p, ok := r.Context().Value(authenticatedKey{}).(principal); ok {
		if p.allTenants || p.tenantID != "" {
			return true
		}
		writeError(w, http.StatusForbidden, "tenant access denied")
		return false
	}
	token := s.Hub.APIAuthToken
	if token == "" {
		if s.Hub.AllowUnauthenticatedMutations {
			return true
		}
		writeError(w, http.StatusServiceUnavailable, "financial endpoints require Config.APIAuthToken or host middleware")
		return false
	}
	scheme, provided, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if strings.EqualFold(scheme, "Bearer") && gateway.VerifySharedSecret(token, provided) {
		return true
	}
	w.Header().Set("WWW-Authenticate", "Bearer")
	writeError(w, http.StatusUnauthorized, "unauthorized")
	return false
}

func authorizeTenant(w http.ResponseWriter, r *http.Request, tenantID string) bool {
	if tenantID == "" {
		writeError(w, http.StatusBadRequest, "tenant_id is required")
		return false
	}
	if p, ok := r.Context().Value(authenticatedKey{}).(principal); ok && !p.allTenants && p.tenantID != tenantID {
		writeError(w, http.StatusForbidden, "tenant access denied")
		return false
	}
	return true
}

func (s *Server) authorizeOperator(w http.ResponseWriter, r *http.Request) bool {
	if !s.authorizeAPI(w, r) {
		return false
	}
	if p, ok := r.Context().Value(authenticatedKey{}).(principal); ok && !p.allTenants {
		writeError(w, http.StatusForbidden, "operator access required")
		return false
	}
	return true
}

// requireTenant validates the query string strictly (tenant_id plus any
// handler-specific parameters), then enforces API + tenant authorization.
func (s *Server) requireTenant(w http.ResponseWriter, r *http.Request, extraAllowed ...string) (string, url.Values, bool) {
	q, ok := strictQuery(w, r, append([]string{"tenant_id"}, extraAllowed...)...)
	if !ok {
		return "", nil, false
	}
	tenantID := q.Get("tenant_id")
	if !s.authorizeAPI(w, r) || !authorizeTenant(w, r, tenantID) {
		return "", nil, false
	}
	return tenantID, q, true
}

func (s *Server) decodeTenantJSON(w http.ResponseWriter, r *http.Request, dst any, tenantID *string) bool {
	if !s.decodeJSON(w, r, dst) {
		return false
	}
	*tenantID = strings.TrimSpace(*tenantID)
	return authorizeTenant(w, r, *tenantID)
}

func getOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeError(w, http.StatusMethodNotAllowed, "GET required")
			return
		}
		next(w, r)
	}
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc(routes.PathHealth, getOnly(s.handleHealth))
	s.mux.HandleFunc(routes.PathRoutes, getOnly(s.handleRoutes))
	s.mux.HandleFunc(routes.PathPaymentsSTK, s.handleSTKPush)
	s.mux.HandleFunc(routes.PathPaymentsCard, s.handleCardInit)
	s.mux.HandleFunc(routes.PathPayments, getOnly(s.handlePaymentsList))
	s.mux.HandleFunc(routes.PathPayments+"/", s.handlePaymentItem)

	s.mux.HandleFunc(routes.PathInvoices, s.handleInvoices)
	s.mux.HandleFunc(routes.PathInvoices+"/", getOnly(s.handleInvoiceItem))

	s.mux.HandleFunc(routes.PathPayoutsB2C, s.handleB2CPayout)
	s.mux.HandleFunc(routes.PathPayouts, getOnly(s.handlePayoutsList))

	s.mux.HandleFunc(routes.PathLedgerJournals, getOnly(s.handleLedgerJournals))
	s.mux.HandleFunc(routes.PathLedgerBalance, getOnly(s.handleLedgerBalance))
	s.mux.HandleFunc(routes.PathLedgerTrialBal, getOnly(s.handleLedgerTrialBalance))

	s.mux.HandleFunc(routes.PathReconcile, s.handleReconcile)
	s.mux.HandleFunc(routes.PathWebhookMpesaSTK, s.handleMpesaSTKWebhook)
	s.mux.HandleFunc(routes.PathWebhookCard, s.handleCardWebhook)

	s.mux.HandleFunc(routes.PathAudit, getOnly(s.handleAuditList))
	s.mux.HandleFunc(routes.PathAuditVerify, getOnly(s.handleAuditVerify))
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
	q, ok := strictQuery(w, r, "category")
	if !ok {
		return
	}
	list, err := routes.ResolvePredefined(q.Get("category"))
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
	if !s.authorizeAPI(w, r) {
		return
	}
	var req engine.STKPushRequest
	if !s.decodeTenantJSON(w, r, &req, &req.TenantID) {
		return
	}
	pi, err := s.Hub.Engine.InitiateSTKPush(r.Context(), req)
	if err != nil {
		status := providerStatus(err)
		if status == 0 {
			status = http.StatusBadRequest
			if errors.Is(err, money.ErrInvalidAmount) || errors.Is(err, money.ErrInvalidKenyanPhone) {
				status = http.StatusUnprocessableEntity
			}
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
	if !s.authorizeAPI(w, r) {
		return
	}
	var req engine.CardInitRequest
	if !s.decodeTenantJSON(w, r, &req, &req.TenantID) {
		return
	}
	pi, err := s.Hub.Engine.InitiateCardCheckout(r.Context(), req)
	if err != nil {
		status := providerStatus(err)
		if status == 0 {
			status = http.StatusBadRequest
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, pi)
}

func (s *Server) handlePaymentsList(w http.ResponseWriter, r *http.Request) {
	tenantID, q, ok := s.requireTenant(w, r, "status", "rail", "limit", "offset")
	if !ok {
		return
	}
	limit, offset, ok := pageParams(w, q)
	if !ok {
		return
	}
	status, err := store.NormalizeStatus(q.Get("status"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rail, err := store.NormalizeRail(q.Get("rail"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if q.Get("rail") == "" {
		rail = "" // empty query means no rail filter, not the M-Pesa default
	}
	list, err := s.Hub.Store.ListPayments(r.Context(), store.Filter{
		TenantID: tenantID,
		Status:   status,
		Rail:     rail,
		Limit:    limit,
		Offset:   offset,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"payments": list, "limit": limit, "offset": offset, "count": len(list)})
}

func (s *Server) handlePaymentItem(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, routes.PathPayments+"/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		writeError(w, http.StatusBadRequest, "payment id required")
		return
	}
	tenantID, _, ok := s.requireTenant(w, r)
	if !ok {
		return
	}
	if len(parts) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		pi, err := s.Hub.Store.GetPayment(r.Context(), tenantID, parts[0])
		if err != nil {
			writeLookupError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, pi)
		return
	}
	if len(parts) == 1 {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	if len(parts) == 2 && parts[1] == "refund" && r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "POST required")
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
		if bodyTenant := strings.TrimSpace(body.TenantID); bodyTenant != "" && bodyTenant != tenantID {
			writeError(w, http.StatusBadRequest, "conflicting tenant_id in query and body")
			return
		}
		if strings.TrimSpace(body.Reason) == "" {
			writeError(w, http.StatusBadRequest, "reason is required for a refund")
			return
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
	case http.MethodGet, http.MethodHead:
		tenantID, q, ok := s.requireTenant(w, r, "limit", "offset")
		if !ok {
			return
		}
		limit, offset, ok := pageParams(w, q)
		if !ok {
			return
		}
		list, err := s.Hub.Store.ListInvoices(r.Context(), store.Filter{TenantID: tenantID, Limit: limit, Offset: offset})
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"invoices": list, "limit": limit, "offset": offset, "count": len(list)})
	case http.MethodPost:
		if !s.authorizeAPI(w, r) {
			return
		}
		var req engine.CreateInvoiceRequest
		if !s.decodeTenantJSON(w, r, &req, &req.TenantID) {
			return
		}
		inv, err := s.Hub.Engine.CreateInvoice(r.Context(), req)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, inv)
	default:
		w.Header().Set("Allow", "GET, HEAD, POST")
		writeError(w, http.StatusMethodNotAllowed, "GET or POST required")
	}
}

func (s *Server) handleInvoiceItem(w http.ResponseWriter, r *http.Request) {
	tenantID, _, ok := s.requireTenant(w, r)
	if !ok {
		return
	}
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, routes.PathInvoices+"/"), "/")
	if id == "" || strings.Contains(id, "/") {
		writeError(w, http.StatusBadRequest, "invoice id required")
		return
	}
	inv, err := s.Hub.Store.GetInvoice(r.Context(), tenantID, id)
	if err != nil {
		writeLookupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, inv)
}

func (s *Server) handleB2CPayout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if !s.authorizeOperator(w, r) {
		return
	}
	var req engine.PayoutRequest
	if !s.decodeTenantJSON(w, r, &req, &req.TenantID) {
		return
	}
	po, err := s.Hub.Engine.InitiateB2CPayout(r.Context(), req)
	if err != nil {
		status := providerStatus(err)
		if status == 0 {
			status = http.StatusBadRequest
			if errors.Is(err, money.ErrInvalidAmount) || errors.Is(err, money.ErrInvalidKenyanPhone) {
				status = http.StatusUnprocessableEntity
			}
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, po)
}

func (s *Server) handlePayoutsList(w http.ResponseWriter, r *http.Request) {
	tenantID, q, ok := s.requireTenant(w, r, "limit", "offset")
	if !ok {
		return
	}
	limit, offset, ok := pageParams(w, q)
	if !ok {
		return
	}
	list, err := s.Hub.Store.ListPayouts(r.Context(), store.Filter{TenantID: tenantID, Limit: limit, Offset: offset})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"payouts": list, "limit": limit, "offset": offset, "count": len(list)})
}

func (s *Server) handleLedgerJournals(w http.ResponseWriter, r *http.Request) {
	tenantID, q, ok := s.requireTenant(w, r, "ref_id", "limit", "offset")
	if !ok {
		return
	}
	limit, offset, ok := pageParams(w, q)
	if !ok {
		return
	}
	list, err := s.Hub.Store.ListJournals(r.Context(), store.Filter{
		TenantID: tenantID, RefID: q.Get("ref_id"), Limit: limit, Offset: offset,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"journals": list, "limit": limit, "offset": offset, "count": len(list)})
}

func (s *Server) handleLedgerBalance(w http.ResponseWriter, r *http.Request) {
	tenantID, q, ok := s.requireTenant(w, r, "account", "currency")
	if !ok {
		return
	}
	account := q.Get("account")
	if account == "" {
		writeError(w, http.StatusBadRequest, "account is required")
		return
	}
	currency, currencyOK := validCurrencyParam(q.Get("currency"))
	if !currencyOK {
		writeError(w, http.StatusBadRequest, "currency must be a three-letter code such as KES")
		return
	}
	ab, err := s.Hub.Ledger.GetAccountBalance(r.Context(), tenantID, account, currency)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, store.ErrNotFound) {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ab)
}

func (s *Server) handleLedgerTrialBalance(w http.ResponseWriter, r *http.Request) {
	tenantID, q, ok := s.requireTenant(w, r, "currency")
	if !ok {
		return
	}
	currency, currencyOK := validCurrencyParam(q.Get("currency"))
	if !currencyOK {
		writeError(w, http.StatusBadRequest, "currency must be a three-letter code such as KES")
		return
	}
	tb, err := s.Hub.Ledger.GetTrialBalance(r.Context(), tenantID, currency)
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
	if !s.authorizeAPI(w, r) {
		return
	}
	var body struct {
		TenantID string                    `json:"tenant_id"`
		Provider string                    `json:"provider"`
		Lines    []reconcile.StatementLine `json:"lines"`
	}
	if !s.decodeTenantJSON(w, r, &body, &body.TenantID) {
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
	if s.Hub.PaystackWebhook != nil {
		tenantID, ok := s.webhookTenant(w, r)
		if !ok {
			return
		}
		payment, replayed, err := s.Hub.HandlePaystackCallback(r.Context(), tenantID, raw,
			strings.Join(r.Header.Values("Paystack-Signature"), ","), r.Header.Get("X-Paystack-Signature"))
		if err != nil {
			if errors.Is(err, gateway.ErrInvalidWebhookSignature) {
				writeError(w, http.StatusUnauthorized, gateway.ErrInvalidWebhookSignature.Error())
				return
			}
			writeError(w, railStatus(err), err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"received": true, "processed": payment != nil, "replayed": replayed})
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
	writeJSON(w, http.StatusOK, map[string]any{
		"received": true, "processed": false,
		"note": "signature verified for generic card gateway",
		"at":   time.Now().UTC(),
	})
}

func (s *Server) handleAuditList(w http.ResponseWriter, r *http.Request) {
	tenantID, q, ok := s.requireTenant(w, r, "limit", "offset")
	if !ok {
		return
	}
	limit, offset, ok := pageParams(w, q)
	if !ok {
		return
	}
	list, err := s.Hub.Audit.List(r.Context(), store.Filter{TenantID: tenantID, Limit: limit, Offset: offset})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": list, "limit": limit, "offset": offset, "count": len(list)})
}

func (s *Server) handleAuditVerify(w http.ResponseWriter, r *http.Request) {
	tenantID, _, ok := s.requireTenant(w, r)
	if !ok {
		return
	}
	ver, err := s.Hub.Audit.VerifyChain(r.Context(), tenantID)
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
	if !s.authorizeAPI(w, r) {
		return
	}
	if !s.Hub.AllowUnauthenticatedMutations || !s.Hub.AllowUnauthenticatedWebhooks {
		writeError(w, http.StatusNotFound, "verification runs are available in development mode")
		return
	}
	var body struct {
		TenantID string `json:"tenant_id"`
	}
	if !s.decodeJSON(w, r, &body) {
		return
	}
	if p, ok := r.Context().Value(authenticatedKey{}).(principal); ok && !p.allTenants && !authorizeTenant(w, r, strings.TrimSpace(body.TenantID)) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	rep, err := verify.RunMock(ctx, strings.TrimSpace(body.TenantID), s.Hub, func(hub *payments.PaymentHub) http.Handler { return NewServer(hub) })
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleUI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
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
	// Encode before committing headers so an unencodable payload never results
	// in a 200 response with a truncated body.
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(payload); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"failed to encode response"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func writeError(w http.ResponseWriter, status int, msg string) {
	switch status {
	case http.StatusInternalServerError:
		msg = "internal server error"
	case http.StatusBadGateway:
		msg = "payment provider request failed"
	case http.StatusGatewayTimeout:
		msg = "payment provider request timed out"
	case http.StatusConflict:
		// Recovery identifiers remain visible through authorized payment listings.
		if strings.HasPrefix(msg, engine.ErrOperationPending.Error()) {
			msg = engine.ErrOperationPending.Error()
		}
	}
	writeJSON(w, status, map[string]any{"error": msg})
}

func writeLookupError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, store.ErrNotFound.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "")
}
