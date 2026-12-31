import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';
import ts from 'typescript';
import * as vue from 'vue';

const read = (path) => readFileSync(new URL('../src/' + path, import.meta.url), 'utf8');
const compile = (source) => ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
}).outputText;
const service = compile(read('services/api.ts'));
const component = read('views/Plugins.vue');
const script = compile(component.match(/<script setup lang="ts">([\s\S]*?)<\/script>/)[1] +
  '\nglobalThis.store = { getCurrentStoreProxy, incompatibleProxy, downloadFromStore, selectedProxy, proxyOptions, customRepo, openStore, storePlugins, fetchStorePlugins, downloadProgress, getStoreDownloadBytes, handleUpload, pluginArchiveExtensions };');
const officialProxy = 'https://gh-proxy.laoyutang.cn/';
const proxyKey = 'l4d2_manager_plugin_proxy';
const tokenKey = 'l4d2_manager_github_token';
const hongKongProxy = 'https://hk.gh-proxy.org/';

// Execute the SFC setup and ApiService without a browser or a network request.
function setup(t, saved, repo, message = { error: assert.fail }) {
  const storage = new Map([[tokenKey, 'obsolete-secret']]);
  if (saved !== undefined) storage.set(proxyKey, saved);
  if (repo) storage.set('l4d2_manager_plugin_repo', repo);
  const touched = [];
  let mounted;
  const globals = {
    exports: {},
    window: { innerWidth: 1024, addEventListener() {}, setInterval: () => 1 },
    clearInterval() {}, URL,
    localStorage: {
      getItem(key) { touched.push(key); return storage.get(key) ?? null; },
      setItem(key, value) { touched.push(key); storage.set(key, value); },
      removeItem(key) { touched.push(key); storage.delete(key); },
    },
    require(id) {
      if (id === 'vue') return { ...vue, onMounted(fn) { mounted = fn; }, onUnmounted() {}, onErrorCaptured() {} };
      if (id === '../stores/auth') return { useAuthStore: () => ({ isAdmin: true }) };
      if (id === '../services/api') return globals.exports;
      if (id === 'ant-design-vue') return { message, Upload: { LIST_IGNORE: 'ignore' } };
      return {};
    },
  };
  vm.runInNewContext(service, { ...globals });
  const api = globals.exports.api;
  api.getPlugins = async () => [];
  api.getStorePluginDownloadStatus = async () => [];
  const scope = vue.effectScope();
  t.after(() => scope.stop());
  scope.run(() => vm.runInNewContext(script, globals));
  mounted();
  return { ...globals.store, api, storage, touched };
}

test('manual upload submits each selection once, refreshes after partial failure and allows retries', async (t) => {
  const errors = [], requests = [];
  const { api, handleUpload, pluginArchiveExtensions, openStore, storePlugins } = setup(t, undefined, undefined, {
    loading: () => () => {}, success() {}, error: msg => errors.push(msg),
  });
  assert.equal(pluginArchiveExtensions.join(','), '.zip,.7z,.rar');
  let refreshes = 0;
  api.getPlugins = async () => { refreshes++; return []; };
  api.post = async (url, { file }) => {
    requests.push([url, file.map(f => f.name)]);
    return requests.length === 1 ? new Response('A.ZIP 重名', { status: 400 }) : Response.json({});
  };
  async function select(files) {
    for (const file of files) assert.equal(handleUpload(file, files), 'ignore');
    await new Promise(setImmediate);
  }
  const max = 512 * 1024 * 1024;
  await select([{ name: 'A.ZIP', size: max }, { name: 'B.rar', size: 1 }]);
  assert.equal(requests.length, 0);
  assert.match(errors.shift(), /512 MiB/);
  api.getStorePlugins = async () => [{ name: 'B', installed: refreshes > 0 }];
  openStore();
  await new Promise(setImmediate);
  assert.equal(storePlugins.value[0].installed, false);
  await select(['skip.txt', 'A.ZIP', 'B.7z', 'C.rAr'].map(name => ({ name, size: 1 })));
  assert.deepEqual(requests, [['/plugins/upload', ['A.ZIP', 'B.7z', 'C.rAr']]]);
  assert.match(errors.shift(), /不支持/);
  assert.match(errors.shift(), /A.ZIP 重名/);
  assert.equal(refreshes, 1);
  assert.equal(storePlugins.value[0].installed, true);
  await select([{ name: 'A.ZIP', size: max }]);
  assert.deepEqual(requests[1], ['/plugins/upload', ['A.ZIP']]);
  assert.equal(refreshes, 2);
  assert.deepEqual(errors, []);
});

test('store lists the official mirror, direct access and the six accelerators in order', (t) => {
  const { proxyOptions } = setup(t);
  const hosts = [
    'hk.gh-proxy.org', 'v4.gh-proxy.org', 'gh.acmsz.top', 'ghproxy.io', 'gh-proxy.com', 'ghproxy.net',
  ];
  assert.deepEqual(Array.from(proxyOptions, ({ label, value }) => [label, value]), [
    ['官方镜像 laoyutang.cn（仅官方仓库）', officialProxy],
    ['GitHub 直连', 'direct'],
    ...hosts.map(host => [host, `https://${host}/`]),
  ]);
});

test('Hong Kong preset migrates and persists only the old root preset', (t) => {
  for (const old of ['https://hk.gh-proxy.com/', 'https://hk.gh-proxy.com']) {
    const state = setup(t, old);
    assert.equal(state.selectedProxy.value[0], hongKongProxy);
    assert.equal(state.storage.get(proxyKey), hongKongProxy);
    assert.ok(state.proxyOptions.some(({ value }) => value === hongKongProxy));
    assert.ok(!state.proxyOptions.some(({ value }) => value.startsWith('https://hk.gh-proxy.com/')));
  }
  for (const url of [
    hongKongProxy, officialProxy, 'https://gh-proxy.com/',
    'https://gh.dpik.top/custom/', 'https://ghfast.top:8443/', 'https://ghfast.top.example/',
    'https://hk.gh-proxy.com/custom/', 'https://hk.gh-proxy.com.example/',
    'https://example.org/a/hk.gh-proxy.com/', 'https://custom.example:8443/github/',
  ]) {
    const state = setup(t, url);
    assert.equal(state.selectedProxy.value[0], url);
    assert.equal(state.storage.get(proxyKey), url);
  }
});

test('retired presets revert to the repository default without saving a replacement', (t) => {
  for (const host of ['gh.llkk.cc', 'gh.dpik.top', 'ghfast.top']) {
    for (const old of [`https://${host}/`, `https://${host}`, host]) {
      for (const repo of [undefined, 'owner/custom']) {
        const state = setup(t, old, repo);
        assert.equal(state.selectedProxy.value.length, 0);
        assert.equal(state.getCurrentStoreProxy(), repo ? '' : officialProxy);
        assert.equal(state.storage.has(proxyKey), false);
      }
    }
  }
});

test('a saved accelerator is reused for refresh, download and README on a custom repository', async (t) => {
  const state = setup(t);
  const proxy = 'https://v4.gh-proxy.org/';
  state.selectedProxy.value = [proxy];
  const page = setup(t, state.storage.get(proxyKey), 'owner/custom');
  const requests = [];
  page.api.postJson = async (path, body) => {
    requests.push([path, body.repo, body.proxy_url]);
    return Response.json(path.endsWith('/download') ? { ...body, status: 'pending' } : []);
  };
  await page.fetchStorePlugins(true);
  await page.downloadFromStore({ name: 'Test', size: 1024 });
  await page.api.getPluginReadme('Test', true, page.getCurrentStoreProxy(), 'owner/custom');
  assert.deepEqual(requests, [
    ['/plugins/store/list', 'owner/custom', proxy],
    ['/plugins/store/download', 'owner/custom', proxy],
    ['/plugins/readme', 'owner/custom', proxy],
  ]);
});

test('legacy credentials stay unused in setup, listing, download and README', async (t) => {
  const { api, touched } = setup(t, hongKongProxy);
  const sent = [];
  api.postJson = async (path, body) => {
    sent.push([path, body]);
    return Response.json([]);
  };
  await api.getStorePlugins(false, hongKongProxy, 'org/store');
  await api.downloadStorePlugin('完整名称', hongKongProxy, 'org/store');
  await api.getPluginReadme('完整名称', true, hongKongProxy, 'org/store');
  assert.ok(!touched.includes(tokenKey));
  assert.equal(sent.length, 3);
  for (const [, body] of sent) {
    assert.equal(body.repo, 'org/store');
    assert.equal(body.proxy_url, hongKongProxy);
    assert.ok(!('github_token' in body));
    assert.ok(!JSON.stringify(body).includes('obsolete-secret'));
  }
  assert.doesNotMatch(component + read('components/PluginDetailModal.vue'), /github[_ -]?token/i);
});

test('a delayed previous repository cannot replace the selected catalog or byte counts', async (t) => {
  const state = setup(t, '');
  const first = Promise.withResolvers();
  const second = Promise.withResolvers();
  state.api.getStorePlugins = (_, __, repo) => repo === 'org/custom' ? second.promise : first.promise;
  state.openStore();
  await vue.nextTick();
  state.customRepo.value = ['org/custom'];
  await vue.nextTick();
  const plugin = { name: 'Test (1.2)', size: 70039017, installed: false };
  second.resolve([plugin]);
  await vue.nextTick();
  first.resolve([{ name: 'old' }]);
  await vue.nextTick();
  assert.equal(state.storePlugins.value[0].name, plugin.name);
  state.downloadProgress.value['org/custom\n' + plugin.name] = { downloaded: 65536, total: plugin.size };
  assert.equal(state.getStoreDownloadBytes(plugin), '65536 / 70039017 B');
});

test('automatic defaults follow the selected repository without persisting a choice', async (t) => {
  const state = setup(t);
  const proxies = [];
  state.api.getStorePlugins = async (_, proxy) => { proxies.push(proxy); return []; };
  assert.equal(state.getCurrentStoreProxy(), officialProxy);
  state.openStore();
  await vue.nextTick();
  state.customRepo.value = ['owner/custom'];
  await vue.nextTick();
  assert.equal(state.getCurrentStoreProxy(), '');
  assert.equal(state.incompatibleProxy.value, false);
  state.customRepo.value = ['laoyutang/l4d2-plugins-store'];
  await vue.nextTick();
  assert.deepEqual(proxies, [officialProxy, '', officialProxy]);
  assert.equal(state.storage.has(proxyKey), false);
  assert.equal(setup(t, undefined, 'owner/custom').getCurrentStoreProxy(), '');
});

test('explicit GitHub direct persists, including legacy empty strings, and never leaks its UI marker', async (t) => {
  const state = setup(t, hongKongProxy);
  const direct = state.proxyOptions.find(({ label }) => label === 'GitHub 直连');
  assert.ok(direct);
  state.selectedProxy.value = [hongKongProxy, direct.value];
  assert.equal(state.storage.get(proxyKey), direct.value);
  for (const saved of ['', state.storage.get(proxyKey)]) {
    const page = setup(t, saved);
    assert.equal(page.selectedProxy.value[0], direct.value);
    assert.equal(page.getCurrentStoreProxy(), '');
    const bodies = [];
    page.api.postJson = async (path, body) => {
      bodies.push(body);
      return Response.json(path.endsWith('/download') ? { ...body, status: 'pending' } : []);
    };
    await page.fetchStorePlugins(true);
    await page.downloadFromStore({ name: 'Test', size: 1024 });
    await page.api.getPluginReadme('Test', true, page.getCurrentStoreProxy(), 'owner/custom');
    assert.equal(bodies.length, 3);
    assert.ok(bodies.every(body => body.proxy_url === ''));
    assert.match(component, /:proxy-url="currentDetailIsStore \? getCurrentStoreProxy\(\) : ''"/);
  }
  state.selectedProxy.value = [];
  assert.equal(state.storage.has(proxyKey), false);
  assert.equal(state.getCurrentStoreProxy(), officialProxy);
});

test('an explicit official mirror blocks custom catalog requests until the user changes sources', async (t) => {
  const state = setup(t, officialProxy, 'owner/custom');
  const proxies = [];
  state.api.getStorePlugins = async (_, proxy) => { proxies.push(proxy); return []; };
  state.openStore();
  await vue.nextTick();
  assert.equal(state.incompatibleProxy.value, true);
  assert.equal(state.storage.get(proxyKey), officialProxy);
  assert.equal(state.selectedProxy.value[0], officialProxy);
  assert.equal(proxies.length, 0);
  state.selectedProxy.value = [officialProxy, hongKongProxy];
  await vue.nextTick();
  assert.equal(state.incompatibleProxy.value, false);
  assert.deepEqual(proxies, [hongKongProxy]);
  assert.equal(state.storage.get(proxyKey), hongKongProxy);
  state.customRepo.value = [];
  await vue.nextTick();
  assert.equal(state.getCurrentStoreProxy(), hongKongProxy);
  state.selectedProxy.value = [officialProxy];
  state.customRepo.value = ['fork/other'];
  await vue.nextTick();
  assert.equal(state.incompatibleProxy.value, true);
  assert.equal(state.getCurrentStoreProxy(), officialProxy);
});
