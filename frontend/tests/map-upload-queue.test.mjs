import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';
import ts from 'typescript';
import { reactive, ref } from 'vue';

const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8');
const compile = (code) => ts.transpileModule(code, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
}).outputText;
const apiCode = compile(read('../src/services/api.ts'));
const panelCode = compile(read('../src/components/MapUploadPanel.vue').match(/<script setup lang="ts">([\s\S]*?)<\/script>/)[1]);
const flush = () => new Promise((resolve) => setImmediate(resolve));

// Exercise the panel and ApiService together. Only the HTTP responses and
// individual chunk transfers are held so the tests can choose completion order.
function panel() {
  const service = { exports: {}, Error, require: () => ({}) };
  vm.runInNewContext(apiCode, service);
  const { api } = service.exports;
  const calls = { init: [], chunk: [], status: [], merge: [], cancel: [] };
  const hold = (kind, data) => new Promise((resolve, reject) => {
    calls[kind].push({ ...data, resolve, reject });
  });
  api.post = (path, data) => hold(path.split('/').at(-1), data);
  api.uploadChunkWithSignal = (uploadId, index, chunk, signal) => hold('chunk', { uploadId, signal });

  let unmount;
  const emitted = [];
  const noop = () => {};
  const context = {
    exports: {}, AbortController, Error,
    require(id) {
      if (id === 'vue') return { reactive, ref, onBeforeUnmount(fn) { unmount = fn; } };
      if (id === '../services/api') return service.exports;
      if (id === 'ant-design-vue') return {
        Upload: { LIST_IGNORE: 'ignore' }, message: { success: noop, warning: noop, error: noop, info: noop },
      };
      throw new Error(`Unexpected import ${id}`);
    },
    defineEmits: () => (...args) => emitted.push(args),
  };
  vm.runInNewContext(panelCode + '\nObject.assign(exports, { uploads, enqueueFile, resumeUpload, removeUpload, settleDiskConfirm });', context);
  const { uploads, enqueueFile, resumeUpload, removeUpload, settleDiskConfirm } = context.exports;
  let uid = 0;
  const add = (...names) => names.map((name) => {
    const file = Object.assign(new File(['map'], name), { uid: String(++uid) });
    assert.equal(enqueueFile(file), 'ignore');
    return uploads.value.find((task) => task.file === file);
  });
  return { ...calls, add, resumeUpload, removeUpload, settleDiskConfirm, unmount, emitted };
}

test('five files start three at a time and advance in FIFO order before merge finishes', async () => {
  const p = panel();
  const [a, b, c, d, e] = p.add('a', 'b', 'c', 'd', 'e');
  assert.deepEqual(p.init.map((r) => r.filename), ['a', 'b', 'c']);
  assert.deepEqual([d.phase, e.phase], ['queued', 'queued']);
  p.init.forEach((r) => r.resolve(Response.json({ uploadId: r.filename })));
  await flush();
  assert.equal(p.chunk.length, 3);
  p.chunk[1].resolve();
  await flush();
  assert.equal(b.phase, 'processing');
  assert.equal(p.init[3].filename, 'd');
  assert.equal(e.phase, 'queued');
  assert.equal(p.add('b')[0], undefined, 'same-name restart is blocked during merge');
  p.removeUpload(b);
  assert.equal(p.cancel.length, 0);
  p.merge[0].resolve(new Response());
  await flush();
  assert.deepEqual(p.emitted, [['uploaded', 'b']]);
  assert.equal(e.phase, 'queued', 'finishing merge cannot release a second slot');

  p.chunk[0].reject(new Error('offline'));
  await flush();
  assert.equal(a.uploadId, 'a');
  assert.equal(a.phase, 'error');
  assert.equal(p.init[4].filename, 'e');
  p.resumeUpload(a);
  p.resumeUpload(a);
  assert.equal(a.phase, 'queued');
  assert.equal(p.status.length, 0);
  p.removeUpload(c);
  assert.ok(p.chunk[2].signal.aborted);
  assert.equal(p.cancel[0].uploadId, 'c');
  assert.deepEqual(p.status.map((r) => r.uploadId), ['a']);
  p.status[0].resolve(Response.json({ uploadedChunks: [] }));
  await flush();
  assert.equal(p.chunk[3].uploadId, 'a');
  const [f] = p.add('f');
  p.chunk[3].resolve();
  await flush();
  assert.equal(a.phase, 'processing');
  assert.equal(f.phase, 'initializing');
  p.merge[1].resolve(new Response());
  await flush();
  assert.equal(a.phase, 'done');
  assert.equal(a.uploadId, undefined);
});

test('queued cancellation, init cancellation and same-name replacement use the exact task', async () => {
  const p = panel();
  const [a, b, c, d] = p.add('a', 'b', 'c', 'd', 'e');
  p.removeUpload(d);
  p.removeUpload(b);
  assert.deepEqual(p.init.map((r) => r.filename), ['a', 'b', 'c', 'e']);
  p.init[1].resolve(Response.json({ uploadId: 'late-b' }));
  p.init[0].resolve(Response.json({ uploadId: 'old-a' }));
  await flush();
  const [replacement] = p.add('a');
  p.removeUpload(a);
  assert.equal(p.chunk.length, 1);
  assert.ok(p.chunk[0].signal.aborted);
  assert.deepEqual(p.cancel.map((r) => r.uploadId), ['late-b', 'old-a']);
  p.init[4].resolve(Response.json({ uploadId: 'new-a' }));
  p.chunk[0].reject(new Error('late error'));
  await flush();
  assert.equal(replacement.uploadId, 'new-a');
  assert.equal(replacement.phase, 'uploading');
  const [last] = p.add('last');
  assert.equal(last.phase, 'queued');
  p.unmount();
  assert.ok(p.chunk[1].signal.aborted);
  assert.equal(p.init.length, 5, 'unmount must not start the queue');
  assert.equal(c.phase, 'initializing');
});

test('cancelled queued and active resumes cannot send chunks or merge, even on a late status', async () => {
  const p = panel();
  const [a, b, c] = p.add('a', 'b', 'c', 'd', 'e');
  p.init.slice(0, 2).forEach((r) => r.resolve(Response.json({ uploadId: r.filename })));
  await flush();
  p.chunk.forEach((r) => r.reject(new Error('offline')));
  await flush();
  p.resumeUpload(a);
  p.resumeUpload(b);
  p.removeUpload(a);
  assert.equal(p.status.length, 0);
  p.removeUpload(c);
  assert.deepEqual(p.status.map((r) => r.uploadId), ['b']);
  p.removeUpload(b);
  p.status[0].resolve(Response.json({ uploadedChunks: [0] }));
  await flush();
  assert.deepEqual(p.cancel.map((r) => r.uploadId), ['a', 'b']);
  assert.equal(p.merge.length, 0);
  assert.equal(p.chunk.length, 2);
});

test('disk confirmation retries in the same slot and a failed init advances the queue', async () => {
  const p = panel();
  const [a, , , d] = p.add('a', 'b', 'c', 'd');
  p.init[0].resolve(Response.json({ code: 'disk_usage_exceeded', can_force: true }, { status: 507 }));
  await flush();
  assert.equal(p.init.length, 3);
  p.settleDiskConfirm(true);
  await flush();
  assert.equal(p.init[3].filename, 'a');
  assert.equal(p.init[3].force, 'true');
  assert.equal(d.phase, 'queued');
  p.init[3].resolve(new Response('no space', { status: 507 }));
  await flush();
  assert.equal(a.phase, 'error');
  assert.equal(p.init[4].filename, 'd');
});
