<script setup lang="ts">
  import { computed, onBeforeUnmount, ref, watch } from 'vue';
  import { SearchOutlined } from '@ant-design/icons-vue';
  import {
    message,
    Modal as AModal,
    Spin as ASpin,
    Form as AForm,
    FormItem as AFormItem,
    Input as AInput,
    Button as AButton,
    Tag as ATag,
    Collapse as ACollapse,
    CollapsePanel as ACollapsePanel,
  } from 'ant-design-vue';
  import { api, type Plugin } from '../services/api';
  import { useAuthStore } from '../stores/auth';
  import PluginConfigBackupCreate from './PluginConfigBackupCreate.vue';

  const authStore = useAuthStore();

  interface CvarConfig {
    name: string;
    value: string;
    default: string;
    min: string;
    max: string;
    description: string;
  }

  interface PluginConfigFile {
    file_name: string;
    cvars: CvarConfig[];
  }

  const props = defineProps<{
    open: boolean;
    pluginName: string;
    pluginType: Plugin['type'];
  }>();

  const emit = defineEmits<{
    (e: 'update:open', value: boolean): void;
  }>();

  const loading = ref(false);
  const pluginConfigs = ref<PluginConfigFile[]>([]);
  const searchKeyword = ref('');
  const tempApplying = ref<Record<string, boolean>>({});
  const activeKey = ref<string>('');
  const backupCreateOpen = ref(false);
  const savedValues = ref(new Map<string, string>());
  const footerOperation = ref<'save' | 'save-and-exec' | null>(null);
  let configRequestId = 0;

  const execHelp = '保存全部已修改的配置，再按文件名顺序执行该插件的全部 CFG。操作期间的新编辑会保留为草稿。';
  const canBackUp = computed(() => authStore.isAdmin && ['sm', 'mix'].includes(props.pluginType));
  const configFileNames = computed(() => pluginConfigs.value.map(file => file.file_name).sort((a, b) => a.localeCompare(b)));
  const footerBusy = computed(() => loading.value || footerOperation.value !== null || backupCreateOpen.value);
  const configKey = (fileName: string, cvarName: string) => JSON.stringify([fileName, cvarName]);
  const hasDraft = (fileName: string, cvar: CvarConfig) =>
    savedValues.value.get(configKey(fileName, cvar.name)) !== cvar.value;
  const hasDrafts = computed(() => pluginConfigs.value.some(file => file.cvars.some(cvar => hasDraft(file.file_name, cvar))));

  const searchQuery = computed(() => searchKeyword.value.trim().toLowerCase());
  const filteredPluginConfigs = computed(() => {
    const query = searchQuery.value;
    if (!query) return pluginConfigs.value;

    return pluginConfigs.value
      .map((file) => ({
        ...file,
        cvars: file.cvars.filter(
          (cvar) =>
            cvar.name.toLowerCase().includes(query) ||
            cvar.description.toLowerCase().includes(query)
        ),
      }))
      .filter((file) => file.cvars.length > 0);
  });

  watch(filteredPluginConfigs, (files) => {
    const firstFile = files[0];
    if (searchQuery.value && firstFile && !files.some((file) => file.file_name === activeKey.value)) {
      activeKey.value = firstFile.file_name;
    }
  });

  const fetchConfigs = async () => {
    if (!props.pluginName) return;
    const id = ++configRequestId;
    loading.value = true;
    pluginConfigs.value = [];
    savedValues.value.clear();
    searchKeyword.value = '';
    activeKey.value = '';
    try {
      const configs: PluginConfigFile[] = await api.getPluginConfigs(props.pluginName);
      if (id !== configRequestId) return;
      const values = new Map<string, string>();
      for (const file of configs) {
        for (const cvar of file.cvars) {
          values.set(configKey(file.file_name, cvar.name), cvar.value);
        }
      }
      savedValues.value = values;
      pluginConfigs.value = configs;
      const [firstFile] = configs;
      if (configs.length === 1 && firstFile) {
        activeKey.value = firstFile.file_name;
      }
    } catch (error: any) {
      if (id === configRequestId) message.error('加载配置失败: ' + error.message);
    } finally {
      if (id === configRequestId) loading.value = false;
    }
  };

  const saveConfigs = async (andExecute = false) => {
    if (!props.open || !authStore.isAdmin || footerBusy.value) return;
    const filesToExecute = andExecute ? [...configFileNames.value] : [];
    if (andExecute ? filesToExecute.length === 0 : !hasDrafts.value) return;
    const id = configRequestId;
    const pluginName = props.pluginName;
    const isCurrentConfig = () => id === configRequestId && props.open && props.pluginName === pluginName && authStore.isAdmin;
    const pending = pluginConfigs.value
      .map(file => ({
        fileName: file.file_name,
        values: file.cvars
          .filter(cvar => hasDraft(file.file_name, cvar))
          .map(cvar => [cvar.name, cvar.value] as const),
      }))
      .filter(file => file.values.length > 0);
    const saveFailures: string[] = [];
    let saved = 0;
    footerOperation.value = andExecute ? 'save-and-exec' : 'save';
    try {
      for (const { fileName, values } of pending) {
        if (!isCurrentConfig()) return;
        try {
          await api.updatePluginConfig(fileName, Object.fromEntries(values));
          if (!isCurrentConfig()) return;
          for (const [name, value] of values) savedValues.value.set(configKey(fileName, name), value);
          saved += values.length;
        } catch (error: any) {
          saveFailures.push(`${fileName}（${error.message}）`);
        }
      }
      if (!isCurrentConfig()) return;
      if (saveFailures.length > 0) {
        const remaining = `以下文件保存失败，编辑已保留。${saveFailures.join('、')}${andExecute ? '。已跳过执行。' : ''}`;
        if (saved > 0) message.warning(`已保存 ${saved} 项。${remaining}`, 8);
        else message.error(remaining, 8);
        return;
      }
      if (!andExecute) {
        message.success(`已保存 ${saved} 项配置`);
        return;
      }

      const executionFailures: string[] = [];
      for (const fileName of filesToExecute) {
        if (!isCurrentConfig()) return;
        try {
          await api.execPluginConfig(pluginName, fileName);
        } catch (error: any) {
          executionFailures.push(`${fileName}（${error.message}）`);
        }
      }
      if (!isCurrentConfig()) return;
      const savedMessage = saved > 0 ? `已保存 ${saved} 项配置。` : '';
      const dispatched = filesToExecute.length - executionFailures.length;
      const sentMessage = `已发送执行指令（${dispatched} 份 CFG）`;
      if (executionFailures.length === 0) {
        message.success(`${savedMessage}${sentMessage}。`);
      } else {
        const failures = `${executionFailures.length} 份 CFG 执行失败。${executionFailures.join('、')}`;
        if (dispatched > 0) message.warning(`${savedMessage}${sentMessage}，${failures}`, 8);
        else message.error(`${savedMessage}${failures}`, 8);
      }
    } finally {
      footerOperation.value = null;
    }
  };

  const applyTempConfig = async (cvar: CvarConfig) => {
    tempApplying.value[cvar.name] = true;
    try {
      // Wrap value in quotes to handle spaces
      await api.sendRconCommand(`sm_cvar ${cvar.name} "${cvar.value}"`);
      message.success(`已临时应用 ${cvar.name}`);
    } catch (error: any) {
      message.error('应用失败: ' + error.message);
    } finally {
      tempApplying.value[cvar.name] = false;
    }
  };

  watch(
    () => [props.open, props.pluginName],
    () => {
      if (props.open) {
        void fetchConfigs();
      } else {
        configRequestId++;
        backupCreateOpen.value = false;
      }
    }
  );

  onBeforeUnmount(() => { configRequestId++; });

  const handleCancel = () => {
    if (footerOperation.value === null) emit('update:open', false);
  };
</script>

<template>
  <a-modal
    :open="open"
    width="min(800px, 95vw)"
    centered
    :footer="authStore.isAdmin ? undefined : null"
    :closable="footerOperation === null"
    :keyboard="footerOperation === null"
    :mask-closable="footerOperation === null"
    @cancel="handleCancel"
  >
    <template #title>
      <div class="me-8 truncate" :title="pluginName">配置插件: {{ pluginName }}</div>
    </template>

    <div v-if="loading" class="flex justify-center py-8">
      <a-spin />
    </div>
    <div
      v-else-if="!pluginConfigs || pluginConfigs.length === 0"
      class="text-center py-8 text-gray-500 dark:text-gray-400"
    >
      该插件没有找到可配置的文件，请确保插件已启用且生成了配置文件。
    </div>
    <div v-else class="flex flex-col gap-4" style="max-height: min(70dvh, calc(100dvh - 11rem))">
      <a-input
        v-model:value="searchKeyword"
        allow-clear
        class="shrink-0"
        placeholder="筛选变量名或注释"
        aria-label="筛选插件配置项"
      >
        <template #prefix><SearchOutlined /></template>
      </a-input>
      <div
        v-if="filteredPluginConfigs.length === 0"
        class="text-center py-8 text-gray-500 dark:text-gray-400"
      >
        未找到匹配的配置项
      </div>
      <a-collapse
        v-else
        v-model:activeKey="activeKey"
        class="min-h-0 overflow-y-auto overscroll-contain"
        accordion
      >
        <a-collapse-panel
          v-for="file in filteredPluginConfigs"
          :key="file.file_name"
          :header="`配置文件: ${file.file_name}`"
        >
          <a-form layout="vertical">
            <div
              v-for="cvar in file.cvars"
              :key="cvar.name"
              class="mb-4 p-3 sm:p-4 bg-gray-50 dark:bg-gray-800 rounded-lg border border-gray-100 dark:border-gray-700 hover:border-blue-100 dark:hover:border-blue-900 transition-colors"
            >
              <div class="flex flex-col sm:flex-row sm:justify-between sm:items-start mb-2 gap-2">
                <label
                  class="text-sm sm:text-base font-medium text-gray-800 dark:text-gray-200 break-all"
                  >{{ cvar.name }}</label
                >
                <div class="flex flex-wrap gap-1 shrink-0">
                  <a-tag v-if="authStore.isAdmin && hasDraft(file.file_name, cvar)" color="gold" class="mr-0">未保存</a-tag>
                  <a-tag v-if="cvar.default" color="blue" class="mr-0"
                    >Def: {{ cvar.default }}</a-tag
                  >
                  <a-tag v-if="cvar.min" color="orange" class="mr-0">Min: {{ cvar.min }}</a-tag>
                  <a-tag v-if="cvar.max" color="red" class="mr-0">Max: {{ cvar.max }}</a-tag>
                </div>
              </div>

              <div
                v-if="cvar.description"
                class="mb-3 text-xs sm:text-sm text-gray-500 dark:text-gray-400 whitespace-pre-wrap bg-white dark:bg-gray-900 p-2 rounded border border-gray-100 dark:border-gray-700"
              >
                {{ cvar.description }}
              </div>

              <a-form-item class="mb-0">
                <div class="flex flex-col sm:flex-row gap-2">
                  <a-input v-model:value="cvar.value" :aria-label="cvar.name" class="flex-1" />
                  <div class="flex gap-2 justify-end sm:justify-start shrink-0">
                    <a-button
                      class="flex-1 sm:flex-none"
                      :loading="tempApplying[cvar.name]"
                      @click="applyTempConfig(cvar)"
                    >
                      临时设置
                    </a-button>
                  </div>
                </div>
              </a-form-item>
            </div>
          </a-form>
        </a-collapse-panel>
      </a-collapse>
    </div>

    <template #footer>
      <div v-if="authStore.isAdmin" class="flex flex-wrap items-center gap-2">
        <a-button v-if="canBackUp" :disabled="footerBusy || !pluginConfigs.length" @click="backupCreateOpen = true">
          备份配置
        </a-button>
        <div class="ms-auto flex items-center gap-2">
          <span id="plugin-config-exec-help" class="sr-only">{{ execHelp }}</span>
          <a-button
            :loading="footerOperation === 'save'"
            :disabled="footerBusy || !hasDrafts"
            @click="saveConfigs()"
          >保存</a-button>
          <a-button
            type="primary"
            class="!ms-0"
            :title="execHelp"
            aria-describedby="plugin-config-exec-help"
            :loading="footerOperation === 'save-and-exec'"
            :disabled="footerBusy || !configFileNames.length"
            @click="saveConfigs(true)"
          >保存并执行</a-button>
        </div>
      </div>
    </template>
  </a-modal>

  <PluginConfigBackupCreate v-if="canBackUp" v-model:open="backupCreateOpen" :plugin-name="pluginName" />
</template>
