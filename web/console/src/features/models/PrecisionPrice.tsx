// One contiguous selectable string. Keep the first significant digit prominent
// even for prices below one cent, and expose the full amount once to AT.
export function PrecisionPrice({ value }: { value: string }) {
  const match = /^([\d,]+\.\d{2})(\d+)( .*)$/.exec(value);
  if (!match || /^0\.00$/.test(match[1])) return <strong>{value}</strong>;
  return <strong className="precision-price" role="group" aria-label={value} title={value}>
    <span aria-hidden="true">{match[1]}<span className="precision-tail">{match[2]}</span>{match[3]}</span>
  </strong>;
}
