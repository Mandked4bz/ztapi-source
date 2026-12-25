import { parsePricingEnvelope } from '../api/contracts';

// Never send the console session, even during an authenticated SPA navigation.
// Coalesce StrictMode remounts, but never retain a user's catalog between visits.
let pending: Promise<ReturnType<typeof parsePricingEnvelope>> | undefined;
export function readPublicDirectory() {
  return pending ??= fetch('/api/pricing', { credentials: 'omit', cache: 'no-store' })
    .then(async response => {
      if (!response.ok) throw new Error('Public directory unavailable');
      return parsePricingEnvelope(await response.json());
    })
    .finally(() => { pending = undefined; });
}
