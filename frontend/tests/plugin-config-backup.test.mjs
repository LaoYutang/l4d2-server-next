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

function setupComponent(file, exposed, props, api, admin = true) {
  const source = readFileSync(new URL(`../src/components/${file}.vue`, import.meta.url), 'utf8');
  const script = source.match(/<script setup lang="ts">([\s\S]*?)<\/script>/)?.[1];
  assert.ok(script, 'component script setup was found');
  const program = ts.transpileModule(`${script}\nglobalThis.component = { ${exposed.join(', ')} };`, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText;
  const events = [];
  const confirmations = [];
  const messages = [];
  const beforeUnmount = [];
  const auth = reactive({
    role: admin ? 'admin' : 'guest', isAuthenticated: true,
    get isAdmin() { return this.role === 'admin'; },
    get isMapUploader() { return this.role === 'map_uploader'; },
  });
  const context = {
    exports: {},
    defineProps: () => props,
    defineEmits: () => (...args) => events.push(args),
    defineExpose: () => {},
    require(id) {
      if (id === '../services/api') return { api, ApiRequestError };
      if (id === '../stores/auth') return { useAuthStore: () => auth };
      if (id === '../stores/theme') return { useThemeStore: () => ({ isDark: false }) };
      if (id === 'ant-design-vue') return { Modal: { confirm: options => confirmations.push(options) }, message: {
        success: text => messages.push({ kind: 'success', text }),
        warning: text => messages.push({ kind: 'warning', text }),
        error: text => messages.push({ kind: 'error', text }),
      } };
      assert.equal(id, 'vue');
      return { ...require(id), onBeforeUnmount: handler => beforeUnmount.push(handler) };
    },
  };
  vm.runInNewContext(program, context, { filename: `${file}.vue` });
  return { ...context.component, auth, events, messages, confirmations, unmount: () => beforeUnmount.forEach(handler => handler()) };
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

const cfg = file_name => ({
  path: 'cfg/sourcemod/' + file_name, file_name, revision: 'initial', executable: true,
  cvars: [
    { name: 'shown', value: '1', description: 'Difficulty' },
    { name: 'hidden', value: '2', description: '' },
  ],
});
const raw = path => ({ path, editable: true });
const documentFor = path => ({ ...raw(path), content: 'original', revision: 'r1' });
const sharedFile = path => ({ path, editable: false, shared_by: ['Another'], error: '共享配置不可修改' });
const sharedDocument = path => ({ ...sharedFile(path), content: 'shared\r\n', revision: '' });

async function openConfig(api, props = {}, admin = true) {
  const state = reactive({ open: true, pluginName: 'Test', pluginType: 'mix', configAccess: 'manage', ...props });
  const component = setupComponent('PluginConfigModal', [
    'files', 'active', 'selectedPath', 'filtered', 'searchKeyword', 'rows', 'saveConfigs', 'drafts', 'hasDraft',
    'footerBusy', 'canBackUp', 'error', 'close', 'reload', 'applyTempConfig', 'canExecute', 'dirty', 'textDraft',
    'maximized', 'sizeAction',
  ], state, {
    async getPluginConfigs() { return []; },
    async listPluginTextConfigs() { return []; },
    ...api,
  }, admin);
  await settle();
  return { ...component, state };
}

test('the file list offers backups and the editor groups only current-file actions below its contents', () => {
  const source = readFileSync(new URL('../src/components/PluginConfigModal.vue', import.meta.url), 'utf8');
  const nav = source.match(/<nav\b[\s\S]*?<\/nav>/)?.[0];
  const editor = source.match(/<section\b[\s\S]*?<\/section>/)?.[0];
  assert.match(source, /<a-modal[\s\S]*?:footer="null"[\s\S]*?@cancel="close"/);
  assert.doesNotMatch(source, /<template #footer>|@click="close"|>保存当前文件<|保存其余键值|批量执行|PluginConfigBackupList/);
  assert.match(nav, /v-model:value="searchKeyword"/);
  assert.match(nav, /v-for="file in filtered"/);
  assert.match(nav, /v-if="canBackUp"[\s\S]*?备份键值配置/);
  assert.match(editor, /@click="applyTempConfig\(cvar\)"\s*>\s*临时设置/);
  const actions = editor.slice(editor.indexOf('aria-label="当前文件操作"'));
  assert.ok(editor.indexOf('aria-label="当前文件操作"') > editor.indexOf('临时设置'));
  assert.match(actions, /@click="reload"[\s\S]*?重新读取[\s\S]*?@click="saveConfigs\(\)"\s*>\s*保存\s*</);
  assert.match(actions, /v-if="canExecute"[\s\S]*?@click="saveConfigs\(true\)"\s*>\s*保存并执行/);
  assert.doesNotMatch(actions, /关闭|备份键值配置|临时设置/);
});

test('expanding and restoring keeps the current editor and drafts, reopening resets the size', async () => {
  let reads = 0;
  const c = await openConfig({
    async getPluginConfigs() { return [cfg('practice.cfg')]; },
    async listPluginTextConfigs() { return [raw('data/practice.cfg')]; },
    async readPluginTextConfig() { reads++; return documentFor('data/practice.cfg'); },
  });
  assert.equal(c.sizeAction.value, '全屏显示');
  c.active.value.cvars[0].value = 'draft';
  c.selectedPath.value = 'data/practice.cfg';
  await settle();
  c.textDraft.value = 'raw draft';
  const current = c.active.value;
  for (const expanded of [true, false, true]) {
    c.maximized.value = expanded;
    await settle();
    assert.equal(c.sizeAction.value, expanded ? '还原窗口' : '全屏显示');
    assert.equal(c.active.value, current);
    assert.equal(c.textDraft.value, 'raw draft');
    assert.equal(c.drafts.value.length, 2);
    assert.equal(reads, 1);
  }
  c.state.open = false;
  await settle();
  c.state.open = true;
  await settle();
  assert.equal(c.maximized.value, false);
});

test('only SM and MIX with a top-level key/value file offer compatible backups', async () => {
  for (const pluginType of ['sm', 'mix', 'other', 'nut']) {
    const c = await openConfig({ async getPluginConfigs() { return [cfg('main.cfg')]; } }, { pluginType });
    assert.equal(c.canBackUp.value, ['sm', 'mix'].includes(pluginType));
  }
  const preset = await openConfig({ async getPluginConfigs() { return [cfg('presets/main.cfg')]; } });
  assert.equal(preset.canBackUp.value, false);
  assert.equal(preset.canExecute.value, true);
});

test('admin entry point keeps both editor types available to the same plugin', () => {
  const modal = readFileSync(new URL('../src/components/PluginConfigModal.vue', import.meta.url), 'utf8');
  const list = readFileSync(new URL('../src/views/Plugins.vue', import.meta.url), 'utf8');
  assert.match(modal, /原文 · 仅保存/);
  assert.match(list, /<PluginConfigModal\s+v-if="configPlugin"[\s\S]*?:config-access="configPlugin.config_access"/);
  assert.doesNotMatch(list, /config_mode ===/);
});

test('the enabled list keeps a disabled configuration button when a temporary grant has no eligible file', () => {
  const list = readFileSync(new URL('../src/views/Plugins.vue', import.meta.url), 'utf8');
  assert.match(list, /v-if="showConfigButton"\s+:title="canConfigure\(record as Plugin\) \? '' : '暂无可配置项'"/);
  assert.match(list, /:disabled="!canConfigure\(record as Plugin\)"\s+@click="openConfig\(record as Plugin\)"/);
  assert.match(list, /const openConfig = \(plugin: Plugin\) => \{\s+if \(!canConfigure\(plugin\)\) return;/);
});

test('guest without temporary access cannot load, save, or reload any plugin config', async () => {
  const calls = [];
  const c = await openConfig({
    async getPluginConfigs() { calls.push('kv'); return [cfg('test.cfg')]; },
    async listPluginTextConfigs() { calls.push('text'); return []; },
    async updatePluginConfig() { calls.push('save'); },
    async updatePluginTextConfig() { calls.push('save text'); },
    async sendRconCommand() { calls.push('temp'); },
    async execPluginConfig() { calls.push('exec'); },
  }, {}, false);
  c.reload();
  await c.saveConfigs();
  await c.saveConfigs(true);
  await c.applyTempConfig('shown');
  assert.deepEqual(calls, []);
  assert.equal(c.files.value.length, 0);
});

test('temporary access reads only top-level CFG, permits a single setting and reload, and has no persistent actions', async () => {
  const calls = [];
  const c = await openConfig({
    async getPluginConfigs(...args) {
      calls.push(args);
      return [cfg('main.cfg'), cfg('presets/main.cfg'), cfg('dir\\alt.cfg'),
        { ...cfg('data.cfg'), path: 'addons/sourcemod/data/data.cfg' }];
    },
    async listPluginTextConfigs() { calls.push('list text'); return [raw('a.ini')]; },
    async readPluginTextConfig() { calls.push('read text'); },
    async updatePluginConfig() { calls.push('save'); },
    async updatePluginTextConfig() { calls.push('save text'); },
    async sendRconCommand(cmd, context) { calls.push([cmd, { ...context }]); },
    async execPluginConfig() { calls.push('exec'); },
  }, { configAccess: 'temporary' }, false);
  assert.deepEqual(Array.from(c.files.value, file => file.path), ['cfg/sourcemod/main.cfg']);
  assert.equal(c.canExecute.value, false);
  assert.equal(c.canBackUp.value, false);
  const row = c.active.value.cvars[0];
  row.value = 'changed';
  assert.equal(c.hasDraft(c.active.value.path, row), false);
  assert.equal(c.drafts.value.length, 0);
  await c.saveConfigs();
  await c.saveConfigs(true);
  await c.applyTempConfig(row);
  c.reload();
  await settle();
  assert.equal(c.active.value.cvars[0].value, '1');
  c.close();
  assert.deepEqual(c.confirmations, []);
  assert.deepEqual(c.events, [['update:open', false]]);
  assert.deepEqual(calls, [['Test'], ['sm_cvar shown "changed"', {
    plugin_name: 'Test', path: 'cfg/sourcemod/main.cfg', expected_revision: 'initial',
  }], ['Test', 'cfg/sourcemod/main.cfg']]);
});

test('roles and plugin capabilities must agree; NUT, unknown access and map uploaders cannot use temporary access', async () => {
  const calls = [];
  const api = {
    async getPluginConfigs() { calls.push('kv'); return [cfg('main.cfg')]; },
    async listPluginTextConfigs() { calls.push('text'); return []; },
  };
  for (const configAccess of ['none', 'other', undefined]) {
    await openConfig(api, { configAccess }, false);
    await openConfig(api, { configAccess }, true);
  }
  await openConfig(api, { configAccess: 'temporary', pluginType: 'nut' }, false);
  const c = await openConfig(api, { configAccess: 'none' }, false);
  c.auth.role = 'map_uploader';
  c.state.configAccess = 'temporary';
  await settle();
  c.reload();
  assert.deepEqual(calls, []);
});

test('losing capabilities clears existing files, blocks stale callbacks and drops late guest responses', async () => {
  const calls = [];
  let finish;
  const c = await openConfig({
    async getPluginConfigs() {
      if (!calls.length) { calls.push('admin'); return [cfg('main.cfg')]; }
      calls.push('guest');
      return new Promise(resolve => { finish = resolve; });
    },
    async listPluginTextConfigs() { calls.push('list'); return []; },
    async sendRconCommand() { calls.push('temp'); },
    async updatePluginConfig() { calls.push('write'); },
    async execPluginConfig() { calls.push('exec'); },
  });
  const old = c.active.value.cvars[0];
  old.value = 'edited';
  c.reload();
  c.auth.role = 'guest';
  c.state.configAccess = 'temporary';
  await settle();
  await c.confirmations.pop().onOk();
  await c.saveConfigs(true);
  await c.applyTempConfig(old);
  c.state.configAccess = 'none';
  await settle();
  finish([cfg('main.cfg')]);
  await settle();
  assert.equal(c.files.value.length, 0);
  assert.equal(c.canBackUp.value, false);
  assert.equal(c.canExecute.value, false);
  assert.deepEqual(calls, ['admin', 'list', 'guest']);
});

test('changing role while saving stops the follow-up execution', async () => {
  let finish;
  const calls = [];
  const c = await openConfig({
    async getPluginConfigs() { return [cfg('main.cfg')]; },
    async updatePluginConfig() {
      calls.push('write');
      return new Promise(resolve => { finish = resolve; });
    },
    async execPluginConfig() { calls.push('exec'); },
  });
  c.active.value.cvars[0].value = 'saved';
  const saving = c.saveConfigs(true);
  c.auth.role = 'guest';
  await settle();
  finish({ revision: 'new', executable: true });
  await saving;
  assert.equal(c.files.value.length, 0);
  assert.deepEqual(calls, ['write']);
  assert.deepEqual(c.messages, []);
});

test('MIX paths use stable mode and full path order with separate drafts, search, and restricted files', async () => {
  const reads = [];
  const c = await openConfig({
    async getPluginConfigs() { return [cfg('test.cfg'), cfg('preset/test.cfg')]; },
    async listPluginTextConfigs() {
      return [
        raw('ems/z.TXT'), raw('ems/a.Yml'), raw('ems/a.JSON'), raw('ems/d.ini'),
        sharedFile('ems/shared.txt'), raw('addons/test.CFG'),
      ];
    },
    async readPluginTextConfig(_name, path) {
      reads.push(path);
      return path === 'ems/shared.txt' ? sharedDocument(path) : documentFor(path);
    },
  });
  assert.deepEqual(Array.from(c.files.value, f => f.path), [
    'cfg/sourcemod/preset/test.cfg', 'cfg/sourcemod/test.cfg', 'addons/test.CFG',
    'ems/a.JSON', 'ems/a.Yml', 'ems/d.ini', 'ems/shared.txt', 'ems/z.TXT',
  ]);
  assert.equal(c.canBackUp.value, true);
  c.searchKeyword.value = 'DiFFiculty';
  assert.equal(c.filtered.value.length, 2);
  assert.deepEqual(Array.from(c.rows.value, item => item.name), ['shown']);
  c.searchKeyword.value = 'SHARED';
  await settle();
  assert.equal(c.active.value.editable, false);
  assert.equal(c.active.value.document.content, 'shared\n');
  assert.equal(c.canBackUp.value, true);
  assert.deepEqual(reads, ['ems/shared.txt']);
  c.searchKeyword.value = 'ADDONS';
  await settle();
  assert.deepEqual(reads, ['ems/shared.txt', 'addons/test.CFG']);
  c.active.value.draft = 'raw';
  c.searchKeyword.value = '';
  await settle();
  assert.equal(c.active.value.mode, 'kv');
  c.active.value.cvars[0].value = 'preset';
  c.selectedPath.value = 'cfg/sourcemod/test.cfg';
  assert.equal(c.active.value.cvars[0].value, '1');
  c.selectedPath.value = 'addons/test.CFG';
  await settle();
  assert.equal(c.active.value.draft, 'raw');
  assert.equal(c.drafts.value.length, 2);
  assert.deepEqual(reads, ['ems/shared.txt', 'addons/test.CFG']);
});

test('a shared top-level CFG is only readable as text and unrelated restrictions never fetch a document', async () => {
  const calls = [];
  const path = 'cfg/sourcemod/shared.cfg';
  const c = await openConfig({
    async listPluginTextConfigs() {
      return [sharedFile(path), { path: 'ems/too-big.ini', editable: false, shared_by: [], error: '超出大小限制' }];
    },
    async readPluginTextConfig(_name, file) { calls.push(file); return sharedDocument(file); },
    async updatePluginTextConfig() { calls.push('save'); },
    async updatePluginConfig() { calls.push('save CFG'); },
    async sendRconCommand() { calls.push('temp'); },
    async execPluginConfig() { calls.push('exec'); },
  });
  assert.equal(c.canBackUp.value, false);
  assert.equal(c.canExecute.value, false);
  assert.equal(c.active.value.mode, 'text');
  assert.equal(c.active.value.document.revision, '');
  assert.equal(c.textDraft.value, 'shared\n');
  c.textDraft.value = 'ignored';
  assert.equal(c.textDraft.value, 'shared\n');
  assert.equal(c.drafts.value.length, 0);
  c.active.value.draft = 'forged';
  await c.saveConfigs();
  await c.saveConfigs(true);
  await c.applyTempConfig({ name: 'shown', value: '1' });
  c.selectedPath.value = 'ems/too-big.ini';
  await settle();
  assert.equal(c.active.value.document, undefined);
  assert.deepEqual(calls, [path]);
});

test('a late shared read cannot replace another draft, and reloading shared text refreshes only that file', async () => {
  const shared = 'cfg/sourcemod/shared.cfg';
  const own = 'ems/own.txt';
  let finish, reads = 0;
  const c = await openConfig({
    async listPluginTextConfigs(_name, path) {
      return path ? [sharedFile(path)] : [sharedFile(shared), raw(own)];
    },
    async readPluginTextConfig(_name, path) {
      if (path === own) return documentFor(path);
      if (++reads === 1) return new Promise(resolve => { finish = resolve; });
      return { ...sharedDocument(path), content: 'read ' + reads };
    },
  }, { pluginType: 'nut' });
  c.selectedPath.value = own;
  await settle();
  c.textDraft.value = 'unsaved';
  finish(sharedDocument(shared));
  await settle();
  assert.equal(c.files.value[0].document, undefined);
  assert.equal(c.textDraft.value, 'unsaved');
  c.selectedPath.value = shared;
  await settle();
  assert.equal(c.textDraft.value, 'read 2');
  c.reload();
  await settle();
  assert.equal(c.textDraft.value, 'read 3');
  assert.equal(c.drafts.value.length, 1);
  c.selectedPath.value = own;
  assert.equal(c.textDraft.value, 'unsaved');
});

test('the read response can restrict access but cannot change paths or silently grant editing', async () => {
  const path = 'ems/demo.txt';
  for (const response of [documentFor(path), sharedDocument('ems/other.txt'), { ...sharedDocument(path), shared_by: [] }]) {
    const c = await openConfig({
      async listPluginTextConfigs() { return [sharedFile(path)]; },
      async readPluginTextConfig() { return response; },
    });
    assert.equal(c.active.value.document, undefined);
    assert.match(c.error.value, /重新读取/);
  }
  const c = await openConfig({
    async listPluginTextConfigs() { return [raw(path)]; },
    async readPluginTextConfig() { return sharedDocument(path); },
  });
  assert.equal(c.active.value.editable, false);
  assert.equal(c.active.value.shared_by[0], 'Another');
  assert.equal(c.textDraft.value, 'shared\n');
});

test('a file becoming shared between list and reload preserves an existing draft and blocks saving', async () => {
  const path = 'ems/demo.txt';
  let reads = 0, saves = 0;
  const c = await openConfig({
    async listPluginTextConfigs() { return [raw(path)]; },
    async readPluginTextConfig() { return ++reads === 1 ? documentFor(path) : sharedDocument(path); },
    async updatePluginTextConfig() { saves++; },
  });
  c.textDraft.value = 'keep';
  c.reload();
  await c.confirmations.pop().onOk();
  assert.equal(c.active.value.conflict, true);
  assert.equal(c.textDraft.value, 'keep');
  assert.match(c.error.value, /共享/);
  await c.saveConfigs();
  assert.equal(saves, 0);
});

test('save snapshots only the selected file, including hidden keys, and keeps newer edits and other drafts', async () => {
  const requests = [];
  let finish;
  const first = new Promise(resolve => { finish = resolve; });
  const c = await openConfig({
    async getPluginConfigs() { return [cfg('base.cfg'), cfg('preset/base.cfg')]; },
    async updatePluginConfig(name, path, values, revision) {
      requests.push([name, path, { ...values }, revision]);
      if (requests.length === 1) await first;
      return { revision: 'changed', executable: true };
    },
  });
  const [base, preset] = c.files.value;
  base.cvars[0].value = '13';
  c.selectedPath.value = preset.path;
  const [shown, hidden] = preset.cvars;
  shown.value = '11';
  hidden.value = '';
  c.searchKeyword.value = 'shown';
  const saving = c.saveConfigs();
  assert.equal(c.footerBusy.value, true);
  shown.value = '12';
  await c.saveConfigs();
  finish();
  await saving;
  assert.equal(c.footerBusy.value, false);
  assert.deepEqual(requests, [['Test', preset.path, { shown: '11', hidden: '' }, 'initial']]);
  assert.equal(c.hasDraft(preset.path, shown), true);
  assert.equal(c.hasDraft(preset.path, hidden), false);
  assert.equal(shown.value, '12');
  await c.saveConfigs();
  await c.saveConfigs();
  assert.deepEqual(requests.slice(1), [['Test', preset.path, { shown: '12' }, 'changed']]);
  assert.equal(c.dirty(preset), false);
  assert.equal(c.dirty(base), true);
  assert.equal(base.cvars[0].value, '13');
  assert.equal(base.revision, 'initial');
  c.close();
  assert.equal(c.confirmations.length, 1);
  assert.deepEqual(c.events, []);
  await c.confirmations[0].onOk();
  assert.deepEqual(c.events, [['update:open', false]]);
});

test('reloading B replaces only B, retaining A’s draft, saved baseline and revision', async () => {
  const reads = [];
  const c = await openConfig({
    async getPluginConfigs(name, path) {
      reads.push(['kv', name, path]);
      if (!path) return [cfg('a.cfg'), cfg('b.cfg')];
      const b = cfg('b.cfg');
      b.cvars[0].value = 'server';
      return [{ ...b, revision: 'external' }];
    },
    async listPluginTextConfigs(name, path) { reads.push(['text', name, path]); return []; },
  });
  const [a, b] = c.files.value;
  a.cvars[0].value = 'draft A';
  b.cvars[0].value = 'draft B';
  c.selectedPath.value = b.path;
  c.reload();
  assert.equal(c.confirmations.length, 1);
  assert.deepEqual(reads, [['kv', 'Test', undefined], ['text', 'Test', undefined]]);
  await c.confirmations[0].onOk();
  assert.deepEqual(reads.slice(2), [['kv', 'Test', b.path], ['text', 'Test', b.path]]);
  assert.equal(c.active.value.path, b.path);
  assert.equal(c.active.value.cvars[0].value, 'server');
  assert.equal(c.active.value.revision, 'external');
  assert.equal(c.drafts.value.length, 1);
  c.selectedPath.value = a.path;
  assert.equal(c.active.value.cvars[0].value, 'draft A');
  assert.equal(c.active.value.revision, 'initial');
  c.active.value.cvars[0].value = '1';
  assert.equal(c.drafts.value.length, 0);
});

test('a 409 leaves only the current CFG conflicted; its removed draft survives saving and executing another file', async () => {
  const requests = [];
  const c = await openConfig({
    async getPluginConfigs(_name, path) { return path ? [] : [cfg('a.cfg'), cfg('b.cfg')]; },
    async updatePluginConfig(_name, path) {
      requests.push(path);
      if (path.endsWith('/a.cfg')) throw new ApiRequestError(409, 'conflict');
      return { revision: 'changed', executable: true };
    },
    async execPluginConfig(...args) { requests.push(args); },
    async sendRconCommand() { requests.push('temp'); },
  });
  const [a, b] = c.files.value;
  a.cvars[0].value = 'keep';
  b.cvars[0].value = 'save';
  await c.saveConfigs(true);
  assert.equal(a.conflict, true);
  assert.equal(b.conflict, false);
  await c.saveConfigs();
  await c.applyTempConfig(a.cvars[0]);
  c.reload();
  await c.confirmations[0].onOk();
  assert.match(c.error.value, /已移除/);
  assert.deepEqual(requests, [a.path]);
  c.searchKeyword.value = 'b.cfg';
  assert.equal(c.active.value.path, b.path);
  await c.saveConfigs(true);
  assert.deepEqual(requests, [a.path, b.path, ['Test', 'b.cfg', 'changed']]);
  assert.equal(c.dirty(b), false);
  assert.equal(c.drafts.value.length, 1);
  assert.equal(c.drafts.value[0].cvars[0].value, 'keep');
});

test('saving a converted raw CFG refreshes its mode without replacing drafts in other files', async () => {
  let converted = false;
  const c = await openConfig({
    async getPluginConfigs(_name, path) {
      if (!converted) return [cfg('main.cfg')];
      assert.equal(path, 'cfg/sourcemod/cmd.cfg');
      return [cfg('cmd.cfg')];
    },
    async listPluginTextConfigs(_name, path) {
      if (!converted) return [raw('cfg/sourcemod/cmd.cfg')];
      assert.equal(path, 'cfg/sourcemod/cmd.cfg');
      return [];
    },
    async readPluginTextConfig(_name, path) { return documentFor(path); },
    async updatePluginTextConfig(name, path, content, revision) {
      assert.deepEqual([name, path, content, revision], ['Test', 'cfg/sourcemod/cmd.cfg', 'shown 1', 'r1']);
      converted = true;
      return { ...documentFor(path), content, revision: 'r2' };
    },
  });
  c.active.value.cvars[0].value = 'new';
  c.selectedPath.value = 'cfg/sourcemod/cmd.cfg';
  await settle();
  c.active.value.draft = 'shown 1';
  await c.saveConfigs();
  assert.equal(c.active.value.mode, 'kv');
  assert.equal(c.files.value.length, 2);
  assert.equal(c.drafts.value[0].cvars[0].value, 'new');
});

test('all plugin types share the desktop file list, path filter and narrow-screen selector', async () => {
  const source = readFileSync(new URL('../src/components/PluginConfigModal.vue', import.meta.url), 'utf8');
  const template = source.slice(source.indexOf('<template>'));
  assert.doesNotMatch(template, /pluginType/);
  assert.match(template, /<nav\b[\s\S]*?hidden md:[a-z]+/);
  assert.match(template, /<a-select[\s\S]*?md:!hidden/);
  for (const pluginType of ['nut', 'sm', 'mix', 'other']) {
    const c = await openConfig({
      async listPluginTextConfigs() { return [raw('cfg/info.cfg'), raw('ems/demo/info.cfg')]; },
      async readPluginTextConfig(_name, path) { return documentFor(path); },
    }, { pluginType });
    c.selectedPath.value = 'ems/demo/info.cfg';
    await settle();
    c.active.value.draft = 'unsaved';
    c.searchKeyword.value = 'CFG/INFO';
    await settle();
    assert.equal(c.active.value.path, 'cfg/info.cfg');
    c.searchKeyword.value = '';
    await settle();
    assert.equal(c.active.value.path, 'ems/demo/info.cfg');
    assert.equal(c.active.value.draft, 'unsaved');
    assert.equal(c.active.value.mode, 'text');
    assert.equal(c.canBackUp.value, false);
  }
});

test('NUT loads only selected raw files and ignores stale reads; conflict, reload and close protect drafts', async () => {
  const requests = [];
  let finish;
  const c = await openConfig({
    async getPluginConfigs() { requests.push('kv'); return []; },
    async listPluginTextConfigs() { return [raw('cfg/sourcemod/a.cfg'), raw('ems/own/b.txt')]; },
    async readPluginTextConfig(_name, path) {
      requests.push(path);
      if (path.endsWith('.cfg')) return new Promise(resolve => { finish = resolve; });
      return documentFor(path);
    },
    async updatePluginTextConfig(...args) { requests.push(args); throw new ApiRequestError(409, 'conflict'); },
  }, { pluginType: 'nut' });
  c.selectedPath.value = 'ems/own/b.txt';
  await settle();
  finish(documentFor('cfg/sourcemod/a.cfg'));
  await settle();
  assert.equal(c.files.value[0].document, undefined);
  assert.equal(c.active.value.document.path, 'ems/own/b.txt');
  c.active.value.draft = 'edited';
  await c.saveConfigs();
  await c.saveConfigs();
  c.reload();
  c.close();
  assert.equal(c.confirmations.length, 2);
  assert.equal(c.active.value.conflict, true);
  assert.equal(c.active.value.draft, 'edited');
  assert.equal(c.canBackUp.value, false);
  assert.deepEqual(c.events, []);
  assert.deepEqual(requests, ['cfg/sourcemod/a.cfg', 'ems/own/b.txt', ['Test', 'ems/own/b.txt', 'edited', 'r1']]);
  await c.confirmations[0].onOk();
  await settle();
  assert.equal(c.active.value.conflict, false);
  assert.equal(c.active.value.draft, 'original');
});

test('failed raw reload keeps the current draft and returns the read error', async () => {
  const requests = [];
  const c = await openConfig({
    async listPluginTextConfigs(_name, path) { requests.push(path); return [raw('ems/demo/a.ini')]; },
    async readPluginTextConfig(_name, path) {
      if (requests.length > 1) throw new Error('读取失败');
      return documentFor(path);
    },
  }, { pluginType: 'nut' });
  c.active.value.draft = 'keep this draft';
  c.reload();
  await c.confirmations[0].onOk();
  assert.deepEqual(requests, [undefined, 'ems/demo/a.ini']);
  assert.equal(c.error.value, '读取失败');
  assert.equal(c.active.value.draft, 'keep this draft');
  assert.equal(c.dirty(c.active.value), true);
});

test('changing the active file during a save never redirects execution to the new selection', async () => {
  const calls = [];
  const c = await openConfig({
    async getPluginConfigs() { return [cfg('a.cfg'), cfg('b.cfg')]; },
    async updatePluginConfig(_name, path) { calls.push(path); return { revision: 'saved', executable: true }; },
    async execPluginConfig(...args) { calls.push(args); },
  });
  const [a, b] = c.files.value;
  a.cvars[0].value = '2';
  b.cvars[0].value = '3';
  const pending = c.saveConfigs(true);
  c.selectedPath.value = b.path;
  await pending;
  assert.deepEqual(calls, [a.path]);
  assert.equal(a.revision, 'saved');
  assert.equal(c.dirty(a), false);
  assert.equal(c.dirty(b), true);
  assert.equal(c.active.value.path, b.path);
});

for (const transition of ['switch plugins', 'close the modal', 'unmount the modal']) {
  test(`save suppresses execution and late feedback if users ${transition} during a write`, async () => {
    const calls = [];
    let finish;
    const pending = new Promise(resolve => { finish = resolve; });
    const c = await openConfig({
      async getPluginConfigs() { return [cfg('a.cfg'), cfg('b.cfg')]; },
      async updatePluginConfig(name, path) { calls.push([name, path]); await pending; return { revision: 'changed', executable: true }; },
      async execPluginConfig() { calls.push('exec'); },
    });
    for (const file of c.files.value) file.cvars[0].value = '2';
    const saving = c.saveConfigs(true);
    if (transition === 'switch plugins') c.state.pluginName = 'Other';
    if (transition === 'close the modal') c.state.open = false;
    if (transition === 'unmount the modal') c.unmount();
    finish();
    await saving;
    assert.deepEqual(calls, [['Test', 'cfg/sourcemod/a.cfg']]);
    assert.deepEqual(c.messages, []);
  });
}

test('textarea undo preserves the clean state of CRLF files before and after a save', async () => {
  const writes = [];
  const c = await openConfig({
    async listPluginTextConfigs() { return [raw('ems/own/a.txt')]; },
    async readPluginTextConfig(_name, path) { return { ...documentFor(path), content: 'a\r\nb\r\n' }; },
    async updatePluginTextConfig(_name, path, content) {
      writes.push(content);
      return { ...documentFor(path), content: content.replace(/\n/g, '\r\n') };
    },
  });
  const file = c.active.value;
  assert.equal(file.draft, 'a\nb\n');
  file.draft = 'test';
  file.draft = 'a\nb\n';
  await c.saveConfigs();
  assert.deepEqual(writes, []);
  file.draft = 'updated\n';
  await c.saveConfigs();
  assert.deepEqual(writes, ['updated\n']);
  assert.equal(file.draft, 'updated\n');
  assert.equal(c.drafts.value.length, 0);
});

test('moving from NUT to SM loads both sources once with the new plugin identity', async () => {
  const requests = [];
  const c = await openConfig({
    async listPluginTextConfigs(name) { requests.push(['text', name]); return []; },
    async getPluginConfigs(name) { requests.push(['kv', name]); return [cfg('main.cfg')]; },
  }, { pluginType: 'nut' });
  c.state.open = false;
  await settle();
  c.state.open = true;
  c.state.pluginName = 'Other';
  c.state.pluginType = 'sm';
  await settle();
  assert.deepEqual(requests, [['text', 'Test'], ['kv', 'Other'], ['text', 'Other']]);
  assert.equal(c.active.value.mode, 'kv');
});

test('plugin calls carry identity and revision while ordinary RCON calls still send the command only', async () => {
  const requests = [];
  const source = readFileSync(new URL('../src/services/api.ts', import.meta.url), 'utf8');
  const context = {
    exports: {}, FormData, File,
    require: () => ({ useAuthStore: () => ({ password: 'fixture' }) }),
    fetch: async (url, options) => {
      requests.push([url, options.headers.Authorization, typeof options.body === 'string' ? JSON.parse(options.body) : Object.fromEntries(options.body)]);
      return new Response('conflict', { status: 409 });
    },
  };
  vm.runInNewContext(ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText, context);
  const { api } = context.exports;
  await assert.rejects(api.getPluginConfigs('Mix'), /conflict/);
  await assert.rejects(api.listPluginTextConfigs('Mix'), { status: 409 });
  await assert.rejects(api.getPluginConfigs('Mix', 'cfg/sourcemod/sub/main.cfg'), /conflict/);
  await assert.rejects(api.listPluginTextConfigs('Mix', 'cfg/sourcemod/sub/main.cfg'), { status: 409 });
  await assert.rejects(api.updatePluginConfig('Mix', 'cfg/sourcemod/sub/main.cfg', { a: '' }, 'a1'), { status: 409 });
  await assert.rejects(api.updatePluginTextConfig('Mix', 'ems/own/main.cfg', 'value', 'a2'), { status: 409 });
  await assert.rejects(api.sendRconCommand('sm_cvar a ""', { plugin_name: 'Mix', path: 'cfg/sourcemod/sub/main.cfg', expected_revision: 'a3' }), { status: 409 });
  await assert.rejects(api.execPluginConfig('Mix', 'main.cfg', 'a4'), { status: 409 });
  await assert.rejects(api.execPluginConfig('Mix', 'sub/main.cfg', 'a5'), { status: 409 });
  await assert.rejects(api.sendRconCommand('status'), /conflict/);
  assert.deepEqual(requests, [
    ['/plugins/config', 'Bearer fixture', { name: 'Mix' }],
    ['/plugins/text-config/list', 'Bearer fixture', { name: 'Mix' }],
    ['/plugins/config', 'Bearer fixture', { name: 'Mix', path: 'cfg/sourcemod/sub/main.cfg' }],
    ['/plugins/text-config/list', 'Bearer fixture', { name: 'Mix', path: 'cfg/sourcemod/sub/main.cfg' }],
    ['/plugins/config/update', 'Bearer fixture', { name: 'Mix', path: 'cfg/sourcemod/sub/main.cfg', updates: { a: '' }, expected_revision: 'a1' }],
    ['/plugins/text-config/update', 'Bearer fixture', { name: 'Mix', path: 'ems/own/main.cfg', content: 'value', expected_revision: 'a2' }],
    ['/rcon', 'Bearer fixture', { cmd: 'sm_cvar a ""', plugin_name: 'Mix', path: 'cfg/sourcemod/sub/main.cfg', expected_revision: 'a3' }],
    ['/plugins/config/exec', 'Bearer fixture', { plugin_name: 'Mix', config_name: 'main.cfg', expected_revision: 'a4' }],
    ['/plugins/config/exec', 'Bearer fixture', { plugin_name: 'Mix', config_name: 'sub/main.cfg', expected_revision: 'a5' }],
    ['/rcon', 'Bearer fixture', { cmd: 'status' }],
  ]);
});

test('temporary settings send one preset draft without prechecking CVar existence or touching disk', async () => {
  const calls = [];
  const c = await openConfig({
    async getPluginConfigs() { return [cfg('preset/test.cfg')]; },
    async sendRconCommand(command, config) { calls.push([command, { ...config }]); return 'Unknown ConVar'; },
  });
  c.rows.value[0].value = '';
  await c.applyTempConfig('not_a_file_key');
  await c.applyTempConfig(c.rows.value[0]);
  assert.deepEqual(calls, [['sm_cvar shown ""', {
    plugin_name: 'Test', path: 'cfg/sourcemod/preset/test.cfg', expected_revision: 'initial',
  }]]);
  assert.equal(c.drafts.value.length, 1);
  assert.deepEqual(c.messages, [{ kind: 'success', text: '已临时应用 shown' }]);
});

test('raw files and NUT only save the selected text, without temporary settings or execution', async () => {
  for (const pluginType of ['nut', 'mix']) {
    const calls = [];
    const c = await openConfig({
      async getPluginConfigs() { return [cfg('main.cfg')]; },
      async listPluginTextConfigs() { return [raw('cfg/sourcemod/commands.cfg'), raw('ems/demo/settings.ini')]; },
      async readPluginTextConfig(_name, path) { return documentFor(path); },
      async updatePluginTextConfig(name, path, content, revision) {
        calls.push([name, path, content, revision]);
        return { ...documentFor(path), content, revision: 'r2' };
      },
      async sendRconCommand() { calls.push('temp'); },
      async execPluginConfig() { calls.push('exec'); },
    }, { pluginType });
    c.selectedPath.value = 'cfg/sourcemod/commands.cfg';
    await settle();
    c.active.value.draft = 'keep CFG';
    c.selectedPath.value = 'ems/demo/settings.ini';
    await settle();
    assert.equal(c.canExecute.value, false);
    c.active.value.draft = 'new';
    await c.applyTempConfig('shown');
    await c.saveConfigs(true);
    assert.deepEqual(calls, []);
    await c.saveConfigs();
    assert.deepEqual(calls, [['Test', 'ems/demo/settings.ini', 'new', 'r1']]);
    assert.deepEqual(Array.from(c.drafts.value, file => file.draft), ['keep CFG']);
  }
});

test('save-and-execute targets only the selected preset, using the returned revision and the relative filename', async () => {
  const calls = [];
  let finish;
  const first = new Promise(resolve => { finish = resolve; });
  const c = await openConfig({
    async getPluginConfigs() { return [cfg('a.cfg'), cfg('presets/a.cfg'), cfg('z.cfg')]; },
    async updatePluginConfig(name, path, values, revision) {
      calls.push(['save', name, path, { ...values }, revision]);
      return { revision: 'updated', executable: true };
    },
    async execPluginConfig(...args) { calls.push(['exec', ...args]); await first; return { output: '' }; },
  });
  const [base, preset, clean] = c.files.value;
  base.cvars[0].value = 'top';
  preset.cvars[0].value = 'preset';
  c.selectedPath.value = preset.path;
  assert.equal(c.canExecute.value, true);
  const saving = c.saveConfigs(true);
  await settle();
  assert.equal(c.footerBusy.value, true);
  await c.saveConfigs(true);
  assert.deepEqual(calls, [
    ['save', 'Test', preset.path, { shown: 'preset' }, 'initial'],
    ['exec', 'Test', 'presets/a.cfg', 'updated'],
  ]);
  finish();
  await saving;
  assert.equal(c.dirty(base), true);
  assert.equal(c.dirty(preset), false);
  assert.equal(calls.length, 2);
  await c.saveConfigs(true);
  c.searchKeyword.value = 'z.cfg';
  assert.equal(c.active.value.path, clean.path);
  await c.saveConfigs(true);
  assert.deepEqual(calls.slice(2), [
    ['exec', 'Test', 'presets/a.cfg', 'updated'],
    ['exec', 'Test', 'z.cfg', 'initial'],
  ]);
  assert.equal(c.dirty(base), true);
});

test('a file without execution permission cannot run even if another file is eligible', async () => {
  const calls = [];
  const c = await openConfig({
    async getPluginConfigs() { return [{ ...cfg('a.cfg'), executable: false }, cfg('b.cfg')]; },
    async updatePluginConfig(_name, path) { calls.push(path); return { revision: 'r2', executable: false }; },
    async execPluginConfig() { calls.push('exec'); },
  });
  const [a, b] = c.files.value;
  assert.equal(c.canExecute.value, false);
  a.cvars[0].value = '2';
  await c.saveConfigs(true);
  assert.deepEqual(calls, []);
  await c.saveConfigs();
  c.selectedPath.value = b.path;
  b.cvars[0].value = '3';
  await c.saveConfigs(true);
  assert.deepEqual(calls, [a.path, b.path]);
  assert.equal(c.canExecute.value, false);
});

test('save errors stop dispatch while new edits during a successful save are kept as drafts', async () => {
  const executions = [];
  let rejectWrite = true;
  const c = await openConfig({
    async getPluginConfigs() { return [cfg('a.cfg')]; },
    async updatePluginConfig() {
      if (rejectWrite) throw new Error('只读');
      return { revision: 'updated', executable: true };
    },
    async execPluginConfig(...args) { executions.push(args); return { output: '' }; },
  });
  c.rows.value[0].value = '2';
  await c.saveConfigs(true);
  assert.match(c.messages[0].text, /只读/);
  assert.equal(c.messages[0].kind, 'error');
  assert.deepEqual(executions, []);
  assert.equal(c.dirty(c.active.value), true);
  rejectWrite = false;
  const saving = c.saveConfigs(true);
  c.rows.value[0].value = '3';
  await saving;
  assert.deepEqual(executions, [['Test', 'a.cfg', 'updated']]);
  assert.equal(c.drafts.value.length, 1);
});

test('execution conflict after saving keeps the persisted revision and leaves other drafts alone', async () => {
  const calls = [];
  const c = await openConfig({
    async getPluginConfigs() { return [cfg('a.cfg'), cfg('b.cfg')]; },
    async updatePluginConfig(_name, path) { calls.push(path); return { revision: 'r2', executable: true }; },
    async execPluginConfig(...args) { calls.push(args); throw new ApiRequestError(409, '冲突'); },
  });
  const [a, b] = c.files.value;
  a.cvars[0].value = 'keep';
  b.cvars[0].value = 'save';
  c.selectedPath.value = b.path;
  await c.saveConfigs(true);
  assert.deepEqual(calls, [b.path, ['Test', 'b.cfg', 'r2']]);
  assert.equal(b.revision, 'r2');
  assert.equal(b.conflict, true);
  assert.equal(c.dirty(b), false);
  assert.equal(c.dirty(a), true);
  assert.equal(a.conflict, false);
  assert.equal(c.messages.at(-1).kind, 'error');
  assert.match(c.messages.at(-1).text, /已保存.*执行失败/);
});

test('switching plugins suppresses late execution feedback', async () => {
  const calls = [];
  let finish;
  const first = new Promise(resolve => { finish = resolve; });
  const c = await openConfig({
    async getPluginConfigs() { return [cfg('a.cfg'), cfg('b.cfg')]; },
    async execPluginConfig(...args) { calls.push(args); await first; return { output: '' }; },
  });
  const running = c.saveConfigs(true);
  c.state.pluginName = 'Other';
  finish();
  await running;
  assert.deepEqual(calls, [['Test', 'a.cfg', 'initial']]);
  assert.deepEqual(c.messages, []);
});

test('temporary setting preserves quoted spaces and the original error message', async () => {
  const calls = [];
  const c = await openConfig({
    async getPluginConfigs() { return [cfg('sample.cfg')]; },
    async sendRconCommand(cmd) { calls.push(cmd); throw new Error('连接失败'); },
  });
  c.rows.value[0].value = 'one two';
  await c.applyTempConfig(c.rows.value[0]);
  assert.deepEqual(calls, ['sm_cvar shown "one two"']);
  assert.deepEqual(c.messages, [{ kind: 'error', text: '应用失败: 连接失败' }]);
});

test('temporary settings apply only to the active row; a stale revision blocks only that file', async () => {
  const calls = [];
  const c = await openConfig({
    async getPluginConfigs() { return [cfg('a.cfg'), cfg('b.cfg')]; },
    async sendRconCommand(cmd, config) {
      calls.push([cmd, config.path]);
      if (config.path.endsWith('/b.cfg')) throw new ApiRequestError(409, '配置已变化');
    },
  });
  const [a, b] = c.files.value;
  c.selectedPath.value = b.path;
  await c.applyTempConfig(a.cvars[0]);
  b.cvars[0].value = '6';
  await c.applyTempConfig(b.cvars[0]);
  await c.applyTempConfig(b.cvars[0]);
  assert.equal(b.conflict, true);
  assert.equal(c.dirty(b), true);
  c.selectedPath.value = a.path;
  await c.applyTempConfig(a.cvars[0]);
  assert.deepEqual(calls, [['sm_cvar shown "6"', b.path], ['sm_cvar shown "1"', a.path]]);
});
