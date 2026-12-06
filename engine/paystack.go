package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/money"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
)

// HandlePaystackCharge applies a charge after the caller verifies its signature.
func (e *Engine) HandlePaystackCharge(ctx context.Context, tenantID string, raw []byte) (*store.PaymentIntent, bool, error) {
	if err := e.ready(); err != nil {
		return nil, false, err
	}
	ctx = ctxOrBackground(ctx)
	charge, err := gateway.ParsePaystackCharge(raw)
	if err != nil || charge == nil {
		return nil, false, err
	}
	tenantID = strings.TrimSpace(tenantID)
	if e.caps.Production && tenantID == "" {
		return nil, false, fmt.Errorf("Paystack settlement requires a tenant")
	}
	return updateWebhook(e, ctx, func(ctx context.Context) (*store.PaymentIntent, bool, error) {
		payment, err := e.store.GetPaymentByCheckoutRequestID(ctx, charge.Reference)
		if err != nil {
			return nil, false, err
		}
		if payment == nil || payment.Provider != "paystack" || payment.Rail != store.RailCard || tenantID != "" && tenantID != payment.TenantID {
			return nil, false, store.ErrNotFound
		}
		if payment.AmountCents != charge.AmountCents || !strings.EqualFold(payment.Currency, charge.Currency) {
			return nil, false, money.ErrAmountMismatch
		}
		if payment.ExternalRef == charge.Reference && payment.PaidAt != nil {
			return payment, true, nil
		}
		if err := e.settlePayment(ctx, payment, charge.Reference); err != nil {
			return nil, false, err
		}
		return payment, false, nil
	})
}
