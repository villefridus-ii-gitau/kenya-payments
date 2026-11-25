package gateway

import (
	"testing"
)

var benchSTKCallback = []byte(`{"Body":{"stkCallback":{"MerchantRequestID":"MR1","CheckoutRequestID":"ws_CO_TEST_1","ResultCode":0,"ResultDesc":"Success","CallbackMetadata":{"Item":[{"Name":"Amount","Value":1500},{"Name":"MpesaReceiptNumber","Value":"QWE8812AB"},{"Name":"PhoneNumber","Value":254712345678}]}}}}`)

var benchAirtelCallback = []byte(`{"transaction":{"id":"AT-BENCH","status":"SUCCESSFUL","amount":"1500.50","currency":"KES"}}`)

func BenchmarkCallbackParsing(b *testing.B) {
	b.Run("STK", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, err := ParseSTKCallback(benchSTKCallback); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Airtel", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, err := ParseAirtelCallback(benchAirtelCallback); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("WebhookHMAC", func(b *testing.B) {
		sig := SignCardWebhookHMAC256("secret", benchAirtelCallback)
		for i := 0; i < b.N; i++ {
			if !VerifyAirtelWebhookSignature("secret", benchAirtelCallback, sig) {
				b.Fatal("signature rejected")
			}
		}
	})
}
