import { calculateKenyaVat, KenyaPaymentsClient, kesToCents } from '../../sdk/typescript/index.ts';

async function main(): Promise<void> {
  console.log('1. 16% Kenya VAT on KES 1000.00 (cents):', calculateKenyaVat(100000, false));

  const url = process.env.KP_URL;
  if (!url) {
    console.log('2. Set KP_URL=http://localhost:8093 to run live calls.');
    return;
  }

  const client = new KenyaPaymentsClient(
    url,
    15000,
    process.env.KP_API_TOKEN || '',
  );
  console.log('2. Health:', await client.health());
  console.log('3. Verification:', (await client.runVerification('ts-kp')).passed);
  console.log('4. STK amount in cents:', kesToCents(1500));
}

main().catch((err) => {
  console.error(err instanceof Error ? err.message : err);
  process.exit(1);
});
