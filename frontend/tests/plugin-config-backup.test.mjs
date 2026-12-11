import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import test from 'node:test';
import vm from 'node:vm';

const require = createRequire(import.meta.url);
const ts = require('typescript');
const { reactive } = require('vue');

class ApiRequestError extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}

function setupComponent(file, exposed, props, api) {
  const source = readFileSync(new URL(`../src/components/${file}.vue`, import.meta.url), 'utf8');
  const script = source.match(/<script setup lang="ts">([\s\S]*?)<\/script>/)?.[1];
  assert.ok(script, 'component script setup was found');
  const program = ts.transpileModule(`${script}\nglobalThis.component = { ${exposed.join(', ')} };`, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText;
  const events = [];
  const messages = [];
  const beforeUnmount = [];
  const context = {
    exports: {},
    defineProps: () => props,
    defineEmits: () => (...args) => events.push(args),
    defineExpose: () => {},
    require(id) {
      if (id === '../services/api') return { api, ApiRequestError };
      if (id === '../stores/auth') return { useAuthStore: () => ({ isAdmin: true }) };
      if (id === 'ant-design-vue') return { message: {
        success: text => messages.push({ kind: 'success', text }),
        warning: text => messages.push({ kind: 'warning', text }),
        error: text => messages.push({ kind: 'error', text }),
      } };
      assert.equal(id, 'vue');
      return { ...require(id), onBeforeUnmount: handler => beforeUnmount.push(handler) };
    },
  };
  vm.runInNewContext(program, context, { filename: `${file}.vue` });
  return { ...context.component, events, messages, unmount: () => beforeUnmount.forEach(handler => handler()) };
}

const settle = () => new Promise(resolve => setImmediate(resolve));
const target = { plugin_name: 'Target', deployment_id: 'deployment-1' };
const backup = { id: 'backup-id', plugin_name: 'Test' };
const candidate = { file_name: 'test.cfg', name: 'changed', value: '16', baseline_value: '14', changed: true };

test('backup defaults to changed persisted values and sends selected keys only', async () => {
  const file = { file_name: 'test.cfg' };
  const requests = [];
  const component = setupComponent('PluginConfigBackupCreate', ['note', 'rowSelection', 'rowKey', 'save'], {
    open: true,
    pluginName: 'Test',
  }, {
    async getPluginConfigBackupCandidates(name) {
      assert.equal(name, 'Test');
      return [
        candidate,
        { ...file, name: 'same', value: '', baseline_value: '', changed: false },
        { ...file, name: 'unknown', value: 'a', baseline_value: null, changed: false },
      ];
    },
    async createPluginConfigBackup(request) {
      requests.push(JSON.parse(JSON.stringify(request)));
      return { item_count: request.items.length };
    },
  });
  await settle();
  const changedKey = component.rowKey({ ...file, name: 'changed' });
  const unchangedKey = component.rowKey({ ...file, name: 'same' });
  assert.deepEqual(Array.from(component.rowSelection.value.selectedRowKeys), [changedKey]);

  component.rowSelection.value.onChange([changedKey, unchangedKey]);
  component.note.value = '  ';
  await component.save();
  assert.deepEqual(requests, [{
    plugin_name: 'Test',
    items: [{ ...file, name: 'changed' }, { ...file, name: 'same' }],
  }]);
  assert.deepEqual(component.events, [['update:open', false]]);
});

test('optional notes are trimmed and limited by Unicode code points', async () => {
  const requests = [];
  const component = setupComponent('PluginConfigBackupCreate', ['note', 'noteTooLong', 'save'], {
    open: true, pluginName: 'Test',
  }, {
    async getPluginConfigBackupCandidates() { return [candidate]; },
    async createPluginConfigBackup(request) {
      requests.push(JSON.parse(JSON.stringify(request)));
      return { item_count: 1 };
    },
  });
  await settle();
  component.note.value = '🔧'.repeat(257);
  assert.equal(component.noteTooLong.value, true);
  await component.save();
  assert.deepEqual(requests, []);

  const note = '🔧'.repeat(256);
  component.note.value = ` ${note}  `;
  assert.equal(component.noteTooLong.value, false);
  await component.save();
  assert.deepEqual(requests, [{ plugin_name: 'Test', note, items: [{ file_name: 'test.cfg', name: 'changed' }] }]);
});

test('loading candidate rows preserves the note and discards older source results', async () => {
  const pending = new Map();
  const props = reactive({ open: true, pluginName: 'Old' });
  const component = setupComponent('PluginConfigBackupCreate', ['note', 'candidates'], props, {
    getPluginConfigBackupCandidates(name) {
      return new Promise(resolve => pending.set(name, resolve));
    },
  });
  props.pluginName = 'Test';
  await settle();
  component.note.value = '比赛服';
  pending.get('Test')([candidate]);
  await settle();
  assert.equal(component.note.value, '比赛服');

  pending.get('Old')([]);
  await settle();
  assert.equal(component.note.value, '比赛服');
  assert.deepEqual(Array.from(component.candidates.value, item => item.name), [candidate.name]);
});

test('backup management waits for explicit selection of a single differently named target', async () => {
  const component = setupComponent('PluginConfigBackupList', [
    'openApply', 'confirmTarget', 'targetBackup', 'targets', 'selectedDeploymentId', 'previewSelection', 'openDetail', 'detail',
  ], {}, {
    async listPluginConfigBackups() { return [backup]; },
    async getPluginConfigBackup() { return { ...backup, items: [candidate] }; },
    async listPluginConfigBackupTargets(id) {
      assert.equal(id, backup.id);
      return [target];
    },
  });

  await component.openDetail(backup.id);
  assert.equal(component.detail.value.note, undefined);
  await component.openApply(backup);
  assert.equal(component.targetBackup.value.id, backup.id);
  assert.deepEqual(Array.from(component.targets.value, item => item.deployment_id), [target.deployment_id]);
  assert.equal(component.selectedDeploymentId.value, undefined);
  component.confirmTarget();
  assert.equal(component.previewSelection.value, null);

  component.selectedDeploymentId.value = target.deployment_id;
  assert.equal(component.previewSelection.value, null);
  component.selectedDeploymentId.value = undefined;
  component.confirmTarget();
  assert.equal(component.previewSelection.value, null);

  component.selectedDeploymentId.value = target.deployment_id;
  component.confirmTarget();
  assert.equal(component.previewSelection.value.target.deployment_id, target.deployment_id);
  assert.equal(component.previewSelection.value.backup.plugin_name, backup.plugin_name);
  assert.equal(component.previewSelection.value.target.plugin_name, target.plugin_name);
  assert.equal(component.targetBackup.value, null);
});

test('backup management searches each eligible option by plugin name, ignoring case', async () => {
  const other = { plugin_name: 'Another', deployment_id: 'deployment-2' };
  const original = { plugin_name: backup.plugin_name, deployment_id: 'deployment-3' };
  const component = setupComponent('PluginConfigBackupList', [
    'openApply', 'confirmTarget', 'targetOptions', 'filterTargetOption', 'selectedDeploymentId', 'previewSelection',
  ], {}, {
    async listPluginConfigBackups() { return [backup]; },
    async listPluginConfigBackupTargets() { return [target, other, original]; },
  });
  await component.openApply(backup);
  const options = component.targetOptions.value;
  assert.deepEqual(Array.from(options, item => item.label), ['Target', 'Another', 'Test']);
  assert.deepEqual(Array.from(options.filter(item => component.filterTargetOption(' tARg  ', item)), item => item.label), ['Target']);
  assert.equal(options.some(item => component.filterTargetOption('deployment-2', item)), false);
  assert.equal(component.selectedDeploymentId.value, undefined);
  component.selectedDeploymentId.value = other.deployment_id;
  component.confirmTarget();
  assert.equal(component.previewSelection.value.target.plugin_name, 'Another');
});

test('apply discards a stale token and requires a new preview', async () => {
  let previews = 0;
  const attempts = [];
  const component = setupComponent('PluginConfigBackupPreview', ['apply', 'loadPreview', 'readyCount'], {
    backup,
    target,
  }, {
    async previewPluginConfigBackup(id, selectedTarget) {
      assert.equal(id, 'backup-id');
      assert.equal(selectedTarget.deployment_id, target.deployment_id);
      assert.equal(selectedTarget.plugin_name, target.plugin_name);
      return { id, target, preview_token: `token-${++previews}`, items: [{ status: 'ready' }] };
    },
    async applyPluginConfigBackup(id, appliedTarget, token) {
      assert.equal(id, 'backup-id');
      assert.equal(appliedTarget.deployment_id, target.deployment_id);
      attempts.push(token);
      if (attempts.length === 1) throw new ApiRequestError(409, '目标配置已变化，请重新预览');
      return { applied: 1 };
    },
  });
  await settle();
  await component.apply();
  assert.equal(component.readyCount.value, 0);
  await component.apply();
  assert.deepEqual(attempts, ['token-1']);
  assert.deepEqual(component.events, []);

  await component.loadPreview();
  await component.apply();
  assert.deepEqual(attempts, ['token-1', 'token-2']);
  assert.deepEqual(component.events, [['close']]);
});

test('re-preview cannot replace a deployment after a conflict', async () => {
  const applicationTargets = [];
  let previews = 0;
  const component = setupComponent('PluginConfigBackupPreview', ['apply', 'loadPreview', 'readyCount'], { backup, target }, {
    async previewPluginConfigBackup(id, currentTarget) {
      assert.equal(currentTarget.deployment_id, target.deployment_id);
      previews++;
      return {
        id, target: previews > 1 ? { ...target, deployment_id: 'replacement' } : target,
        preview_token: `token-${previews}`, items: [{ status: 'ready' }],
      };
    },
    async applyPluginConfigBackup(_id, appliedTarget) {
      applicationTargets.push(appliedTarget.deployment_id);
      throw new ApiRequestError(409, '目标已变化');
    },
  });
  await settle();
  await component.apply();
  await component.loadPreview();
  assert.equal(component.readyCount.value, 0);
  await component.apply();
  assert.deepEqual(applicationTargets, [target.deployment_id]);
});

test('the configuration modal keeps per-row temporary settings and orders save before save-and-execute', () => {
  const source = readFileSync(new URL('../src/components/PluginConfigModal.vue', import.meta.url), 'utf8');
  const footer = source.match(/<template #footer>([\s\S]*?)\n    <\/template>\r?\n  <\/a-modal>/)?.[1];
  assert.ok(footer, 'configuration modal has a fixed footer slot');
  assert.match(footer, /备份配置[\s\S]*?>保存<[\s\S]*?保存并执行/);
  assert.equal(footer.match(/保存并执行/g)?.length, 1);
  assert.match(footer, /@click="saveConfigs\(true\)"/);
  assert.match(source, /@click="applyTempConfig\(cvar\)"\s*>\s*临时设置/);
  assert.doesNotMatch(footer, /临时设置|执行已保存配置|a-dropdown|a-menu/);
  assert.doesNotMatch(source, /应用备份|PluginConfigBackupList/);
});

test('footer save submits hidden drafts, keeps failed drafts and records only successful snapshots', async () => {
  const requests = [];
  const executions = [];
  let finishFirstWrite;
  const firstWrite = new Promise(resolve => { finishFirstWrite = resolve; });
  let shouldFail = true;
  const component = setupComponent('PluginConfigModal', [
    'fetchConfigs', 'pluginConfigs', 'filteredPluginConfigs', 'searchKeyword', 'saveConfigs', 'hasDraft',
  ], { open: true, pluginName: 'Test', pluginType: 'sm' }, {
    async getPluginConfigs() {
      return [
        { file_name: 'test.cfg', cvars: [
          { name: 'shown', value: '1', description: '' }, { name: 'hidden', value: '2', description: '' },
        ] },
        { file_name: 'other.cfg', cvars: [{ name: 'another', value: '3', description: '' }] },
      ];
    },
    async updatePluginConfig(file, values) {
      requests.push({ file, values });
      if (requests.length === 1) await firstWrite;
      if (file === 'other.cfg' && shouldFail) throw new Error('只读');
    },
    async execPluginConfig(...args) { executions.push(args); },
  });
  await component.fetchConfigs();
  const [first, second] = component.pluginConfigs.value;
  const [shown, hidden] = first.cvars;
  const [another] = second.cvars;
  shown.value = '11';
  hidden.value = '';
  another.value = '13';
  component.searchKeyword.value = 'shown';
  assert.deepEqual(Array.from(component.filteredPluginConfigs.value[0].cvars, cvar => cvar.name), ['shown']);

  const saving = component.saveConfigs();
  shown.value = '12';
  finishFirstWrite();
  await saving;
  assert.deepEqual(JSON.parse(JSON.stringify(requests)), [
    { file: 'test.cfg', values: { shown: '11', hidden: '' } },
    { file: 'other.cfg', values: { another: '13' } },
  ]);
  assert.equal(component.hasDraft(first.file_name, shown), true);
  assert.equal(component.hasDraft(first.file_name, hidden), false);
  assert.equal(component.hasDraft(second.file_name, another), true);
  assert.match(component.messages[0].text, /已保存 2 项.*other\.cfg/);
  assert.equal(component.messages[0].kind, 'warning');

  shouldFail = false;
  await component.saveConfigs();
  assert.deepEqual(JSON.parse(JSON.stringify(requests.slice(2))), [
    { file: 'test.cfg', values: { shown: '12' } },
    { file: 'other.cfg', values: { another: '13' } },
  ]);
  assert.equal(component.hasDraft(first.file_name, shown), false);
  assert.equal(component.hasDraft(second.file_name, another), false);
  assert.deepEqual(executions, []);
});

test('save-and-execute waits for every draft then executes all captured CFGs sequentially', async () => {
  const operations = [];
  let finishFirstWrite;
  let finishExecution;
  const firstWrite = new Promise(resolve => { finishFirstWrite = resolve; });
  const execution = new Promise(resolve => { finishExecution = resolve; });
  const component = setupComponent('PluginConfigModal', [
    'fetchConfigs', 'pluginConfigs', 'configFileNames', 'filteredPluginConfigs', 'searchKeyword',
    'footerBusy', 'saveConfigs', 'hasDraft',
  ], { open: true, pluginName: 'Test', pluginType: 'sm' }, {
    async getPluginConfigs() {
      return [
        { file_name: 'shown.cfg', cvars: [{ name: 'shown', value: '1', description: '' }] },
        { file_name: 'hidden.cfg', cvars: [{ name: 'hidden', value: '2', description: '' }] },
        { file_name: 'clean.cfg', cvars: [{ name: 'clean', value: '3', description: '' }] },
      ];
    },
    async updatePluginConfig(file, values) {
      operations.push(['save', file, { ...values }]);
      if (operations.length === 1) await firstWrite;
    },
    async execPluginConfig(plugin, file) {
      operations.push(['execute', plugin, file]);
      if (file === 'clean.cfg') await execution;
      return { output: '' };
    },
  });
  await component.fetchConfigs();
  const [shown] = component.pluginConfigs.value[0].cvars;
  const [hidden] = component.pluginConfigs.value[1].cvars;
  shown.value = '11';
  hidden.value = '12';
  component.searchKeyword.value = 'shown';
  assert.deepEqual(Array.from(component.filteredPluginConfigs.value, file => file.file_name), ['shown.cfg']);
  assert.deepEqual(Array.from(component.configFileNames.value), ['clean.cfg', 'hidden.cfg', 'shown.cfg']);

  const savingAndExecuting = component.saveConfigs(true);
  assert.equal(component.footerBusy.value, true);
  assert.deepEqual(operations, [['save', 'shown.cfg', { shown: '11' }]]);
  hidden.value = '13';
  await component.saveConfigs(true);
  await component.saveConfigs();
  assert.deepEqual(operations, [['save', 'shown.cfg', { shown: '11' }]]);
  finishFirstWrite();
  await settle();
  assert.deepEqual(operations, [
    ['save', 'shown.cfg', { shown: '11' }],
    ['save', 'hidden.cfg', { hidden: '12' }],
    ['execute', 'Test', 'clean.cfg'],
  ]);
  assert.equal(component.footerBusy.value, true);
  finishExecution();
  await savingAndExecuting;

  assert.deepEqual(operations.slice(2), [
    ['execute', 'Test', 'clean.cfg'], ['execute', 'Test', 'hidden.cfg'], ['execute', 'Test', 'shown.cfg'],
  ]);
  assert.equal(component.footerBusy.value, false);
  assert.equal(hidden.value, '13');
  assert.equal(component.hasDraft('hidden.cfg', hidden), true);
  assert.deepEqual(component.messages, [{ kind: 'success', text: '已保存 2 项配置。已发送执行指令（3 份 CFG）。' }]);
});

test('a failed CFG write skips execution and keeps the failed draft', async () => {
  const executions = [];
  const component = setupComponent('PluginConfigModal', ['fetchConfigs', 'pluginConfigs', 'hasDraft', 'saveConfigs'], {
    open: true, pluginName: 'Test', pluginType: 'sm',
  }, {
    async getPluginConfigs() {
      return [
        { file_name: 'ok.cfg', cvars: [{ name: 'ok', value: '1', description: '' }] },
        { file_name: 'failed.cfg', cvars: [{ name: 'failed', value: '2', description: '' }] },
      ];
    },
    async updatePluginConfig(file) { if (file === 'failed.cfg') throw new Error('只读'); },
    async execPluginConfig(...args) { executions.push(args); },
  });
  await component.fetchConfigs();
  const [saved, failed] = component.pluginConfigs.value;
  saved.cvars[0].value = '11';
  failed.cvars[0].value = '22';
  await component.saveConfigs(true);
  assert.deepEqual(executions, []);
  assert.equal(component.hasDraft(saved.file_name, saved.cvars[0]), false);
  assert.equal(component.hasDraft(failed.file_name, failed.cvars[0]), true);
  assert.match(component.messages[0].text, /已保存 1 项.*failed\.cfg.*已跳过执行/);
});

test('save-and-execute still executes everything without writes when there are no drafts', async () => {
  const calls = [];
  const component = setupComponent('PluginConfigModal', ['fetchConfigs', 'saveConfigs', 'footerBusy'], {
    open: true, pluginName: 'Test', pluginType: 'sm',
  }, {
    async getPluginConfigs() {
      return [
        { file_name: 'two.cfg', cvars: [{ name: 'two', value: '2', description: '' }] },
        { file_name: 'one.cfg', cvars: [{ name: 'one', value: '1', description: '' }] },
      ];
    },
    async updatePluginConfig(...args) { calls.push(['save', ...args]); },
    async execPluginConfig(...args) { calls.push(['execute', ...args]); },
  });
  await component.fetchConfigs();
  await component.saveConfigs(true);
  assert.deepEqual(calls, [['execute', 'Test', 'one.cfg'], ['execute', 'Test', 'two.cfg']]);
  assert.equal(component.footerBusy.value, false);
  assert.deepEqual(component.messages, [{ kind: 'success', text: '已发送执行指令（2 份 CFG）。' }]);
});

for (const [kind, failedFiles, result] of [
  ['warning', ['one.cfg'], '已发送执行指令（1 份 CFG），1 份 CFG 执行失败。one.cfg（RCON 连接失败）'],
  ['error', ['one.cfg', 'two.cfg'], '2 份 CFG 执行失败。one.cfg（RCON 连接失败）、two.cfg（RCON 连接失败）'],
]) {
  test(`save-and-execute continues remaining files and reports execution failures at ${kind} level`, async () => {
    const executions = [];
    const component = setupComponent('PluginConfigModal', ['fetchConfigs', 'pluginConfigs', 'hasDraft', 'saveConfigs', 'footerBusy'], {
      open: true, pluginName: 'Test', pluginType: 'sm',
    }, {
      async getPluginConfigs() {
        return [
          { file_name: 'two.cfg', cvars: [{ name: 'two', value: '2', description: '' }] },
          { file_name: 'one.cfg', cvars: [{ name: 'one', value: '1', description: '' }] },
        ];
      },
      async updatePluginConfig() {},
      async execPluginConfig(_plugin, file) {
        executions.push(file);
        if (failedFiles.includes(file)) throw new Error('RCON 连接失败');
      },
    });
    await component.fetchConfigs();
    const [file] = component.pluginConfigs.value;
    file.cvars[0].value = '22';
    await component.saveConfigs(true);
    assert.deepEqual(executions, ['one.cfg', 'two.cfg']);
    assert.equal(component.footerBusy.value, false);
    assert.equal(component.hasDraft(file.file_name, file.cvars[0]), false);
    assert.deepEqual(component.messages, [{ kind, text: `已保存 1 项配置。${result}` }]);
  });
}

for (const transition of ['switch plugins', 'close the modal', 'unmount the modal']) {
  test(`save-and-execute skips execution after users ${transition} during a write`, async () => {
    const props = reactive({ open: true, pluginName: 'Test', pluginType: 'sm' });
    const calls = [];
    let finishWrite;
    const pending = new Promise(resolve => { finishWrite = resolve; });
    const component = setupComponent('PluginConfigModal', ['fetchConfigs', 'pluginConfigs', 'saveConfigs'], props, {
      async getPluginConfigs() { return [{ file_name: 'test.cfg', cvars: [{ name: 'one', value: '1', description: '' }] }]; },
      async updatePluginConfig(file) { calls.push(['save', file]); await pending; },
      async execPluginConfig(...args) { calls.push(['execute', ...args]); },
    });
    await component.fetchConfigs();
    component.pluginConfigs.value[0].cvars[0].value = '2';
    const savingAndExecuting = component.saveConfigs(true);
    if (transition === 'switch plugins') props.pluginName = 'Other';
    if (transition === 'close the modal') props.open = false;
    if (transition === 'unmount the modal') component.unmount();
    finishWrite();
    await savingAndExecuting;
    assert.deepEqual(calls, [['save', 'test.cfg']]);
    assert.deepEqual(component.messages, []);
  });
}

test('save-and-execute stops sending subsequent CFGs when the plugin changes mid-run', async () => {
  const props = reactive({ open: true, pluginName: 'Test', pluginType: 'sm' });
  const calls = [];
  let finishExecution;
  const pending = new Promise(resolve => { finishExecution = resolve; });
  const component = setupComponent('PluginConfigModal', ['fetchConfigs', 'saveConfigs'], props, {
    async getPluginConfigs() {
      return [
        { file_name: 'one.cfg', cvars: [{ name: 'one', value: '1', description: '' }] },
        { file_name: 'two.cfg', cvars: [{ name: 'two', value: '2', description: '' }] },
      ];
    },
    async execPluginConfig(...args) { calls.push(args); await pending; },
  });
  await component.fetchConfigs();
  const executing = component.saveConfigs(true);
  props.pluginName = 'Other';
  finishExecution();
  await executing;
  assert.deepEqual(calls, [['Test', 'one.cfg']]);
  assert.deepEqual(component.messages, []);
});
