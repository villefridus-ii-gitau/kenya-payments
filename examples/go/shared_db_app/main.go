package main

import (
	"context"
	stdsql "database/sql"
	"fmt"
	"os"
	"path/filepath"

	sdk "github.com/villefridus-ii-gitau/kenya-payments/sdk/go"
	sqlstore "github.com/villefridus-ii-gitau/kenya-payments/store/sql"
	_ "github.com/villefridus-ii-gitau/kenya-payments/store/sql/drivers"
)

func main() {
	tmp, _ := os.MkdirTemp("", "kp-shared-*")
	defer os.RemoveAll(tmp)

	hostDB, err := stdsql.Open("sqlite", filepath.Join(tmp, "app.db"))
	if err != nil {
		panic(err)
	}
	defer hostDB.Close()

	_, err = hostDB.Exec(`CREATE TABLE orders (id TEXT PRIMARY KEY, amount_cents INTEGER);
		INSERT INTO orders VALUES ('ORD-101', 150000);`)
	if err != nil {
		panic(err)
	}

	hub, err := sdk.NewHub(sdk.Config{
		SharedSQLDB: hostDB, Dialect: sdk.DialectSQLite, TablePrefix: "kp_", AutoMigrate: true,
	})
	if err != nil {
		panic(err)
	}
	defer hub.Close()

	pi, err := hub.Engine.InitiateSTKPush(context.Background(), sdk.STKPushRequest{
		TenantID: "gck", OrderReference: "ORD-101", Phone: "0712345678", AmountCents: 150000,
	})
	if err != nil {
		panic(err)
	}
	tables, _ := hub.Store.(*sqlstore.Store).DiscoverTables(context.Background())
	fmt.Printf("1. Shared DB tables (%d): %v\n", len(tables), tables)
	fmt.Printf("2. STK Push id=%s msisdn=%s checkout=%s status=%s\n", pi.ID, pi.CustomerPhone, pi.CheckoutRequestID, pi.Status)
}
