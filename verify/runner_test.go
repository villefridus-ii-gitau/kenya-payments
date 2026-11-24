package verify

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestReportAndRunnerGuards(t *testing.T) {
	rep := &VerificationReport{
		TenantID: "gck", Passed: true, Total: 1, PassedCnt: 1,
		StoreInfo: "sqlite(prefix=kp_)", Tables: []string{"kp_payments", "kp_journal_entries"},
		Checks: []CheckResult{{Name: "Trial Balance", Passed: true, Details: "balanced=true"}},
	}
	if !strings.Contains(rep.FormatText(), "[PASS]") || !strings.Contains(rep.FormatText(), "kp_payments") {
		t.Fatalf("FormatText unexpected:\n%s", rep.FormatText())
	}
	if _, err := NewRunner(Options{}).RunAll(context.Background()); err == nil {
		t.Fatalf("expected error without Target or Handler")
	}
	failRep, err := NewRunner(Options{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) }),
	}).RunAll(context.Background())
	if err != nil || failRep.Passed {
		t.Fatalf("expected failed report against 404 stub, got %+v err=%v", failRep, err)
	}
}
