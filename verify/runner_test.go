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

func TestVerifyNilSafety(t *testing.T) {
	var r *Runner
	if _, err := r.RunAll(context.Background()); err == nil {
		t.Fatal("nil runner must error")
	}
	if _, err := r.RunAll(nil); err == nil {
		t.Fatal("nil runner with nil ctx must error, not panic")
	}
	var rep *VerificationReport
	if rep.FormatText() == "" {
		t.Fatal("nil report FormatText must return text")
	}
	if _, err := RunMock(context.Background(), "t", nil, nil); err == nil {
		t.Fatal("RunMock with nil handler must error")
	}
	if _, err := RunMock(nil, "t", nil, nil); err == nil {
		t.Fatal("RunMock nil ctx + nil handler must error, not panic")
	}
	runner := NewRunner(Options{TenantID: "  "})
	if runner.opts.TenantID != "verify-pay" {
		t.Fatalf("whitespace tenant = %q, want default", runner.opts.TenantID)
	}
}
