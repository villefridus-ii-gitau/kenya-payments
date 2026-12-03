package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/money"
)

func (s *Server) authorizeHakikisha(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return false
	}
	// Personal data requires an operator even when other development routes
	// allow unauthenticated access.
	if _, hasPrincipal := r.Context().Value(authenticatedKey{}).(principal); !hasPrincipal && s.Hub.APIAuthToken == "" {
		writeError(w, http.StatusServiceUnavailable, "Hakikisha requires Config.APIAuthToken or operator middleware")
		return false
	}
	return s.authorizeOperator(w, r)
}

func (s *Server) handleB2CHakikisha(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeHakikisha(w, r) {
		return
	}
	var req gateway.B2CHakikishaRequest
	if !s.decodeTenantJSON(w, r, &req, &req.TenantID) {
		return
	}
	res, err := s.Hub.Engine.B2CHakikisha(r.Context(), req)
	if err != nil {
		writeHakikishaError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleB2BHakikisha(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeHakikisha(w, r) {
		return
	}
	var req gateway.B2BHakikishaRequest
	if !s.decodeTenantJSON(w, r, &req, &req.TenantID) {
		return
	}
	res, err := s.Hub.Engine.B2BHakikisha(r.Context(), req)
	if err != nil {
		writeHakikishaError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func writeHakikishaError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, gateway.ErrHakikishaUnavailable):
		writeError(w, http.StatusServiceUnavailable, gateway.ErrHakikishaUnavailable.Error())
	case errors.Is(err, money.ErrInvalidKenyanPhone):
		writeError(w, http.StatusUnprocessableEntity, money.ErrInvalidKenyanPhone.Error())
	case errors.Is(err, gateway.ErrInvalidHakikishaIdentifier):
		writeError(w, http.StatusUnprocessableEntity, gateway.ErrInvalidHakikishaIdentifier.Error())
	case errors.Is(err, context.DeadlineExceeded) || providerStatus(err) == http.StatusGatewayTimeout:
		writeError(w, http.StatusGatewayTimeout, "Hakikisha provider timed out")
	default:
		writeError(w, http.StatusBadGateway, "Hakikisha provider did not return a verified recipient")
	}
}
