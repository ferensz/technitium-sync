// Captures the marketplace screenshots of the plugin in the light and the dark
// theme, into /out (docs/screenshots). Run by e2e/screenshots.sh in the
// Playwright container of e2e/compose.yml, after the demo data is in place:
//
//   node screenshots.mjs status conflict settings
//   node screenshots.mjs preview
import { chromium } from 'playwright'

const BASE = process.env.NUI_URL
const USER = process.env.NUI_USER
const PASS = process.env.NUI_PASS
const ID = 'io.github.ferensz.technitium-sync'
const OUT = '/out'

// A common laptop size in CSS pixels, at 4/3: 1920×1200 images, 16:10 as the
// catalog asks for.
const VIEWPORT = { width: 1440, height: 900 }
const SCALE = 4 / 3

// File names: the order of the screenshots in plugin.json.
const FILES = {
  status: '1-status',
  conflict: '2-conflict',
  preview: '3-preview',
  settings: '4-settings',
}

async function openSyncPage(page) {
  await page.goto(`${BASE}/#/technitium-sync`)
  await page.locator('.ts-page .ant-table-row').first().waitFor()
  // Open DNS in the sidebar, so it shows where the page lives.
  const dns = page.locator('.ant-menu-submenu-selected')
  if (!(await dns.getAttribute('class')).includes('ant-menu-submenu-open'))
    await dns.locator('> .ant-menu-submenu-title').click()
  await dns.locator('.ant-menu-item-selected').waitFor()
  await page.waitForLoadState('networkidle')
}

const shots = {
  async status(page) {
    await openSyncPage(page)
  },

  async conflict(page) {
    await openSyncPage(page)
    const row = page.locator('.ant-table-row', { hasText: 'git.example.com' }).filter({ hasText: 'Conflict' })
    await row.getByRole('button', { name: 'Take over' }).click()
    await page.getByText('Take over git.example.com?').waitFor()
  },

  async preview(page) {
    await openSyncPage(page)
    await page.getByRole('button', { name: 'Preview' }).click()
    await page.locator('.ant-modal .ant-table-row').first().waitFor()
  },

  async settings(page) {
    await page.goto(`${BASE}/#/system/plugins?plugin=${ID}`)
    const drawer = page.locator('.ant-drawer-open .plugin-drawer')
    await drawer.getByRole('tab', { name: 'Settings' }).click()
    await drawer.getByRole('button', { name: 'Test & load zones' }).click()
    await drawer.locator('.ant-alert-success').waitFor()
    await drawer.locator('.ant-form-item', { hasText: 'Managed zones' }).locator('.ant-select').click()
    await page.locator('.ant-select-dropdown:visible').waitFor()
  },
}

async function login(context) {
  const page = await context.newPage()
  await page.goto(`${BASE}/#/login`)
  await page.getByPlaceholder('Username').fill(USER)
  await page.getByPlaceholder('Password').fill(PASS)
  await page.getByRole('button', { name: 'Login' }).click()
  await page.waitForURL(u => !u.hash.startsWith('#/login'))
  await page.close()
}

const names = process.argv.slice(2)
for (const name of names) {
  if (!shots[name])
    throw new Error(`unknown screenshot ${name}, known: ${Object.keys(shots).join(', ')}`)
}

const browser = await chromium.launch()
try {
  for (const theme of ['light', 'dark']) {
    const context = await browser.newContext({
      viewport: VIEWPORT,
      deviceScaleFactor: SCALE,
      colorScheme: theme,
      locale: 'en-US',
      timezoneId: 'UTC',
    })
    await login(context)
    for (const name of names) {
      const page = await context.newPage()
      await shots[name](page)
      // Let toasts and enter animations finish.
      await page.locator('.ant-message-notice').waitFor({ state: 'detached' }).catch(() => {})
      await page.waitForTimeout(800)
      const file = `${OUT}/${FILES[name]}${theme === 'dark' ? '-dark' : ''}.png`
      await page.screenshot({ path: file, animations: 'disabled' })
      console.log(`  ${file.replace(`${OUT}/`, 'docs/screenshots/')}`)
      await page.close()
    }
    await context.close()
  }
}
finally {
  await browser.close()
}
