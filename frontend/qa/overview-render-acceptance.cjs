const assert = require('node:assert/strict')
const run = require('./browser-harness.cjs')

run(async ({ page, context, base, setRole }) => {
  setRole('ADMIN')
  let mode = 'normal'
  await context.route('**/api/v1/notices/list', route => {
    if (mode === 'error') return route.fulfill({ status: 503, json: { code: 'SERVICE_UNAVAILABLE' } })
    const texts = mode === 'empty' ? [] : [{ textId: 1, picId: 0, title: 'Notice A', time: '2026-11-28' }]
    return route.fulfill({ json: { returnCode: '1111', texts, total: texts.length } })
  })
  await page.goto(base + '/#/operations/overview')
  for (const width of [1440, 390, 1440]) {
    await page.setViewportSize({ width, height: 900 })
    const current = width <= 760 ? '.mobile-announcements' : '.desktop-announcements'
    const absent = width <= 760 ? '.desktop-announcements' : '.mobile-announcements'
    await page.locator(current).getByText('Notice A', { exact: true }).waitFor()
    assert.equal(await page.locator(absent).count(), 0)
    assert.equal(await page.locator(current).count(), 1)
    console.log('PASS: single mounted announcement layout at width ' + width)
  }
  for (const state of ['empty', 'error']) {
    mode = state
    await page.reload()
    await page.locator('.desktop-announcements .table-empty').waitFor()
    assert.equal(await page.locator('.mobile-announcements').count(), 0)
    await page.setViewportSize({ width: 390, height: 844 })
    await page.locator('.mobile-announcements .table-empty').waitFor()
    assert.equal(await page.locator('.desktop-announcements').count(), 0)
    console.log('PASS: ' + state + ' state survives layout changes')
    await page.setViewportSize({ width: 1440, height: 900 })
  }
}).catch(error => { console.error(error); process.exitCode = 1 })
