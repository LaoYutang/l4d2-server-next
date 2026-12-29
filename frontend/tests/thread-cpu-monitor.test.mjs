import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';
import ts from 'typescript';
import { computed, defineComponent, ref, shallowRef } from 'vue';
import { compileScript, parse } from 'vue/compiler-sfc';

function compile(path) {
  let source = readFileSync(new URL('../src/' + path, import.meta.url), 'utf8');
  if (path.endsWith('.vue')) {
    const { descriptor } = parse(source, { filename: path });
    source = compileScript(descriptor, { id: 'test' }).content;
  }
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  });
  return new vm.Script(outputText, { filename: path });
}

const apiScript = compile('services/api.ts');
const monitorScript = compile('composables/useThreadCpuMonitor.ts');
const settle = () => new Promise(setImmediate);
const snapshot = (status, task_id = '', ...seqs) =>
  Response.json({ task_id, status, points: seqs.map((seq) => ({ seq })) });

function harness(...responses) {
  const requests = [];
  const auth = { password: 'fixture', logout() { this.password = ''; } };
  const api = {};
  apiScript.runInNewContext({
    exports: api,
    FormData, File, Error,
    require: () => ({ useAuthStore: () => auth }),
    fetch: async (url, options) => {
      requests.push({ url, ...options });
      const next = responses.shift();
      if (next instanceof Error) throw next;
      return next;
    },
  });

  let mount, unmount;
  const timers = new Map();
  const document = new EventTarget();
  const monitor = {};
  const lifecycle = {
    ref, shallowRef, computed,
    onMounted(fn) { mount = fn; },
    onUnmounted(fn) { unmount = fn; },
  };
  monitorScript.runInNewContext({
    exports: monitor, document, AbortController, Error,
    require: (id) => id === 'vue' ? lifecycle : api,
    window: {
      setTimeout(fn, delay) { timers.set(fn, delay); return fn; },
      clearTimeout(fn) { timers.delete(fn); },
    },
  });
  const state = monitor.useThreadCpuMonitor();
  return {
    ...state, auth, requests, timers,
    async mount() { mount(); await settle(); },
    unmount() { unmount(); },
    async tick(delay = 1000) {
      assert.deepEqual([...timers.values()], [delay]);
      const [fn] = timers.keys();
      timers.delete(fn);
      fn();
      await settle();
    },
    async hide(hidden) {
      document.hidden = hidden;
      document.dispatchEvent(new Event('visibilitychange'));
      await settle();
    },
  };
}

test('admin status and start send no body, polling uses the last sequence and stops on completion', async () => {
  const m = harness(
    snapshot('idle'), snapshot('probing', 'a'), snapshot('running', 'a', 1, 2),
    snapshot('completed', 'a', 2, 3),
  );
  await m.mount();
  assert.equal(m.timers.size, 0);
  await m.run('start');
  await m.tick();
  await m.tick();
  assert.deepEqual(m.requests.map((r) => r.url), [
    '/monitor/thread/status', '/monitor/thread/start', '/monitor/thread/status', '/monitor/thread/status',
  ]);
  for (const request of m.requests) {
    assert.equal(request.method, 'POST');
    assert.equal(request.headers.Authorization, 'Bearer fixture');
  }
  assert.equal(m.requests[0].body, undefined);
  assert.equal(m.requests[1].body, undefined);
  assert.deepEqual(Object.fromEntries(m.requests[2].body), { task_id: 'a', after_seq: '0' });
  assert.deepEqual(Object.fromEntries(m.requests[3].body), { task_id: 'a', after_seq: '2' });
  assert.deepEqual(m.report.value.points.map((p) => p.seq), [1, 2, 3]);
  assert.equal(m.timers.size, 0);
});

test('a stop supersedes an in-flight poll and cannot be rolled back by a stale response', async () => {
  let resolvePoll;
  const poll = new Promise((resolve) => { resolvePoll = resolve; });
  const m = harness(snapshot('running', 'a', 1), poll, snapshot('stopping', 'a', 1),
    snapshot('stopped', 'a', 2));
  await m.mount();
  await m.tick();
  await m.run();
  assert.equal(m.requests.length, 2);
  await m.run('stop');
  assert.equal(m.requests[1].signal.aborted, true);
  assert.equal(m.requests[2].url, '/monitor/thread/stop');
  assert.deepEqual(Object.fromEntries(m.requests[2].body), { task_id: 'a' });
  resolvePoll(snapshot('running', 'a', 9));
  await settle();
  assert.equal(m.report.value.status, 'stopping');
  await m.tick();
  assert.equal(m.report.value.status, 'stopped');
  assert.deepEqual(m.report.value.points.map((p) => p.seq), [1, 2]);
  assert.equal(m.timers.size, 0);
});

test('tab visibility pauses requests and restores the current task after expiry without mixing points', async () => {
  const m = harness(snapshot('running', 'old', 1, 2), new Response('', { status: 404 }),
    snapshot('running', 'new', 1));
  await m.mount();
  await m.hide(true);
  assert.equal(m.timers.size, 0);
  await m.hide(false);
  assert.equal(m.requests.length, 3);
  assert.equal(m.requests[2].body, undefined);
  assert.equal(m.report.value.task_id, 'new');
  assert.equal(m.report.value.points.length, 1);
  m.unmount();
  await m.hide(false);
  assert.equal(m.timers.size, 0);
  assert.equal(m.requests.length, 3);
});

test('lost start response and failed polls trigger read-only recovery', async () => {
  const m = harness(snapshot('idle'), new Error('offline'), snapshot('running', 'a', 1),
    new Error('offline'), snapshot('completed', 'a', 2));
  await m.mount();
  await m.run('start');
  assert.equal(m.error.value, 'offline');
  await m.tick(3000);
  await m.tick();
  assert.equal(m.report.value.points.length, 1);
  await m.tick(3000);
  assert.ok(m.requests.slice(2).every((r) => r.url === '/monitor/thread/status'));
  assert.equal(m.report.value.points.length, 2);
  assert.equal(m.error.value, '');
  assert.equal(m.timers.size, 0);
});

test('permission errors go through ApiService and an expired login is cleared', async () => {
  const m = harness(new Response('', { status: 403 }), new Response('', { status: 401 }));
  await m.mount();
  assert.match(m.error.value, /没有权限/);
  assert.equal(m.auth.password, 'fixture');
  await m.run();
  assert.match(m.error.value, /认证失效/);
  assert.equal(m.auth.password, '');
  assert.equal(m.timers.size, 0);
});

test('the server platform controls the 10ms panel independently of browser OS and history', async () => {
  const storeExports = {};
  let config;
  compile('stores/monitor.ts').runInNewContext({
    exports: storeExports,
    navigator: { userAgent: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64)' },
    require: (id) => ({
      vue: { ref, computed },
      pinia: { defineStore: (_name, setup) => setup },
      '../services/api': { api: { getMonitorConfig: async () => config } },
      'ant-design-vue': {},
    })[id],
  });
  const store = storeExports.useMonitorStore();
  assert.equal(store.threadCpuPlatformSupported.value, false);
  for (const [platform, history] of [[false, true], [true, false], [true, true], [undefined, true]]) {
    config = { history_enabled: history, thread_cpu_platform_supported: platform };
    await store.fetchConfig();
    assert.equal(store.threadCpuPlatformSupported.value, platform === true);
    assert.equal(store.historyEnabled.value, history);
    assert.equal(store.isMonitoring.value, false);
  }
});

function setupComponent(path, props, mocks) {
  const exports = {};
  compile('components/' + path).runInNewContext({
    exports,
    require: (id) => id === 'vue' ? { computed, defineComponent, ref } : mocks[id] ?? {},
  });
  return exports.default.setup(props, { expose() {} });
}

test('collapsing only shortens the countdown, without starting or stopping the active task', () => {
  const monitor = {
    active: ref(true),
    report: ref({ status: 'running', elapsed_ms: 61900, duration_seconds: 300 }),
    run: () => assert.fail('a running test does not need a new request to expand or collapse'),
  };
  const panel = setupComponent('ThreadCpuMonitor.vue', {}, {
    '../composables/useThreadCpuMonitor': { useThreadCpuMonitor: () => monitor },
  });
  assert.equal(panel.expanded.value, false);
  assert.equal(panel.duration.value, '剩余 03:59');
  panel.toggle();
  assert.equal(panel.duration.value, '已检测 01:01 / 05:00 · 剩余 03:59');
  panel.toggle();
  assert.equal(panel.duration.value, '剩余 03:59');
});

test('both charts distinguish zero from missing samples and show actual counts for each second', () => {
  const points = [
    { seq: 1, ge80_ratio: 42, ge95_ratio: 0, avg_cpu: 70, p95_cpu: 89, valid: 100, invalid: 0, missed: 0 },
    { seq: 2, ge80_ratio: null, ge95_ratio: null, avg_cpu: null, p95_cpu: null, valid: 0, invalid: 1, missed: 99 },
    { seq: 4, ge80_ratio: 50, ge95_ratio: 12, avg_cpu: 80, p95_cpu: 96, valid: 100, invalid: 0, missed: 0 },
  ];
  const chart = setupComponent('ThreadCpuTrends.vue', { points }, {
    'echarts/core': { use() {} },
    '../stores/theme': { useThemeStore: () => ({ isDark: true }) },
  });
  const charts = chart.options.value;
  assert.equal(charts.length, 2);
  assert.deepEqual(Array.from(charts[0].option.series[0].data), [0, null, null, 12]);
  assert.deepEqual(Array.from(charts[0].option.series[1].data), [42, null, null, 50]);
  for (const { option } of charts) {
    assert.ok(option.series.every((line) => !line.connectNulls && line.data[1] === null && line.data[2] === null));
    assert.equal(option.tooltip.renderMode, 'richText');
    assert.match(option.tooltip.formatter([{ dataIndex: 1 }]), /有效 0.*无效 1.*漏采 99/);
  }
});
