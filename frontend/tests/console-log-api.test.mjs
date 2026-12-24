import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';
import ts from 'typescript';

const source = readFileSync(new URL('../src/services/api.ts', import.meta.url), 'utf8');
const code = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
}).outputText;

function harness(respond) {
  const requests = [];
  const context = {
    exports: {}, URL, AbortController, TextDecoder, window: { location: { origin: 'https://logs.test' } },
    require: () => ({ useAuthStore: () => ({ password: 'fixture' }) }),
    fetch: async (url, options) => {
      requests.push({ url, ...options });
      return respond();
    },
  };
  vm.runInNewContext(code, context);
  return { api: context.exports.api, requests };
}

test('console and same-named SourceMod streams use distinct queries and only console handles control events', async () => {
  const { api, requests } = harness(() => new Response(
    'data: {"line":"old"}\n\nevent:reset\ndata:{}\n\n' +
    'data: {"line":"new"}\r\n\r\nevent: unavailable\r\ndata: {}\r\n\r\n'
  ));
  const events = [];
  const lines = [];
  const receive = (target, output) => {
    const stream = api.streamLog(target, (line) => output.push(line), assert.fail, (event) => {
      output.push(event);
      if (event === 'unavailable') stream.close();
    });
  };
  receive({ source: 'console' }, events);
  receive('console.log', lines);
  await new Promise(setImmediate);
  assert.equal(requests[0].url, 'https://logs.test/logs/stream?source=console');
  assert.equal(requests[1].url, 'https://logs.test/logs/stream?file=console.log');
  assert.equal(requests[0].headers.Authorization, 'Bearer fixture');
  assert.deepEqual(events, ['old', 'reset', 'new', 'unavailable']);
  assert.deepEqual(lines, ['old', 'new']);
});

test('a disconnected console stream reports an error so clearing is disabled', async () => {
  const { api } = harness(() => new Response(''));
  const errors = [];
  api.streamLog({ source: 'console' }, assert.fail, (err) => errors.push(err));
  await new Promise(setImmediate);
  assert.equal(errors.length, 1);
  assert.match(errors[0], /断开/);
});

test('console clear uses the authenticated fixed endpoint with no filename or body and surfaces errors', async () => {
  const { api, requests } = harness(() => new Response('文件正在被占用', { status: 409 }));
  await assert.rejects(api.clearConsoleLog(), /文件正在被占用/);
  assert.equal(requests[0].url, '/logs/console/clear');
  assert.equal(requests[0].method, 'POST');
  assert.equal(requests[0].body, undefined);
  assert.equal(requests[0].headers.Authorization, 'Bearer fixture');
});
