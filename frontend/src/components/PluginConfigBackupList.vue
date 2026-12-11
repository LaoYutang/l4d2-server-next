<script setup lang="ts">
  import { computed, ref } from 'vue';
  import { message } from 'ant-design-vue';
  import { ReloadOutlined } from '@ant-design/icons-vue';
  import {
    api,
    type PluginConfigBackupDetail,
    type PluginConfigBackupItem,
    type PluginConfigBackupSummary,
    type PluginConfigBackupTargetRef,
  } from '../services/api';
  import PluginConfigBackupPreview from './PluginConfigBackupPreview.vue';

  const backups = ref<PluginConfigBackupSummary[]>([]);
  const loading = ref(false);
  const errorMessage = ref('');
  const deleting = ref('');
  const detailId = ref('');
  const detail = ref<PluginConfigBackupDetail | null>(null);
  const detailLoading = ref(false);
  const detailError = ref('');
  const targetBackup = ref<PluginConfigBackupSummary | null>(null);
  const targets = ref<PluginConfigBackupTargetRef[]>([]);
  const selectedDeploymentId = ref<string>();
  const loadingTargets = ref(false);
  const targetError = ref('');
  const previewSelection = ref<{ backup: PluginConfigBackupSummary; target: PluginConfigBackupTargetRef } | null>(null);
  let listRequestId = 0;
  let detailRequestId = 0;
  let targetRequestId = 0;

  const selectedTarget = computed(() => targets.value.find(target => target.deployment_id === selectedDeploymentId.value));
  const targetOptions = computed(() => targets.value.map(target => ({
    label: target.plugin_name,
    value: target.deployment_id,
  })));
  const filterTargetOption = (query: string, option?: { label?: string }) =>
    option?.label?.toLowerCase().includes(query.trim().toLowerCase()) ?? false;

  const listColumns = [
    { title: '插件名称', dataIndex: 'plugin_name', key: 'plugin_name', width: 170, ellipsis: { showTitle: false } },
    { title: '备注', dataIndex: 'note', key: 'note', width: 200 },
    { title: '备份时间', dataIndex: 'created_at', key: 'created_at', width: 155 },
    { title: '配置项数', dataIndex: 'item_count', key: 'item_count', width: 85 },
    { title: '操作', key: 'actions', width: 168 },
  ];
  const detailColumns = [
    { title: '配置文件', dataIndex: 'file_name', key: 'file_name', width: 190 },
    { title: '变量名', dataIndex: 'name', key: 'name', width: 190 },
    { title: '备份值', dataIndex: 'value', key: 'value', width: 130 },
  ];
  const formatTime = new Intl.DateTimeFormat('zh-CN', {
    year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit',
  });
  const rowKey = (item: PluginConfigBackupItem) => JSON.stringify([item.file_name, item.name]);
  const getPopupContainer = () => document.body;

  const loadBackups = async () => {
    const id = ++listRequestId;
    loading.value = true;
    errorMessage.value = '';
    try {
      const result = await api.listPluginConfigBackups();
      if (id === listRequestId) backups.value = result;
    } catch (error: any) {
      if (id === listRequestId) errorMessage.value = error.message;
    } finally {
      if (id === listRequestId) loading.value = false;
    }
  };

  const openDetail = async (backupId: string) => {
    const id = ++detailRequestId;
    detailId.value = backupId;
    detail.value = null;
    detailError.value = '';
    detailLoading.value = true;
    try {
      const result = await api.getPluginConfigBackup(backupId);
      if (id === detailRequestId) detail.value = result;
    } catch (error: any) {
      if (id === detailRequestId) detailError.value = error.message;
    } finally {
      if (id === detailRequestId) detailLoading.value = false;
    }
  };

  const closeDetail = () => {
    detailRequestId++;
    detailId.value = '';
  };

  const closeTargetChooser = () => {
    targetRequestId++;
    targetBackup.value = null;
    loadingTargets.value = false;
  };

  const openApply = async (backup: PluginConfigBackupSummary) => {
    const id = ++targetRequestId;
    targetBackup.value = backup;
    targets.value = [];
    selectedDeploymentId.value = undefined;
    targetError.value = '';
    loadingTargets.value = true;
    try {
      const result = await api.listPluginConfigBackupTargets(backup.id);
      if (id === targetRequestId) targets.value = result;
    } catch (error: any) {
      if (id === targetRequestId) targetError.value = error.message || '无法读取目标插件。';
    } finally {
      if (id === targetRequestId) loadingTargets.value = false;
    }
  };

  const confirmTarget = () => {
    const backup = targetBackup.value;
    const target = selectedTarget.value;
    if (!backup || !target || loadingTargets.value) return;
    previewSelection.value = { backup, target };
    closeTargetChooser();
  };

  const deleteBackup = async (id: string) => {
    if (deleting.value) return;
    deleting.value = id;
    try {
      await api.deletePluginConfigBackup(id);
      message.success('配置备份已删除');
      backups.value = backups.value.filter(backup => backup.id !== id);
    } catch (error: any) {
      message.error('删除配置备份失败：' + error.message);
    } finally {
      deleting.value = '';
    }
  };

  void loadBackups();
</script>

<template>
  <div class="space-y-3">
    <div class="flex justify-end">
      <a-button :loading="loading" @click="loadBackups">
        <template #icon><ReloadOutlined /></template>
        刷新
      </a-button>
    </div>
    <a-alert v-if="errorMessage" type="error" show-icon :message="`读取备份列表失败：${errorMessage}`" />
    <a-table
      v-else
      :columns="listColumns"
      :data-source="backups"
      :loading="loading"
      row-key="id"
      :pagination="{ pageSize: 10, hideOnSinglePage: true }"
      :scroll="{ x: 780 }"
      size="small"
    >
      <template #emptyText>暂无插件配置备份</template>
      <template #bodyCell="{ column, record }">
        <a-tooltip
          v-if="column.key === 'plugin_name'"
          :title="record.plugin_name"
          :trigger="['hover', 'focus']"
          placement="topLeft"
          overlay-class-name="plugin-config-backup-name-tooltip"
          :get-popup-container="getPopupContainer"
        >
          <span class="plugin-config-backup-name block truncate" tabindex="0">{{ record.plugin_name }}</span>
        </a-tooltip>
        <span v-else-if="column.key === 'note'" :title="record.note" class="line-clamp-2 break-all">{{ record.note }}</span>
        <span v-else-if="column.key === 'created_at'" class="whitespace-nowrap">
          {{ formatTime.format(record.created_at * 1000) }}
        </span>
        <div v-else-if="column.key === 'actions'" class="flex flex-wrap gap-1">
          <a-button size="small" @click="openDetail(record.id)">查看</a-button>
          <a-button
            size="small"
            type="primary"
            :disabled="loadingTargets"
            @click="openApply(record as PluginConfigBackupSummary)"
          >应用</a-button>
          <a-popconfirm
            title="确定要删除这份插件配置备份吗？"
            ok-text="删除"
            cancel-text="取消"
            placement="topRight"
            :arrow="{ pointAtCenter: true }"
            overlay-class-name="plugin-config-backup-delete-confirm"
            :get-popup-container="getPopupContainer"
            :destroy-tooltip-on-hide="true"
            @confirm="deleteBackup(record.id)"
          >
            <a-button size="small" danger :loading="deleting === record.id" :disabled="!!deleting">删除</a-button>
          </a-popconfirm>
        </div>
      </template>
    </a-table>
  </div>

  <a-modal
    :open="!!detailId"
    :title="detail ? `${detail.plugin_name} — 配置备份` : '插件配置备份'"
    width="min(720px, 95vw)"
    :footer="null"
    @cancel="closeDetail"
  >
    <div v-if="detailLoading" class="py-8 text-center"><a-spin /></div>
    <a-alert v-else-if="detailError" type="error" show-icon :message="`读取备份详情失败：${detailError}`" />
    <template v-else-if="detail">
      <dl class="mb-3">
        <dt class="text-sm text-gray-600 dark:text-gray-300">备注</dt>
        <dd class="m-0 break-all">{{ detail.note }}</dd>
      </dl>
      <a-table
        :columns="detailColumns"
        :data-source="detail.items"
        :row-key="rowKey"
        :pagination="false"
        :scroll="{ x: 510, y: 350 }"
        size="small"
      >
        <template #bodyCell="{ column, record }">
          <span v-if="column.key === 'value'" class="whitespace-pre-wrap break-all">
            {{ record.value === '' ? '（空值）' : record.value }}
          </span>
        </template>
      </a-table>
    </template>
  </a-modal>

  <a-modal
    :open="!!targetBackup"
    title="选择目标插件"
    width="min(560px, 95vw)"
    ok-text="确认目标"
    cancel-text="取消"
    :ok-button-props="{ disabled: !selectedTarget || loadingTargets }"
    :mask-closable="false"
    @ok="confirmTarget"
    @cancel="closeTargetChooser"
  >
    <template v-if="targetBackup">
      <p class="mb-3 break-all text-gray-600 dark:text-gray-300">备份来源 {{ targetBackup.plugin_name }}</p>
      <div v-if="loadingTargets" class="py-5 text-center"><a-spin /></div>
      <div v-else-if="targetError" class="space-y-3">
        <a-alert type="error" show-icon :message="targetError" />
        <a-button @click="openApply(targetBackup)">重新读取</a-button>
      </div>
      <a-alert v-else-if="!targets.length" type="info" show-icon message="暂无符合条件的已启用 SM/MIX 插件。" />
      <a-select
        v-else
        v-model:value="selectedDeploymentId"
        class="w-full"
        aria-label="目标插件"
        placeholder="搜索并选择目标插件"
        show-search
        allow-clear
        :options="targetOptions"
        :filter-option="filterTargetOption"
        not-found-content="未找到匹配的插件"
      />
    </template>
  </a-modal>

  <PluginConfigBackupPreview
    :backup="previewSelection?.backup ?? null"
    :target="previewSelection?.target ?? null"
    @close="previewSelection = null"
  />
</template>
