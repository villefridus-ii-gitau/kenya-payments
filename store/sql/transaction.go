package sql

import (
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
)

type transactionKey struct{ store *Store }

var errAuditSequenceConflict = errors.New("concurrent audit append")

func (s *Store) transaction(ctx context.Context) *stdsql.Tx {
	if ctx == nil {
		return nil
	}
	tx, _ := ctx.Value(transactionKey{s}).(*stdsql.Tx)
	return tx
}

// Transact retries short, storage-only serializable transactions on contention.
func (s *Store) Transact(ctx context.Context, run func(context.Context) error) error {
	if err := s.ready(); err != nil {
		return err
	}
	ctx = ctxOrBackground(ctx)
	if run == nil {
		return fmt.Errorf("transact callback is nil")
	}
	if s.transaction(ctx) != nil {
		return run(ctx)
	}
	const attempts = 20
	var err error
	for attempt := 0; attempt < attempts; attempt++ {
		err = s.transactOnce(ctx, run)
		if err == nil || !isBusyError(err) && !errors.Is(err, errAuditSequenceConflict) {
			return err
		}
		if !backoff(ctx, attempt) {
			return ctx.Err()
		}
	}
	return err
}

func (s *Store) transactOnce(ctx context.Context, run func(context.Context) error) error {
	tx, err := s.db.BeginTx(ctx, &stdsql.TxOptions{Isolation: stdsql.LevelSerializable})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := run(context.WithValue(ctx, transactionKey{s}, tx)); err != nil {
		return err
	}
	return tx.Commit()
}
