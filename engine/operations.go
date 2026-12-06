package engine

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/money"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
)

var (
	// ErrOperationPending indicates that a provider dispatch has an unresolved outcome.
	ErrOperationPending = errors.New("provider operation is awaiting confirmation")
	// ErrIdempotencyConflict indicates reuse of a key for a different operation.
	ErrIdempotencyConflict = errors.New("idempotency key already belongs to a different operation")
	// ErrProviderUnavailable indicates the rail has no configured provider.
	ErrProviderUnavailable = errors.New("payment provider is not configured")
	// ErrNotConfigured indicates a method was called on a nil or
	// zero-value Engine instead of one built by New/NewWithCapabilities.
	ErrNotConfigured = errors.New("payment engine is not initialized")
)

// ready guards every exported method against nil/zero receivers: fields
// like caps/store are dereferenced throughout, so an uninitialized engine
// must fail with an error, never a panic.
func (e *Engine) ready() error {
	if e == nil || isNil(e.store) {
		return ErrNotConfigured
	}
	return nil
}

// ctxOrBackground keeps a nil context (a common caller mistake) from
// panicking in context.WithTimeout/WithoutCancel or database/sql.
func ctxOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// OperationPendingError gives callers the identifier to reconcile after an
// ambiguous dispatch. It matches ErrOperationPending with errors.Is.
type OperationPendingError struct {
	OperationID string
	Cause       error
}

func (e *OperationPendingError) Error() string {
	if e == nil {
		return ErrOperationPending.Error()
	}
	if e.Cause != nil {
		return fmt.Sprintf("%s (id %s): %v", ErrOperationPending, e.OperationID, e.Cause)
	}
	return fmt.Sprintf("%s (id %s)", ErrOperationPending, e.OperationID)
}

func (e *OperationPendingError) Is(target error) bool { return target == ErrOperationPending }
func (e *OperationPendingError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func (e *Engine) requireProvider(provider any) error {
	if isNil(provider) {
		return ErrProviderUnavailable
	}
	if _, mock := provider.(*gateway.MockGateway); e.caps.Production && mock {
		return ErrProviderUnavailable
	}
	return nil
}

func (e *Engine) requireIdempotencyKey(key string) error {
	if e.caps.Production && strings.TrimSpace(key) == "" {
		return fmt.Errorf("idempotency_key is required")
	}
	return nil
}

func (e *Engine) primaryStore() store.Store {
	if split, ok := e.store.(*store.SplitStore); ok {
		return split.Primary
	}
	return e.store
}

func (e *Engine) reserver() store.OperationReserver {
	reserver, _ := e.primaryStore().(store.OperationReserver)
	return reserver
}

// failReservedPayment terminally fails a payment whose dispatch produced a
// definite local failure (for example a blank provider checkout ID) after
// an idempotency reservation was taken. Without this the reservation stays
// in Created forever and every corrected retry hits ErrIdempotencyConflict
// or a pending error instead of re-dispatching.
func (e *Engine) failReservedPayment(ctx context.Context, pi *store.PaymentIntent, reason string) {
	if pi == nil || pi.IdempotencyKey == "" || e.reserver() == nil {
		return
	}
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctxOrBackground(ctx)), 10*time.Second)
	defer cancel()
	_ = e.update(dctx, func(ctx context.Context) error {
		pi.Status = store.StatusFailed
		pi.FailureReason = reason
		pi.UpdatedAt = time.Now().UTC()
		return e.store.SavePayment(ctx, pi)
	})
}

// failReservedPayout is failReservedPayment for B2C/Airtel payouts.
func (e *Engine) failReservedPayout(ctx context.Context, po *store.Payout, reason string) {
	if po == nil || po.IdempotencyKey == "" || e.reserver() == nil {
		return
	}
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctxOrBackground(ctx)), 10*time.Second)
	defer cancel()
	_ = e.update(dctx, func(ctx context.Context) error {
		po.Status = store.StatusFailed
		po.Reason = reason
		return e.store.SavePayout(ctx, po)
	})
}

// validateEmailAddress is intentionally stricter than "contains an @":
// exactly one @, a non-empty local part, and a dotted domain.
func validateEmailAddress(email string) bool {
	if len(email) == 0 || len(email) > 254 || strings.ContainsAny(email, " \t\r\n") {
		return false
	}
	local, domain, found := strings.Cut(email, "@")
	if !found || local == "" || strings.Contains(domain, "@") {
		return false
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if l == "" {
			return false
		}
	}
	return true
}

// validCallbackURL requires an HTTPS URL, or HTTP on a loopback host for
// local development. Provider callback URLs are fetched by third parties,
// so javascript:/data:/plain-http-to-the-internet values are rejected
// before any provider dispatch.
func validCallbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	if u.Scheme != "http" {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

// validKRAPIN reports whether s has the KRA PIN shape (letter, nine
// digits, letter). Empty is handled by callers as "not provided".
func validKRAPIN(s string) bool {
	if len(s) != 11 {
		return false
	}
	isLetter := func(r byte) bool { return (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') }
	if !isLetter(s[0]) || !isLetter(s[10]) {
		return false
	}
	for i := 1; i < 10; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func (e *Engine) dispatchError(id string, reserved bool, err error) error {
	if reserved && e.reserver() != nil {
		return fmt.Errorf("%w (id %s): %w", ErrOperationPending, id, err)
	}
	return err
}

func (e *Engine) dispatchLock() func() {
	if e.reserver() != nil {
		return func() {}
	}
	e.mu.Lock()
	return e.mu.Unlock
}

func (e *Engine) preparePayment(ctx context.Context, pi *store.PaymentIntent) (*store.PaymentIntent, error) {
	if pi.IdempotencyKey == "" {
		return nil, nil
	}
	var reserve func(context.Context) error
	if r := e.reserver(); r != nil {
		reserve = func(ctx context.Context) error { return r.ReservePayment(ctx, pi) }
	}
	return prepareOperation(ctx, reserve, func(ctx context.Context) (*store.PaymentIntent, error) {
		return e.store.GetPaymentByIdempotencyKey(ctx, pi.TenantID, pi.IdempotencyKey)
	}, func(existing *store.PaymentIntent) (string, time.Time, bool, bool) {
		matches := existing.Rail == pi.Rail && existing.AmountCents == pi.AmountCents &&
			existing.Currency == pi.Currency && existing.CustomerPhone == pi.CustomerPhone &&
			existing.CustomerEmail == pi.CustomerEmail && existing.OrderReference == pi.OrderReference
		return existing.ID, existing.CreatedAt, existing.Status == store.StatusCreated, matches
	})
}

func (e *Engine) preparePayout(ctx context.Context, po *store.Payout) (*store.Payout, error) {
	var reserve func(context.Context) error
	if r := e.reserver(); r != nil {
		reserve = func(ctx context.Context) error { return r.ReservePayout(ctx, po) }
	}
	return prepareOperation(ctx, reserve, func(ctx context.Context) (*store.Payout, error) {
		if po.IdempotencyKey != "" {
			return e.store.GetPayoutByIdempotencyKey(ctx, po.TenantID, po.IdempotencyKey)
		}
		return e.store.GetPayout(ctx, po.TenantID, po.ID)
	}, func(existing *store.Payout) (string, time.Time, bool, bool) {
		matches := existing.Rail == po.Rail && existing.AmountCents == po.AmountCents &&
			existing.Currency == po.Currency && existing.RecipientPhone == po.RecipientPhone &&
			existing.RecipientID == po.RecipientID
		return existing.ID, existing.CreatedAt, existing.Status == store.StatusCreated, matches
	})
}

// prepareOperation serializes dispatch through a durable reservation where the
// store supports it. An unresolved outcome remains reserved across restarts.
func prepareOperation[T any](ctx context.Context, reserve func(context.Context) error, lookup func(context.Context) (*T, error), status func(*T) (id string, created time.Time, pending, matches bool)) (*T, error) {
	existing, err := lookup(ctx)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if existing == nil {
		if reserve == nil {
			return nil, nil
		}
		if err := reserve(ctx); !errors.Is(err, store.ErrAlreadyExists) {
			return nil, err
		}
		existing, err = lookup(ctx)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, ErrIdempotencyConflict
			}
			return nil, err
		}
		if existing == nil {
			return nil, ErrIdempotencyConflict
		}
	}

	const wait = 500 * time.Millisecond
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for {
		id, created, pending, matches := status(existing)
		if !matches {
			return nil, ErrIdempotencyConflict
		}
		if !pending {
			return existing, nil
		}
		if time.Since(created) >= wait {
			return nil, fmt.Errorf("%w (id %s)", ErrOperationPending, id)
		}
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-waitCtx.Done():
			timer.Stop()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("%w (id %s)", ErrOperationPending, id)
		case <-timer.C:
		}
		existing, err = lookup(waitCtx)
		if err != nil || existing == nil {
			if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil || errors.Is(err, store.ErrNotFound) || err == nil {
				return nil, fmt.Errorf("%w (id %s)", ErrOperationPending, id)
			}
			return nil, err
		}
	}
}

// update only wraps local financial writes. Provider calls must complete
// before entering a transaction that the store may run more than once.
func (e *Engine) update(ctx context.Context, run func(context.Context) error) error {
	if atomic, ok := e.primaryStore().(store.AtomicTransactor); ok {
		return atomic.Transact(ctx, run)
	}
	return run(ctx)
}

func updateWebhook[T any](e *Engine, ctx context.Context, run func(context.Context) (*T, bool, error)) (*T, bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var record *T
	var replayed bool
	var resultErr error
	err := e.update(ctx, func(ctx context.Context) error {
		record, replayed, resultErr = run(ctx)
		if errors.Is(resultErr, money.ErrAmountMismatch) {
			return nil // Preserve a recorded mismatch while returning the validation error.
		}
		return resultErr
	})
	if err != nil {
		return nil, replayed, err
	}
	return record, replayed, resultErr
}

func (e *Engine) completePayoutDispatch(ctx context.Context, po *store.Payout, providerStatus, action string) (*store.Payout, error) {
	status, err := store.NormalizeStatus(providerStatus)
	if err != nil {
		return nil, fmt.Errorf("%w (id %s): %w", ErrOperationPending, po.ID, err)
	}
	if status == "" || status == store.StatusCreated {
		status = store.StatusPending
	}
	po.Status = status
	if status == store.StatusSucceeded {
		now := time.Now().UTC()
		po.CompletedAt = &now
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	result := po
	err = e.update(ctx, func(ctx context.Context) error {
		result = po
		current, err := e.store.GetPayout(ctx, po.TenantID, po.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if current != nil && current.Status != store.StatusCreated && current.Status != store.StatusPending {
			result = current // A provider callback finalized the payout first.
			return nil
		}
		if err := e.savePayoutResult(ctx, po); err != nil {
			return err
		}
		return e.log(ctx, po.TenantID, action, "payout", po.ID, map[string]any{"amount_cents": po.AmountCents, "status": po.Status})
	})
	if err != nil {
		return nil, fmt.Errorf("%w (id %s): %w", ErrOperationPending, po.ID, err)
	}
	return result, nil
}

func (e *Engine) savePayoutResult(ctx context.Context, po *store.Payout) error {
	if po.Status == store.StatusSucceeded {
		existing, err := e.findJournal(ctx, po.TenantID, "payout", po.ID)
		if err != nil {
			return err
		}
		if existing != nil {
			return e.store.SavePayout(ctx, po)
		}
		floatAccount := "mpesa_b2c_float"
		if po.Rail == store.RailAirtelMoney {
			floatAccount = "airtel_money_float"
		}
		if err := e.postJournalIdempotent(ctx, po.TenantID, "payout", po.ID, "Payout "+po.RecipientID, []store.LedgerLine{
			{Account: po.SourceAccount, Currency: po.Currency, DebitCents: po.AmountCents},
			{Account: floatAccount, Currency: po.Currency, CreditCents: po.AmountCents},
		}); err != nil {
			return err
		}
	}
	return e.store.SavePayout(ctx, po)
}

func (e *Engine) findJournal(ctx context.Context, tenantID, referenceType, referenceID string) (*store.JournalEntry, error) {
	if reader, ok := e.primaryStore().(store.JournalReferenceReader); ok {
		journal, err := reader.GetJournalByReference(ctx, tenantID, referenceType, referenceID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		return journal, err
	}
	journals, err := e.store.ListJournals(ctx, store.Filter{TenantID: tenantID, RefID: referenceID})
	if err != nil {
		return nil, err
	}
	for _, journal := range journals {
		if journal != nil && journal.ReferenceType == referenceType {
			return journal, nil
		}
	}
	return nil, nil
}
