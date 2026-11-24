package money

import (
	"errors"
	"testing"
)

func TestMoneyMathVATLimitsAndMSISDN(t *testing.T) {
	if got := FromMajor(1500.50); got != 150050 {
		t.Fatalf("FromMajor mismatch: %d", got)
	}
	if Format(150050, "KES") != "KES 1500.50" {
		t.Fatalf("Format mismatch: %s", Format(150050, "KES"))
	}
	if err := ValidateMpesaAmount(50); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("expected under-min error, got %v", err)
	}
	if err := ValidateMpesaAmount(MaxMpesaSingleTxCents + 1); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("expected over-max CBK error, got %v", err)
	}
	if err := ValidateMpesaAmount(250000); err != nil {
		t.Fatalf("valid KES 2500 failed: %v", err)
	}

	msisdn, err := NormalizeKenyanMSISDN("0712 345 678")
	if err != nil || msisdn != "254712345678" {
		t.Fatalf("MSISDN mismatch: %s err=%v", msisdn, err)
	}
	if _, err := NormalizeKenyanMSISDN("+447911123456"); !errors.Is(err, ErrInvalidKenyanPhone) {
		t.Fatalf("expected ErrInvalidKenyanPhone")
	}

	vat, tot := CalculateKenyaVAT(100000, false)
	if vat != 16000 || tot != 116000 {
		t.Fatalf("VAT mismatch: vat=%d tot=%d", vat, tot)
	}
	vatEx, totEx := CalculateKenyaVAT(100000, true)
	if vatEx != 0 || totEx != 100000 {
		t.Fatalf("VAT exempt mismatch: vat=%d tot=%d", vatEx, totEx)
	}

	fee, ben := SplitAmount(100001, 500) // 5%
	if fee+ben != 100001 {
		t.Fatalf("split does not reconcile: fee=%d ben=%d", fee, ben)
	}
}
