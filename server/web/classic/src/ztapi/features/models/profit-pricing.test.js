import { describe, expect, it } from 'vitest';
import { profitForSale, saleForProfit } from './profit-pricing.js';

describe('verified profit arithmetic', () => {
  it('rounds the price up rather than accepting a value below five percent', () => {
    const minimum = saleForProfit('1', '6.63', '5');
    expect(profitForSale('1', '6.63', minimum).meetsFloor).toBe(true);
    expect(saleForProfit('1', '6.63', '4.999999')).toBeNull();
    expect(profitForSale('1', '6.63', '1.1').meetsFloor).toBe(false);
    expect(saleForProfit('1', '6.63', '100')).toBeNull();
    expect(saleForProfit('1', '6.63', '5e0')).toBeNull();
  });
});
