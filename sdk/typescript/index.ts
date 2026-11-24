export const PREDEFINED_ROUTES = {
  'system.health': '/health',
  'system.routes': '/v1/routes',
  'system.verify': '/v1/verify/run',
  'payments.stk': '/v1/payments/stk-push',
  'payments.card': '/v1/payments/card',
  'payments.list': '/v1/payments',
  'invoices': '/v1/invoices',
  'payouts.b2c': '/v1/payouts/b2c',
  'ledger.trial_balance': '/v1/ledger/trial-balance',
  'reconcile': '/v1/reconcile',
  'audit.verify': '/v1/audit/verify',
} as const;

export function kesToCents(amountKes: number): number {
  return Math.round(amountKes * 100);
}

export function centsToKes(cents: number): string {
  const whole = Math.trunc(cents / 100);
  const frac = Math.abs(cents) % 100;
  return `KES ${whole}.${String(frac).padStart(2, '0')}`;
}

export class KenyaPaymentsClient {
  private readonly baseUrl: string;

  constructor(baseUrl: string = 'http://localhost:8093') {
    this.baseUrl = baseUrl.replace(/\/+$/, '');
  }

  async health(): Promise<Record<string, unknown>> {
    return this.request('GET', PREDEFINED_ROUTES['system.health']);
  }

  async stkPush(payload: Record<string, unknown>): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['payments.stk'], payload);
  }

  async createInvoice(payload: Record<string, unknown>): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['invoices'], payload);
  }

  async trialBalance(tenantId: string, currency: string = 'KES'): Promise<Record<string, unknown>> {
    const qs = new URLSearchParams({ tenant_id: tenantId, currency }).toString();
    return this.request('GET', `${PREDEFINED_ROUTES['ledger.trial_balance']}?${qs}`);
  }

  async verifyAuditChain(tenantId: string = ''): Promise<Record<string, unknown>> {
    const qs = tenantId ? `?tenant_id=${encodeURIComponent(tenantId)}` : '';
    return this.request('GET', `${PREDEFINED_ROUTES['audit.verify']}${qs}`);
  }

  async runVerification(tenantId: string = 'ts-kp'): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['system.verify'], { tenant_id: tenantId });
  }

  private async request<T>(method: string, path: string, payload?: unknown): Promise<T> {
    const res = await fetch(`${this.baseUrl}${path}`, {
      method,
      headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
      body: payload === undefined ? undefined : JSON.stringify(payload),
    });
    const text = await res.text();
    const parsed = text ? JSON.parse(text) : {};
    if (!res.ok) throw new Error(`HTTP ${res.status}: ${parsed.error || text}`);
    return parsed as T;
  }
}
