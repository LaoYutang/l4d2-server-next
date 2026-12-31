<script setup lang="ts">
  import { computed, ref, watch } from 'vue';
  import { message } from 'ant-design-vue';
  import { api, type PluginConfigBackupCandidate } from '../services/api';

  const props = defineProps<{ open: boolean; pluginName: string }>();
  const emit = defineEmits<{ 'update:open': [open: boolean] }>();

  const candidates = ref<PluginConfigBackupCandidate[]>([]);
  const selectedKeys = ref<(string | number)[]>([]);
  const note = ref('');
  const loading = ref(false);
  const saving = ref(false);
  const errorMessage = ref('');
  let requestId = 0;

  const noteTooLong = computed(() => Array.from(note.value.trim()).length > 256);
  const rowKey = (item: PluginConfigBackupCandidate) => JSON.stringify([item.file_name, item.name]);
  const rowSelection = computed(() => ({
    selectedRowKeys: selectedKeys.value,
    onChange: (keys: (string | number)[]) => { selectedKeys.value = keys; },
  }));
  const columns = [
    { title: '配置项', key: 'setting', width: 260 },
    { title: '已保存值', dataIndex: 'value', key: 'value', width: 140 },
    { title: '原始值', dataIndex: 'baseline_value', key: 'baseline_value', width: 140 },
    { title: '状态', key: 'changed', width: 135 },
  ];

  const loadCandidates = async () => {
    const id = ++requestId;
    loading.value = true;
    errorMessage.value = '';
    try {
      const items = await api.getPluginConfigBackupCandidates(props.pluginName);
      if (id !== requestId) return;
      candidates.value = [...items].sort((a, b) => Number(b.changed) - Number(a.changed));
      selectedKeys.value = items.filter(item => item.changed).map(rowKey);
    } catch (error: any) {
      if (id === requestId) errorMessage.value = error.message;
    } finally {
      if (id === requestId) loading.value = false;
    }
  };

  const save = async () => {
    if (loading.value || saving.value || !selectedKeys.value.length || noteTooLong.value) return;
    const selected = new Set(selectedKeys.value);
    const items = candidates.value
      .filter(item => selected.has(rowKey(item)))
      .map(({ file_name, name }) => ({ file_name, name }));
    saving.value = true;
    try {
      const backup = await api.createPluginConfigBackup({
        plugin_name: props.pluginName,
        note: note.value.trim() || undefined,
        items,
      });
      message.success(`已备份 ${backup.item_count} 项配置`);
      emit('update:open', false);
    } catch (error: any) {
      message.error('创建配置备份失败：' + error.message);
    } finally {
      saving.value = false;
    }
  };

  watch(() => [props.open, props.pluginName], () => {
    if (props.open) {
      note.value = '';
      candidates.value = [];
      selectedKeys.value = [];
      void loadCandidates();
    } else {
      requestId++;
    }
  }, { immediate: true });
</script>

<template>
  <a-modal
    :open="open"
    :title="`${pluginName} — 备份配置`"
    width="min(860px, 95vw)"
    ok-text="创建备份"
    cancel-text="取消"
    :confirm-loading="saving"
    :ok-button-props="{ disabled: loading || !selectedKeys.length || noteTooLong }"
    :cancel-button-props="{ disabled: saving }"
    :closable="!saving"
    :keyboard="!saving"
    :mask-closable="false"
    @ok="save"
    @cancel="emit('update:open', false)"
  >
    <p class="mb-3 text-gray-600 dark:text-gray-300">
      这里只备份服务器上已保存的顶层标准 CFG 键值，默认选中已修改项。要同时备份原文配置和子目录预设，请使用整服备份。
    </p>
    <a-form layout="vertical">
      <a-form-item
        label="备注（选填）"
        html-for="plugin-backup-note"
        :validate-status="noteTooLong ? 'error' : undefined"
        :help="noteTooLong ? '最多 256 个字符' : undefined"
      >
        <a-input id="plugin-backup-note" v-model:value="note" :disabled="saving" />
      </a-form-item>
    </a-form>
    <div v-if="errorMessage" class="space-y-3">
      <a-alert type="error" show-icon :message="`读取配置失败：${errorMessage}`" />
      <a-button @click="loadCandidates">重新读取</a-button>
    </div>
    <template v-else>
      <a-table
        size="small"
        :columns="columns"
        :data-source="candidates"
        :row-key="rowKey"
        :row-selection="rowSelection"
        :loading="loading"
        :pagination="false"
        :scroll="{ x: 700, y: 330 }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'setting'">
            <div class="break-all" :title="record.description">{{ record.name }}</div>
            <div class="break-all text-xs text-gray-500 dark:text-gray-400">{{ record.file_name }}</div>
          </template>
          <span v-else-if="column.key === 'value'" class="whitespace-pre-wrap break-all">
            {{ record.value === '' ? '（空值）' : record.value }}
          </span>
          <span v-else-if="column.key === 'baseline_value'" class="whitespace-pre-wrap break-all">
            {{ record.baseline_value === '' ? '（空值）' : (record.baseline_value ?? '未知') }}
          </span>
          <template v-else-if="column.key === 'changed'">
            <a-tag v-if="record.changed" color="blue">已修改</a-tag>
            <span v-else>{{ record.baseline_value == null ? '原值未知' : '与原值相同' }}</span>
          </template>
        </template>
        <template #emptyText>没有可备份的配置项</template>
      </a-table>
      <p v-if="candidates.length" class="mt-3 mb-0 text-gray-600 dark:text-gray-300">
        已选择 {{ selectedKeys.length }} 项，共 {{ candidates.length }} 项
      </p>
    </template>
  </a-modal>
</template>
