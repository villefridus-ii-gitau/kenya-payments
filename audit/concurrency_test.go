package audit_test

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/audit"
	sqlstore "github.com/villefridus-ii-gitau/kenya-payments/store/sql"
	_ "github.com/villefridus-ii-gitau/kenya-payments/store/sql/drivers"
)

func TestConcurrentAuditAppendsAcrossSQLConnections(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "audit.db")
	st1, err := sqlstore.Open(sqlstore.DialectSQLite, path, sqlstore.Options{TablePrefix: "kp_"})
	if err != nil {
		t.Fatal(err)
	}
	st2, err := sqlstore.Open(sqlstore.DialectSQLite, path, sqlstore.Options{TablePrefix: "kp_"})
	if err != nil {
		t.Fatal(err)
	}
	defer st1.Close()
	defer st2.Close()
	if err := st1.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	loggers := []*audit.Logger{audit.NewLogger(st1), audit.NewLogger(st2)}
	const n = 20
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = loggers[i%2].Record(ctx, audit.Event{
				TenantID: "t", ActorID: "worker", Action: "payment.settled",
				ResourceType: "payment", ResourceID: "p1",
			})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent append %d failed: %v", i, err)
		}
	}
	ver, err := loggers[0].VerifyChain(ctx, "t")
	if err != nil || !ver.Valid || ver.EntryCount != n {
		t.Fatalf("concurrent appends forked the audit chain: %+v err=%v", ver, err)
	}
}
