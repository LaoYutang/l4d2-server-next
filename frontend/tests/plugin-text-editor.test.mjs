import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import test from 'node:test';
import vm from 'node:vm';
import ts from 'typescript';

const require = createRequire(import.meta.url);
const { EditorState, Transaction } = require('@codemirror/state');
const { EditorView, keymap } = require('@codemirror/view');
const { ensureSyntaxTree, foldable, syntaxTree } = require('@codemirror/language');
const { insertNewlineAndIndent, undo, redo, undoDepth } = require('@codemirror/commands');
const { reactive, nextTick } = require('vue');

const source = name => readFileSync(new URL('../src/components/' + name, import.meta.url), 'utf8');
const compile = code => ts.transpileModule(code, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
}).outputText;
const logic = { exports: {}, require };
vm.runInNewContext(compile(source('pluginTextEditor.ts')), logic);
const { createPluginTextState } = logic.exports;

// Use real CM6 state transactions. Only DOM mounting is simulated.
function harness(content, path, failMount = false) {
  const props = reactive({ modelValue: content, path, dark: false, disabled: false, ariaLabel: '配置全文' });
  const changes = [];
  let mount, destroy, editor;
  class TestView extends EditorView {
    constructor({ state }) {
      if (failMount) throw new Error('Editor unavailable');
      editor = {
        state,
        setState: next => { editor.state = next; },
        destroy: () => { editor.destroyed = true; },
        dispatch: spec => {
          const tr = spec instanceof Transaction ? spec : editor.state.update(spec);
          editor.state = tr.state;
          for (const listener of tr.state.facet(EditorView.updateListener)) listener(tr);
        },
      };
      return editor;
    }
  }
  const context = {
    exports: {}, defineProps: () => props, withDefaults: value => value,
    defineEmits: () => (event, value) => {
      assert.equal(event, 'update:modelValue');
      changes.push(value);
      props.modelValue = value;
    },
    require(id) {
      if (id === './pluginTextEditor') return logic.exports;
      if (id === 'vue') return { ...require(id), onMounted: fn => { mount = fn; }, onBeforeUnmount: fn => { destroy = fn; } };
      if (id === '@codemirror/view') return { ...require(id), EditorView: TestView };
      return require(id);
    },
  };
  const script = source('PluginTextEditor.vue').match(/<script setup lang="ts">([\s\S]*?)<\/script>/)[1];
  vm.runInNewContext(compile(script + '\nglobalThis.exposed = { fallback, fallbackText, canUndo, canRedo };'), context);
  mount();
  return { props, editor, changes, destroy, ...context.exposed };
}

test('raw editor uses real JSON and YAML highlighting parsers and folding for uppercase suffixes', () => {
  for (const [path, content, syntax] of [
    ['a.JSON', '{\n  "name": "中文"\n}', 'Object'],
    ['b.yaml', 'parent:\n  key: value\n  next: text\n', 'BlockMapping'],
    ['c.YML', 'parent:\n  key: value\n  next: text\n', 'BlockMapping'],
  ]) {
    // Under load CodeMirror may defer part of the parse beyond its initial time budget.
    const initial = createPluginTextState(content, path);
    assert.ok(ensureSyntaxTree(initial, initial.doc.length, 1000), path);
    const state = initial.update({}).state;
    assert.ok(syntaxTree(state).toString().includes(syntax), path);
    assert.ok(foldable(state, 0, state.doc.line(1).to), path);
    assert.equal(state.doc.toString(), content);
  }
});

test('plain INI sections and indented CFG/TXT blocks fold without treating commands as editable settings', () => {
  for (const [path, content] of [
    ['a.ini', '[section]\nname = 1\n\n[next]\nother = 2'],
    ['a.cfg', '{\n\t"key" "text"\n}'],
    ['a.txt', 'Title\n    detail\nNext'],
  ]) {
    const state = createPluginTextState(content, path);
    assert.equal(foldable(state, 0, state.doc.line(1).to).to, state.doc.line(2).to);
    assert.equal(state.doc.toString(), content);
  }
});

test('typing, undo and redo preserve whitespace, Unicode, trailing empty lines and the active history', async () => {
  const original = '\t中文  \n\n  blank  \n\n';
  const c = harness(original, 'raw.txt');
  c.editor.dispatch({ selection: { anchor: 1 } });
  assert.deepEqual(c.changes, []);
  c.editor.dispatch({ changes: { from: 1, insert: '测试' } });
  await nextTick();
  assert.equal(c.canUndo.value, true);
  c.props.dark = true;
  await nextTick();
  assert.equal(c.editor.state.facet(EditorView.darkTheme), true);
  assert.equal(c.changes.length, 1);
  assert.ok(undo(c.editor));
  assert.equal(c.canRedo.value, true);
  assert.equal(c.changes[1], original);
  assert.ok(redo(c.editor));
  assert.equal(c.changes[2], '\t测试中文  \n\n  blank  \n\n');
  c.destroy();
  assert.ok(c.editor.destroyed);
});

test('CFG and TXT named KeyValues blocks highlight keys, values, comments and braces only', () => {
  const text = '// header\n"MapInfo"\n{\n  "map" { "name" "练习 // 地图" "count" "20" rate -1.5 } // end\n}\n';
  for (const path of ['data/practice.CFG', 'configs/mapinfo.txt']) {
    const state = createPluginTextState(text, path);
    const tokens = [];
    syntaxTree(state).iterate({ enter(node) {
      if (!node.type.isTop) tokens.push([node.name, text.slice(node.from, node.to)]);
    } });
    assert.deepEqual(tokens, [
      ['comment', '// header'], ['propertyName', '"MapInfo"'], ['brace', '{'],
      ['propertyName', '"map"'], ['brace', '{'], ['propertyName', '"name"'],
      ['string', '"练习 // 地图"'], ['propertyName', '"count"'], ['number', '"20"'],
      ['propertyName', 'rate'], ['number', '-1.5'], ['brace', '}'], ['comment', '// end'], ['brace', '}'],
    ]);
    assert.equal(state.doc.toString(), text);
    assert.ok(foldable(state, state.doc.line(3).from, state.doc.line(3).to));
  }
});

test('plain text, scripts, CVar files and INI files stay unhighlighted', () => {
  for (const [path, text] of [
    ['a.ini', '"Root" { "key" "value" }'],
    ['a.txt', '// { comment }\nplain text'],
    ['a.cfg', 'sv_name "{server}"\nexec game.cfg'],
    ['a.cfg', 'cvar 1\ncvar 2'],
    ['a.txt', '"word" "text"\n// braces { }'],
  ]) {
    const state = createPluginTextState(text, path);
    assert.equal(syntaxTree(state).length, 0);
    assert.equal(state.doc.toString(), text);
  }
});

test('editor removes the search panel and shortcuts but keeps history and the save lock', async () => {
  const c = harness('测试\n\n  测试  \n', 'a.cfg');
  const bindings = c.editor.state.facet(keymap).flat();
  for (const key of ['Mod-f', 'Mod-h']) assert.ok(!bindings.some(item => item.key === key));
  for (const key of ['Mod-z', 'Mod-y']) assert.ok(bindings.some(item => item.key === key));
  assert.doesNotMatch(source('PluginTextEditor.vue'), /查找替换|@codemirror\/search/);
  c.editor.dispatch({ changes: { from: 0, insert: '草稿' } });
  c.props.disabled = true;
  await nextTick();
  assert.equal(c.editor.state.readOnly, true);
  assert.equal(c.editor.state.facet(EditorView.editable), false);
  assert.equal(c.changes.length, 1);
  assert.equal(undo(c.editor), false);
  assert.equal(redo(c.editor), false);
  c.destroy();
});

test('shared content remains readable but locked in both CodeMirror and the fallback', async () => {
  for (const fail of [false, true]) {
    const c = harness('"root" { "name" "原文" }', 'shared.txt', fail);
    c.props.readonly = true;
    await nextTick();
    if (!fail) {
      assert.equal(c.editor.state.readOnly, true);
      assert.equal(c.editor.state.facet(EditorView.editable), false);
      assert.equal(c.editor.state.doc.toString(), c.props.modelValue);
    }
    c.fallbackText.value = 'should never propagate';
    assert.deepEqual(c.changes, []);
    c.destroy();
  }
});

test('reloading externally and switching paths cannot undo into stale drafts', async () => {
  const c = harness('before', 'first.txt');
  c.editor.dispatch({ changes: { from: 0, insert: 'draft' } });
  c.props.modelValue = 'fresh\n';
  await nextTick();
  assert.equal(c.editor.state.doc.toString(), 'fresh\n');
  assert.equal(undoDepth(c.editor.state), 0);
  assert.equal(c.changes.length, 1);
  c.editor.dispatch({ changes: { from: 0, insert: 'another' } });
  c.props.path = 'another.txt';
  await nextTick();
  assert.equal(undo(c.editor), false);
  c.destroy();
});

test('newlines inherit indentation without reformatting unrelated lines', () => {
  const c = harness('  value\n\n\tkeep  ', 'file.cfg');
  c.editor.dispatch({ selection: { anchor: 7 } });
  assert.ok(insertNewlineAndIndent(c.editor));
  assert.equal(c.props.modelValue, '  value\n  \n\n\tkeep  ');
  c.destroy();
});

test('failed editor initialization retains content and supports fallback edits', () => {
  const c = harness('\n\n原文\n', 'test.cfg', true);
  assert.equal(c.fallback.value, true);
  assert.equal(c.fallbackText.value, '\n\n原文\n');
  c.fallbackText.value = '修改后\n';
  assert.deepEqual(c.changes, ['修改后\n']);
  c.destroy();
});
