// Diagnostic A/B only: fixture API, production assets, same fonts and CSS.
const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const run = require('./browser-harness.cjs')
const routes = [
  { name: 'overview', hash: '/operations/overview', label: '运营总览', shell: '.dashboard .page-heading', data: '.alert-card .metric-copy strong', match: '^1$' },
  { name: 'devices', hash: '/operations/devices', label: '设备管理', shell: '.device .collection-heading', data: '.device-table-name', match: 'Navigation QA device' },
  { name: 'notices', hash: '/operations/notices', label: '公告管理', group: '公告与互动', shell: '.announcement-toolbar', data: '.managed-notices-desktop .el-table__body td', match: 'Navigation QA notice' }
]
const candidate = Boolean(process.env.CARE_NAV_CANDIDATE_DIST)
const repetitions = Number(process.env.CARE_NAV_AB_ROUNDS || 5)
assert.ok(Number.isInteger(repetitions) && repetitions >= 1 && repetitions <= 20)

function probe({ spec, cold }) {
  const visible = (selector, pattern) => [...document.querySelectorAll(selector)].some(node => {
    const style = getComputedStyle(node)
    return node.getClientRects().length && style.visibility !== 'hidden' &&
      (!pattern || new RegExp(pattern).test(node.textContent.trim()))
  })
  let start, shell, frame, deadline
  window.__navProbe = new Promise((resolve, reject) => {
    function sample() {
      if (location.hash === '#' + spec.hash) {
        if (shell === undefined && visible(spec.shell)) shell = performance.now() - start
        if (shell !== undefined && visible(spec.data, spec.match)) {
          frame = requestAnimationFrame(() => {
            if (!visible(spec.data, spec.match)) { frame = requestAnimationFrame(sample); return }
            clearTimeout(deadline)
            const content = performance.now() - start
            const entries = performance.getEntriesByType('resource')
              .filter(e => e.startTime >= start && e.responseEnd <= start + content)
              .map(e => ({ path: new URL(e.name).pathname, startMs: e.startTime - start, endMs: e.responseEnd - start, bytes: e.transferSize }))
            const fcp = performance.getEntriesByName('first-contentful-paint')[0]?.startTime ?? null
            resolve({ shellMs: shell, contentMs: content, fcpMs: cold ? fcp : null, entries, startedAt: start })
          })
          return
        }
      }
      frame = requestAnimationFrame(sample)
    }
    function begin(time) {
      start = time
      if (!cold) performance.clearResourceTimings()
      deadline = setTimeout(() => { cancelAnimationFrame(frame); reject(new Error('Missing confirmed DOM: ' + spec.name)) }, 15000)
      frame = requestAnimationFrame(sample)
    }
    if (cold) begin(0)
    else document.addEventListener('click', () => begin(performance.now()), { capture: true, once: true })
  })
  window.__navProbe.catch(() => {})
}
const metrics = async cdp => Object.fromEntries((await cdp.send('Performance.getMetrics')).metrics.map(m => [m.name, m.value]))
const delta = (before, after) => Object.fromEntries(['ScriptDuration', 'LayoutDuration', 'RecalcStyleDuration', 'TaskDuration'].map(key => [key, 1000 * ((after[key] || 0) - (before[key] || 0))]))
const pct = (xs, p) => [...xs].sort((a,b) => a-b)[Math.ceil(xs.length * p)-1]
const stats = xs => ({ n: xs.length, p50: +pct(xs,.5).toFixed(2), p95: +pct(xs,.95).toFixed(2), max: +Math.max(...xs).toFixed(2) })

run(async ({ page, context, base, report, setRole, setAssetVariant }) => {
  setRole('ADMIN')
  await context.route('**/api/v1/operations/snapshot', route => route.fulfill({ json: {returnCode:'1111',snapshot:{health:{heartRate:1,bloodPressure:0,sleep:0},totalResidents:1,activeLocationAlerts:0,activeCareIncidents:0,overdueCareIncidents:0,pendingNotifications:0,failedNotifications:0,staleNotifications:0,activeDevices:1,offlineDevices:0,lowBatteryDevices:0,unboundDevices:0,capturedAt:'2026-11-28T00:00:00Z'}} }))
  await context.route('**/api/v1/device/list', route => route.fulfill({json:{returnCode:'1111',devices:[{deviceId:1,deviceNo:'QA-001',alias:'Navigation QA device',online:1,battery:76}],total:1,onlineCount:1}}))
  await context.route('**/api/v1/notices/list', route => route.fulfill({json:{returnCode:'1111',texts:[{textId:1,picId:0,title:'Navigation QA notice',time:'2026-11-28'}],total:1}}))
  await page.setViewportSize({width:1440,height:900})
  let variant = 'A'
  // Both variants use the same document interception. Only preload hints differ.
  if (!candidate) await page.route(url => url.origin === base && url.pathname === '/', async route => {
    const response = await route.fetch()
    let body = await response.text()
    if (variant === 'B') {
      const previous = body
      body = body.replace(/<link\b[^>]*\brel=["']preload["'][^>]*\bas=["']font["'][^>]*>/gi, '')
      assert.notEqual(body, previous, 'Font preload hints missing')
    }
    const headers = {...response.headers()}
    delete headers['content-encoding']
    delete headers['content-length']
    await route.fulfill({response,headers,body})
  })
  const cdp = await context.newCDPSession(page)
  await cdp.send('Performance.enable')
  const samples = []
  await page.addInitScript({content: '('+probe.toString()+')({spec:'+JSON.stringify(routes)+'.find(r=>r.name===new URL(location.href).searchParams.get("nav")),cold:true})'})
  // Each navigation gets the same browser context and disabled HTTP cache due to routing.
  // ABBA balances first-run JIT/OS cache and host drift; no native compositor claims.
  for (let round=0; round<repetitions; round++) {
    for (const arm of ['A','B','B','A']) {
      variant = arm
      if (candidate) setAssetVariant(arm)
      for (const spec of routes) {
        await page.goto(base + '/?nav=' + spec.name + '#' + spec.hash, {waitUntil:'domcontentloaded'})
        const result = await page.evaluate(() => window.__navProbe)
        assert.ok(Number.isFinite(result?.contentMs), spec.name)
        const after = await metrics(cdp)
        const fonts = await page.evaluate(async start => {
          await document.fonts.ready
          await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
          return {fontReadyMs: performance.now()-start, fontResources: performance.getEntriesByType('resource').filter(e => new URL(e.name).pathname.endsWith('.woff2')).map(e => ({path:new URL(e.name).pathname,startMs:e.startTime-start,endMs:e.responseEnd-start,bytes:e.transferSize}))}
        },result.startedAt)
        samples.push({variant:arm,mode:'cold-document',route:spec.name,...result,...fonts,cdpMs:delta({},after)})
      }
      console.log('ABBA round '+(round+1)+' arm '+arm+' complete')
    }
  }
  // Measure warmed in-app clicks separately, using A only; no font-hint claim on warm routes.
  variant = 'A'
  if (candidate) setAssetVariant('A')
  await page.goto(base + '/?nav=overview#/operations/overview')
  await page.evaluate(() => window.__navProbe)
  for(let round=-1;round<repetitions*4;round++) for (const spec of [routes[1],routes[2],routes[0]]) {
    const target = page.locator('#admin-navigation .el-menu-item').filter({hasText:spec.label})
    if(spec.group && !(await target.isVisible())) await page.locator('#admin-navigation .el-sub-menu__title').filter({hasText:spec.group}).click()
    await target.waitFor()
    const before=await metrics(cdp)
    await page.evaluate(probe,{spec,cold:false})
    await target.click()
    const result=await page.evaluate(()=>window.__navProbe)
    if(round>=0) samples.push({variant:'A',mode:'warm-click',route:spec.name,...result,cdpMs:delta(before,await metrics(cdp))})
  }
  if (candidate) {
    for (const suffix of ['A','B','A2']) {
      setAssetVariant(suffix === 'B' ? 'B' : 'A')
      for (const width of [1440,390]) for (const spec of routes) {
        await page.setViewportSize({width,height:900})
        await page.goto(base + '/?nav=' + spec.name + '#' + spec.hash)
        await page.waitForSelector(spec.shell)
        if (width === 1440) await page.evaluate(() => window.__navProbe)
        else if (spec.name === 'overview') await page.locator(spec.data + ':visible').filter({hasText:/^1$/}).first().waitFor()
        else await page.getByText(spec.match,{exact:true}).filter({visible:true}).first().waitFor()
        await page.evaluate(async () => {await document.fonts.ready;await new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r)))})
        await page.screenshot({path:path.join(__dirname,'artifacts/screenshots/font-'+spec.name+'-'+width+'-'+suffix+'.png'),animations:'disabled'})
      }
    }
  }
  assert.deepEqual(report.pageErrors,[])
  assert.deepEqual(report.missingAssets,[])
  const summary=[]
  for(const mode of ['cold-document','warm-click']) for(const arm of ['A','B']) for(const spec of routes) {
    const rows=samples.filter(s=>s.mode===mode&&s.variant===arm&&s.route===spec.name)
    if(!rows.length)continue
    summary.push({mode,variant:arm,route:spec.name,shell:stats(rows.map(s=>s.shellMs)),content:stats(rows.map(s=>s.contentMs)),script:stats(rows.map(s=>s.cdpMs.ScriptDuration)),layout:stats(rows.map(s=>s.cdpMs.LayoutDuration)),style:stats(rows.map(s=>s.cdpMs.RecalcStyleDuration)),...(mode==='cold-document'?{fontReady:stats(rows.map(s=>s.fontReadyMs))}:{})})
  }
  fs.writeFileSync(path.join(__dirname,'artifacts/navigation-resource-ab.json'),JSON.stringify({experiment:candidate?'font-subset':'font-preload',environment:'production Chromium with mocked API, diagnostic only', source:process.env.CARE_NAV_SOURCE || 'unspecified', browser:page.context().browser().version(), samples,summary},null,2))
  console.log(JSON.stringify(summary.map(({mode,variant,route,shell,content,fontReady})=>({mode,variant,route,shell,content,fontReady}))))
}).catch(e=>{console.error(e);process.exitCode=1})
