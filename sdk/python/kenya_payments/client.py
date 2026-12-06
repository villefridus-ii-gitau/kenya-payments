"""Zero-dependency Python SDK for Kenya Payments."""

from __future__ import annotations

import json
import math
import urllib.parse
import urllib.request
from typing import Any, Dict, List, Optional, Tuple

# Mirrors routes.AllRoutes() in the Go library. Legacy keys are kept as aliases.
# Bound untrusted HTTP responses (proxies, misconfigured gateways) so a
# malicious peer cannot exhaust SDK memory with an endless body.
MAX_RESPONSE_BYTES = 8 * 1024 * 1024


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None

PREDEFINED_ROUTES: Dict[str, str] = {
    "system.health": "/health",
    "system.routes": "/v1/routes",
    "system.verify": "/v1/verify/run",
    "payments.stk": "/v1/payments/stk-push",
    "payments.card": "/v1/payments/card",
    "payments.list": "/v1/payments",
    "invoices.manage": "/v1/invoices",
    "invoices": "/v1/invoices",  # legacy alias
    "payouts.b2c": "/v1/payouts/b2c",
    "payouts.list": "/v1/payouts",
    "ledger.journals": "/v1/ledger/journals",
    "ledger.balance": "/v1/ledger/balance",
    "ledger.trial_balance": "/v1/ledger/trial-balance",
    "reconcile.run": "/v1/reconcile",
    "reconcile": "/v1/reconcile",  # legacy alias
    "mpesa.stk_query": "/v1/mpesa/stk/query",
    "mpesa.c2b_register": "/v1/mpesa/c2b/register",
    "mpesa.c2b_simulate": "/v1/mpesa/c2b/simulate",
    "mpesa.b2b": "/v1/mpesa/b2b",
    "mpesa.reversal": "/v1/mpesa/reversal",
    "operations.get": "/v1/provider-operations",
    "mpesa.status": "/v1/mpesa/transaction-status",
    "mpesa.balance": "/v1/mpesa/account-balance",
    "mpesa.b2c_hakikisha": "/v1/mpesa/b2c/hakikisha",
    "mpesa.b2b_hakikisha": "/v1/mpesa/b2b/hakikisha",
    "airtel.stk": "/v1/airtel/stk-push",
    "airtel.payout": "/v1/airtel/payout",
    "airtel.refund": "/v1/airtel/refund",
    "airtel.status": "/v1/airtel/transaction-status",
    "airtel.balance": "/v1/airtel/balance",
    "webhooks.mpesa_stk": "/v1/webhooks/mpesa/stk",
    "webhooks.mpesa_c2b": "/v1/webhooks/mpesa/c2b",
    "webhooks.mpesa_b2c": "/v1/webhooks/mpesa/b2c",
    "webhooks.mpesa_b2b": "/v1/webhooks/mpesa/b2b",
    "webhooks.mpesa_reversal": "/v1/webhooks/mpesa/reversal",
    "webhooks.airtel": "/v1/webhooks/airtel",
    "webhooks.card": "/v1/webhooks/card",
    "audit.list": "/v1/audit",
    "audit.verify": "/v1/audit/verify",
    "ui": "/ui/",
}

ROUTE_CATEGORIES = (
    "all", "system", "payments", "invoices", "payouts", "ledger",
    "reconcile", "mpesa", "airtel", "webhooks", "audit",
)


def kes_to_cents(amount_kes: float) -> int:
    if isinstance(amount_kes, bool) or not isinstance(amount_kes, (int, float)):
        raise TypeError("amount_kes must be a number")
    if not math.isfinite(amount_kes):
        raise ValueError("amount_kes must be finite")
    scaled = abs(amount_kes) * 100
    if scaled > 9.223372036854776e18:
        raise ValueError("amount_kes is out of range")
    # Match the Go SDK: half away from zero, never banker's rounding.
    magnitude = int(math.floor(scaled + 0.5))
    return -magnitude if amount_kes < 0 else magnitude


def cents_to_kes(cents: int) -> str:
    if isinstance(cents, bool) or not isinstance(cents, int):
        raise TypeError("cents must be an integer")
    sign = "-" if cents < 0 else ""
    magnitude = abs(cents)
    return f"KES {sign}{magnitude // 100}.{magnitude % 100:02d}"


def calculate_kenya_vat(subtotal_cents: int, exempt: bool = False) -> Tuple[int, int]:
    if isinstance(subtotal_cents, bool) or not isinstance(subtotal_cents, int):
        raise TypeError("subtotal_cents must be an integer")
    if exempt or subtotal_cents <= 0:
        return 0, subtotal_cents
    vat = (subtotal_cents * 1600 + 5000) // 10000
    return vat, subtotal_cents + vat


class KenyaPaymentsError(Exception):
    """Raised for non-2xx API responses, with the parsed payload attached."""

    def __init__(self, status: int, payload: Dict[str, Any], message: str) -> None:
        super().__init__(f"HTTP {status}: {message}")
        self.status = status
        self.payload = payload if isinstance(payload, dict) else {}
        self.message = message


def edit_distance(left: str, right: str) -> int:
    if len(left) < len(right):
        left, right = right, left
    previous = list(range(len(right) + 1))
    for i, ch in enumerate(left, 1):
        current = [i]
        for j, other in enumerate(right, 1):
            current.append(min(current[j - 1] + 1, previous[j] + 1, previous[j - 1] + (ch != other)))
        previous = current
    return previous[-1]


def closest_token(token: str, candidates) -> str:
    best, distance = "", len(token) + len("".join(candidates)) + 1
    for candidate in candidates:
        candidate_distance = edit_distance(token, candidate)
        if candidate_distance < distance:
            best, distance = candidate, candidate_distance
    if best and distance <= (2 if len(best) >= 5 else 1):
        return best
    return ""


_PROVIDER_FAMILIES = {
    "mpesa": "mpesa", "mpesadaraja": "mpesa", "mpesastk": "mpesa",
    "mpesac2b": "mpesa", "mpesab2c": "mpesa", "safaricom": "mpesa",
    "airtel": "airtel", "airtelmoney": "airtel", "airtelmoneyke": "airtel",
    "card": "card", "cardgateway": "card", "paystack": "card", "bank": "bank",
    "bankpesalink": "bank", "pesalink": "bank",
}


def normalize_provider(provider: str) -> str:
    """Map common provider spellings to a canonical name.

    "M-Pesa", "mpesa_daraja", "mpsea" all become "mpesa". Unknown values are
    left trimmed and lower-cased rather than silently matching nothing.
    """
    if not isinstance(provider, str):
        raise TypeError("provider must be a string")
    token = "".join(ch for ch in provider.lower() if ch.isalnum())
    if not token:
        return ""
    if token in _PROVIDER_FAMILIES:
        return _PROVIDER_FAMILIES[token]
    for key, value in _PROVIDER_FAMILIES.items():
        if token.startswith(key):
            return value
    close = closest_token(token, _PROVIDER_FAMILIES.keys())
    return _PROVIDER_FAMILIES[close] if close else token


def normalize_route_category(category: str) -> str:
    """Resolve a route category, tolerating case, separators and typos."""
    if not isinstance(category, str):
        raise TypeError("category must be a string")
    if not category.strip():
        return "all"
    token = normalize_provider(category) if category.lower().startswith("m") else "".join(
        ch for ch in category.lower() if ch.isalnum()
    )
    if token in ("mpesa", "mpesastk"):
        return "mpesa"
    for candidate in ROUTE_CATEGORIES:
        if token == candidate:
            return candidate
    close = closest_token(token, ROUTE_CATEGORIES)
    if close:
        return close
    raise ValueError(f"unknown route category {category!r} (available: {', '.join(ROUTE_CATEGORIES)})")


class KenyaPaymentsClient:
    def __init__(
        self,
        base_url: str = "http://localhost:8093",
        timeout: int = 15,
        api_token: str = "",
    ) -> None:
        if not isinstance(base_url, str) or not base_url.strip():
            raise ValueError("base_url is required")
        parsed = urllib.parse.urlparse(base_url.strip())
        if parsed.scheme not in ("http", "https") or not parsed.netloc:
            raise ValueError("base_url must be an http(s) URL with a host")
        self.base_url = base_url.strip().rstrip("/")
        if isinstance(timeout, bool) or not isinstance(timeout, (int, float)) or not math.isfinite(timeout) or timeout <= 0:
            raise ValueError("timeout must be a positive number of seconds")
        self.timeout = timeout
        if api_token is None:
            api_token = ""
        if not isinstance(api_token, str):
            raise TypeError("api_token must be a string")
        if api_token.strip() == "" and api_token != "":
            raise ValueError("api_token must not be blank")
        self.api_token = api_token.strip()
        self._opener = urllib.request.build_opener(_NoRedirect())

    # -- system -----------------------------------------------------------
    def health(self) -> Dict[str, Any]:
        return self._request("GET", PREDEFINED_ROUTES["system.health"])

    def list_routes(self, category: str = "all") -> Dict[str, Any]:
        return self._request("GET", PREDEFINED_ROUTES["system.routes"], params={"category": normalize_route_category(category)})

    def resolve_routes(self, category: str) -> List[Dict[str, Any]]:
        return self.list_routes(category).get("routes", [])

    def run_verification(self, tenant_id: str = "python-verify") -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["system.verify"], {"tenant_id": tenant_id})

    # -- payments / invoices / payouts ------------------------------------
    def stk_push(self, payload: Dict[str, Any]) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["payments.stk"], payload)

    def card_checkout(self, payload: Dict[str, Any]) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["payments.card"], payload)

    def list_payments(self, tenant_id: str, status: str = "", rail: str = "") -> Dict[str, Any]:
        params: Dict[str, Any] = {"tenant_id": tenant_id}
        if status:
            params["status"] = status
        if rail:
            params["rail"] = rail
        return self._request("GET", PREDEFINED_ROUTES["payments.list"], params=params)

    def create_invoice(self, payload: Dict[str, Any]) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["invoices.manage"], payload)

    def list_invoices(self, tenant_id: str) -> Dict[str, Any]:
        return self._request("GET", PREDEFINED_ROUTES["invoices.manage"], params={"tenant_id": tenant_id})

    def b2c_payout(self, payload: Dict[str, Any]) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["payouts.b2c"], payload)

    def list_payouts(self, tenant_id: str) -> Dict[str, Any]:
        return self._request("GET", PREDEFINED_ROUTES["payouts.list"], params={"tenant_id": tenant_id})

    # -- ledger / reconciliation / audit ----------------------------------
    def ledger_journals(self, tenant_id: str, ref_id: str = "") -> Dict[str, Any]:
        params: Dict[str, Any] = {"tenant_id": tenant_id}
        if ref_id:
            params["ref_id"] = ref_id
        return self._request("GET", PREDEFINED_ROUTES["ledger.journals"], params=params)

    def ledger_balance(self, tenant_id: str, account: str, currency: str = "KES") -> Dict[str, Any]:
        return self._request("GET", PREDEFINED_ROUTES["ledger.balance"], params={
            "tenant_id": tenant_id, "account": account, "currency": currency,
        })

    def trial_balance(self, tenant_id: str, currency: str = "KES") -> Dict[str, Any]:
        return self._request("GET", PREDEFINED_ROUTES["ledger.trial_balance"], params={
            "tenant_id": tenant_id, "currency": currency,
        })

    def reconcile(self, tenant_id: str, provider: str, lines: List[Dict[str, Any]]) -> Dict[str, Any]:
        normalized = normalize_provider(provider)
        if not normalized:
            raise ValueError("provider is required")
        return self._request("POST", PREDEFINED_ROUTES["reconcile.run"], {
            "tenant_id": tenant_id, "provider": normalized, "lines": lines,
        })

    def list_audit(self, tenant_id: str) -> Dict[str, Any]:
        return self._request("GET", PREDEFINED_ROUTES["audit.list"], params={"tenant_id": tenant_id})

    def verify_audit_chain(self, tenant_id: str = "") -> Dict[str, Any]:
        params = {"tenant_id": tenant_id} if tenant_id else {}
        return self._request("GET", PREDEFINED_ROUTES["audit.verify"], params=params)

    # -- M-Pesa extended rails --------------------------------------------
    def mpesa_stk_query(self, tenant_id: str, checkout_request_id: str) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["mpesa.stk_query"], {
            "tenant_id": tenant_id, "checkout_request_id": checkout_request_id,
        })

    def mpesa_c2b_register(self, payload: Dict[str, Any]) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["mpesa.c2b_register"], payload)

    def mpesa_c2b_simulate(self, payload: Dict[str, Any]) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["mpesa.c2b_simulate"], payload)

    def mpesa_b2b(self, payload: Dict[str, Any]) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["mpesa.b2b"], payload)

    def provider_operation(self, tenant_id: str, operation_id: str) -> Dict[str, Any]:
        return self._request("GET", PREDEFINED_ROUTES["operations.get"], params={
            "tenant_id": tenant_id, "operation_id": operation_id,
        })

    def mpesa_reversal(self, payload: Dict[str, Any]) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["mpesa.reversal"], payload)

    def mpesa_status(self, payload: Dict[str, Any]) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["mpesa.status"], payload)

    def mpesa_balance(self, payload: Dict[str, Any]) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["mpesa.balance"], payload)

    def mpesa_b2c_hakikisha(self, tenant_id: str, phone: str) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["mpesa.b2c_hakikisha"], {
            "tenant_id": tenant_id, "phone": phone,
        })

    def mpesa_b2b_hakikisha(self, tenant_id: str, identifier_type: str, identifier: str) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["mpesa.b2b_hakikisha"], {
            "tenant_id": tenant_id, "identifier_type": identifier_type, "identifier": identifier,
        })

    # -- Airtel Money rails ------------------------------------------------
    def airtel_stk(self, payload: Dict[str, Any]) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["airtel.stk"], payload)

    def airtel_payout(self, payload: Dict[str, Any]) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["airtel.payout"], payload)

    def airtel_refund(self, payload: Dict[str, Any]) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["airtel.refund"], payload)

    def airtel_status(self, payload: Dict[str, Any]) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["airtel.status"], payload)

    def airtel_balance(self, tenant_id: str, msisdn: str) -> Dict[str, Any]:
        return self._request("POST", PREDEFINED_ROUTES["airtel.balance"], {
            "tenant_id": tenant_id, "msisdn": msisdn,
        })

    # -- transport ---------------------------------------------------------
    def _request(
        self,
        method: str,
        path: str,
        payload: Optional[Dict[str, Any]] = None,
        params: Optional[Dict[str, Any]] = None,
    ) -> Dict[str, Any]:
        if params:
            path += "?" + urllib.parse.urlencode(params)
        data = json.dumps(payload).encode("utf-8") if payload is not None else None
        headers = {"Content-Type": "application/json", "Accept": "application/json"}
        if self.api_token:
            headers["Authorization"] = "Bearer " + self.api_token
        req = urllib.request.Request(
            f"{self.base_url}{path}", data=data, headers=headers, method=method,
        )
        try:
            with self._opener.open(req, timeout=self.timeout) as resp:
                raw = resp.read(MAX_RESPONSE_BYTES + 1)
        except urllib.error.HTTPError as exc:
            payload: Dict[str, Any] = {}
            message = f"HTTP {exc.code}"
            try:
                body = exc.read(MAX_RESPONSE_BYTES + 1)
            except Exception:
                body = b""
            if body:
                try:
                    parsed = json.loads(body.decode("utf-8", errors="replace"))
                except (ValueError, UnicodeDecodeError):
                    parsed = None
                if isinstance(parsed, dict):
                    payload = parsed
                    detail = parsed.get("error")
                    if isinstance(detail, str) and detail:
                        message = detail
            raise KenyaPaymentsError(exc.code, payload, message) from None
        if len(raw) > MAX_RESPONSE_BYTES:
            raise ValueError(f"response exceeds {MAX_RESPONSE_BYTES} bytes")
        if not raw:
            return {}
        parsed = json.loads(raw.decode("utf-8"))
        if not isinstance(parsed, dict):
            raise ValueError("expected a JSON object response")
        return parsed
