import json
import threading
import time
import unittest
import urllib.error
from http.server import BaseHTTPRequestHandler, HTTPServer

from kenya_payments import (
    PREDEFINED_ROUTES,
    KenyaPaymentsClient,
    KenyaPaymentsError,
    calculate_kenya_vat,
    cents_to_kes,
    kes_to_cents,
    normalize_provider,
)


class _Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        self.server.last_auth = self.headers.get("Authorization")
        p = self.path.split("?", 1)[0]
        if p == PREDEFINED_ROUTES["system.health"]:
            self._send(200, {"status": "ok"})
        elif p == PREDEFINED_ROUTES["ledger.trial_balance"]:
            self._send(200, {"balanced": True, "total_debits": 1000, "total_credits": 1000})
        elif p == PREDEFINED_ROUTES["audit.verify"]:
            self._send(200, {"valid": True})
        elif p == "/large":
            self.send_response(200)
            self.send_header("Content-Length", str(9 * 1024 * 1024))
            self.end_headers()
            self.wfile.write(b"x" * (9 * 1024 * 1024))
        elif p == "/html":
            self.send_response(200)
            self.send_header("Content-Type", "text/html")
            self.end_headers()
            self.wfile.write(b"<html>not json</html>")
        elif p == "/boom":
            self.send_response(500)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(b'{"error":"boom"}')
        elif p == "/badrequest":
            self.send_response(400)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(b'{"error":"bad request"}')
        else:
            self._send(200, {"routes": []})

    def do_POST(self):
        p = self.path.split("?", 1)[0]
        if p == PREDEFINED_ROUTES["system.verify"]:
            self._send(200, {"passed": True})
        elif p == PREDEFINED_ROUTES["reconcile"]:
            self._send(200, {"matched_count": 1})
        elif p in ("/v1/mpesa/b2c/hakikisha", "/v1/mpesa/b2b/hakikisha"):
            body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            self._send(200, {"path": p, "body": body, "auth": self.headers.get("Authorization")})
        else:
            self._send(201, {"id": "kp_py_1", "status": "pending"})

    def log_message(self, format, *args):
        return

    def _send(self, code, obj):
        raw = json.dumps(obj).encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)


class TestKenyaPaymentsPythonSDK(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.srv = HTTPServer(("127.0.0.1", 0), _Handler)
        cls.th = threading.Thread(target=cls.srv.serve_forever, daemon=True)
        cls.th.start()
        cls.url = f"http://127.0.0.1:{cls.srv.server_port}"

    @classmethod
    def tearDownClass(cls):
        cls.srv.shutdown()
        cls.srv.server_close()

    def test_http_errors_and_oversized_responses(self):
        c = KenyaPaymentsClient(self.url)
        with self.assertRaises(ValueError):
            c._request("GET", "/large")
        with self.assertRaises(json.JSONDecodeError):
            c._request("GET", "/html")
        with self.assertRaises(KenyaPaymentsError) as ctx:
            c._request("GET", "/boom")
        self.assertEqual(ctx.exception.status, 500)
        self.assertEqual(ctx.exception.payload.get("error"), "boom")
        with self.assertRaises(KenyaPaymentsError) as bad:
            c._request("GET", "/badrequest")
        self.assertEqual(bad.exception.status, 400)

    def test_api_token_header(self):
        c = KenyaPaymentsClient(self.url, api_token="sdk-token")
        c.health()
        self.assertEqual(self.srv.last_auth, "Bearer sdk-token")

    def test_request_timeout(self):
        class SlowHandler(BaseHTTPRequestHandler):
            def do_GET(self):
                time.sleep(0.3)
                self._send(200, {"status": "ok"})

            def _send(self, code, obj):
                raw = json.dumps(obj).encode("utf-8")
                self.send_response(code)
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                try:
                    self.wfile.write(raw)
                except BrokenPipeError:
                    pass

            def log_message(self, format, *args):
                return

        srv = HTTPServer(("127.0.0.1", 0), SlowHandler)
        th = threading.Thread(target=srv.serve_forever, daemon=True)
        th.start()
        try:
            c = KenyaPaymentsClient(f"http://127.0.0.1:{srv.server_port}", timeout=0.05)
            with self.assertRaises(OSError):
                c.health()
        finally:
            srv.shutdown()
            srv.server_close()

    def test_randomized_http_error_matrix(self):
        cases = []
        statuses = [200, 400, 401, 500, 503]
        bodies = [b'{"status":"ok"}', b"not-json", b"", b'{"error":"boom"}']
        for i in range(20):
            cases.append((statuses[i % len(statuses)], bodies[(i // len(statuses)) % len(bodies)]))

        class MatrixHandler(BaseHTTPRequestHandler):
            def do_GET(self):
                idx = int(self.path.rsplit("/", 1)[-1])
                code, raw = cases[idx]
                self.send_response(code)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(raw)

            def log_message(self, format, *args):
                return

        srv = HTTPServer(("127.0.0.1", 0), MatrixHandler)
        th = threading.Thread(target=srv.serve_forever, daemon=True)
        th.start()
        try:
            c = KenyaPaymentsClient(f"http://127.0.0.1:{srv.server_port}")
            for i in range(len(cases)):
                try:
                    c._request("GET", f"/matrix/{i}")
                except (urllib.error.HTTPError, KenyaPaymentsError, ValueError, json.JSONDecodeError, OSError):
                    pass
        finally:
            srv.shutdown()
            srv.server_close()

    def test_route_table_matches_go_registry(self):
        expected = {
            "system.health", "system.routes", "system.verify",
            "payments.stk", "payments.card", "payments.list", "invoices.manage",
            "payouts.b2c", "payouts.list", "ledger.journals", "ledger.balance",
            "ledger.trial_balance", "reconcile.run",
            "mpesa.stk_query", "mpesa.c2b_register", "mpesa.c2b_simulate",
            "mpesa.b2b", "mpesa.reversal", "mpesa.status", "mpesa.balance",
            "mpesa.b2c_hakikisha", "mpesa.b2b_hakikisha",
            "airtel.stk", "airtel.payout", "airtel.refund", "airtel.status",
            "airtel.balance", "webhooks.mpesa_stk", "webhooks.mpesa_c2b",
            "webhooks.mpesa_b2c", "webhooks.mpesa_reversal", "webhooks.airtel",
            "webhooks.card", "audit.list", "audit.verify",
        }
        self.assertTrue(expected.issubset(PREDEFINED_ROUTES))
        self.assertEqual(PREDEFINED_ROUTES["airtel.balance"], "/v1/airtel/balance")

    def test_money_and_vat_helpers(self):
        self.assertEqual(kes_to_cents(1500.50), 150050)
        self.assertEqual(cents_to_kes(150050), "KES 1500.50")
        self.assertEqual(calculate_kenya_vat(100000, exempt=False), (16000, 116000))
        self.assertEqual(calculate_kenya_vat(100000, exempt=True), (0, 100000))
        self.assertEqual(cents_to_kes(-150050), "KES -1500.50")
        self.assertEqual(cents_to_kes(-1), "KES -0.01")
        self.assertEqual(kes_to_cents(-1500.5), -150050)
        self.assertEqual(kes_to_cents(0.125), 13)
        self.assertEqual(normalize_provider("M-Pesa"), "mpesa")
        self.assertEqual(normalize_provider("mpsea"), "mpesa")
        self.assertEqual(normalize_provider("Airtel Money"), "airtel")
        with self.assertRaises(ValueError):
            kes_to_cents(1e308)
        with self.assertRaises(TypeError):
            kes_to_cents(True)
        with self.assertRaises(TypeError):
            kes_to_cents("1500")
        with self.assertRaises(TypeError):
            cents_to_kes(1500.9)
        with self.assertRaises(TypeError):
            cents_to_kes(True)
        with self.assertRaises(TypeError):
            calculate_kenya_vat(100.5)
        with self.assertRaises(TypeError):
            normalize_provider(None)
        self.assertEqual(normalize_provider("none"), "none")
        from kenya_payments.client import normalize_route_category
        self.assertEqual(normalize_route_category(""), "all")
        with self.assertRaises(TypeError):
            normalize_route_category(None)
        with self.assertRaises(ValueError):
            KenyaPaymentsClient(None)
        with self.assertRaises(ValueError):
            KenyaPaymentsClient("htp://localhost:8093")
        with self.assertRaises(ValueError):
            KenyaPaymentsClient("http://127.0.0.1:8093", timeout=0)
        with self.assertRaises(ValueError):
            KenyaPaymentsClient("http://127.0.0.1:8093", timeout=-1)
        with self.assertRaises(ValueError):
            KenyaPaymentsClient("http://127.0.0.1:8093", api_token="   ")
        with self.assertRaises(ValueError):
            c_reconcile = KenyaPaymentsClient(self.url)
            c_reconcile.reconcile("gck", "", [])

    def test_http_client(self):
        c = KenyaPaymentsClient(self.url, api_token="operator")
        self.assertEqual(c.health()["status"], "ok")
        self.assertEqual(c.stk_push({"amount_cents": 1000})["id"], "kp_py_1")
        self.assertEqual(c.create_invoice({"lines": []})["id"], "kp_py_1")
        self.assertEqual(c.b2c_payout({"amount_cents": 500})["id"], "kp_py_1")
        self.assertTrue(c.trial_balance("gck")["balanced"])
        self.assertEqual(c.reconcile("gck", "mpesa", [])["matched_count"], 1)
        self.assertTrue(c.verify_audit_chain("gck")["valid"])
        self.assertTrue(c.run_verification("gck")["passed"])
        self.assertEqual(c.card_checkout({"amount_cents": 1000})["id"], "kp_py_1")
        self.assertEqual(c.airtel_stk({"amount_cents": 1000})["id"], "kp_py_1")
        self.assertEqual(c.mpesa_stk_query("gck", "ws_CO_1")["id"], "kp_py_1")
        self.assertEqual(c.mpesa_b2c_hakikisha("gck", "0712345678"), {
            "path": "/v1/mpesa/b2c/hakikisha",
            "body": {"tenant_id": "gck", "phone": "0712345678"},
            "auth": "Bearer operator",
        })
        self.assertEqual(c.mpesa_b2b_hakikisha("gck", "4", "060000"), {
            "path": "/v1/mpesa/b2b/hakikisha",
            "body": {"tenant_id": "gck", "identifier_type": "4", "identifier": "060000"},
            "auth": "Bearer operator",
        })
        self.assertEqual(c.list_payments("gck")["routes"], [])
        self.assertTrue(c.list_routes("mpse")["routes"] == [])
        self.assertEqual(c.reconcile("gck", "MPESA", [])["matched_count"], 1)


if __name__ == "__main__":
    unittest.main()
