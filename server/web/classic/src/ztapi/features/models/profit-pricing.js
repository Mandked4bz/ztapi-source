// Decimal strings share the backend's exact fraction. BigInt prevents a value
// just below the five-percent boundary from rounding into an allowed price.
const scale = 10n ** 30n;
const priceScale = 100000000n;

function units(raw) {
  const text = String(raw);
  if (text.length > 40 || !/^\d{1,12}(?:\.\d{1,30})?$/.test(text)) return null;
  const [whole, fraction = ''] = text.split('.');
  return BigInt(whole) * scale + BigInt(fraction.padEnd(30, '0'));
}

function format(raw, digits) {
  const sign = raw < 0n ? '-' : '';
  const magnitude = raw < 0n ? -raw : raw;
  const d = 10n ** BigInt(digits);
  return `${sign}${magnitude / d}.${String(magnitude % d).padStart(digits, '0')}`;
}

function fraction(fx) {
  const e = units(fx);
  if (e === null || e < 5n * scale || e > 9n * scale) return null;
  return [658n * scale - 5n * e, 105n * e];
}

export function saleForProfit(cost, fx, pct) {
  const c = units(cost),
    m = units(pct),
    f = fraction(fx);
  if (c === null || m === null || !f || m < 5n * scale || m >= 100n * scale)
    return null;
  const [n, d] = f;
  const top = c * d * 100n * priceScale;
  const bottom = n * (100n * scale - m);
  return format((top + bottom - 1n) / bottom, 8);
}

export function profitForSale(cost, fx, sale) {
  const c = units(cost),
    p = units(sale),
    f = fraction(fx);
  if (c === null || p === null || p <= 0n || !f) return null;
  const [n, d] = f;
  const retained = p * n,
    spent = c * d;
  return {
    meetsFloor: 95n * retained >= 100n * spent,
    pct: format(((retained - spent) * 100000000n) / retained, 6),
  };
}

export function supplierName(channels = []) {
  return (
    channels
      .map(
        (id) =>
          `${{ 2: '云信', 4: 'Xcloud Claude', 8: 'Xcloud DeepSeek', 13: '乾行 OpenAI', 14: '乾行 Claude' }[id] || '渠道'} (#${id})`,
      )
      .join('、') || '未绑定'
  );
}
