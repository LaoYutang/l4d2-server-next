import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import test from 'node:test';
import vm from 'node:vm';

const require = createRequire(import.meta.url);
const ts = require('typescript');
const source = readFileSync(new URL('../src/utils/steamWeapons.ts', import.meta.url), 'utf8');
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
});
const moduleScope = { exports: {} };
vm.runInNewContext(outputText, moduleScope);
const { getSteamWeaponRows } = moduleScope.exports;

const rangedIds = 'smg smg_silenced smg_mp5 pumpshotgun shotgun_chrome pistol pistol_magnum autoshotgun shotgun_spas rifle rifle_ak47 rifle_desert rifle_sg552 hunting_rifle sniper_scout sniper_military sniper_awp rifle_m60 grenade_launcher machinegun';
const meleeIds = 'knife machete katana tonfa crowbar frying_pan baseball_bat cricket_bat golfclub electric_guitar shovel pitchfork fireaxe chainsaw melee';
const throwableIds = 'pipe_bomb molotov vomitjar';
const ids = [rangedIds, meleeIds, throwableIds].join(' ').split(' ');
const rangedLabels = '乌兹 消音 MP5 木喷 铁喷 小手枪 马格南 一代连喷 二代连喷 M16 AK47 三连发 sg552 猎枪 鸟狙 军狙 大狙 M60 榴弹 固定机枪';
const meleeLabels = '匕首 砍刀 武士刀 警棍 撬棍 平底锅 棒球棍 板球拍 高尔夫球杆 吉他 铁铲 草叉 消防斧 电锯 通用近战';
const throwableLabels = '土制炸弹 燃烧瓶 胆汁';
const labels = [rangedLabels, meleeLabels, throwableLabels].join(' ').split(' ');

test('all known weapon IDs keep the manager labels and default order', () => {
  const stats = Object.fromEntries(ids.map((id, kills) => [id, { kills }]).reverse());
  const rows = getSteamWeaponRows(stats);
  assert.deepEqual(Array.from(rows, (row) => row.id), ids);
  assert.deepEqual(Array.from(rows, (row) => row.label), labels);
  assert.deepEqual(Array.from(rows, (row) => row.stats), ids.map((id) => stats[id]));
});

test('partial results contain only returned IDs and unknown weapons append in stable order', () => {
  const records = [['z_new', { kills: 10 }], ['knife_custom', { kills: 3 }], ['knife', { kills: 0 }], ['smg', { hits: 1 }]];
  const expected = [
    ['smg', '乌兹', { hits: 1 }], ['knife', '匕首', { kills: 0 }],
    ['knife_custom', 'knife_custom', { kills: 3 }], ['z_new', 'z_new', { kills: 10 }],
  ];
  for (const entries of [records, [...records].reverse()]) {
    const rows = getSteamWeaponRows(Object.fromEntries(entries));
    assert.deepEqual(Array.from(rows, ({ id, label, stats }) => [id, label, stats]), expected);
  }
});
