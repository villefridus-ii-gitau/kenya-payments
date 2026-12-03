package main

import (
	"context"
	stdsql "database/sql"
	"fmt"
	"os"
	"path/filepath"

	sdk "github.com/villefridus-ii-gitau/kenya-payments/sdk/go"
	_ "github.com/villefridus-ii-gitau/kenya-payments/store/sql/drivers"
)

func main() {
	tmp, _ := os.MkdirTemp("", "kp-split-*")
	defer os.RemoveAll(tmp)

	payDB := filepath.Join(tmp, "payments.db")
	audDB := filepath.Join(tmp, "audit.db")

	hub, err := sdk.NewHub(sdk.Config{
		Dialect: sdk.DialectSQLite, DSN: payDB, TablePrefix: "kp_",
		AuditDBDialect: sdk.DialectSQLite, AuditDBDSN: audDB, AutoMigrate: true,
	})
	if err != nil {
		panic(err)
	}
	defer hub.Close()

	ctx := context.Background()
	_, _ = hub.Engine.InitiateSTKPush(ctx, sdk.STKPushRequest{
		TenantID: "gck", OrderReference: "ORD-SPLIT", Phone: "0712345678", AmountCents: 250000,
	})
	okVer, _ := hub.Audit.VerifyChain(ctx, "gck")
	fmt.Printf("1. Store driver: %s\n", hub.Store.DriverInfo())
	fmt.Printf("2. Audit before tamper: valid=%v entries=%d\n", okVer.Valid, okVer.EntryCount)

	rawAud, _ := stdsql.Open("sqlite", audDB)
	defer rawAud.Close()
	_, _ = rawAud.Exec(`UPDATE audit_audit_log SET payload = replace(payload, 'payment.stk.initiated', 'forged') WHERE seq = 1`)

	badVer, _ := hub.Audit.VerifyChain(ctx, "gck")
	fmt.Printf("3. Audit after SQL tamper: valid=%v brokenAtSeq=%d reason=%s\n", badVer.Valid, badVer.BrokenAtSequence, badVer.Reason)
}
