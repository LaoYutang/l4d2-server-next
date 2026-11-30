import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import test from 'node:test';
import vm from 'node:vm';

const require = createRequire(import.meta.url);
const ts = require('typescript');
const { parse } = require('vue/compiler-sfc');
const source = (path) => readFileSync(new URL(path, import.meta.url), 'utf8');
const compile = (code) => ts.transpileModule(code, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, esModuleInterop: true },
}).outputText;
const apiCode = compile(source('../src/services/api.ts'));
const { descriptor } = parse(source('../src/views/PlayerStats.vue'));
const setup = compile(descriptor.scriptSetup.content + `
  export { keyword, draftRange, onRangeCalendarChange, playerPage, playerTotal, players, searchLoading,
    applyPlayerFilters, clearPlayerFilters, loadPlayers, refresh, selectPlayer };
`);
const searchPath = '/player-stats/players/search';

function pickDate(page, range, start, end = '') {
  const values = start || end ? [start || null, end || null] : null;
  page.onRangeCalendarChange(values, [start, end], { range });
}

function numberedRows(page, total = 65) {
  const first = (page - 1) * 10;
  const count = Math.min(10, Math.max(0, total - first));
  return { total, items: Array.from({ length: count }, (_, i) => ({ steam_id: `player-${first + i + 1}` })) };
}

// Execute the page's mount, actions and real ApiService, replacing only the network,
// browser lifecycle and chart rendering. Inspect the form fields actually sent.
async function openPage(search = (fields) => numberedRows(Number(fields.page))) {
  const calls = [];
  const messages = [];
  const auth = { useAuthStore: () => ({ isAdmin: true, password: 'stats-fixture' }) };
  const service = {
    exports: {}, require: () => auth, FormData, File,
    async fetch(path, options) {
      const fields = Object.fromEntries(options.body);
      calls.push({ path, fields });
      switch (path) {
        case '/player-stats/config': return Response.json({
          enabled: true, list_min_date: '2025-02-01', list_max_date: '2025-03-02',
        });
        case searchPath: return Response.json(await search(fields));
        case '/player-stats/hourly': return Response.json([]);
        case '/player-stats/player-days': return Response.json({ days: [], aliases: [] });
        default: throw new Error(`Unexpected API request to ${path}`);
      }
    },
  };
  vm.runInNewContext(apiCode, service);
  let mount;
  const dependencies = {
    vue: { ...require('vue'), onMounted(callback) { mount = callback; }, onUnmounted() {} },
    '../services/api': service.exports,
    '../stores/auth': auth,
    '../stores/theme': { useThemeStore: () => ({ isDark: false }) },
    'ant-design-vue': { message: { error: (text) => messages.push(text), warning: (text) => messages.push(text) } },
    '@ant-design/icons-vue': {},
    'ant-design-vue/es/date-picker/locale/zh_CN': {},
  };
  const page = {
    exports: {}, window: { addEventListener() {} },
    require(id) { return id.startsWith('echarts/') ? { use() {} } : dependencies[id] ?? require(id); },
  };
  vm.runInNewContext(setup, page, { filename: 'PlayerStats.vue setup' });
  await mount();
  return { ...page.exports, calls, messages, searches: () => calls.filter(({ path }) => path === searchPath).map(({ fields }) => fields) };
}

test('the default list requests a server page beyond player 50', async () => {
  const page = await openPage();
  assert.deepEqual(page.searches(), [{ keyword: '', page: '1', page_size: '10' }]);
  assert.equal(page.playerTotal.value, 65);
  await page.loadPlayers(6);
  assert.deepEqual(page.searches().at(-1), { keyword: '', page: '6', page_size: '10' });
  assert.equal(page.playerPage.value, 6);
  assert.equal(page.players.value.length, 10);
  assert.equal(page.players.value[0].steam_id, 'player-51');
});

test('pagination and refresh keep the applied filters while draft edits are pending', async () => {
  const page = await openPage();
  page.keyword.value = 'pilot';
  pickDate(page, 'start', '2025-02-11');
  pickDate(page, 'end', '2025-02-11', '2025-02-11');
  await page.applyPlayerFilters();
  const applied = { keyword: 'pilot', start_date: '2025-02-11', end_date: '2025-02-11', page: '1', page_size: '10' };
  assert.deepEqual(page.searches().at(-1), applied);

  page.keyword.value = 'pending';
  // RangePicker can include the old end when a newly selected start falls before it.
  pickDate(page, 'start', '2025-02-03', '2025-02-11');
  assert.deepEqual(Array.from(page.draftRange.value), ['2025-02-03', '']);
  const searchesBeforeApply = page.searches().length;
  await page.applyPlayerFilters();
  assert.equal(page.searches().length, searchesBeforeApply, 'a new start requires a new end');
  await page.loadPlayers(2);
  await page.refresh();
  assert.deepEqual(page.searches().slice(-2), [{ ...applied, page: '2' }, { ...applied, page: '2' }]);
  await page.selectPlayer(page.players.value[0]);
  const hourly = page.calls.findLast(({ path }) => path === '/player-stats/hourly');
  const detail = page.calls.at(-1);
  assert.deepEqual(Object.keys(hourly.fields).sort(), ['bucket', 'end', 'start']);
  assert.equal(detail.path, '/player-stats/player-days');
  assert.deepEqual(Object.keys(detail.fields).sort(), ['end', 'start', 'steam_id']);
  assert.equal(detail.fields.steam_id, 'player-11');
  assert.ok(Number(detail.fields.end) > Number(detail.fields.start));

  await page.clearPlayerFilters();
  assert.equal(page.playerPage.value, 1);
  assert.equal(page.keyword.value, '');
  assert.deepEqual(Array.from(page.draftRange.value), ['', '']);
  assert.deepEqual(page.searches().at(-1), { keyword: '', page: '1', page_size: '10' });
});

test('incomplete, impossible, reversed and outside-retention dates do not issue a request', async () => {
  const page = await openPage();
  const count = page.calls.length;
  for (const [start, end] of [
    ['2025-02-01', ''], ['', '2025-02-15'], ['2025-02-01', '2025-02-29'],
    ['2025-02-21', '2025-02-20'], ['2025-01-31', '2025-02-15'], ['2025-02-15', '2025-03-03'],
  ]) {
    pickDate(page, 'start', start);
    if (end) pickDate(page, 'end', start, end);
    await page.applyPlayerFilters();
    assert.equal(page.calls.length, count, JSON.stringify([start, end]));
  }
  pickDate(page, 'start', '2025-02-01');
  pickDate(page, 'end', '2025-02-01', '2025-03-02');
  assert.equal(page.calls.length, count, 'finishing a range does not submit the form');
  await page.applyPlayerFilters();
  assert.equal(page.calls.length, count + 1, 'both retention boundaries are inclusive');
  assert.deepEqual(page.searches().at(-1), {
    keyword: '', start_date: '2025-02-01', end_date: '2025-03-02', page: '1', page_size: '10',
  });
});

test('clearing the picker removes both dates on apply and keeps the keyword', async () => {
  const page = await openPage();
  page.keyword.value = 'pilot';
  pickDate(page, 'start', '2025-02-27');
  pickDate(page, 'end', '2025-02-27', '2025-03-01');
  await page.applyPlayerFilters();

  const searches = page.searches().length;
  pickDate(page, 'end', '', '');
  assert.deepEqual(Array.from(page.draftRange.value), ['', '']);
  assert.equal(page.searches().length, searches);
  await page.applyPlayerFilters();
  assert.deepEqual(page.searches().at(-1), { keyword: 'pilot', page: '1', page_size: '10' });
});

test('a newer empty result persists after a slower earlier query completes', async () => {
  let resolveFirst;
  const firstResult = new Promise((resolve) => { resolveFirst = resolve; });
  const page = await openPage(({ keyword, page }) => {
    if (keyword === 'slower') return firstResult;
    return numberedRows(Number(page), keyword === 'absent' ? 0 : 65);
  });
  page.keyword.value = 'slower';
  const stale = page.applyPlayerFilters();
  page.keyword.value = 'absent';
  await page.applyPlayerFilters();
  assert.deepEqual(page.searches().map(({ keyword }) => keyword), ['', 'slower', 'absent']);
  assert.equal(page.playerTotal.value, 0);
  assert.equal(page.players.value.length, 0);
  resolveFirst(numberedRows(1));
  await stale;
  assert.equal(page.playerTotal.value, 0);
  assert.equal(page.players.value.length, 0);
  assert.equal(page.searchLoading.value, false);
  assert.deepEqual(page.messages, []);
});
