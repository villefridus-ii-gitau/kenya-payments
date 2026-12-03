package engine

import (
	"context"
	"errors"
	"strings"

	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
)

// B2CHakikisha looks up a recipient's registered M-Pesa name.
func (e *Engine) B2CHakikisha(ctx context.Context, req gateway.B2CHakikishaRequest) (*gateway.B2CHakikishaResponse, error) {
	req.TenantID = strings.TrimSpace(req.TenantID)
	if req.TenantID == "" {
		return nil, errors.New("tenant_id is required")
	}
	if isNil(e.caps.Hakikisha) {
		return nil, gateway.ErrHakikishaUnavailable
	}
	return e.caps.Hakikisha.B2CHakikisha(ctx, req)
}

// B2BHakikisha looks up the organization registered for a till or shortcode.
func (e *Engine) B2BHakikisha(ctx context.Context, req gateway.B2BHakikishaRequest) (*gateway.B2BHakikishaResponse, error) {
	req.TenantID = strings.TrimSpace(req.TenantID)
	if req.TenantID == "" {
		return nil, errors.New("tenant_id is required")
	}
	if isNil(e.caps.Hakikisha) {
		return nil, gateway.ErrHakikishaUnavailable
	}
	return e.caps.Hakikisha.B2BHakikisha(ctx, req)
}
