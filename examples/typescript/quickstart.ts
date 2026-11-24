import { KenyaPaymentsClient } from '../../sdk/typescript/index.ts';

async function main(): Promise<void> {
  const client = new KenyaPaymentsClient(process.env.KP_URL || 'http://localhost:8093');
  const health = await client.health();
  console.log('Health:', health);
  const report = await client.runVerification('ts-kp');
  console.log('Verification passed:', report.passed);
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
