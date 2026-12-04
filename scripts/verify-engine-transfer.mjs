import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { mkdir } from 'node:fs/promises';
import path from 'node:path';
import { createDemoServer, preparePage } from './readme-screenshots.mjs';

const require = createRequire(import.meta.url);
const { chromium } = require(process.env.PLAYWRIGHT_MODULE_PATH || 'playwright');
const server = await createDemoServer();
const browser = await chromium.launch({
  channel: process.env.SCREENSHOT_BROWSER_EXECUTABLE ? undefined : 'msedge',
  executablePath: process.env.SCREENSHOT_BROWSER_EXECUTABLE || undefined,
  headless: true,
});
const output = path.resolve(process.env.TAO_VERIFY_OUTPUT || 'build/verification/engine-transfer');
await mkdir(output, { recursive: true });
const waitForDialogs = page => page.waitForFunction(() =>
  !document.querySelector('[class*="-enter-active"], [class*="-leave-active"]'));

try {
  for (const mobile of [false, true]) {
    const state = await preparePage(browser, server.url, mobile);
    const { page, context } = state;
    const engine = { id: 1, engineType: 'taosync', displayName: 'opensync', directoryCount: 2 };
    const cloud = {
      id: 11, engineId: 1, name: 'Cloud', driverType: 'local', copyConcurrency: 5,
      config: { root_path: '/data' },
    };
    const archive = { id: 12, engineId: 1, name: 'Archive', driverType: 'local', copyConcurrency: 2, config: { root_path: 'D:\\Archive' } };
    let saved = null;
    await context.route('**/svr/openlist', async route => {
      assert.equal(route.request().method(), 'GET');
      await route.fulfill({ json: { code: 200, data: [engine] } });
    });
    await context.route('**/svr/storage**', async route => {
      const request = route.request();
      let data = [cloud, archive];
      if (request.method() === 'PUT') {
        saved = request.postDataJSON();
        const mount = saved.id === cloud.id ? cloud : archive;
        mount.copyConcurrency = saved.copyConcurrency;
        if (saved.config) mount.config = { ...mount.config, ...saved.config };
      }
      await route.fulfill({ json: { code: 200, data } });
    });
    try {
      await page.goto(server.url + '/#/engine');
      await page.getByRole('button', { name: '目录管理', exact: true }).waitFor();
      assert.equal(await page.getByRole('button', { name: '并行复制数', exact: true }).count(), 0);
      await page.getByRole('button', { name: '目录管理', exact: true }).click();
      const cloudRow = page.locator('.mount-item').filter({ has: page.locator('strong', { hasText: /^Cloud$/ }) });
      const archiveRow = page.locator('.mount-item').filter({ has: page.locator('strong', { hasText: /^Archive$/ }) });
      await cloudRow.getByRole('button', { name: '并行复制数', exact: true }).click();
      const settings = page.getByRole('dialog', { name: '并行复制数：Cloud', exact: true });
      assert.equal(await settings.getByRole('spinbutton').inputValue(), '5');
      await settings.getByRole('spinbutton').fill('8');
      await settings.getByRole('button', { name: '确定', exact: true }).click();
      await settings.waitFor({ state: 'hidden' });
      await cloudRow.getByRole('button', { name: '并行复制数', exact: true }).click();
      assert.equal(await settings.getByRole('spinbutton').inputValue(), '8');
      assert.equal(cloud.copyConcurrency, 8);
      assert.equal(archive.copyConcurrency, 2);
      await archiveRow.getByText('并行 2', { exact: true }).waitFor();
      await waitForDialogs(page);
      await page.screenshot({ path: path.join(output, 'concurrency-' + (mobile ? 'mobile' : 'desktop') + '.png') });
      await settings.getByRole('button', { name: '取消', exact: true }).click();
      await waitForDialogs(page);
      await page.screenshot({ path: path.join(output, 'directories-' + (mobile ? 'mobile' : 'desktop') + '.png') });
      assert.deepEqual(state.errors, []);
    } finally {
      await context.close();
    }
  }
} finally {
  await browser.close();
  await server.close();
}
