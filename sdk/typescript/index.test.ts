import test from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import { calculateKenyaVat, centsToKes, KenyaPaymentsClient, KenyaPaymentsHTTPError, kesToCents, normalizeProvider, normalizeRouteCategory, PREDEFINED_ROUTES } from './index.ts';

test('money helpers & routes', () => {
  assert.equal(kesToCents(1500.5), 150050);
  assert.equal(centsToKes(150050), 'KES 1500.50');
  assert.equal(PREDEFINED_ROUTES['payments.stk'], '/v1/payments/stk-push');
  assert.equal(centsToKes(-150050), 'KES -1500.50');
  assert.equal(centsToKes(-1), 'KES -0.01');
  assert.equal(kesToCents(-1500.5), -150050);
  assert.equal(kesToCents(0.125), 13);
  assert.equal(normalizeProvider('M-Pesa'), 'mpesa');
  assert.equal(normalizeProvider('mpsea'), 'mpesa');
  assert.equal(normalizeProvider('Airtel Money'), 'airtel');
  assert.equal(normalizeProvider('Paystack'), 'card');
  assert.deepEqual(calculateKenyaVat(100000, false), [16000, 116000]);
  assert.equal(normalizeRouteCategory('mpse'), 'mpesa');
  assert.equal(normalizeRouteCategory('M-Pesa'), 'mpesa');
});

test('pending operations preserve the operation ID and can be queried', async () => {
  const srv = http.createServer((req, res) => {
    const status = req.method === 'POST' ? 409 : 200;
    res.writeHead(status, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify(status === 409 ? { error: 'awaiting confirmation', operation_id: 'op-test' } : { path: req.url, status: 'pending' }));
  });
  await new Promise<void>((resolve) => srv.listen(0, '127.0.0.1', resolve));
  const addr = srv.address();
  if (!addr || typeof addr === 'string') throw new Error('bad addr');
  const client = new KenyaPaymentsClient(`http://127.0.0.1:${addr.port}`);
  try {
    await assert.rejects(() => client.mpesaB2b({ tenant_id: 'tenant' }), (err) => {
      return err instanceof KenyaPaymentsHTTPError && err.status === 409 && err.payload.operation_id === 'op-test';
    });
    assert.deepEqual(await client.providerOperation('tenant', 'op-test'), {
      path: '/v1/provider-operations?tenant_id=tenant&operation_id=op-test',
      status: 'pending',
    });
  } finally {
    await new Promise<void>((resolve) => srv.close(() => resolve()));
  }
});

test('client sends API auth token', async () => {
  let lastAuth = '';
  const srv = http.createServer((req, res) => {
    lastAuth = req.headers.authorization ?? '';
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ status: 'ok' }));
  });
  await new Promise<void>((r) => srv.listen(0, '127.0.0.1', r));
  const addr = srv.address();
  if (!addr || typeof addr === 'string') throw new Error('bad addr');
  const client = new KenyaPaymentsClient(`http://127.0.0.1:${addr.port}`, 15000, 'sdk-token');
  try {
    await client.health();
    assert.equal(lastAuth, 'Bearer sdk-token');
  } finally {
    await new Promise<void>((r) => srv.close(() => r()));
  }
});

test('client request timeout is enforced', async () => {
  const srv = http.createServer((_req, res) => {
    setTimeout(() => {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ status: 'ok' }));
    }, 200);
  });
  await new Promise<void>((r) => srv.listen(0, '127.0.0.1', r));
  const addr = srv.address();
  if (!addr || typeof addr === 'string') throw new Error('bad addr');
  const client = new KenyaPaymentsClient(`http://127.0.0.1:${addr.port}`, 20);
  try {
    await assert.rejects(() => client.health());
  } finally {
    await new Promise<void>((r) => srv.close(() => r()));
  }
});

test('randomized HTTP error matrix', async () => {
  const statuses = [200, 400, 401, 500, 503];
  const bodies = [JSON.stringify({ status: 'ok' }), 'not-json', '', JSON.stringify({ error: 'boom' })];
  const srv = http.createServer((req, res) => {
    const i = Number((req.url ?? '').split('/').pop());
    const code = statuses[i % statuses.length];
    const body = bodies[Math.floor(i / statuses.length) % bodies.length];
    res.writeHead(code, { 'Content-Type': 'application/json' });
    res.end(body);
  });
  await new Promise<void>((r) => srv.listen(0, '127.0.0.1', r));
  const addr = srv.address();
  if (!addr || typeof addr === 'string') throw new Error('bad addr');
  const client = new KenyaPaymentsClient(`http://127.0.0.1:${addr.port}`);
  try {
    for (let i = 0; i < 20; i++) {
      try {
        await (client as any).request('GET', `/matrix/${i}`);
      } catch (e) {
        if (!(e instanceof Error)) throw new Error('non-Error thrown');
      }
    }
  } finally {
    await new Promise<void>((r) => srv.close(() => r()));
  }
});

test('route table mirrors the Go registry', () => {
  const expected = [
    'system.health', 'system.routes', 'system.verify', 'payments.stk', 'payments.card',
    'payments.list', 'invoices.manage', 'payouts.b2c', 'payouts.list', 'ledger.journals',
    'ledger.balance', 'ledger.trial_balance', 'reconcile.run', 'mpesa.stk_query',
    'mpesa.c2b_register', 'mpesa.c2b_simulate', 'mpesa.b2b', 'mpesa.reversal',
    'mpesa.status', 'mpesa.balance', 'mpesa.b2c_hakikisha', 'mpesa.b2b_hakikisha',
    'airtel.stk', 'airtel.payout', 'airtel.refund',
    'airtel.status', 'airtel.balance', 'webhooks.mpesa_stk', 'webhooks.mpesa_c2b',
    'webhooks.mpesa_b2c', 'webhooks.mpesa_reversal', 'webhooks.airtel', 'webhooks.card',
    'audit.list', 'audit.verify',
  ];
  for (const key of expected) assert.ok(PREDEFINED_ROUTES[key as keyof typeof PREDEFINED_ROUTES], key);
  assert.equal(PREDEFINED_ROUTES['airtel.balance'], '/v1/airtel/balance');
});

test('KenyaPaymentsClient interacts over HTTP', async () => {
  const srv = http.createServer(async (req, res) => {
    if (req.method === 'POST' && (req.url === '/v1/mpesa/b2c/hakikisha' || req.url === '/v1/mpesa/b2b/hakikisha')) {
      let payload = '';
      for await (const chunk of req) payload += chunk;
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ path: req.url, body: JSON.parse(payload), auth: req.headers.authorization }));
      return;
    }
    if (req.url === '/large') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end('x'.repeat(9 * 1024 * 1024));
      return;
    }
    if (req.url === '/html') {
      res.writeHead(200, { 'Content-Type': 'text/html' });
      res.end('<html>not json</html>');
      return;
    }
    if (req.url === '/boom') {
      res.writeHead(500, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ error: 'boom' }));
      return;
    }
    if (req.url === '/badrequest') {
      res.writeHead(400, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ error: 'bad request' }));
      return;
    }
    res.writeHead(200, { 'Content-Type': 'application/json' });
    if (req.url?.startsWith('/health')) res.end(JSON.stringify({ status: 'ok' }));
    else res.end(JSON.stringify({ id: 'kp_1', balanced: true, passed: true, valid: true }));
  });
  await new Promise<void>((r) => srv.listen(0, '127.0.0.1', r));
  const addr = srv.address();
  if (!addr || typeof addr === 'string') throw new Error('bad addr');
  const client = new KenyaPaymentsClient(`http://127.0.0.1:${addr.port}`, 15000, 'operator');
  try {
    assert.equal((await client.health()).status, 'ok');
    assert.equal((await client.stkPush({ amount_cents: 1000 })).id, 'kp_1');
    assert.equal((await client.trialBalance('gck')).balanced, true);
    assert.equal((await client.verifyAuditChain('gck')).valid, true);
    assert.equal((await client.runVerification('gck')).passed, true);
    assert.equal((await client.cardCheckout({ amount_cents: 1000 })).id, 'kp_1');
    assert.equal((await client.airtelStk({ amount_cents: 1000 })).id, 'kp_1');
    assert.equal((await client.mpesaStkQuery('gck', 'ws_CO_1')).id, 'kp_1');
    assert.deepEqual(await client.mpesaB2cHakikisha('gck', '0712345678'), {
      path: '/v1/mpesa/b2c/hakikisha', body: { tenant_id: 'gck', phone: '0712345678' }, auth: 'Bearer operator',
    });
    assert.deepEqual(await client.mpesaB2bHakikisha('gck', '4', '060000'), {
      path: '/v1/mpesa/b2b/hakikisha', body: { tenant_id: 'gck', identifier_type: '4', identifier: '060000' }, auth: 'Bearer operator',
    });
    assert.equal((await client.listPayments('gck')).balanced, true);
    assert.ok(Array.isArray(await client.resolveRoutes('mpse')));
    assert.equal((await client.reconcile('gck', 'MPESA', [])).matched_count, undefined);
    await assert.rejects(() => (client as any).request('GET', '/large'), /exceeds/);
    await assert.rejects(() => (client as any).request('GET', '/html'), /invalid JSON response/);
    await assert.rejects(() => (client as any).request('GET', '/boom'), /HTTP 500: boom/);
    await assert.rejects(() => (client as any).request('GET', '/badrequest'), /HTTP 400: bad request/);
  } finally {
    await new Promise<void>((r) => srv.close(() => r()));
  }
});

test('misuse guards', () => {
  assert.throws(() => kesToCents(1e308));
  assert.throws(() => kesToCents(Number.NaN));
  assert.throws(() => centsToKes(Number.NaN));
  assert.throws(() => centsToKes(1500.9));
  assert.throws(() => centsToKes(Infinity));
  assert.throws(() => calculateKenyaVat(100.5));
  assert.throws(() => calculateKenyaVat(Number.MAX_SAFE_INTEGER - 1), /out of range/);
  assert.throws(() => normalizeProvider(null as any), /must be a string/);
  assert.throws(() => normalizeRouteCategory(undefined as any), /must be a string/);
  assert.equal(normalizeRouteCategory(''), 'all');
  assert.throws(() => new KenyaPaymentsClient(null as any));
  assert.throws(() => new KenyaPaymentsClient('htp://localhost:8093'));
  assert.throws(() => new KenyaPaymentsClient('http://localhost:8093', 0));
  assert.throws(() => new KenyaPaymentsClient('http://localhost:8093', Number.NaN));
  assert.throws(() => new KenyaPaymentsClient('http://localhost:8093', 15000, '   '));
  assert.throws(() => new KenyaPaymentsClient('http://localhost:8093', 15000, null as any));
});
