package sdk_test

import (
	"context"
	"fmt"

	sdk "github.com/villefridus-ii-gitau/kenya-payments/sdk/go"
)

func ExampleNewHub() {
	hub, err := sdk.NewHub(sdk.Config{AllowUnauthenticatedMutations: true, AutoMigrate: true})
	if err != nil {
		panic(err)
	}
	defer hub.Close()

	pi, err := hub.Engine.InitiateSTKPush(context.Background(), sdk.STKPushRequest{
		TenantID:       "gck",
		OrderReference: "CARE-101",
		Phone:          "0712345678",
		AmountCents:    150000,
	})
	if err != nil {
		panic(err)
	}
	fmt.Println(pi.CustomerPhone, pi.AmountCents, pi.Status)
	// Output:
	// 254712345678 150000 pending
}
