import type { FormItemRule } from 'element-plus'

/** Shared Element Plus validator for physiological threshold values. */
export function checkThreshold(
  _rule: FormItemRule,
  value: unknown,
  callback: (error?: Error) => void
): void {
  if (value === '' || value == null) {
    callback(new Error('请输入阈值'))
    return
  }
  const number = Number(value)
  callback(Number.isInteger(number) && number >= 1 && number <= 300
    ? undefined : new Error('阈值须为1-300的整数'))
}

/** Validates that a low threshold is strictly less than its paired high threshold when both are valid integers. */
export function checkThresholdOrder(
  low: unknown,
  high: unknown,
  message: string,
  callback: (error?: Error) => void
): void {
  const lowNum = Number(low)
  const highNum = Number(high)
  const validPair = low !== '' && low != null && high !== '' && high != null &&
    Number.isInteger(lowNum) && Number.isInteger(highNum) &&
    lowNum >= 1 && lowNum <= 300 && highNum >= 1 && highNum <= 300
  if (validPair && lowNum >= highNum) {
    callback(new Error(message))
    return
  }
  callback()
}
