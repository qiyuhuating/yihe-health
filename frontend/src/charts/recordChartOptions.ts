import type { EChartsType } from 'echarts/core'

export interface ChartOptions {
  title: string
  subtitle: string
  labels: unknown[]
  values: unknown[]
  unit: string
  type?: 'bar'
}
export function applyRecordChartOptions(chart: EChartsType, options: ChartOptions): void {
  const bar = options.type === 'bar'
  const rootStyle = getComputedStyle(document.documentElement)
  const token = (name: string, fallback: string) => rootStyle.getPropertyValue(name).trim() || fallback
  const color = bar ? token('--care-warning', '#806025') : token('--care-primary', '#235442')
  const fontFamily = getComputedStyle(document.body).fontFamily
  const reducedMotion = document.documentElement.classList.contains('reduce-motion') ||
    (typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches)
  const largeText = document.documentElement.classList.contains('large-text')
  const axisFontSize = largeText ? 18 : 16
  const highContrast = document.documentElement.classList.contains('high-contrast')
  const mutedColor = highContrast ? token('--care-text-secondary', '#111111') : token('--care-text-muted', '#53645c')
  const headingColor = token('--care-heading', highContrast ? '#000000' : '#213c32')
  const tooltipBg = token('--care-brand-dark', '#183e33')
  const axisLineColor = token('--care-border', '#dfe5d8')
  const splitLineColor = token('--care-border-subtle', '#e8ece3')
  const pointerLineColor = token('--care-control-border', '#81917b')
  const shadowColor = token('--care-primary-soft', 'rgba(35,84,66,.05)')
  chart.setOption({
    animation: !reducedMotion,
    animationDuration: reducedMotion ? 0 : 240,
    animationDurationUpdate: reducedMotion ? 0 : 140,
    aria: { enabled: true },
    color: [color],
    textStyle: { fontFamily, fontSize: axisFontSize, color: mutedColor },
    title: { text: options.title, subtext: options.subtitle, textStyle: { fontSize: largeText ? 22 : 20, fontWeight: 500, color: headingColor }, subtextStyle: { fontSize: largeText ? 16 : 14, color: mutedColor } },
    grid: { left: 20, right: 20, top: 92, bottom: 20, containLabel: true },
    tooltip: { trigger: 'axis', backgroundColor: tooltipBg, padding: [10, 14], confine: true, textStyle: { fontFamily }, axisPointer: { type: bar ? 'shadow' : 'line', lineStyle: { color: pointerLineColor, type: 'dashed' }, shadowStyle: { color: shadowColor } } },
    xAxis: { type: 'category', data: options.labels, boundaryGap: bar, axisLine: { lineStyle: { color: axisLineColor } }, axisTick: { show: false }, axisLabel: { color: mutedColor, fontSize: axisFontSize, hideOverlap: true } },
    yAxis: { type: 'value', name: options.unit, nameTextStyle: { color: mutedColor, fontSize: axisFontSize }, axisLine: { show: false }, axisTick: { show: false }, axisLabel: { color: mutedColor, fontSize: axisFontSize }, splitLine: { lineStyle: { color: splitLineColor, type: 'dashed' } } },
    series: [{ name: options.title, type: bar ? 'bar' : 'line', data: options.values, barMaxWidth: 32, symbol: 'circle', symbolSize: 6, lineStyle: { width: 2 }, itemStyle: { color, borderRadius: bar ? [3, 3, 0, 0] : 0 } }]
  }, true)
}
