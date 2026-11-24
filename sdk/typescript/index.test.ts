import test from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import { centsToKes, KenyaPaymentsClient, kesToCents, PREDEFINED_ROUTES } from './index.ts';

test('money helpers & routes', () => {
  assert.equal(kesToCents(1500.5), 150050);
  assert.equal(centsToKes(150050), 'KES 1500.50');
  assert.equal(PREDEFINED_ROUTES['payments.stk'], '/v1/payments/stk-push');
});

test('KenyaPaymentsClient interacts over HTTP', async () => {
  const srv = http.createServer((req, res) => {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    if (req.url?.startsWith('/health')) res.end(JSON.stringify({ status: 'ok' }));
    else res.end(JSON.stringify({ id: 'kp_1', balanced: true, passed: true, valid: true }));
  });
  await new Promise<void>((r) => srv.listen(0, '127.0.0.1', r));
  const addr = srv.address();
  if (!addr || typeof addr === 'string') throw new Error('bad addr');
  const client = new KenyaPaymentsClient(`http://127.0.0.1:${addr.port}`);
  try {
    assert.equal((await client.health()).status, 'ok');
    assert.equal((await client.stkPush({ amount_cents: 1000 })).id, 'kp_1');
    assert.equal((await client.trialBalance('gck')).balanced, true);
    assert.equal((await client.verifyAuditChain('gck')).valid, true);
    assert.equal((await client.runVerification('gck')).passed, true);
  } finally {
    await new Promise<void>((r) => srv.close(() => r()));
  }
});
