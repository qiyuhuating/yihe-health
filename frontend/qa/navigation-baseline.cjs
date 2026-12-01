const assert = require('node:assert/strict')
const { chromium, request } = require('playwright')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')

const base = process.env.CARE_NAV_BASE
const phone = process.env.CARE_NAV_PHONE
const password = process.env.CARE_NAV_PASSWORD
const coldRuns = Number(process.env.CARE_NAV_COLD_RUNS || 5)
const warmRuns = Number(process.env.CARE_NAV_WARM_RUNS || 15)
const routes = [
  { name: 'overview', route: '/operations/overview', label: '运营总览', shell: '.dashboard .page-heading', content: '.alert-card .metric-copy strong', text: '^\\d+$' },
  { name: 'devices', route: '/operations/devices', label: '设备管理', shell: '.device .collection-heading', content: '.device-desktop-table .device-table-name', text: 'Navigation QA device' },
  { name: 'notices', route: '/operations/notices', label: '公告管理', group: '公告与互动', shell: '.announcement-admin .announcement-toolbar', content: '.managed-notices-desktop .el-table__body td', text: 'Navigation QA notice' }
]

// Use the browser's monotonic clock, not Playwright polling or transport time.
// Two animation callbacks approximate the first rendering opportunity after the
// expected visible DOM content. They do not prove actual compositor presentation.
function installProbe({ spec, cold }) {
  const visible = (selector, pattern) => [...document.querySelectorAll(selector)].some(node => {
    const style = getComputedStyle(node)
    return node.getClientRects().length && style.visibility !== 'hidden' && style.display !== 'none' &&
      (!pattern || new RegExp(pattern).test(node.textContent.trim()))
  })
  let start
  let shell
  let content
  let frame
  let timeout
  window.__navigationMeasurement = new Promise((resolve, reject) => {
    const finish = () => {
      cancelAnimationFrame(frame)
      clearTimeout(timeout)
      const resources = performance.getEntriesByType('resource')
        .filter(entry => entry.startTime >= start && entry.startTime <= start + content)
        .map(entry => ({ path: new URL(entry.name).pathname, durationMs: +entry.duration.toFixed(2), transferBytes: entry.transferSize }))
      resolve({ shellMs: +shell.toFixed(2), contentMs: +content.toFixed(2), resources })
    }
    function tick() {
      if (location.hash === '#' + spec.route) {
        if (shell === undefined && visible(spec.shell)) shell = performance.now() - start
        if (content === undefined && visible(spec.content, spec.text)) {
          // At least one render opportunity after the DOM condition is met.
          frame = requestAnimationFrame(() => {
            if (!visible(spec.content, spec.text)) { frame = requestAnimationFrame(tick); return }
            content = performance.now() - start
            if (shell !== undefined) finish()
            else frame = requestAnimationFrame(tick)
          })
          return
        }
        if (shell !== undefined && content !== undefined) { finish(); return }
      }
      frame = requestAnimationFrame(tick)
    }
    const begin = time => {
      start = time
      if (!cold) performance.clearResourceTimings()
      timeout = setTimeout(() => { cancelAnimationFrame(frame); reject(new Error('Navigation content deadline: ' + spec.name)) }, 15000)
      frame = requestAnimationFrame(tick)
    }
    if (cold) begin(0)
    else document.addEventListener('click', () => begin(performance.now()), { capture: true, once: true })
  })
  // Observe a failure even if the driver has not attached its await yet.
  window.__navigationMeasurement.catch(() => {})
}

function percentile(values, p) {
  const ordered = [...values].sort((a, b) => a - b)
  return ordered[Math.ceil(p * ordered.length) - 1]
}
function summarize(samples, field) {
  const values = samples.map(sample => sample[field])
  return { n: values.length, p50: percentile(values, .5), p95: percentile(values, .95), max: Math.max(...values) }
}

async function measureSetup() {
  const spec = { name: 'setup', route: '/setup', shell: '.setup-panel h2', content: '.setup-panel input[autocomplete="username"]' }
  const browser = await chromium.launch({ headless: true, ...(process.env.CARE_CHROME_PATH ? { executablePath: process.env.CARE_CHROME_PATH } : {}) })
  const samples = []
  try {
    for (let i = 0; i < coldRuns; i++) {
      const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1 })
      try {
        const page = await ctx.newPage()
        await page.addInitScript(installProbe, { spec, cold: true })
        await page.goto(base + '/#/setup', { waitUntil: 'domcontentloaded' })
        const result = await page.evaluate(() => window.__navigationMeasurement)
        assert.ok(Number.isFinite(result.shellMs) && Number.isFinite(result.contentMs))
        samples.push({ mode: 'cold-document', route: 'setup', ...result })
      } finally { await ctx.close() }
    }
    const report = {
      environment: 'Production frontend + actual Go service, uninitialized database, no API mocks; headless Chromium, not WebView2',
      platform: os.platform(), cpu: os.cpus()[0].model, browser: browser.version(),
      source: process.env.CARE_NAV_SOURCE || 'unspecified', database: process.env.CARE_NAV_DB_VERSION || 'unspecified',
      viewport: { width: 1440, height: 900 }, samples,
      summary: { shell: summarize(samples, 'shellMs'), content: summarize(samples, 'contentMs') }
    }
    fs.mkdirSync(path.join(__dirname, 'artifacts'), { recursive: true })
    fs.writeFileSync(path.join(__dirname, 'artifacts/setup-navigation-baseline.json'), JSON.stringify(report, null, 2))
    console.log(JSON.stringify(report.summary, null, 2))
  } finally { await browser.close() }
}
async function main() {
  assert.equal(new URL(base).hostname, '127.0.0.1', 'Local isolated test service only')
  assert.equal(process.env.CARE_NAV_TEST_ONLY, '1')
  assert.ok(Number.isInteger(coldRuns) && coldRuns >= 1 && coldRuns <= 100)
  assert.ok(Number.isInteger(warmRuns) && warmRuns >= 1 && warmRuns <= 100)
  if (process.argv.includes('--setup-only')) return measureSetup()
  assert.ok(phone && password, 'Use a dedicated fixture account')
  const session = await request.newContext({ baseURL: base })
  let storageState
  try {
    const before = await (await session.get('/api/v1/auth/session')).json()
    const login = await session.post('/api/v1/auth/login', { headers: { [before.csrfHeader]: before.csrfToken }, data: { phone, password, otp: '', recoveryCode: '' } })
    assert.equal(login.status(), 200)
    assert.equal((await login.json()).authenticated, true)
    const account = await (await session.get('/api/v1/auth/session')).json()
    assert.equal(account.account.role, 'ADMIN')
    storageState = await session.storageState()
  } finally { await session.dispose() }
  const browser = await chromium.launch({ headless: true, ...(process.env.CARE_CHROME_PATH ? { executablePath: process.env.CARE_CHROME_PATH } : {}) })
  const samples = []
  const opts = { storageState, viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1 }
  try {
    for (let i = 0; i < coldRuns; i++) {
      for (const spec of routes) {
        const ctx = await browser.newContext(opts)
        try {
          const page = await ctx.newPage()
          await page.addInitScript(installProbe, { spec, cold: true })
          await page.goto(base + '/#' + spec.route, { waitUntil: 'domcontentloaded' })
          const result = await page.evaluate(() => window.__navigationMeasurement)
          assert.ok(Number.isFinite(result.shellMs) && Number.isFinite(result.contentMs))
          samples.push({ mode: 'cold-document', route: spec.name, ...result })
        } finally { await ctx.close() }
      }
    }
    const ctx = await browser.newContext(opts)
    try {
      const page = await ctx.newPage()
      await page.goto(base + '/#/operations/overview')
      await page.locator('.dashboard .page-heading').waitFor()
      // Prime all route modules first. Each measured transition still fetches actual business data.
      const navigate = async (spec, mode) => {
        if (spec.group) {
          const item = page.locator('#admin-navigation .el-menu-item').filter({ hasText: spec.label })
          if (!(await item.isVisible())) await page.locator('#admin-navigation .el-sub-menu__title').filter({ hasText: spec.group }).click()
        }
        const target = page.locator('#admin-navigation .el-menu-item').filter({ hasText: spec.label })
        await target.waitFor()
        await page.evaluate(installProbe, { spec, cold: false })
        await target.click()
        const result = await page.evaluate(() => window.__navigationMeasurement)
        assert.ok(Number.isFinite(result.shellMs) && Number.isFinite(result.contentMs))
        if (mode) samples.push({ mode, route: spec.name, ...result })
      }
      for (const spec of [routes[1], routes[2], routes[0]]) await navigate(spec, 'first-cycle')
      for (let i = 0; i < warmRuns; i++) for (const spec of [routes[1], routes[2], routes[0]]) await navigate(spec, 'warm-route')
    } finally { await ctx.close() }
    const summary = []
    for (const mode of [...new Set(samples.map(sample => sample.mode))]) for (const spec of routes) {
      const group = samples.filter(sample => sample.mode === mode && sample.route === spec.name)
      summary.push({ mode, route: spec.name, shell: summarize(group, 'shellMs'), content: summarize(group, 'contentMs') })
    }
    const report = { platform: os.platform(), cpu: os.cpus()[0].model, browser: browser.version(), viewport: opts.viewport, source: process.env.CARE_NAV_SOURCE || 'unspecified', database: process.env.CARE_NAV_DB_VERSION || 'unspecified', environment: 'Production frontend + real loopback Go service; no API mocks; Chromium headless, not WebView2', samples, summary }
    fs.mkdirSync(path.join(__dirname, 'artifacts'), { recursive: true })
    fs.writeFileSync(path.join(__dirname, 'artifacts/navigation-baseline.json'), JSON.stringify(report, null, 2))
    console.log(JSON.stringify(summary, null, 2))
  } finally { await browser.close() }
}

main().catch(error => { console.error(error); process.exitCode = 1 })
