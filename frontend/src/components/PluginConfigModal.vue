<script setup lang="ts">
  import { computed, defineAsyncComponent, onBeforeUnmount, ref, watch } from 'vue';
  import { FullscreenExitOutlined, FullscreenOutlined, SearchOutlined } from '@ant-design/icons-vue';
  import { message, Modal } from 'ant-design-vue';
  import { api, ApiRequestError, type Plugin, type PluginConfigFile, type TextConfigDocument, type TextConfigFile } from '../services/api';
  import { useAuthStore } from '../stores/auth';
  import { useThemeStore } from '../stores/theme';
  import PluginConfigBackupCreate from './PluginConfigBackupCreate.vue';

  const props = defineProps<{
    open: boolean;
    pluginName: string;
    pluginType: Plugin['type'];
    configAccess: Plugin['config_access'];
  }>();
  const emit = defineEmits<{ 'update:open': [open: boolean] }>();
  const authStore = useAuthStore();
  const theme = useThemeStore();
  const maximized = ref(false);
  const sizeAction = computed(() => maximized.value ? '还原窗口' : '全屏显示');
  const simpleEditor = ref(false);
  const TextEditor = defineAsyncComponent(async () => {
    try {
      return (await import('./PluginTextEditor.vue')).default;
    } catch {
      simpleEditor.value = true;
      return () => null;
    }
  });

  type CvarConfig = PluginConfigFile['cvars'][number];
  const keyValueFile = (file: PluginConfigFile) => ({ ...file, mode: 'kv' as const, conflict: false });
  type TextFile = TextConfigFile & {
    mode: 'text';
    document?: TextConfigDocument;
    draft?: string;
    conflict: boolean;
  };
  type ConfigFile = ReturnType<typeof keyValueFile> | TextFile;

  const files = ref<ConfigFile[]>([]);
  const selectedPath = ref('');
  const searchKeyword = ref('');
  const loading = ref(false);
  const reading = ref(false);
  const pluginConfigs = computed(() => files.value.filter((file): file is ReturnType<typeof keyValueFile> => file.mode === 'kv'));
  const tempApplying = ref<Record<string, boolean>>({});
  const savedValues = ref(new Map<string, string>());
  const footerOperation = ref<'save' | 'save-and-exec' | null>(null);
  const saving = computed(() => footerOperation.value !== null);
  const error = ref('');
  const backupCreateOpen = ref(false);
  let configRequestId = 0;
  const canManage = computed(() => authStore.isAuthenticated && authStore.isAdmin && props.configAccess === 'manage');
  const canView = computed(() => canManage.value || (authStore.isAuthenticated && !authStore.isAdmin &&
    !authStore.isMapUploader && props.configAccess === 'temporary' && props.pluginType !== 'nut'));
  const current = (id: number) => id === configRequestId && props.open && canView.value;
  const canReadConfig = (file: PluginConfigFile) => canManage.value ||
    (/^[^/\\]+\.cfg$/i.test(file.file_name) && file.path.toLowerCase() === 'cfg/sourcemod/' + file.file_name.toLowerCase());
  const canBackUp = computed(() => canManage.value && ['sm', 'mix'].includes(props.pluginType) &&
    files.value.some(file => file.mode === 'kv' && !file.file_name.includes('/')));
  const configKey = (fileName: string, cvarName: string) => JSON.stringify([fileName, cvarName]);
  const hasDraft = (fileName: string, cvar: CvarConfig) =>
    canManage.value && savedValues.value.get(configKey(fileName, cvar.name)) !== cvar.value;
  const dirty = (file: ConfigFile) => file.mode === 'kv'
    ? file.cvars.some(cvar => hasDraft(file.path, cvar))
    : file.draft !== file.document?.content;
  const drafts = computed(() => files.value.filter(dirty));
  const footerBusy = computed(() => loading.value || footerOperation.value !== null || backupCreateOpen.value);
  const query = computed(() => searchKeyword.value.trim().toLowerCase());
  const matches = (file: ConfigFile) => file.path.toLowerCase().includes(query.value);
  const matchesCvar = (cvar: PluginConfigFile['cvars'][number]) =>
    cvar.name.toLowerCase().includes(query.value) || cvar.description.toLowerCase().includes(query.value);
  const filtered = computed(() => files.value.filter(file =>
    matches(file) || (file.mode === 'kv' && file.cvars.some(matchesCvar))));
  const active = computed(() => filtered.value.find(file => file.path === selectedPath.value) ?? filtered.value[0]);
  const rows = computed(() => {
    const file = active.value;
    if (file?.mode !== 'kv') return [];
    return matches(file) ? file.cvars : file.cvars.filter(matchesCvar);
  });
  const canExecute = computed(() => canManage.value && active.value?.mode === 'kv' && active.value.executable === true);
  const execHelp = '只保存并执行当前文件。没有改动时，直接执行已保存的配置。';
  const group = (file: ConfigFile) => file.mode === 'kv' ? 0 :
    /\.cfg$/i.test(file.path) ? 1 : /\.txt$/i.test(file.path) ? 3 : 2;
  const byPath = (a: ConfigFile, b: ConfigFile) => group(a) - group(b) ||
    (a.path < b.path ? -1 : a.path > b.path ? 1 : 0);
  const shared = (file: TextConfigFile) => file.editable === false && !!file.shared_by?.length;
  const readable = (file: TextConfigFile) => file.editable || shared(file);
  const label = (file: ConfigFile) => file.mode === 'kv' ? '键值' :
    shared(file) ? '共享只读' : file.editable ? '原文' : '受限';
  const options = computed(() => filtered.value.map(file => ({
    value: file.path,
    label: (file.conflict ? '冲突 · ' : dirty(file) ? '● ' : file.mode === 'text' && shared(file) ? '共享只读 · ' : '') + file.path,
  })));

  const textDraft = computed({
    get: () => active.value?.mode === 'text' ? active.value.draft ?? '' : '',
    set(value: string) {
      const file = active.value;
      if (canManage.value && file?.mode === 'text' && file.editable && file.document && !saving.value) file.draft = value;
    },
  });

  // 两种编辑器都用 LF 比较草稿和基准，保存时由服务端按原文件还原换行。
  const setDocument = (file: TextFile, doc: TextConfigDocument) => {
    // 列表和正文之间归属可能改变。可降为共享只读，恢复编辑权限需重新读取列表。
    if (doc.path !== file.path || !readable(doc) || (!file.editable && doc.editable)) {
      throw new Error('文件或访问权限已变化，请重新读取。');
    }
    if (shared(doc)) {
      file.editable = false;
      file.shared_by = doc.shared_by;
      file.error = doc.error || file.error;
    }
    file.draft = doc.content.replace(/\r\n?/g, '\n');
    file.document = { ...doc, content: file.draft };
  };

  // 只读取当前原文，切换文件后忽略旧请求。未打开的文件无需下载正文。
  watch(active, async (file, _, onCleanup) => {
    const id = configRequestId;
    let stale = false;
    onCleanup(() => { stale = true; });
    reading.value = false;
    error.value = '';
    if (!current(id) || !canManage.value || file?.mode !== 'text' || !readable(file) || file.document) return;
    reading.value = true;
    try {
      const doc = await api.readPluginTextConfig(props.pluginName, file.path);
      if (stale || !current(id)) return;
      setDocument(file, doc);
    } catch (e: any) {
      if (!stale && current(id)) error.value = e.message || '读取文件失败';
    } finally {
      if (!stale && current(id)) reading.value = false;
    }
  });

  const fetchConfigs = async (target?: ConfigFile) => {
    const id = configRequestId;
    if (!current(id)) return;
    loading.value = true;
    error.value = '';
    try {
      const args: [string, string?] = target ? [props.pluginName, target.path] : [props.pluginName];
      const [allConfigs, texts] = await Promise.all([
        props.pluginType === 'nut' ? [] : api.getPluginConfigs(...args),
        canManage.value ? api.listPluginTextConfigs(...args) : [],
      ]);
      if (!current(id) || (target && active.value !== target)) return;
      const configs = allConfigs.filter(canReadConfig);
      // 两次读取期间文件可能改变模式，同一路径不可出现两个编辑器。
      const available = new Map<string, ConfigFile>();
      for (const file of configs) available.set(file.path, keyValueFile(file));
      for (const file of texts) {
        if (available.has(file.path)) throw new Error('配置类型已变化，请重新读取。');
        available.set(file.path, { ...file, mode: 'text', conflict: false });
      }
      for (const file of configs) {
        if (target && target.path !== file.path) continue;
        for (const cvar of file.cvars) {
          savedValues.value.set(configKey(file.path, cvar.name), cvar.value);
        }
      }
      if (target) {
        const updated = available.get(target.path);
        if (!updated) throw new Error('当前文件已移除或不再可编辑，请重新打开配置。');
        // 正文读取成功后再替换旧文件，避免重读失败时丢失草稿。
        if (updated.mode === 'text' && readable(updated)) {
          const doc = await api.readPluginTextConfig(props.pluginName, updated.path);
          if (!current(id) || active.value !== target) return;
          setDocument(updated, doc);
        }
        if (updated.mode === 'text' && !updated.editable && dirty(target)) {
          target.conflict = true;
          throw new Error(updated.error || '当前文件不再可编辑，草稿已保留。');
        }
        selectedPath.value = target.path;
        files.value = files.value.map(file => file === target ? updated : file).sort(byPath);
      } else {
        files.value = [...available.values()].sort(byPath);
      }
    } catch (e: any) {
      if (current(id) && (!target || active.value === target)) error.value = e.message || '加载配置失败';
    } finally {
      if (current(id)) loading.value = false;
    }
  };

  const reload = () => {
    const file = active.value;
    const id = configRequestId;
    if (footerBusy.value || !current(id)) return;
    if (file && dirty(file)) {
      Modal.confirm({
        title: '重新读取此文件？',
        content: '此文件未保存的草稿将被服务器上的最新内容替换，其他文件的草稿会保留。',
        okText: '重新读取', cancelText: '保留草稿',
        onOk: () => current(id) && fetchConfigs(file),
      });
    } else if (file || !files.value.length) {
      void fetchConfigs(file);
    }
  };

  const saveText = async (file: TextFile) => {
    if (!canManage.value || !file.editable || !file.document || file.draft === undefined || !dirty(file)) return;
    const id = configRequestId;
    footerOperation.value = 'save';
    error.value = '';
    try {
      const document = await api.updatePluginTextConfig(props.pluginName, file.path, file.draft, file.document.revision);
      if (!current(id)) return;
      setDocument(file, document);
      message.success('已保存当前文件，未执行任何命令。');
      // 特殊 CFG 可能已变为标准键值文件，只刷新该路径。
      if (props.pluginType !== 'nut' && /^cfg\/sourcemod\/.+\.cfg$/i.test(file.path)) await fetchConfigs(file);
    } catch (e: any) {
      if (!current(id)) return;
      if (e instanceof ApiRequestError && e.status === 409) file.conflict = true;
      else error.value = e.message || '保存失败，草稿已保留';
    } finally {
      if (current(id)) footerOperation.value = null;
    }
  };

  const saveConfigs = async (andExecute = false) => {
    const id = configRequestId;
    const pluginName = props.pluginName;
    const file = active.value;
    if (!current(id) || !canManage.value || footerBusy.value || !file || file.conflict) return;
    if (andExecute && !canExecute.value) return;
    if (file.mode === 'text') return saveText(file);

    // 保存当前文件的全部改动（含筛选隐藏项），请求发出后的新编辑保留为草稿。
    const values = file.cvars
      .filter(cvar => hasDraft(file.path, cvar))
      .map(cvar => [cvar.name, cvar.value] as const);
    if (!andExecute && !values.length) return;
    footerOperation.value = andExecute ? 'save-and-exec' : 'save';
    error.value = '';
    let savedMessage = '';
    try {
      if (values.length) {
        try {
          const result = await api.updatePluginConfig(pluginName, file.path, Object.fromEntries(values), file.revision);
          if (!current(id)) return;
          file.revision = result.revision;
          file.executable = result.executable;
          for (const [name, value] of values) savedValues.value.set(configKey(file.path, name), value);
          savedMessage = `已保存 ${values.length} 项配置。`;
        } catch (e: any) {
          if (!current(id)) return;
          if (e instanceof ApiRequestError && e.status === 409) file.conflict = true;
          message.error(`保存失败，编辑已保留。${e.message}${andExecute ? '。已跳过执行。' : ''}`, 8);
          return;
        }
      }
      if (!andExecute) {
        message.success(`已保存 ${values.length} 项配置`);
        return;
      }
      if (!canManage.value || active.value !== file || props.pluginName !== pluginName) return;
      try {
        if (!file.executable) throw new Error('配置已不符合执行条件');
        await api.execPluginConfig(pluginName, file.file_name, file.revision);
        if (current(id)) message.success(`${savedMessage}已发送执行指令（1 份 CFG）。`);
      } catch (e: any) {
        if (!current(id)) return;
        if (e instanceof ApiRequestError && e.status === 409) file.conflict = true;
        message.error(`${savedMessage}执行失败。${file.file_name}（${e.message}）`, 8);
      }
    } finally {
      if (current(id)) footerOperation.value = null;
    }
  };

  const applyTempConfig = async (cvar: CvarConfig) => {
    const file = active.value;
    if (!props.open || !canView.value || file?.mode !== 'kv' || !canReadConfig(file) ||
      file.conflict || !file.cvars.includes(cvar)) return;
    const pluginName = props.pluginName;
    const id = configRequestId;
    const key = configKey(file.path, cvar.name);
    tempApplying.value[key] = true;
    try {
      // Wrap value in quotes to handle spaces
      await api.sendRconCommand(`sm_cvar ${cvar.name} "${cvar.value}"`, {
        plugin_name: pluginName, path: file.path, expected_revision: file.revision,
      });
      if (current(id)) message.success(`已临时应用 ${cvar.name}`);
    } catch (error: any) {
      if (!current(id)) return;
      if (error instanceof ApiRequestError && error.status === 409) file.conflict = true;
      message.error('应用失败: ' + error.message);
    } finally {
      if (current(id)) delete tempApplying.value[key];
    }
  };

  const close = () => {
    if (saving.value) return;
    const id = configRequestId;
    const finish = () => { if (current(id)) emit('update:open', false); };
    if (!drafts.value.length) return finish();
    Modal.confirm({
      title: '关闭配置编辑器？', content: `将丢弃 ${drafts.value.length} 个文件的未保存草稿。`,
      okText: '丢弃并关闭', cancelText: '继续编辑', onOk: finish,
    });
  };

  watch(() => [props.open, props.pluginName, props.pluginType, props.configAccess, authStore.role, canView.value], () => {
    configRequestId++;
    maximized.value = false;
    files.value = [];
    searchKeyword.value = selectedPath.value = error.value = '';
    loading.value = reading.value = backupCreateOpen.value = false;
    footerOperation.value = null;
    tempApplying.value = {};
    savedValues.value.clear();
    if (props.pluginName && current(configRequestId)) void fetchConfigs();
  }, { immediate: true });

  onBeforeUnmount(() => { configRequestId++; });
</script>


<template>
  <a-modal
    :open="open && canView" :footer="null"
    :width="maximized ? '100%' : 'min(1040px, 96vw)'" :centered="!maximized"
    :wrap-class-name="maximized ? 'plugin-config-maximized' : undefined"
    :closable="!saving" :keyboard="!saving" :mask-closable="false" @cancel="close"
  >
    <template #title>
      <div class="me-8 flex min-w-0 items-center gap-1">
        <span class="truncate" :title="pluginName">插件配置 · {{ pluginName }}</span>
        <a-tooltip :title="sizeAction">
          <button
            type="button" :aria-label="sizeAction" :aria-pressed="maximized" @click="maximized = !maximized"
            class="inline-flex size-7 shrink-0 cursor-pointer items-center justify-center rounded text-gray-500 hover:bg-gray-100 hover:text-blue-600 dark:text-gray-400 dark:hover:bg-gray-700 dark:hover:text-blue-300"
          >
            <FullscreenExitOutlined v-if="maximized" />
            <FullscreenOutlined v-else />
          </button>
        </a-tooltip>
      </div>
    </template>
    <div v-if="!files.length" class="py-8 text-center">
      <a-spin v-if="loading" />
      <a-alert v-else-if="error" type="error" show-icon :message="error" />
      <a-empty v-else description="暂无可配置的文件，请确认插件已启用并生成了配置。" />
      <a-button v-if="!loading" class="mt-3" @click="reload">重新读取</a-button>
    </div>
    <div v-else class="flex flex-col md:flex-row gap-4 pt-2" :style="{ height: maximized ? '100%' : 'min(70dvh, 640px)' }">
      <nav
        aria-label="配置文件"
        class="flex flex-wrap md:flex-nowrap md:flex-col gap-3 min-h-0 shrink-0 pb-3 border-b md:w-[31%] md:pe-4 md:pb-0 md:border-b-0 md:border-e border-gray-200 dark:border-gray-700"
      >
        <a-input
          v-model:value="searchKeyword" :disabled="footerBusy" allow-clear aria-label="筛选插件配置"
          class="basis-full md:basis-auto shrink-0"
          :placeholder="pluginConfigs.length ? '筛选文件路径、变量名或注释' : '筛选文件路径'"
        >
          <template #prefix><SearchOutlined /></template>
        </a-input>
        <a-select
          v-if="files.length > 1" class="md:!hidden min-w-0 flex-1"
          :value="active?.path" :options="options" :disabled="footerBusy" show-search aria-label="配置文件"
          @change="(value: any) => selectedPath = String(value)"
        />
        <div class="hidden md:block min-h-0 flex-1 overflow-y-auto overscroll-contain">
          <div class="px-3 pb-2 text-xs text-gray-500 dark:text-gray-400">配置文件（{{ filtered.length }}）<span v-if="drafts.length" class="ms-1 text-amber-600 dark:text-amber-400">{{ drafts.length }} 个未保存</span></div>
          <button
            v-for="file in filtered" :key="file.path" :title="file.path" type="button" :disabled="footerBusy"
            :aria-current="active?.path === file.path ? 'true' : undefined"
            class="block w-full text-left rounded-md px-3 py-1.5 cursor-pointer transition-colors"
            :class="active?.path === file.path
              ? 'bg-blue-50 text-blue-700 dark:bg-blue-900/40 dark:text-blue-300'
              : 'hover:bg-gray-50 dark:hover:bg-gray-700'"
            @click="selectedPath = file.path"
          >
            <span class="flex items-center gap-1">
              <span class="font-medium break-all">{{ file.path.split('/').pop() }}</span>
              <span v-if="file.conflict" class="text-xs text-red-500 shrink-0">冲突</span>
              <span v-else-if="dirty(file)" class="text-amber-500" aria-label="未保存">●</span>
              <span class="ms-auto shrink-0 text-xs" :class="file.mode === 'kv' ? 'text-blue-600 dark:text-blue-300' : 'text-gray-500 dark:text-gray-400'">
                {{ label(file) }}
              </span>
            </span>
            <span class="block text-xs text-gray-500 dark:text-gray-400 break-all mt-0.5">
              {{ file.path.slice(0, file.path.lastIndexOf('/') + 1) || './' }}
            </span>
          </button>
        </div>
        <div v-if="canBackUp" class="md:border-t md:pt-3 border-gray-200 dark:border-gray-700">
          <a-button :disabled="footerBusy" class="md:w-full" @click="backupCreateOpen = true">备份键值配置</a-button>
        </div>
      </nav>
      <div v-if="!active" class="flex-1 py-8 text-center text-gray-500 dark:text-gray-400">未找到匹配的配置项</div>
      <section v-else :key="active.path" class="min-w-0 min-h-0 flex-1 flex flex-col">
        <div class="min-h-0 flex-1 flex flex-col gap-3 overflow-y-auto overscroll-contain pe-1">
          <div>
            <div class="flex flex-wrap items-center gap-2">
              <a-tag :color="active.mode === 'kv' ? 'blue' : undefined" class="!me-0">
                {{ !canManage ? '仅临时设置' : active.mode === 'kv' ? '键值编辑' : shared(active) ? '共享只读' : active.editable ? '原文 · 仅保存' : '不可编辑' }}
              </a-tag>
              <span class="font-medium break-all">{{ active.path }}</span>
              <span v-if="active.mode === 'kv'" class="text-xs text-gray-500 dark:text-gray-400">{{ rows.length }} 项</span>
              <span v-else-if="active.document" class="text-xs text-gray-500 dark:text-gray-400">
                {{ active.document.encoding.toUpperCase() }} {{ active.document.newline.toUpperCase() }}
                {{ active.document.bom ? 'BOM' : '' }}
              </span>
              <a-tag v-if="dirty(active)" color="gold">未保存</a-tag>
            </div>
            <p v-if="active.mode === 'kv'" class="!mt-2 !mb-0 text-xs text-gray-500 dark:text-gray-400">
              <span v-if="active.file_name.includes('/')">子目录预设。</span>
              临时设置只发送当前项，不写入文件。<span v-if="canExecute">{{ execHelp }}</span>
            </p>
            <p v-else-if="active.editable" class="!mt-2 !mb-0 text-xs text-gray-500 dark:text-gray-400">
              原文只保存文件，不临时设置或执行命令。生效时间由插件决定。
            </p>
          </div>
          <a-alert v-if="error" type="error" show-icon :message="error" />
          <a-alert
            v-if="active.conflict" type="warning" show-icon
            :message="canManage ? '服务器上的配置已变化，草稿已保留。请复制需要保留的内容，再重新读取当前文件。' : '服务器上的配置已变化，请重新读取当前文件。'"
          />
          <div v-if="loading || reading" class="py-8 text-center"><a-spin /></div>
          <template v-else-if="active.mode === 'text'">
            <a-alert
              v-if="!active.editable" type="warning" show-icon
              :message="active.error || (shared(active) ? '共享配置仅供查看和复制。' : '此文件不可编辑')"
              :description="shared(active) ? '其他使用此文件的插件有 ' + active.shared_by?.join('、') : undefined"
              class="shrink-0 break-all"
            />
            <template v-if="active.document && active.draft !== undefined && readable(active)">
              <TextEditor
                v-if="!simpleEditor" :key="active.document.revision"
                v-model="textDraft" :path="active.path" :dark="theme.isDark" :disabled="saving" :readonly="!active.editable"
              />
              <a-textarea
                v-else v-model:value="textDraft"
                :readonly="saving || !active.editable" :spellcheck="false" aria-label="配置全文" :maxlength="524288"
                class="flex-1 !min-h-36 !resize-none !font-mono !leading-relaxed" style="tab-size: 4"
              />
            </template>
          </template>
          <div
            v-else v-for="cvar in rows" :key="cvar.name"
            class="border-t border-gray-100 dark:border-gray-700 pt-3"
          >
            <div class="flex items-center flex-wrap gap-1.5">
              <span class="font-mono font-medium break-all me-auto">{{ cvar.name }}</span>
              <a-tag v-if="hasDraft(active.path, cvar)" color="gold" class="!me-0">未保存</a-tag>
              <a-tag v-if="cvar.default" class="!me-0 !whitespace-normal break-all">默认 {{ cvar.default }}</a-tag>
              <a-tag v-if="cvar.min" class="!me-0">最小 {{ cvar.min }}</a-tag>
              <a-tag v-if="cvar.max" class="!me-0">最大 {{ cvar.max }}</a-tag>
            </div>
            <div v-if="cvar.description" class="mt-1 text-gray-500 dark:text-gray-400 whitespace-pre-wrap break-words">{{ cvar.description }}</div>
            <div class="flex flex-col sm:flex-row gap-2 mt-2">
              <a-input v-model:value="cvar.value" :aria-label="cvar.name" class="flex-1" />
              <div class="flex gap-2 justify-end sm:justify-start shrink-0">
                <a-button
                  class="flex-1 sm:flex-none"
                  :disabled="active.conflict"
                  :loading="tempApplying[configKey(active.path, cvar.name)]"
                  @click="applyTempConfig(cvar)"
                >
                  临时设置
                </a-button>
              </div>
            </div>
          </div>
        </div>
        <div
          role="group" aria-label="当前文件操作"
          class="flex flex-wrap justify-end gap-2 mt-3 pt-3 border-t border-gray-200 dark:border-gray-700"
        >
          <a-button :disabled="footerBusy || reading" @click="reload">重新读取</a-button>
          <a-button
            v-if="canManage && (active.mode === 'kv' || active.editable)"
            :type="canExecute ? 'default' : 'primary'" :loading="footerOperation === 'save'"
            :disabled="footerBusy || reading || active.conflict || !dirty(active)" @click="saveConfigs()"
          >保存</a-button>
          <a-button
            v-if="canExecute" type="primary" :title="execHelp"
            :loading="footerOperation === 'save-and-exec'" :disabled="footerBusy || active.conflict"
            @click="saveConfigs(true)"
          >保存并执行</a-button>
        </div>
      </section>
    </div>
  </a-modal>

  <PluginConfigBackupCreate v-if="canBackUp" v-model:open="backupCreateOpen" :plugin-name="pluginName" />
</template>

<style scoped>
  :global(.plugin-config-maximized .ant-modal) {
    top: 0;
    max-width: none;
    margin: 0;
    padding: 0;
  }

  :global(.plugin-config-maximized .ant-modal-content) {
    display: flex;
    flex-direction: column;
    height: 100dvh;
    border-radius: 0;
  }

  :global(.plugin-config-maximized .ant-modal-body) {
    flex: 1;
    min-height: 0;
  }
</style>
