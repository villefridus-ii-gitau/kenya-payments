package audit_test

import (
	"context"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/audit"
	"github.com/villefridus-ii-gitau/kenya-payments/store/nosql"
)

func TestVerifyChainAcrossTenants(t *testing.T) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	defer st.Close()
	logger := audit.NewLogger(st)
	for _, tenant := range []string{"tenant-a", "tenant-b"} {
		for i := 0; i < 2; i++ {
			if _, err := logger.Record(ctx, audit.Event{
				TenantID: tenant, ActorID: "test", Action: "payment.settled",
				ResourceType: "payment", ResourceID: "p1",
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	ver, err := logger.VerifyChain(ctx, "")
	if err != nil || !ver.Valid || ver.EntryCount != 4 {
		t.Fatalf("multi-tenant chain = %+v err=%v", ver, err)
	}
	if _, err := (&audit.Logger{}).Record(ctx, audit.Event{}); err == nil {
		t.Fatal("unconfigured audit logger must return an error")
	}
}

func TestConcurrentLoggersKeepOneChain(t *testing.T) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	defer st.Close()
	loggers := []*audit.Logger{audit.NewLogger(st), audit.NewLogger(st)}
	done := make(chan error, 20)
	for i := 0; i < 20; i++ {
		go func(i int) {
			_, err := loggers[i%2].Record(ctx, audit.Event{
				TenantID: "shared", ActorID: "worker", Action: "payment.settled",
				ResourceType: "payment", ResourceID: "p1",
			})
			done <- err
		}(i)
	}
	for i := 0; i < 20; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	ver, err := loggers[0].VerifyChain(ctx, "shared")
	if err != nil || !ver.Valid || ver.EntryCount != 20 {
		t.Fatalf("concurrent loggers forked the chain: %+v err=%v", ver, err)
	}
}
