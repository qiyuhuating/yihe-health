import { describe, expect, it } from 'vitest'
import type { FormItemRule } from 'element-plus'
import { checkThreshold, checkThresholdOrder } from '@/views/watch.validation'

function runValidator(fn: (cb: (error?: Error) => void) => void): string | undefined {
  let message: string | undefined
  fn((error?: Error) => {
    message = error?.message
  })
  return message
}

describe('watch threshold validation', () => {
  const rule = {} as FormItemRule

  it('requires an integer between 1 and 300 for individual thresholds', () => {
    expect(runValidator(cb => checkThreshold(rule, '', cb))).toBe('请输入阈值')
    expect(runValidator(cb => checkThreshold(rule, null, cb))).toBe('请输入阈值')
    expect(runValidator(cb => checkThreshold(rule, 0, cb))).toBe('阈值须为1-300的整数')
    expect(runValidator(cb => checkThreshold(rule, 301, cb))).toBe('阈值须为1-300的整数')
    expect(runValidator(cb => checkThreshold(rule, 72.5, cb))).toBe('阈值须为1-300的整数')
    expect(runValidator(cb => checkThreshold(rule, 80, cb))).toBeUndefined()
  })

  it('rejects low >= high when both bounds are valid integers', () => {
    expect(runValidator(cb => checkThresholdOrder(120, 120, '低压须小于高压', cb))).toBe('低压须小于高压')
    expect(runValidator(cb => checkThresholdOrder(140, 120, '低压须小于高压', cb))).toBe('低压须小于高压')
    expect(runValidator(cb => checkThresholdOrder(80, 120, '低压须小于高压', cb))).toBeUndefined()
  })

  it('defers ordering errors when either bound is missing or out of range', () => {
    expect(runValidator(cb => checkThresholdOrder('', 120, '低压须小于高压', cb))).toBeUndefined()
    expect(runValidator(cb => checkThresholdOrder(80, null, '低压须小于高压', cb))).toBeUndefined()
    expect(runValidator(cb => checkThresholdOrder(0, 120, '低压须小于高压', cb))).toBeUndefined()
    expect(runValidator(cb => checkThresholdOrder(80, 301, '低压须小于高压', cb))).toBeUndefined()
  })
})
