const assert = require('node:assert/strict')
const run = require('./browser-harness.cjs')

run(async ({ page, context, base, setRole, setSignedIn }) => {
  setRole('ADMIN')
  let mode = 'loading'
  let releaseLoading
  const loading = new Promise(resolve => { releaseLoading = resolve })
  await context.route('**/api/v1/notices/list', async route => {
    if (mode === 'loading') await loading
    if (mode === 'error') return route.fulfill({ status: 503, json: { code: 'SERVICE_UNAVAILABLE' } })
    const texts = mode === 'empty' ? [] : [{ textId: 1, picId: 0, title: 'Notice A', time: '2026-11-28' }]
    return route.fulfill({ json: { returnCode: '1111', texts, total: texts.length } })
  })
  try {
    await page.goto(base + '/#/operations/overview')
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 900 })
      const layout = width <= 760 ? '.mobile-announcements' : '.desktop-announcements'
      const empty = page.locator(layout + ' .table-empty')
      await empty.waitFor()
      assert.equal(await empty.locator('strong').textContent(), '正在加载公告…')
      assert.equal(await empty.locator('span').textContent(), '请稍候。')
      assert.equal(await empty.locator('img').count(), 0)
      console.log('PASS: pending announcement request shows loading state at width ' + width)
    }
  } finally {
    mode = 'normal'
    releaseLoading()
  }
  for (const width of [1440, 390, 1440]) {
    await page.setViewportSize({ width, height: 900 })
    const current = width <= 760 ? '.mobile-announcements' : '.desktop-announcements'
    const absent = width <= 760 ? '.desktop-announcements' : '.mobile-announcements'
    await page.locator(current).getByText('Notice A', { exact: true }).waitFor()
    assert.equal(await page.locator(absent).count(), 0)
    assert.equal(await page.locator(current).count(), 1)
    console.log('PASS: single mounted announcement layout at width ' + width)
  }
  const contrast = (a, b) => {
    const luminance = value => {
      const rgb = value.match(/\d+(?:\.\d+)?/g).slice(0, 3).map(channel => Number(channel) / 255)
      return rgb.reduce((sum, v, i) => sum + (v <= .04045 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4) * [.2126, .7152, .0722][i], 0)
    }
    return (Math.max(luminance(a), luminance(b)) + .05) / (Math.min(luminance(a), luminance(b)) + .05)
  }
  const activeNav = page.locator('.care-menu .el-menu-item.is-active').first()
  await page.keyboard.press('Tab')
  await activeNav.focus()
  const navFocus = await activeNav.evaluate(el => {
    const s = getComputedStyle(el)
    return { visible: el.matches(':focus-visible'), style: s.outlineStyle, width: parseFloat(s.outlineWidth), color: s.outlineColor, background: s.backgroundColor, offset: parseFloat(s.outlineOffset) }
  })
  assert.ok(navFocus.visible && navFocus.style === 'solid' && navFocus.width >= 2 && navFocus.offset < 0 && contrast(navFocus.color, navFocus.background) >= 3, JSON.stringify(navFocus))
  console.log('PASS: active admin navigation keyboard ring contrast ' + contrast(navFocus.color, navFocus.background).toFixed(2))
  const searchInput = page.locator('.announcement-panel .el-input-group input').first()
  const searchButton = page.locator('.announcement-panel .el-input-group button').first()
  await searchInput.focus()
  assert.equal(await searchInput.evaluate(el => getComputedStyle(el).outlineStyle), 'none')
  await searchInput.press('Tab')
  const buttonFocus = await searchButton.evaluate(el => {
    const s = getComputedStyle(el)
    return { active: el === document.activeElement, style: s.outlineStyle, width: parseFloat(s.outlineWidth), color: s.outlineColor, background: s.backgroundColor }
  })
  assert.ok(buttonFocus.active && buttonFocus.style === 'solid' && buttonFocus.width >= 2 && contrast(buttonFocus.color, buttonFocus.background) >= 3, JSON.stringify(buttonFocus))
  console.log('PASS: search button has a distinct keyboard ring ' + contrast(buttonFocus.color, buttonFocus.background).toFixed(2))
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
  // The global search-control style must not shrink the auth views' large text.
  setSignedIn(false)
  for (const [route, selector, height] of [
    ['/sign-in', '.auth-page .login-form .el-input__inner', 58],
    ['/join-family', '.register-page .register-form .el-input__inner', 56]
  ]) {
    const values = []
    for (const large of [false, true]) {
      await page.goto(base + '/?large=' + Number(large) + '&auth=' + encodeURIComponent(route) + '#' + route)
      const input = page.locator(selector).first()
      await input.waitFor()
      values.push(await input.evaluate(el => {
        const s = getComputedStyle(el)
        return { font: parseFloat(s.fontSize), height: parseFloat(s.height), large: document.documentElement.classList.contains('large-text') }
      }))
    }
    assert.ok(values[1].large && values[1].font === 20 && values[1].height === height, JSON.stringify(values))
    assert.ok(values[1].font > values[0].font && values[1].height > values[0].height, JSON.stringify(values))
    console.log('PASS: auth large text preserved for ' + route)
  }
}).catch(error => { console.error(error); process.exitCode = 1 })
