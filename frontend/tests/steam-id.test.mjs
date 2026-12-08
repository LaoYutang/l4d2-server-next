import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import test from 'node:test';
import vm from 'node:vm';

const require = createRequire(import.meta.url);
const ts = require('typescript');
const source = readFileSync(new URL('../src/utils/steamId.ts', import.meta.url), 'utf8');
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
});
const moduleScope = { exports: {} };
vm.runInNewContext(outputText, moduleScope);
const { toSteamId64 } = moduleScope.exports;

test('Steam2 converts to the exact SteamID64 string for both supported universes', () => {
  assert.equal(toSteamId64('STEAM_0:1:19867136'), '76561198000000001');
  assert.equal(toSteamId64('STEAM_1:1:19867136'), '76561198000000001');
  assert.equal(toSteamId64('STEAM_1:0:19867136'), '76561198000000000');
  assert.equal(toSteamId64('76561198000000001'), '76561198000000001');
});

test('only valid public individual accounts are eligible for a lookup', () => {
  assert.equal(toSteamId64('STEAM_0:1:0'), '76561197960265729');
  assert.equal(toSteamId64('STEAM_1:1:2147483647'), '76561202255233023');
  for (const id of [
    undefined, null, '', 'BOT', 'STEAM_ID_PENDING', 'STEAM_1:0:0', 'STEAM_1:0:2147483648',
    'STEAM_2:1:19867136', '76561197960265728', '76561202255233024', 76561198000000000,
  ]) {
    assert.equal(toSteamId64(id), null, String(id));
  }
});
