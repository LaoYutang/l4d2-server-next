<script setup lang="ts">
  import { computed, ref, watch } from 'vue';
  import { message } from 'ant-design-vue';
  import {
    api,
    ApiRequestError,
    type PluginConfigBackupPreview,
    type PluginConfigBackupPreviewItem,
    type PluginConfigBackupSummary,
    type PluginConfigBackupTargetRef,
  } from '../services/api';

  const props = defineProps<{
    backup: PluginConfigBackupSummary | null;
    target: PluginConfigBackupTargetRef | null;
  }>();
  const emit = defineEmits<{
    close: [];
  }>();

  const preview = ref<PluginConfigBackupPreview | null>(null);
  const loading = ref(false);
  const applying = ref(false);
  const errorMessage = ref('');
  let requestId = 0;

  const targetPlugin = computed(() => preview.value?.target ?? props.target);
  const readyCount = computed(() => preview.value?.items.filter(item => item.status === 'ready').length ?? 0);
  const statusLabels: Record<PluginConfigBackupPreviewItem['status'], { label: string; color: string }> = {
    ready: { label: '可应用', color: 'blue' },
    same: { label: '值相同', color: 'default' },
    missing: { label: '找不到配置', color: 'orange' },
    incompatible: { label: '不兼容', color: 'red' },
  };
  const columns = [
    { title: '配置项', key: 'setting', width: 180 },
    { title: '当前值 → 备份值', key: 'change', width: 190 },
    { title: '结果', key: 'status', width: 160 },
  ];
  const rowKey = (item: PluginConfigBackupPreviewItem) => JSON.stringify([item.file_name, item.name]);

  const loadPreview = async () => {
    const id = ++requestId;
    const { backup, target } = props;
    preview.value = null;
    errorMessage.value = '';
    if (!backup || !target) {
      loading.value = false;
      return;
    }
    loading.value = true;
    try {
      const result = await api.previewPluginConfigBackup(backup.id, target);
      if (id !== requestId) return;
      if (result.target.plugin_name !== target.plugin_name || result.target.deployment_id !== target.deployment_id) {
        errorMessage.value = '预览返回的目标与已选插件不一致。请关闭后重新选择。';
        return;
      }
      preview.value = result;
    } catch (error: any) {
      if (id === requestId) errorMessage.value = error.message || '无法预览配置备份。';
    } finally {
      if (id === requestId) loading.value = false;
    }
  };

  const apply = async () => {
    const snapshot = preview.value;
    if (applying.value || !snapshot || readyCount.value === 0) return;
    applying.value = true;
    try {
      const result = await api.applyPluginConfigBackup(snapshot.id, snapshot.target, snapshot.preview_token);
      message.success(`已应用 ${result.applied} 项配置。请按插件说明重载或重启游戏服务器。`, 5);
      emit('close');
    } catch (error: any) {
      if (error instanceof ApiRequestError && error.status === 409) {
        preview.value = null;
        errorMessage.value = error.message || '请重新预览后再应用。';
      } else {
        message.error('应用配置备份失败：' + error.message);
      }
    } finally {
      applying.value = false;
    }
  };

  watch(() => [props.backup, props.target], loadPreview, { immediate: true });
</script>

<template>
  <a-modal
    :open="!!backup && !!target"
    :title="targetPlugin ? `应用备份预览 — 目标插件 ${targetPlugin.plugin_name}` : '应用备份预览'"
    width="min(900px, 95vw)"
    ok-text="确认应用"
    cancel-text="取消"
    :confirm-loading="applying"
    :ok-button-props="{ disabled: loading || readyCount === 0 }"
    :cancel-button-props="{ disabled: applying }"
    :closable="!applying"
    :keyboard="!applying"
    :mask-closable="false"
    @ok="apply"
    @cancel="emit('close')"
  >
    <dl v-if="backup && targetPlugin" class="mb-4 grid grid-cols-1 gap-3 sm:grid-cols-2">
      <div class="rounded bg-gray-50 p-3 dark:bg-gray-800">
        <dt class="text-sm text-gray-600 dark:text-gray-300">备份来源</dt>
        <dd class="m-0 break-all font-medium">{{ backup.plugin_name }}</dd>
        <dd v-if="backup.note" class="m-0 break-all text-sm">备注 {{ backup.note }}</dd>
      </div>
      <div class="rounded bg-gray-50 p-3 dark:bg-gray-800">
        <dt class="text-sm text-gray-600 dark:text-gray-300">目标插件</dt>
        <dd class="m-0 break-all font-medium">{{ targetPlugin.plugin_name }}</dd>
      </div>
    </dl>
    <div v-if="loading" class="py-8 text-center"><a-spin /></div>
    <div v-else-if="errorMessage" class="space-y-3">
      <a-alert type="warning" show-icon :message="errorMessage" />
      <p class="m-0 text-gray-600 dark:text-gray-300">如果插件已重新部署，请关闭预览后重新选择目标。</p>
      <a-button @click="loadPreview">重新预览</a-button>
    </div>
    <template v-else-if="preview">
      <p class="mb-3 text-gray-600 dark:text-gray-300">
        {{ readyCount ? `将写入 ${readyCount} 项配置，其余项目将跳过。` : '没有需要应用的配置。' }}
      </p>
      <a-table
        :columns="columns"
        :data-source="preview.items"
        :row-key="rowKey"
        :pagination="false"
        :scroll="{ x: 530, y: 350 }"
        size="small"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'setting'">
            <div class="break-all">{{ record.name }}</div>
            <div class="break-all text-xs text-gray-500 dark:text-gray-400">{{ record.file_name }}</div>
          </template>
          <div v-else-if="column.key === 'change'" class="flex items-start gap-2">
            <span class="whitespace-pre-wrap break-all">
              {{ record.current_value === '' ? '（空值）' : (record.current_value ?? '—') }}
            </span>
            <span>→</span>
            <span class="whitespace-pre-wrap break-all">
              {{ record.value === '' ? '（空值）' : record.value }}
            </span>
          </div>
          <template v-else-if="column.key === 'status'">
            <a-tag :color="statusLabels[(record as PluginConfigBackupPreviewItem).status].color">
              {{ statusLabels[(record as PluginConfigBackupPreviewItem).status].label }}
            </a-tag>
            <div v-if="record.reason" class="mt-1 text-xs text-gray-600 dark:text-gray-300">{{ record.reason }}</div>
          </template>
        </template>
      </a-table>
    </template>
  </a-modal>
</template>
