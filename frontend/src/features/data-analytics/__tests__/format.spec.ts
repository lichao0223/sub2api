import { describe, expect, it } from 'vitest'
import { moneyText, tokenText, sumDecimalStrings } from '../format'

describe('analytics exact string formatting', () => {
  it('uses compact units for every nonzero token value', () => {
    expect(['0','1','999','1000','1234567','1000000000','9007199254740993'].map(tokenText))
      .toEqual(['0','＜1K','＜1K','1K','1.23M','1B','9007199.25B'])
  })
  it('does not round tiny positive procurement costs to zero', () => {
    expect(moneyText('0.000000000001')).toBe('¥＜0.000001')
    expect(moneyText('9007199254740993.123456789012')).toBe('¥9,007,199,254,740,993.123456')
  })
  it('renders a fixed number of decimals for amounts sharing a table row', () => {
    expect(moneyText('9139.169753086420', 2)).toBe('¥9,139.17')
    expect(moneyText('345.678901234567', 2)).toBe('¥345.68')
    expect(moneyText('2645.342592592481', 2)).toBe('¥2,645.34')
    expect(moneyText('11784.512345678901', 2)).toBe('¥11,784.51')
    expect(moneyText('9122', 2)).toBe('¥9,122.00')
    expect(moneyText('0', 2)).toBe('¥0.00')
    expect(moneyText('', 2)).toBe('¥0.00')
    expect(moneyText(undefined, 2)).toBe('¥0.00')
    expect(moneyText('0.000000000001', 2)).toBe('¥0.00')
  })
  it('adds annual procurement totals without losing tiny costs or large integers', () => {
    expect(sumDecimalStrings(['9007199254740993.000000000001','0.000000000002'])).toBe('9007199254740993.000000000003')
    expect(sumDecimalStrings(['0.1','0.2','-0.3'])).toBe('0')
    expect(sumDecimalStrings([])).toBe('0')
  })
})
