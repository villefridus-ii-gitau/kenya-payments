package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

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
