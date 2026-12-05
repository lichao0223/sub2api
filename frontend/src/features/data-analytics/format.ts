// Keep decimal strings exact: money and token counts never pass through floating point arithmetic.
export function tokenText(value: string | undefined): string {
  const n = BigInt((value || '0').split('.')[0] || '0')
  if (n === 0n) return '0'
  if (n < 1000n) return '＜1K'
  const [unit, suffix]: [bigint, string] = n >= 1000000000n ? [1000000000n, 'B'] : n >= 1000000n ? [1000000n, 'M'] : [1000n, 'K']
  const hundredths = n * 100n / unit
  return `${hundredths / 100n}${hundredths % 100n ? `.${String(hundredths % 100n).padStart(2, '0').replace(/0$/, '')}` : ''}${suffix}`
}
// Pass fractionDigits to render a fixed number of decimals, so amounts sitting in the same
// table row keep one precision instead of mixing trailing-zero-trimmed values of different scale.
// Rounding happens on the decimal string with BigInt: no floating point, no lost cents.
export function moneyText(value: string | undefined, fractionDigits?: number): string {
  const raw = value || '0'
  const negative = raw.startsWith('-')
  const [wholePart = '0', fraction = ''] = raw.replace(/^-/, '').split('.')
  const whole = wholePart || '0'
  if (fractionDigits !== undefined) {
    const scale = 10n ** BigInt(fractionDigits)
    const dropped = BigInt(fraction.padEnd(fractionDigits + 1, '0').slice(0, fractionDigits + 1))
    const units = BigInt(whole) * scale + (dropped + 5n) / 10n
    const decimals = fractionDigits ? (units % scale).toString().padStart(fractionDigits, '0') : ''
    return `¥${negative && units !== 0n ? '-' : ''}${(units / scale).toString().replace(/\B(?=(\d{3})+(?!\d))/g, ',')}${decimals ? `.${decimals}` : ''}`
  }
  const decimals = fraction.slice(0, 6).replace(/0+$/, '')
  if (whole === '0' && !decimals && /[1-9]/.test(fraction)) return '¥＜0.000001'
  return `¥${whole.replace(/\B(?=(\d{3})+(?!\d))/g, ',')}${decimals ? `.${decimals}` : '.00'}`
}

export function sumDecimalStrings(values: string[]): string {
  const scale = 1000000000000n
  const sum = values.reduce((total, value) => {
    const negative = value.startsWith('-')
    const [whole = '0', fraction = ''] = value.replace(/^-/, '').split('.')
    const units = BigInt(whole) * scale + BigInt(fraction.padEnd(12, '0').slice(0, 12))
    return total + (negative ? -units : units)
  }, 0n)
  const absolute = sum < 0n ? -sum : sum
  const fraction = String(absolute % scale).padStart(12, '0').replace(/0+$/, '')
  return `${sum < 0n ? '-' : ''}${absolute / scale}${fraction ? `.${fraction}` : ''}`
}
