package main

import (
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/payments"
	"github.com/villefridus-ii-gitau/kenya-payments/store/nosql"
)

type closeTracker struct {
	*nosql.Store
	closed bool
}

func (c *closeTracker) Close() error {
	c.closed = true
	return c.Store.Close()
}

func TestCLIFlagMisuseIsReported(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "kenya-payments")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, out)
	}
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"flag after positional arg", []string{"routes", "extra", "--category", "mpesa"}, "unexpected argument"},
		{"unknown flag", []string{"routes", "--nope"}, "flag provided but not defined"},
		{"sql dialect without dsn", []string{"migrate", "--db-dialect", "sqlite", "--db-dsn", ""}, "--db-dsn is required"},
		{"misspelled category", []string{"routes", "--category", "nonsense"}, "unknown route category"},
	}
	for _, tc := range cases {
		out, err := exec.Command(bin, tc.args...).CombinedOutput()
		if err == nil {
			t.Errorf("%s: expected failure, got %s", tc.name, out)
			continue
		}
		if !strings.Contains(string(out), tc.want) {
			t.Errorf("%s: output %q does not contain %q", tc.name, out, tc.want)
		}
	}
}

func TestCLIFlagPermutationsNeverPanic(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "kenya-payments")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, out)
	}
	perms := [][]string{
		{"routes", "--category", "mpesa"},
		{"routes", "--category=mpesa"},
		{"routes", "-category", "M-Pesa"},
		{"routes", "mpesa", "--category"},
		{"routes", "--category"},
		{"routes", "--category", "mpse"},
		{"routes", "--category", "nonsense"},
		{"stk-push", "0712345678", "--amount-cents", "500"},
		{"stk-push", "--amount-cents=500", "--phone", "0712345678"},
	}
	for _, args := range perms {
		out, err := exec.Command(bin, args...).CombinedOutput()
		if strings.Contains(string(out), "panic:") {
			t.Fatalf("%v panicked: %s", args, out)
		}
		if err == nil && strings.Contains(string(out), "error:") {
			t.Errorf("%v reported an error but exited 0: %s", args, out)
		}
	}
}

func TestCLISQLBackedFlagPermutations(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "kenya-payments")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, out)
	}
	db := filepath.Join(t.TempDir(), "kp.db")
	perms := [][]string{
		{"migrate", "--db-dsn", db, "--db-dialect", "sqlite", "--table-prefix", "kp_"},
		{"migrate", "--db-dialect=sqlite", "--db-dsn=" + db},
		{"trial-balance", "--tenant", "cli-perm", "--db-dsn", db, "--db-dialect", "sqlite"},
		{"verify", "--db-dialect", "sqlite", "--tenant", "cli-perm", "--db-dsn", db},
	}
	for _, args := range perms {
		out, err := exec.Command(bin, args...).CombinedOutput()
		if err != nil || strings.Contains(string(out), "panic:") {
			t.Fatalf("%v failed: %v\n%s", args, err, out)
		}
	}
}

func TestCLIRandomizedArgumentPermutations(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "kenya-payments")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, out)
	}
	pools := [][]string{
		{"routes", "migrate", "trial-balance", "verify-audit", "verify"},
		{"--category", "--tenant", "--db-dialect", "--db-dsn", "--json"},
		{"mpesa", "t", "sqlite", ":memory:", "all"},
	}
	seed := uint32(20261126)
	next := func(n int) int { seed = seed*1664525 + 1013904223; return int(seed>>16) % n }
	workDir := t.TempDir()
	for i := 0; i < 30; i++ {
		args := []string{pools[0][next(len(pools[0]))]}
		for j := 0; j < 1+next(4); j++ {
			args = append(args, pools[1][next(len(pools[1]))], pools[2][next(len(pools[2]))])
		}
		cmd := exec.Command(bin, args...)
		cmd.Dir = workDir // arbitrary --db-dsn values must not litter the repo
		out, err := cmd.CombinedOutput()
		if strings.Contains(string(out), "panic:") {
			t.Fatalf("%v panicked: %s", args, out)
		}
		if err == nil && strings.Contains(string(out), "error:") {
			t.Errorf("%v reported an error but exited 0: %s", args, out)
		}
	}
}

func TestBearerAuthWebhookExemptionAndJSON401(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	h := bearerAuth("s3cret", func(r *http.Request) bool {
		return strings.HasPrefix(r.URL.Path, "/v1/webhooks/mpesa")
	})(next)
	// Webhook path with configured secret: no bearer needed.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/webhooks/mpesa/stk", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("webhook exemption = %d, want 200", rec.Code)
	}
	// Financial path without token: JSON 401, never plaintext.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/payments", nil))
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"error":"unauthorized"`) {
		t.Fatalf("financial 401 = %d %q", rec.Code, rec.Body.String())
	}
}

func TestServeAuthTokenMiddleware(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := bearerAuth("s3cret", nil)(next)
	for _, tc := range []struct {
		name, header, value string
		want                int
	}{
		{"missing", "", "", http.StatusUnauthorized},
		{"wrong bearer", "Authorization", "Bearer nope", http.StatusUnauthorized},
		{"bearer", "Authorization", "Bearer s3cret", http.StatusOK},
		{"token header", "X-Auth-Token", "s3cret", http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		if tc.header != "" {
			req.Header.Set(tc.header, tc.value)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, rec.Code, tc.want)
		}
	}
}

func TestCloseHubsRunsBeforeExitPaths(t *testing.T) {
	tracker := &closeTracker{Store: nosql.NewMemoryStore()}
	openHubs = append(openHubs, &payments.PaymentHub{Store: tracker})
	closeHubs()
	if !tracker.closed || len(openHubs) != 0 {
		t.Fatalf("exit cleanup did not close the hub: closed=%v remaining=%d", tracker.closed, len(openHubs))
	}
}

func TestPaymentsCLI(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "kenya-payments")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, out)
	}
	dbPath := filepath.Join(t.TempDir(), "kp.db")
	if out, err := exec.Command(bin, "migrate", "--db-dialect", "sqlite", "--db-dsn", dbPath).CombinedOutput(); err != nil {
		t.Fatalf("migrate failed: %v\n%s", err, out)
	}
	if out, err := exec.Command(bin, "verify", "--db-dialect", "sqlite", "--db-dsn", dbPath, "--tenant", "cli-kp").CombinedOutput(); err != nil {
		t.Fatalf("verify failed: %v\n%s", err, out)
	}
	if out, err := exec.Command(bin, "trial-balance", "--db-dialect", "sqlite", "--db-dsn", dbPath, "--tenant", "cli-kp").CombinedOutput(); err != nil || !strings.Contains(string(out), `"balanced": true`) {
		t.Fatalf("trial-balance failed: %v\n%s", err, out)
	}
	if out, err := exec.Command(bin, "verify-audit", "--db-dialect", "sqlite", "--db-dsn", dbPath, "--tenant", "cli-kp").CombinedOutput(); err != nil || !strings.Contains(string(out), `"valid": true`) {
		t.Fatalf("verify-audit failed: %v\n%s", err, out)
	}
}
