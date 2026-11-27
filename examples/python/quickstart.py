"""Python SDK quickstart for Kenya Payments."""

from __future__ import annotations

import os
from kenya_payments import KenyaPaymentsClient, calculate_kenya_vat


def main() -> None:
    print("1. 16% Kenya VAT on KES 1000.00 (cents):", calculate_kenya_vat(100000))
    url = os.environ.get("KP_URL")
    if not url:
        print("2. Set KP_URL=http://localhost:8093 to run live calls.")
        return
    token = os.environ.get("KP_API_TOKEN", "")
    c = KenyaPaymentsClient(url, api_token=token)
    print("2. Health:", c.health())
    print("3. Verification:", c.run_verification("python-kp")["passed"])


if __name__ == "__main__":
    main()
