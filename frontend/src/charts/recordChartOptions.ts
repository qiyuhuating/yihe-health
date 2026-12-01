import type { EChartsType } from 'echarts/core'

export interface ChartOptions {
  title: string
  subtitle: string
  labels: unknown[]
  values: unknown[]
  unit: string
  type?: 'bar'
}
export interface ChartTheme {
  primary: string
  warning: string
  heading: string
  muted: string
  tooltipBg: string
  axisLine: string
  splitLine: string
  pointerLine: string
  shadow: string
  fontFamily: string
  reducedMotion: boolean
  largeText: boolean
  axisFontSize: number
}

export function readChartTheme(): ChartTheme {
  const root = document.documentElement
  const rootStyle = getComputedStyle(root)
  const token = (name: string, fallback: string) => rootStyle.getPropertyValue(name).trim() || fallback
  const highContrast = root.classList.contains('high-contrast')
  const largeText = root.classList.contains('large-text')
  const reducedMotion = root.classList.contains('reduce-motion') ||
    (typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches)
  return {
    primary: token('--care-primary', '#235442'),
    warning: token('--care-warning', '#806025'),
    heading: token('--care-heading', highContrast ? '#000000' : '#213c32'),
    muted: highContrast ? token('--care-text-secondary', '#111111') : token('--care-text-muted', '#53645c'),
    tooltipBg: token('--care-brand-dark', '#183e33'),
    axisLine: token('--care-border', '#dfe5d8'),
    splitLine: token('--care-border-subtle', '#e8ece3'),
    pointerLine: token('--care-control-border', '#81917b'),
    shadow: token('--care-primary-soft', 'rgba(35,84,66,.05)'),
    fontFamily: getComputedStyle(document.body).fontFamily,
    reducedMotion,
    largeText,
    axisFontSize: largeText ? 18 : 16
  }
}

export function applyRecordChartOptions(
  chart: EChartsType,
  options: ChartOptions,
  theme: ChartTheme = readChartTheme()
): void {
  const bar = options.type === 'bar'
  const color = bar ? theme.warning : theme.primary
  chart.setOption({
    animation: !theme.reducedMotion,
    animationDuration: theme.reducedMotion ? 0 : 240,
    animationDurationUpdate: theme.reducedMotion ? 0 : 140,
    aria: { enabled: true },
    color: [color],
    textStyle: { fontFamily: theme.fontFamily, fontSize: theme.axisFontSize, color: theme.muted },
    title: { text: options.title, subtext: options.subtitle, textStyle: { fontSize: theme.largeText ? 22 : 20, fontWeight: 500, color: theme.heading }, subtextStyle: { fontSize: theme.largeText ? 16 : 14, color: theme.muted } },
    grid: { left: 20, right: 20, top: 92, bottom: 20, containLabel: true },
    tooltip: { trigger: 'axis', backgroundColor: theme.tooltipBg, padding: [10, 14], confine: true, textStyle: { fontFamily: theme.fontFamily }, axisPointer: { type: bar ? 'shadow' : 'line', lineStyle: { color: theme.pointerLine, type: 'dashed' }, shadowStyle: { color: theme.shadow } } },
    xAxis: { type: 'category', data: options.labels, boundaryGap: bar, axisLine: { lineStyle: { color: theme.axisLine } }, axisTick: { show: false }, axisLabel: { color: theme.muted, fontSize: theme.axisFontSize, hideOverlap: true } },
    yAxis: { type: 'value', name: options.unit, nameTextStyle: { color: theme.muted, fontSize: theme.axisFontSize }, axisLine: { show: false }, axisTick: { show: false }, axisLabel: { color: theme.muted, fontSize: theme.axisFontSize }, splitLine: { lineStyle: { color: theme.splitLine, type: 'dashed' } } },
    series: [{ name: options.title, type: bar ? 'bar' : 'line', data: options.values, barMaxWidth: 32, symbol: 'circle', symbolSize: 6, lineStyle: { width: 2 }, itemStyle: { color, borderRadius: bar ? [3, 3, 0, 0] : 0 } }]
  }, true)
}
