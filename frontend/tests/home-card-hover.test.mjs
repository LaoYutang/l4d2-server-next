import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import test from 'node:test';

// Run against a local build preview, as in map-layout.test.mjs.
const baseURL = process.env.HOME_LAYOUT_BASE_URL;

test('home status cards stay raised at the bottom edge without moving the sections below', {
  skip: !baseURL && 'Set HOME_LAYOUT_BASE_URL to run the browser hover regression',
}, async (t) => {
  const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE || 'playwright');
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  t.after(() => browser.close());

  const page = await browser.newPage();
  await page.addInitScript(() => {
    localStorage.setItem('server_password', 'hover-fixture');
    localStorage.setItem('server_role', 'guest');
  });
  const status = { hostname: 'Local server', map: 'c1m1_hotel', difficulty: 'Normal', gameMode: 'coop' };
  const origin = new URL(baseURL).origin;
  await page.route('**/*', (route) => {
    const request = route.request();
    const url = new URL(request.url());
    if (url.pathname === `/${status.map}`) return route.fulfill({ body: 'Local campaign' });
    if (url.origin !== origin) return route.abort();
    if (url.pathname === '/rcon/getstatus') return route.fulfill({ json: status });
    if (request.method() !== 'GET') return route.fulfill({ json: {} });
    return route.continue();
  });

  const cards = page.locator('.main-content .ant-card').filter({
    hasText: /服务器名称|当前地图|游戏难度|游戏模式/,
  });
  const tips = page.locator('.ant-tooltip-inner:visible');
  const sectionTops = () => page.getByRole('heading', { name: /在线玩家列表|操作区/ })
    .evaluateAll((els) => els.map((el) => el.getBoundingClientRect().top));

  for (const [width, inset] of [[1440, 1], [390, 3]]) {
    // Start each layout without the tooltip containers created on first hover.
    await page.mouse.move(0, 0);
    await page.setViewportSize({ width, height: 960 });
    await page.goto(`${baseURL}/`);
    await page.getByText('Local campaign', { exact: true }).waitFor();
    await page.waitForTimeout(400);
    const boxes = await cards.evaluateAll((els) => els.map((el) => el.getBoundingClientRect().toJSON()));
    assert.equal(boxes.length, 4);
    const initialTops = await sectionTops();
    assert.equal(initialTops.length, 2);

    for (const [i, box] of boxes.entries()) {
      const x = box.left + box.width / 2;
      await page.mouse.move(x, box.bottom - inset);
      await page.waitForTimeout(400);

      // A single screenshot can catch the raised half of an oscillation.
      const positions = await cards.evaluateAll(async (els) => {
        const tops = els.map(() => new Set());
        const end = performance.now() + 700;
        do {
          await new Promise(requestAnimationFrame);
          els.forEach((el, j) => tops[j].add(el.getBoundingClientRect().top));
        } while (performance.now() < end);
        return tops.map((values) => [...values]);
      });
      assert.deepEqual(
        positions, boxes.map(({ top }, j) => [i === j ? top - 4 : top]),
        `${width}px: only card ${i} should stay raised`,
      );
      const expectedTip = [status.hostname, 'Local campaign'][i];
      assert.deepEqual(await tips.allTextContents(), expectedTip ? [expectedTip] : []);
      assert.deepEqual(await sectionTops(), initialTops, `${width}px: card ${i} moved the sections below`);

      // Move directly between adjacent columns, and through the gaps in the stacked layout.
      if (width === 1440 && i < boxes.length - 1) continue;
      await page.mouse.move(x, box.bottom + 1);
      await page.waitForTimeout(450);
      assert.deepEqual(
        await cards.evaluateAll((els) => els.map((el) => el.getBoundingClientRect().top)),
        boxes.map((b) => b.top), 'all cards must return to rest in the gap',
      );
      assert.equal(await tips.count(), 0);
      assert.deepEqual(await sectionTops(), initialTops);
    }
  }
});
