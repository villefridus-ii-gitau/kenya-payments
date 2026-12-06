package engine

import (
	"context"
	"errors"
	"strings"

	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
)

// B2CHakikisha looks up a recipient's registered M-Pesa name.
func (e *Engine) B2CHakikisha(ctx context.Context, req gateway.B2CHakikishaRequest) (*gateway.B2CHakikishaResponse, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	req.TenantID = strings.TrimSpace(req.TenantID)
	if req.TenantID == "" {
		return nil, errors.New("tenant_id is required")
	}
	if isNil(e.caps.Hakikisha) {
		return nil, gateway.ErrHakikishaUnavailable
	}
	res, err := e.caps.Hakikisha.B2CHakikisha(ctx, req)
	if err == nil && res == nil {
		return nil, errors.New("provider returned no Hakikisha response")
	}
	return res, err
}

// B2BHakikisha looks up the organization registered for a till or shortcode.
func (e *Engine) B2BHakikisha(ctx context.Context, req gateway.B2BHakikishaRequest) (*gateway.B2BHakikishaResponse, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	req.TenantID = strings.TrimSpace(req.TenantID)
	if req.TenantID == "" {
		return nil, errors.New("tenant_id is required")
	}
	if isNil(e.caps.Hakikisha) {
		return nil, gateway.ErrHakikishaUnavailable
	}
	res, err := e.caps.Hakikisha.B2BHakikisha(ctx, req)
	if err == nil && res == nil {
		return nil, errors.New("provider returned no Hakikisha response")
	}
	return res, err
}
