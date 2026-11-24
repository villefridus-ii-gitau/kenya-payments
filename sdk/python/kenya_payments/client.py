"""Zero-dependency Python SDK for Kenya Payments."""

from __future__ import annotations

import json
import urllib.parse
import urllib.request
from typing import Any, Dict, List, Optional, Tuple

PREDEFINED_ROUTES: Dict[str, str] = {
    "system.health": "/health",
    "system.routes": "/v1/routes",
    "system.verify": "/v1/verify/run",
    "payments.stk": "/v1/payments/stk-push",
    "payments.card": "/v1/payments/card",
    "payments.list": "/v1/payments",
    "invoices": "/v1/invoices",
    "payouts.b2c": "/v1/payouts/b2c",
    "ledger.journals": "/v1/ledger/journals",
    "ledger.trial_balance": "/v1/ledger/trial-balance",
    "reconcile": "/v1/reconcile",
    "webhooks.mpesa_stk": "/v1/webhooks/mpesa/stk",
    "audit.verify": "/v1/audit/verify",
}


def kes_to_cents(amount_kes: float) -> int:
    return int(round(amount_kes * 100))


def cents_to_kes(cents: int) -> str:
    return f"KES {cents // 100}.{abs(cents) % 100:02d}"


def calculate_kenya_vat(subtotal_cents: int, exempt: bool = False) -> Tuple[int, int]:
    if exempt or subtotal_cents <= 0:
        return 0, subtotal_cents
    vat = (subtotal_cents * 1600 + 5000) // 10000
    return vat, subtotal_cents + vat


class KenyaPaymentsClient:
    def __init__(self, base_url: str = "http://localhost:8093") -> None:
        self.base_url = base_url.rstrip("/")

    def health(self) -> Dict[str, Any]:
        return self._request("GET", PREDEFINED_ROUTES["system.health"])

    def list_routes(self) -> Dict[str, Any]:
        return self._request("GET", PREDEFINED_ROUTES["system.routes"])

    def stk_push(self, payload: Dict[str, Any]) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["payments.stk"], payload)

    def create_invoice(self, payload: Dict[str, Any]) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["invoices"], payload)

    def b2c_payout(self, payload: Dict[str, Any]) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["payouts.b2c"], payload)

    def trial_balance(self, tenant_id: str, currency: str = "KES") -> Dict[str, Any]:
        qs = urllib.parse.urlencode({"tenant_id": tenant_id, "currency": currency})
        return self._request("GET", f"{PREDEFINED_ROUTES['ledger.trial_balance']}?{qs}")

    def reconcile(self, tenant_id: str, provider: str, lines: List[Dict[str, Any]]) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["reconcile"], {
            "tenant_id": tenant_id, "provider": provider, "lines": lines,
        })

    def verify_audit_chain(self, tenant_id: str = "") -> Dict[str, Any]:
        qs = f"?tenant_id={urllib.parse.quote(tenant_id)}" if tenant_id else ""
        return self._request("GET", f"{PREDEFINED_ROUTES['audit.verify']}{qs}")

    def run_verification(self, tenant_id: str = "python-verify") -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["system.verify"], {"tenant_id": tenant_id})

    def _request(self, method: str, path: str, payload: Optional[Dict[str, Any]] = None) -> Dict[str, Any]:
        data = json.dumps(payload).encode("utf-8") if payload is not None else None
        req = urllib.request.Request(
            f"{self.base_url}{path}", data=data,
            headers={"Content-Type": "application/json", "Accept": "application/json"},
            method=method,
        )
        with urllib.request.urlopen(req, timeout=15) as resp:
            return json.loads(resp.read().decode("utf-8"))
