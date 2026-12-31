<script setup lang="ts">
  import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
  import { Compartment, EditorState } from '@codemirror/state';
  import { EditorView } from '@codemirror/view';
  import { redo, redoDepth, undo, undoDepth } from '@codemirror/commands';
  import { RedoOutlined, UndoOutlined } from '@ant-design/icons-vue';
  import { createPluginTextState } from './pluginTextEditor';

  const props = withDefaults(defineProps<{
    modelValue: string;
    path: string;
    dark: boolean;
    disabled: boolean;
    readonly?: boolean;
    ariaLabel?: string;
  }>(), { ariaLabel: '配置全文' });
  const emit = defineEmits<{ 'update:modelValue': [content: string] }>();

  const host = ref<HTMLDivElement>();
  const fallback = ref(false);
  const canUndo = ref(false);
  const canRedo = ref(false);
  const locked = computed(() => props.readonly || props.disabled);
  const fallbackText = computed({
    get: () => props.modelValue,
    set: value => { if (!locked.value) emit('update:modelValue', value); },
  });

  // 不将 EditorView 放入响应式对象，避免代理编辑器内部状态。
  let view: EditorView | undefined;
  const settings = new Compartment();
  const options = () => [
    EditorView.darkTheme.of(props.dark),
    EditorState.readOnly.of(locked.value),
    EditorView.editable.of(!locked.value),
    EditorView.contentAttributes.of({
      'aria-label': props.ariaLabel, 'aria-readonly': String(locked.value), tabindex: '0',
      spellcheck: 'false', autocapitalize: 'off', autocorrect: 'off',
    }),
  ];

  const newState = () => createPluginTextState(props.modelValue, props.path, [
    settings.of(options()),
    EditorView.updateListener.of(update => {
      if (!update.docChanged || locked.value) return;
      canUndo.value = undoDepth(update.state) > 0;
      canRedo.value = redoDepth(update.state) > 0;
      emit('update:modelValue', update.state.doc.toString());
    }),
  ]);

  const dispose = () => {
    view?.destroy();
    view = undefined;
  };
  const useTextarea = () => {
    fallback.value = true;
    dispose();
  };

  onMounted(() => {
    try {
      view = new EditorView({ state: newState(), parent: host.value });
    } catch {
      useTextarea();
    }
  });
  onBeforeUnmount(dispose);

  watch(() => [props.dark, locked.value, props.ariaLabel], () => {
    if (!view) return;
    try {
      view.dispatch({ effects: settings.reconfigure(options()) });
    } catch {
      useTextarea();
    }
  });
  watch([() => props.path, () => props.modelValue], ([path, content], [previousPath]) => {
    if (!view || (path === previousPath && view.state.doc.toString() === content)) return;
    // 仅在切换文件或外部替换正文时清空历史。输入回传不能打断中文输入法。
    try {
      view.setState(newState());
      canUndo.value = canRedo.value = false;
    } catch {
      useTextarea();
    }
  });

  const runHistory = (command: typeof undo) => {
    if (!view || locked.value || view.composing) return;
    command(view);
    view.focus();
  };
  const handleKeydown = (event: KeyboardEvent) => {
    if (event.key === 'Escape' && (event.isComposing || view?.composing)) event.stopPropagation();
  };
</script>

<template>
  <div
    class="plugin-text-editor min-w-0 flex-1 flex flex-col overflow-hidden rounded-md"
    :class="{ 'is-dark': dark }" @keydown.capture="handleKeydown"
  >
    <template v-if="fallback">
      <p role="status" class="!m-0 px-3 py-1 text-xs">代码编辑器加载失败，已切换到纯文本编辑。</p>
      <textarea
        v-model="fallbackText" :aria-label="ariaLabel" :readonly="locked" :spellcheck="false"
        class="w-full flex-1 min-h-0 px-3 py-2 resize-none font-mono leading-relaxed"
      />
    </template>
    <template v-else>
      <div v-if="!readonly" role="group" aria-label="原文编辑工具" class="editor-toolbar flex flex-wrap items-center gap-1">
        <button type="button" title="撤销 (Ctrl+Z)" :disabled="disabled || !canUndo" @click="runHistory(undo)">
          <UndoOutlined /> 撤销
        </button>
        <button type="button" title="重做 (Ctrl+Y)" :disabled="disabled || !canRedo" @click="runHistory(redo)">
          <RedoOutlined /> 重做
        </button>
      </div>
      <div ref="host" class="min-h-0 flex-1" />
    </template>
  </div>
</template>

<style scoped>
  .plugin-text-editor {
    --editor-border: #d9dfe8;
    --editor-sidebar: #f8fafc;
    --editor-muted: #64748b;
    --editor-active: #dbeafe;
    --editor-key: #1d4ed8;
    --editor-brace: #b45309;
    --editor-value: #9333ad;
    --editor-string: #08724d;
    background: #fff;
    color: #1e293b;
    border: 1px solid var(--editor-border);
    min-height: 12rem;
  }
  .plugin-text-editor.is-dark {
    --editor-border: #475569;
    --editor-sidebar: #192436;
    --editor-muted: #a1b1c8;
    --editor-active: #233d60;
    --editor-key: #93c5fd;
    --editor-brace: #fbbf24;
    --editor-value: #e0b4ff;
    --editor-string: #6ee7b7;
    background: #0f172a;
    color: #e2e8f0;
  }
  .plugin-text-editor:focus-within { border-color: #4096ff; }
  .editor-toolbar { background: var(--editor-sidebar); border-bottom: 1px solid var(--editor-border); padding: 3px 6px; }
  .editor-toolbar button {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 4px 7px;
    font-size: 13px;
    border-radius: 4px;
    cursor: pointer;
  }
  .editor-toolbar button:hover:enabled { background: var(--editor-active); }
  .editor-toolbar button:disabled { color: var(--editor-muted); opacity: .65; cursor: default; }
  .plugin-text-editor :deep(.cm-editor) { height: 100%; outline: none; }
  .plugin-text-editor :deep(.cm-scroller) {
    font-family: ui-monospace, Consolas, monospace;
    line-height: 1.65;
    overscroll-behavior: contain;
  }
  .plugin-text-editor :deep(.cm-gutters) {
    background: var(--editor-sidebar);
    border-color: var(--editor-border);
    color: var(--editor-muted);
  }
  .plugin-text-editor :deep(.cm-activeLineGutter) { background: var(--editor-active); color: var(--editor-key); }
  .plugin-text-editor :deep(.cm-content[aria-readonly="true"]) { user-select: text; }
  @media (pointer: coarse) {
    .editor-toolbar button { min-height: 34px; }
    .plugin-text-editor :deep(.cm-content) { font-size: 16px; }
    .plugin-text-editor :deep(.cm-foldGutter span) { padding: 0 6px; }
  }
</style>
