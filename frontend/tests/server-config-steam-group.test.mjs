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
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
}).outputText;
const utils = { exports: {} };
vm.runInNewContext(compile(source('../src/utils/serverConfig.ts')), utils);
const { descriptor } = parse(source('../src/views/ServerConfig.vue'));
const setup = compile(descriptor.scriptSetup.content + '\nexport { form, fetchData, save };');

async function openSettings(initialSteamGroup) {
  let config = { steam_group: initialSteamGroup, hidden: false, lobby_connect_only: false, custom_config: [] };
  const updates = [];
  const errors = [];
  const dependencies = {
    vue: { ...require('vue'), onMounted() {} },
    '../services/api': { api: {
      async getServerConfig() { return config; },
      async updateServerConfig(update) { updates.push(update); config = update; },
    } },
    '../stores/auth': { useAuthStore: () => ({ isAdmin: true }) },
    '../utils/serverConfig': utils.exports,
    'ant-design-vue': { message: { error: (text) => errors.push(text), success() {} } },
  };
  const page = { exports: {}, require(id) { return dependencies[id] ?? require(id); } };
  vm.runInNewContext(setup, page, { filename: 'ServerConfig.vue setup' });
  await page.exports.fetchData();
  return { ...page.exports, updates, errors };
}

test('saving a list preserves ID text, order and duplicates on reload and the next save', async () => {
  const page = await openSettings('7');
  page.form.steam_group = '  002 , 9007199254740993, 0 , 002 ';
  const expected = '002,9007199254740993,0,002';
  await page.save();
  assert.equal(page.form.steam_group, expected);
  page.form.hidden = true;
  await page.save();
  assert.deepEqual(page.updates.map(({ steam_group }) => steam_group), [expected, expected]);
  assert.equal(page.updates[1].hidden, true);
  assert.deepEqual(page.errors, []);
});

test('empty input or only ASCII spaces clears an existing group list', async () => {
  for (const value of ['', '   ']) {
    const page = await openSettings('001,2');
    page.form.steam_group = value;
    await page.save();
    assert.deepEqual(page.updates.map(({ steam_group }) => steam_group), ['']);
    assert.equal(page.form.steam_group, '');
    assert.deepEqual(page.errors, []);
  }
});

test('invalid Steam group input is kept for correction and never sent to the API', async () => {
  const page = await openSettings('1,2');
  const invalid = [
    '1，2', '１,2', '1、2', '1;2', 'group7', '+1', '1.2', '1 2',
    ',1', '1,', '1,,2', '1, ,2', '\t', '\t1', '1\t', '1,\t2',
    '\n', '\r', '1\r', '1\n2', '123\n', '123\r\n', '1\u00a0', '1\u2028', '1\u3000,2',
  ];
  for (const value of invalid) {
    page.form.steam_group = value;
    await page.save();
    assert.equal(page.updates.length, 0, JSON.stringify(value));
    assert.equal(page.form.steam_group, value);
    assert.equal(page.errors.pop(), 'Steam 组 ID 格式无效，请输入数字 ID，多个 ID 用英文逗号分隔，留空可清除');
  }
  page.form.steam_group = ' 7 ';
  await page.save();
  assert.deepEqual(page.updates.map(({ steam_group }) => steam_group), ['7']);
});
