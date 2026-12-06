package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/engine"
	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/money"
	"github.com/villefridus-ii-gitau/kenya-payments/routes"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
)

func (s *Server) registerRailRoutes() {
	s.mux.HandleFunc(routes.PathMpesaSTKQuery, s.handleMpesaSTKQuery)
	s.mux.HandleFunc(routes.PathMpesaC2BRegister, s.handleMpesaC2BRegister)
	s.mux.HandleFunc(routes.PathMpesaC2BSimulate, s.handleMpesaC2BSimulate)
	s.mux.HandleFunc(routes.PathMpesaB2B, s.handleMpesaB2B)
	s.mux.HandleFunc(routes.PathMpesaReversal, s.handleMpesaReversal)
	s.mux.HandleFunc(routes.PathProviderOperations, getOnly(s.handleProviderOperation))
	s.mux.HandleFunc(routes.PathMpesaStatus, s.handleMpesaStatus)
	s.mux.HandleFunc(routes.PathMpesaBalance, s.handleMpesaBalance)
	s.mux.HandleFunc(routes.PathMpesaB2CHakikisha, s.handleB2CHakikisha)
	s.mux.HandleFunc(routes.PathMpesaB2BHakikisha, s.handleB2BHakikisha)
	s.mux.HandleFunc(routes.PathAirtelSTK, s.handleAirtelSTK)
	s.mux.HandleFunc(routes.PathAirtelPayout, s.handleAirtelPayout)
	s.mux.HandleFunc(routes.PathAirtelRefund, s.handleAirtelRefund)
	s.mux.HandleFunc(routes.PathAirtelStatus, s.handleAirtelStatus)
	s.mux.HandleFunc(routes.PathAirtelBalance, s.handleAirtelBalance)
	s.mux.HandleFunc(routes.PathWebhookMpesaC2B, s.handleMpesaC2BWebhook)
	s.mux.HandleFunc(routes.PathWebhookMpesaB2C, s.handleMpesaB2CWebhook)
	s.mux.HandleFunc(routes.PathWebhookMpesaB2B, s.handleMpesaB2BWebhook)
	s.mux.HandleFunc(routes.PathWebhookMpesaRev, s.handleMpesaReversalWebhook)
	s.mux.HandleFunc(routes.PathWebhookAirtel, s.handleAirtelWebhook)
}

// authorizedMpesa applies the optional shared-secret/HMAC gate to every M-Pesa
// webhook, not just STK callbacks.
func (s *Server) authorizedMpesa(w http.ResponseWriter, r *http.Request, raw []byte) bool {
	secret := s.Hub.MpesaWebhookSecret
	if secret == "" {
		if s.Hub.AllowUnauthenticatedWebhooks {
			return true // explicit local-development opt-out only
		}
		writeError(w, http.StatusServiceUnavailable, "M-Pesa webhook secret is not configured; webhooks are disabled")
		return false
	}
	if sig := r.Header.Get("X-KP-Webhook-Signature"); sig != "" {
		if !gateway.VerifyCardWebhookSignature(secret, raw, sig) {
			writeError(w, http.StatusUnauthorized, "invalid webhook HMAC signature")
			return false
		}
		return true
	}
	if !gateway.VerifySharedSecret(secret, r.Header.Get("X-KP-Webhook-Token")) {
		writeError(w, http.StatusUnauthorized, "invalid webhook shared token")
		return false
	}
	return true
}

func railStatus(err error) int {
	if status := providerStatus(err); status != 0 {
		return status
	}
	if errors.Is(err, money.ErrInvalidAmount) || errors.Is(err, money.ErrInvalidKenyanPhone) || errors.Is(err, money.ErrAmountMismatch) {
		return http.StatusUnprocessableEntity
	}
	if errors.Is(err, store.ErrNotFound) {
		return http.StatusNotFound
	}
	return http.StatusBadRequest
}

func (s *Server) handleMpesaSTKQuery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if !s.authorizeAPI(w, r) {
		return
	}
	var body struct {
		TenantID          string `json:"tenant_id"`
		CheckoutRequestID string `json:"checkout_request_id"`
	}
	if !s.decodeTenantJSON(w, r, &body, &body.TenantID) {
		return
	}
	res, err := s.Hub.Engine.QuerySTKPush(r.Context(), body.TenantID, body.CheckoutRequestID)
	if err != nil {
		writeError(w, railStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleMpesaC2BRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if !s.authorizeOperator(w, r) {
		return
	}
	var req gateway.C2BRegisterRequest
	if !s.decodeTenantJSON(w, r, &req, &req.TenantID) {
		return
	}
	res, err := s.Hub.Engine.RegisterC2BURLs(r.Context(), req)
	if err != nil {
		writeError(w, railStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) handleMpesaC2BSimulate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if !s.authorizeOperator(w, r) {
		return
	}
	var req gateway.C2BSimulateRequest
	if !s.decodeTenantJSON(w, r, &req, &req.TenantID) {
		return
	}
	res, err := s.Hub.Engine.SimulateC2B(r.Context(), req)
	if err != nil {
		writeError(w, railStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) handleMpesaB2B(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if !s.authorizeOperator(w, r) {
		return
	}
	var req gateway.B2BRequest
	if !s.decodeTenantJSON(w, r, &req, &req.TenantID) {
		return
	}
	res, err := s.Hub.Engine.InitiateB2B(r.Context(), req)
	if err != nil {
		writeOperationError(w, err)
		return
	}
	if res == nil {
		writeError(w, http.StatusInternalServerError, "")
		return
	}
	if res.Status == string(store.StatusPending) {
		writeJSON(w, http.StatusAccepted, res)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) handleMpesaReversal(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if !s.authorizeAPI(w, r) {
		return
	}
	var req gateway.ReversalRequest
	if !s.decodeTenantJSON(w, r, &req, &req.TenantID) {
		return
	}
	res, err := s.Hub.Engine.ReversePayment(r.Context(), req)
	if err != nil {
		writeOperationError(w, err)
		return
	}
	if res == nil {
		writeError(w, http.StatusInternalServerError, "")
		return
	}
	if res.PendingReversalID != "" {
		writeJSON(w, http.StatusAccepted, res)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleProviderOperation(w http.ResponseWriter, r *http.Request) {
	tenantID, q, ok := s.requireTenant(w, r, "operation_id")
	if !ok {
		return
	}
	id := q.Get("operation_id")
	if strings.TrimSpace(id) == "" {
		writeError(w, http.StatusBadRequest, "operation_id is required")
		return
	}
	op, err := s.Hub.Engine.GetProviderOperation(r.Context(), tenantID, id)
	if err != nil {
		if errors.Is(err, engine.ErrProviderUnavailable) {
			writeError(w, http.StatusServiceUnavailable, engine.ErrProviderUnavailable.Error())
			return
		}
		writeLookupError(w, err)
		return
	}
	if op == nil {
		writeError(w, http.StatusInternalServerError, "")
		return
	}
	value := *op
	value.RequestHash = ""
	writeJSON(w, http.StatusOK, value)
}

func writeOperationError(w http.ResponseWriter, err error) {
	var pending *engine.OperationPendingError
	if errors.As(err, &pending) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": engine.ErrOperationPending.Error(), "operation_id": pending.OperationID})
		return
	}
	writeError(w, railStatus(err), err.Error())
}

func (s *Server) handleMpesaStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if !s.authorizeOperator(w, r) {
		return
	}
	var req gateway.TransactionStatusRequest
	if !s.decodeTenantJSON(w, r, &req, &req.TenantID) {
		return
	}
	res, err := s.Hub.Engine.TransactionStatus(r.Context(), req)
	if err != nil {
		writeError(w, railStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleMpesaBalance(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if !s.authorizeOperator(w, r) {
		return
	}
	var req gateway.AccountBalanceRequest
	if !s.decodeTenantJSON(w, r, &req, &req.TenantID) {
		return
	}
	res, err := s.Hub.Engine.AccountBalance(r.Context(), req)
	if err != nil {
		writeError(w, railStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleAirtelSTK(w http.ResponseWriter, r *http.Request) {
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
	req.Rail = store.RailAirtelMoney
	pi, err := s.Hub.Engine.InitiateSTKPush(r.Context(), req)
	if err != nil {
		writeError(w, railStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, pi)
}

func (s *Server) handleAirtelPayout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if !s.authorizeOperator(w, r) {
		return
	}
	var req gateway.AirtelPayoutRequest
	if !s.decodeTenantJSON(w, r, &req, &req.TenantID) {
		return
	}
	po, err := s.Hub.Engine.InitiateAirtelPayout(r.Context(), req)
	if err != nil {
		writeError(w, railStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, po)
}

func (s *Server) handleAirtelRefund(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if !s.authorizeAPI(w, r) {
		return
	}
	var req gateway.AirtelRefundRequest
	if !s.decodeTenantJSON(w, r, &req, &req.TenantID) {
		return
	}
	pi, err := s.Hub.Engine.RefundAirtel(r.Context(), req)
	if err != nil {
		writeOperationError(w, err)
		return
	}
	if pi == nil {
		writeError(w, http.StatusInternalServerError, "")
		return
	}
	if pi.PendingReversalID != "" {
		writeJSON(w, http.StatusAccepted, pi)
		return
	}
	writeJSON(w, http.StatusOK, pi)
}

func (s *Server) handleAirtelStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if !s.authorizeOperator(w, r) {
		return
	}
	var body struct {
		TenantID      string `json:"tenant_id"`
		MSISDN        string `json:"msisdn"`
		TransactionID string `json:"transaction_id"`
	}
	if !s.decodeTenantJSON(w, r, &body, &body.TenantID) {
		return
	}
	res, err := s.Hub.Engine.QueryAirtelTransaction(r.Context(), body.TenantID, body.MSISDN, body.TransactionID)
	if err != nil {
		writeError(w, railStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleAirtelBalance(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if !s.authorizeOperator(w, r) {
		return
	}
	var body struct {
		TenantID string `json:"tenant_id"`
		MSISDN   string `json:"msisdn"`
	}
	if !s.decodeTenantJSON(w, r, &body, &body.TenantID) {
		return
	}
	res, err := s.Hub.Engine.QueryAirtelBalance(r.Context(), body.TenantID, body.MSISDN)
	if err != nil {
		writeError(w, railStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleMpesaC2BWebhook(w http.ResponseWriter, r *http.Request) {
	s.handleRailCallback(w, r, func(tenantID string, raw []byte) (any, bool, error) {
		return s.Hub.Engine.HandleC2BCallback(r.Context(), tenantID, raw)
	})
}

func (s *Server) handleMpesaB2CWebhook(w http.ResponseWriter, r *http.Request) {
	s.handleRailCallback(w, r, func(tenantID string, raw []byte) (any, bool, error) {
		payout, replayed, err := s.Hub.Engine.HandleB2CResult(r.Context(), tenantID, raw)
		if errors.Is(err, store.ErrNotFound) {
			operation, replayed, err := s.handleB2BResult(r, tenantID, raw)
			if errors.Is(err, store.ErrNotFound) {
				return s.Hub.Engine.HandleReversalResult(r.Context(), tenantID, raw)
			}
			return operation, replayed, err
		}
		return payout, replayed, err
	})
}

func (s *Server) handleMpesaB2BWebhook(w http.ResponseWriter, r *http.Request) {
	s.handleRailCallback(w, r, func(tenantID string, raw []byte) (any, bool, error) {
		return s.handleB2BResult(r, tenantID, raw)
	})
}

func (s *Server) handleB2BResult(r *http.Request, tenantID string, raw []byte) (*store.ProviderOperation, bool, error) {
	op, replayed, err := s.Hub.Engine.HandleB2BResult(r.Context(), tenantID, raw)
	if op != nil {
		value := *op
		value.RequestHash = ""
		op = &value
	}
	return op, replayed, err
}

func (s *Server) handleMpesaReversalWebhook(w http.ResponseWriter, r *http.Request) {
	s.handleRailCallback(w, r, func(tenantID string, raw []byte) (any, bool, error) {
		return s.Hub.Engine.HandleReversalResult(r.Context(), tenantID, raw)
	})
}

func (s *Server) handleAirtelWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	raw, ok := s.readWebhookBody(w, r)
	if !ok {
		return
	}
	sig := firstHeader(r, "X-Airtel-Signature", "X-Webhook-Signature", "X-KP-Webhook-Signature")
	if s.Hub.AirtelWebhookSecret == "" && s.Hub.AllowUnauthenticatedWebhooks {
		// Explicit local-development opt-out, mirroring authorizedMpesa:
		// unsigned Airtel callbacks are accepted only in this mode.
	} else if !gateway.VerifyAirtelWebhookSignature(s.Hub.AirtelWebhookSecret, raw, sig) {
		writeError(w, http.StatusUnauthorized, "invalid webhook HMAC signature")
		return
	}
	tenantID, ok := s.webhookTenant(w, r)
	if !ok {
		return
	}
	pi, replayed, err := s.Hub.Engine.HandleAirtelCallback(r.Context(), tenantID, raw)
	if err != nil {
		writeError(w, railStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"payment": pi, "replayed": replayed, "received_at": time.Now().UTC()})
}

func (s *Server) handleRailCallback(w http.ResponseWriter, r *http.Request, handle func(string, []byte) (any, bool, error)) {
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
	tenantID, ok := s.webhookTenant(w, r)
	if !ok {
		return
	}
	value, replayed, err := handle(tenantID, raw)
	if err != nil {
		writeError(w, railStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": value, "replayed": replayed})
}

func (s *Server) webhookTenant(w http.ResponseWriter, r *http.Request) (string, bool) {
	provided := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	if tenantID := strings.TrimSpace(s.opts.WebhookTenantID); tenantID != "" {
		if provided != "" && provided != tenantID {
			writeError(w, http.StatusForbidden, "webhook tenant does not match this mount")
			return "", false
		}
		return tenantID, true
	}
	if s.Hub.Production {
		writeError(w, http.StatusServiceUnavailable, "webhook requires a configured tenant")
		return "", false
	}
	return provided, true
}

func firstHeader(r *http.Request, names ...string) string {
	for _, name := range names {
		if v := r.Header.Get(name); v != "" {
			return v
		}
	}
	return ""
}
