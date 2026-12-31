import { EditorState, type Extension } from '@codemirror/state';
import { EditorView, highlightActiveLineGutter, keymap, lineNumbers } from '@codemirror/view';
import { defaultKeymap, history, historyKeymap } from '@codemirror/commands';
import { foldGutter, foldKeymap, foldService, HighlightStyle, StreamLanguage, syntaxHighlighting } from '@codemirror/language';
import { json } from '@codemirror/lang-json';
import { yaml } from '@codemirror/lang-yaml';
import { tags } from '@lezer/highlight';

// 纯文本不解析成配置指令，只按缩进或 INI 分节为折叠栏提供范围。
const textFolding = foldService.of((state, from, to) => {
  const line = state.doc.lineAt(from);
  if (!line.text.trim()) return null;
  const section = /^\s*\[[^\]]+\]\s*(?:[;#].*)?$/;
  const isSection = section.test(line.text);
  const indent = line.text.search(/\S/);
  let end = to;
  for (let i = line.number + 1; i <= state.doc.lines; i++) {
    const next = state.doc.line(i);
    if (!next.text.trim()) continue;
    if (isSection ? section.test(next.text) : next.text.search(/\S/) <= indent) break;
    end = next.to;
  }
  return end > to ? { from: to, to: end } : null;
});

// 只给以命名块开头的 Valve KeyValues 原文着色，不参与配置分类或校验。
const blockHeader = /^(?:\s|\/\/[^\r\n]*)*(?:"(?:\\.|[^"\\\r\n])+"|[\w.-]+)(?:\s|\/\/[^\r\n]*)*\{/;
const keyValues = StreamLanguage.define({
  startState: () => ({ key: true }),
  token(stream, state) {
    if (stream.eatSpace()) return null;
    if (stream.match('//')) {
      stream.skipToEnd();
      return 'comment';
    }
    if (stream.eat('{') || stream.eat('}')) {
      state.key = true;
      return 'brace';
    }
    if (!stream.match(/^"(?:\\.|[^"\\])*"/) && !stream.match(/^[^\s"{}]+/)) {
      stream.skipToEnd();
      return null;
    }
    const isKey = state.key;
    state.key = !isKey;
    if (isKey) return 'propertyName';
    return /^"?[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?"?$/i.test(stream.current()) ? 'number' : 'string';
  },
});
const braceColor = syntaxHighlighting(HighlightStyle.define([
  { tag: tags.brace, color: 'var(--editor-brace)' },
], { scope: keyValues }));

const highlighting = syntaxHighlighting(HighlightStyle.define([
  { tag: tags.propertyName, color: 'var(--editor-key)' },
  { tag: tags.string, color: 'var(--editor-string)' },
  { tag: [tags.number, tags.bool, tags.null, tags.keyword], color: 'var(--editor-value)' },
  { tag: tags.comment, color: 'var(--editor-muted)', fontStyle: 'italic' },
]));

const phrases = EditorState.phrases.of({
  'Fold line': '折叠行', 'Unfold line': '展开行', 'Folded lines': '已折叠行',
  'Unfolded lines': '已展开行', 'folded code': '已折叠内容', 'unfold': '展开', 'to': '至',
});

export function createPluginTextState(content: string, path: string, extensions: Extension = []) {
  const language = /\.json$/i.test(path) ? json() : /\.ya?ml$/i.test(path) ? yaml()
    : /\.(cfg|txt)$/i.test(path) && blockHeader.test(content) && content.includes('}')
      ? [textFolding, keyValues, braceColor] : textFolding;
  return EditorState.create({
    doc: content,
    extensions: [
      lineNumbers(), highlightActiveLineGutter(), foldGutter(), history(),
      language, highlighting, phrases, EditorView.lineWrapping,
      keymap.of([...historyKeymap, ...foldKeymap, ...defaultKeymap]),
      extensions,
    ],
  });
}
