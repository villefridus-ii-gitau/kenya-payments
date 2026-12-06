// Mirrors routes.AllRoutes() in the Go library. Legacy keys remain as aliases.
const MAX_RESPONSE_BYTES = 8 * 1024 * 1024;

export const PREDEFINED_ROUTES = {
  'system.health': '/health',
  'system.routes': '/v1/routes',
  'system.verify': '/v1/verify/run',
  'payments.stk': '/v1/payments/stk-push',
  'payments.card': '/v1/payments/card',
  'payments.list': '/v1/payments',
  'invoices.manage': '/v1/invoices',
  'invoices': '/v1/invoices',
  'payouts.b2c': '/v1/payouts/b2c',
  'payouts.list': '/v1/payouts',
  'ledger.journals': '/v1/ledger/journals',
  'ledger.balance': '/v1/ledger/balance',
  'ledger.trial_balance': '/v1/ledger/trial-balance',
  'reconcile.run': '/v1/reconcile',
  'reconcile': '/v1/reconcile',
  'mpesa.stk_query': '/v1/mpesa/stk/query',
  'mpesa.c2b_register': '/v1/mpesa/c2b/register',
  'mpesa.c2b_simulate': '/v1/mpesa/c2b/simulate',
  'mpesa.b2b': '/v1/mpesa/b2b',
  'mpesa.reversal': '/v1/mpesa/reversal',
  'operations.get': '/v1/provider-operations',
  'mpesa.status': '/v1/mpesa/transaction-status',
  'mpesa.balance': '/v1/mpesa/account-balance',
  'mpesa.b2c_hakikisha': '/v1/mpesa/b2c/hakikisha',
  'mpesa.b2b_hakikisha': '/v1/mpesa/b2b/hakikisha',
  'airtel.stk': '/v1/airtel/stk-push',
  'airtel.payout': '/v1/airtel/payout',
  'airtel.refund': '/v1/airtel/refund',
  'airtel.status': '/v1/airtel/transaction-status',
  'airtel.balance': '/v1/airtel/balance',
  'webhooks.mpesa_stk': '/v1/webhooks/mpesa/stk',
  'webhooks.mpesa_c2b': '/v1/webhooks/mpesa/c2b',
  'webhooks.mpesa_b2c': '/v1/webhooks/mpesa/b2c',
  'webhooks.mpesa_b2b': '/v1/webhooks/mpesa/b2b',
  'webhooks.mpesa_reversal': '/v1/webhooks/mpesa/reversal',
  'webhooks.airtel': '/v1/webhooks/airtel',
  'webhooks.card': '/v1/webhooks/card',
  'audit.list': '/v1/audit',
  'audit.verify': '/v1/audit/verify',
  'ui': '/ui/',
} as const;

const ROUTE_CATEGORIES = [
  'all', 'system', 'payments', 'invoices', 'payouts', 'ledger',
  'reconcile', 'mpesa', 'airtel', 'webhooks', 'audit',
] as const;

export function kesToCents(amountKes: number): number {
  if (typeof amountKes !== 'number' || !Number.isFinite(amountKes)) throw new Error('amountKes must be a finite number');
  // Match the Go SDK: half away from zero, never banker's rounding.
  const magnitude = Math.floor(Math.abs(amountKes) * 100 + 0.5);
  if (!Number.isSafeInteger(magnitude)) throw new Error('amountKes is out of range');
  return amountKes < 0 ? -magnitude : magnitude;
}

export function centsToKes(cents: number): string {
  if (typeof cents !== 'number' || !Number.isSafeInteger(cents)) throw new Error('cents must be a safe integer');
  const sign = cents < 0 ? '-' : '';
  const magnitude = Math.abs(cents);
  return `KES ${sign}${Math.trunc(magnitude / 100)}.${String(magnitude % 100).padStart(2, '0')}`;
}

export function calculateKenyaVat(subtotalCents: number, exempt = false): [number, number] {
  if (typeof subtotalCents !== 'number' || !Number.isSafeInteger(subtotalCents)) throw new Error('subtotalCents must be a safe integer');
  if (exempt || subtotalCents <= 0) return [0, subtotalCents];
  if (subtotalCents > Math.floor(Number.MAX_SAFE_INTEGER / 1600)) throw new Error('subtotalCents is out of range');
  const vat = Math.floor((subtotalCents * 1600 + 5000) / 10000);
  if (!Number.isSafeInteger(vat)) throw new Error('subtotalCents is out of range');
  return [vat, subtotalCents + vat];
}

const PROVIDER_FAMILIES: Record<string, string> = {
  mpesa: 'mpesa', mpesadaraja: 'mpesa', mpesastk: 'mpesa', mpesac2b: 'mpesa',
  mpesab2c: 'mpesa', safaricom: 'mpesa', airtel: 'airtel', airtelmoney: 'airtel',
  airtelmoneyke: 'airtel', card: 'card', cardgateway: 'card', paystack: 'card', bank: 'bank',
  bankpesalink: 'bank', pesalink: 'bank',
};

function editDistance(a: string, b: string): number {
  const prev = Array.from({ length: b.length + 1 }, (_, i) => i);
  const cur = new Array<number>(b.length + 1).fill(0);
  for (let i = 1; i <= a.length; i++) {
    cur[0] = i;
    for (let j = 1; j <= b.length; j++) {
      cur[j] = Math.min(cur[j - 1] + 1, prev[j] + 1, prev[j - 1] + (a[i - 1] === b[j - 1] ? 0 : 1));
    }
    for (let j = 0; j <= b.length; j++) prev[j] = cur[j];
  }
  return prev[b.length];
}

function closest(token: string, candidates: readonly string[]): string {
  let best = '';
  let bestDistance = Infinity;
  for (const candidate of candidates) {
    const d = editDistance(token, candidate);
    if (d < bestDistance) { best = candidate; bestDistance = d; }
  }
  if (!best) return '';
  return bestDistance <= (best.length >= 5 ? 2 : 1) ? best : '';
}

/** Map misspelled/alternate provider names to a canonical family. */
export function normalizeProvider(provider: string): string {
  if (typeof provider !== 'string') throw new Error('provider must be a string');
  const token = provider.toLowerCase().replace(/[^a-z0-9]/g, '');
  if (!token) return '';
  if (PROVIDER_FAMILIES[token]) return PROVIDER_FAMILIES[token];
  for (const [key, value] of Object.entries(PROVIDER_FAMILIES)) {
    if (token.startsWith(key)) return value;
  }
  const near = closest(token, Object.keys(PROVIDER_FAMILIES));
  return near ? PROVIDER_FAMILIES[near] : token;
}

/** Resolve a route category, tolerating case, separators and typos. */
export function normalizeRouteCategory(category: string): string {
  if (typeof category !== 'string') throw new Error('category must be a string');
  const token = category.toLowerCase().replace(/[^a-z0-9]/g, '');
  if (!token || token === 'all') return 'all';
  const provider = normalizeProvider(token);
  if ((provider === 'mpesa' || provider === 'airtel') && (ROUTE_CATEGORIES as readonly string[]).includes(provider)) {
    return provider;
  }
  if ((ROUTE_CATEGORIES as readonly string[]).includes(token)) return token;
  const near = closest(token, ROUTE_CATEGORIES);
  if (near) return near;
  throw new Error(`unknown route category "${category}" (available: ${ROUTE_CATEGORIES.join(', ')})`);
}

type Params = Record<string, string | number | undefined>;

export class KenyaPaymentsHTTPError extends Error {
  readonly status: number;
  readonly payload: Record<string, unknown>;

  constructor(status: number, payload: Record<string, unknown>, message: string) {
    super(`HTTP ${status}: ${message}`);
    this.name = 'KenyaPaymentsHTTPError';
    this.status = status;
    this.payload = payload;
  }
}

export class KenyaPaymentsClient {
  private readonly baseUrl: string;
  private readonly timeoutMs: number;
  private readonly authToken: string;

  constructor(baseUrl: string = 'http://localhost:8093', timeoutMs = 15000, authToken = '') {
    if (typeof baseUrl !== 'string' || !baseUrl.trim()) throw new Error('baseUrl is required');
    let parsed: URL;
    try {
      parsed = new URL(baseUrl.trim());
    } catch {
      throw new Error('baseUrl must be a valid http(s) URL');
    }
    if ((parsed.protocol !== 'http:' && parsed.protocol !== 'https:') || !parsed.host) {
      throw new Error('baseUrl must be an http(s) URL with a host');
    }
    if (typeof timeoutMs !== 'number' || !Number.isFinite(timeoutMs) || timeoutMs <= 0) {
      throw new Error('timeoutMs must be a positive number');
    }
    if (typeof authToken !== 'string') throw new Error('authToken must be a string');
    if (authToken !== '' && authToken.trim() === '') throw new Error('authToken must not be blank');
    this.baseUrl = baseUrl.trim().replace(/\/+$/, '');
    this.timeoutMs = timeoutMs;
    this.authToken = authToken.trim();
  }

  private path(route: string, params?: Params): string {
    const query = new URLSearchParams();
    for (const [key, value] of Object.entries(params ?? {})) {
      if (value !== undefined && value !== '') query.set(key, String(value));
    }
    const suffix = query.toString();
    return suffix ? `${route}?${suffix}` : route;
  }

  // -- system -------------------------------------------------------------
  async health(): Promise<Record<string, unknown>> {
    return this.request('GET', PREDEFINED_ROUTES['system.health']);
  }

  async listRoutes(category = 'all'): Promise<Record<string, unknown>> {
    return this.request('GET', this.path(PREDEFINED_ROUTES['system.routes'], { category: normalizeRouteCategory(category) }));
  }

  async resolveRoutes(category: string): Promise<Array<Record<string, unknown>>> {
    const body = await this.listRoutes(category);
    return (body.routes as Array<Record<string, unknown>>) ?? [];
  }

  async runVerification(tenantId: string = 'ts-kp'): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['system.verify'], { tenant_id: tenantId });
  }

  // -- payments / invoices / payouts --------------------------------------
  async stkPush(payload: Record<string, unknown>): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['payments.stk'], payload);
  }

  async cardCheckout(payload: Record<string, unknown>): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['payments.card'], payload);
  }

  async listPayments(tenantId: string, status?: string, rail?: string): Promise<Record<string, unknown>> {
    return this.request('GET', this.path(PREDEFINED_ROUTES['payments.list'], { tenant_id: tenantId, status, rail }));
  }

  async createInvoice(payload: Record<string, unknown>): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['invoices.manage'], payload);
  }

  async listInvoices(tenantId: string): Promise<Record<string, unknown>> {
    return this.request('GET', this.path(PREDEFINED_ROUTES['invoices.manage'], { tenant_id: tenantId }));
  }

  async b2cPayout(payload: Record<string, unknown>): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['payouts.b2c'], payload);
  }

  async listPayouts(tenantId: string): Promise<Record<string, unknown>> {
    return this.request('GET', this.path(PREDEFINED_ROUTES['payouts.list'], { tenant_id: tenantId }));
  }

  // -- ledger / reconciliation / audit ------------------------------------
  async ledgerJournals(tenantId: string, refId?: string): Promise<Record<string, unknown>> {
    return this.request('GET', this.path(PREDEFINED_ROUTES['ledger.journals'], { tenant_id: tenantId, ref_id: refId }));
  }

  async ledgerBalance(tenantId: string, account: string, currency = 'KES'): Promise<Record<string, unknown>> {
    return this.request('GET', this.path(PREDEFINED_ROUTES['ledger.balance'], { tenant_id: tenantId, account, currency }));
  }

  async trialBalance(tenantId: string, currency = 'KES'): Promise<Record<string, unknown>> {
    return this.request('GET', this.path(PREDEFINED_ROUTES['ledger.trial_balance'], { tenant_id: tenantId, currency }));
  }

  async reconcile(tenantId: string, provider: string, lines: Array<Record<string, unknown>>): Promise<Record<string, unknown>> {
    const normalized = normalizeProvider(provider);
    if (!normalized) throw new Error('provider is required');
    return this.request('POST', PREDEFINED_ROUTES['reconcile.run'], {
      tenant_id: tenantId, provider: normalized, lines,
    });
  }

  async listAudit(tenantId: string): Promise<Record<string, unknown>> {
    return this.request('GET', this.path(PREDEFINED_ROUTES['audit.list'], { tenant_id: tenantId }));
  }

  async verifyAuditChain(tenantId = ''): Promise<Record<string, unknown>> {
    return this.request('GET', this.path(PREDEFINED_ROUTES['audit.verify'], { tenant_id: tenantId }));
  }

  // -- M-Pesa extended rails ----------------------------------------------
  async mpesaStkQuery(tenantId: string, checkoutRequestId: string): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['mpesa.stk_query'], {
      tenant_id: tenantId, checkout_request_id: checkoutRequestId,
    });
  }

  async mpesaC2bRegister(payload: Record<string, unknown>): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['mpesa.c2b_register'], payload);
  }

  async mpesaC2bSimulate(payload: Record<string, unknown>): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['mpesa.c2b_simulate'], payload);
  }

  async mpesaB2b(payload: Record<string, unknown>): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['mpesa.b2b'], payload);
  }

  async providerOperation(tenantId: string, operationId: string): Promise<Record<string, unknown>> {
    return this.request('GET', this.path(PREDEFINED_ROUTES['operations.get'], {
      tenant_id: tenantId, operation_id: operationId,
    }));
  }

  async mpesaReversal(payload: Record<string, unknown>): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['mpesa.reversal'], payload);
  }

  async mpesaStatus(payload: Record<string, unknown>): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['mpesa.status'], payload);
  }

  async mpesaBalance(payload: Record<string, unknown>): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['mpesa.balance'], payload);
  }

  async mpesaB2cHakikisha(tenantId: string, phone: string): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['mpesa.b2c_hakikisha'], {
      tenant_id: tenantId, phone,
    });
  }

  async mpesaB2bHakikisha(tenantId: string, identifierType: '2' | '4', identifier: string): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['mpesa.b2b_hakikisha'], {
      tenant_id: tenantId, identifier_type: identifierType, identifier,
    });
  }

  // -- Airtel Money rails --------------------------------------------------
  async airtelStk(payload: Record<string, unknown>): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['airtel.stk'], payload);
  }

  async airtelPayout(payload: Record<string, unknown>): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['airtel.payout'], payload);
  }

  async airtelRefund(payload: Record<string, unknown>): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['airtel.refund'], payload);
  }

  async airtelStatus(payload: Record<string, unknown>): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['airtel.status'], payload);
  }

  async airtelBalance(tenantId: string, msisdn: string): Promise<Record<string, unknown>> {
    return this.request('POST', PREDEFINED_ROUTES['airtel.balance'], { tenant_id: tenantId, msisdn });
  }

  private async readBoundedBody(res: Response): Promise<string> {
    if (!res.body) return '';
    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let text = '';
    let bytes = 0;
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      bytes += value.byteLength;
      if (bytes > MAX_RESPONSE_BYTES) {
        await reader.cancel();
        throw new Error(`response exceeds ${MAX_RESPONSE_BYTES} bytes`);
      }
      text += decoder.decode(value, { stream: true });
    }
    text += decoder.decode();
    return text;
  }

  private async request<T>(method: string, path: string, payload?: unknown): Promise<T> {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), this.timeoutMs);
    try {
      const headers: Record<string, string> = {
        'Content-Type': 'application/json', Accept: 'application/json',
      };
      if (this.authToken) headers.Authorization = `Bearer ${this.authToken}`;
      const res = await fetch(`${this.baseUrl}${path}`, {
        method,
        headers,
        body: payload === undefined ? undefined : JSON.stringify(payload),
        redirect: 'error',
        signal: controller.signal,
      });
      const text = await this.readBoundedBody(res);
      let parsed: Record<string, unknown> = {};
      if (text) {
        try {
          parsed = JSON.parse(text);
        } catch {
          throw new Error(`HTTP ${res.status}: invalid JSON response`);
        }
        if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) {
          throw new Error(`HTTP ${res.status}: expected a JSON object response`);
        }
      }
      if (!res.ok) {
        const detail = typeof parsed?.error === 'string' ? parsed.error : text;
        throw new KenyaPaymentsHTTPError(res.status, parsed, detail);
      }
      return parsed as T;
    } finally {
      clearTimeout(timer);
    }
  }
}
