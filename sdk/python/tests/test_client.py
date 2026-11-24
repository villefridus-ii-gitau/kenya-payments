import json
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer

from kenya_payments import (
    PREDEFINED_ROUTES,
    KenyaPaymentsClient,
    calculate_kenya_vat,
    cents_to_kes,
    kes_to_cents,
)


class _Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        p = self.path.split("?", 1)[0]
        if p == PREDEFINED_ROUTES["system.health"]:
            self._send(200, {"status": "ok"})
        elif p == PREDEFINED_ROUTES["ledger.trial_balance"]:
            self._send(200, {"balanced": True, "total_debits": 1000, "total_credits": 1000})
        elif p == PREDEFINED_ROUTES["audit.verify"]:
            self._send(200, {"valid": True})
        else:
            self._send(200, {"routes": []})

    def do_POST(self):
        p = self.path.split("?", 1)[0]
        if p == PREDEFINED_ROUTES["system.verify"]:
            self._send(200, {"passed": True})
        elif p == PREDEFINED_ROUTES["reconcile"]:
            self._send(200, {"matched_count": 1})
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

    def test_money_and_vat_helpers(self):
        self.assertEqual(kes_to_cents(1500.50), 150050)
        self.assertEqual(cents_to_kes(150050), "KES 1500.50")
        self.assertEqual(calculate_kenya_vat(100000, exempt=False), (16000, 116000))
        self.assertEqual(calculate_kenya_vat(100000, exempt=True), (0, 100000))

    def test_http_client(self):
        c = KenyaPaymentsClient(self.url)
        self.assertEqual(c.health()["status"], "ok")
        self.assertEqual(c.stk_push({"amount_cents": 1000})["id"], "kp_py_1")
        self.assertEqual(c.create_invoice({"lines": []})["id"], "kp_py_1")
        self.assertEqual(c.b2c_payout({"amount_cents": 500})["id"], "kp_py_1")
        self.assertTrue(c.trial_balance("gck")["balanced"])
        self.assertEqual(c.reconcile("gck", "mpesa", [])["matched_count"], 1)
        self.assertTrue(c.verify_audit_chain("gck")["valid"])
        self.assertTrue(c.run_verification("gck")["passed"])


if __name__ == "__main__":
    unittest.main()
