<script setup lang="ts">
  import { onBeforeUnmount, reactive, ref } from 'vue';
  import { message, Upload } from 'ant-design-vue';
  import {
    CloseCircleOutlined,
    ExclamationCircleOutlined,
    InboxOutlined,
    LoadingOutlined,
    PlayCircleOutlined,
  } from '@ant-design/icons-vue';
  import {
    api,
    DiskLimitError,
    MapImportRejectedError,
    type MapImportViolation,
    type DiskLimitInfo,
    type MapUploadProgressEvent,
  } from '../services/api';
  import MapImportRejectionDetails from './MapImportRejectionDetails.vue';
  import { formatBytes, formatPercent } from '../utils/format';

  const MAX_CONCURRENT_UPLOADS = 3;
  type MapUploadPhase = 'queued' | 'initializing' | 'uploading' | 'processing' | 'done' | 'error';

  interface MapUploadFailure {
    stage: MapUploadPhase;
    message: string;
    violations?: MapImportViolation[];
  }

  interface UploadTask {
    file: File & { uid: string };
    phase: MapUploadPhase;
    percent: number;
    speed?: string;
    uploadId?: string;
    controller?: AbortController;
    failure?: MapUploadFailure;
  }

  const emit = defineEmits<{
    uploaded: [filename: string];
  }>();

  const uploads = ref<UploadTask[]>([]);
  // Set 按加入顺序迭代，续传排到队尾，取消时只移除对应任务。
  const pending = new Set<UploadTask>();
  const transferring = new Set<UploadTask>();

  // 磁盘使用率超过限制时的二次确认状态。只有管理员会走到这里：
  // 后端在 507 响应里用 can_force 标明当前角色能否确认。
  const diskConfirmOpen = ref(false);
  const diskConfirmFile = ref<File | null>(null);
  const diskConfirmInfo = ref<DiskLimitInfo | null>(null);
  let resolveDiskConfirm: ((confirmed: boolean) => void) | null = null;

  const askDiskConfirm = (file: File, info: DiskLimitInfo) => {
    // 同一时刻只处理一个超限确认，避免多个弹窗互相覆盖待决状态
    if (resolveDiskConfirm) return Promise.resolve(false);

    return new Promise<boolean>((resolve) => {
      diskConfirmFile.value = file;
      diskConfirmInfo.value = info;
      resolveDiskConfirm = resolve;
      diskConfirmOpen.value = true;
    });
  };

  const settleDiskConfirm = (confirmed: boolean) => {
    diskConfirmOpen.value = false;
    diskConfirmFile.value = null;
    const resolve = resolveDiskConfirm;
    resolveDiskConfirm = null;
    resolve?.(confirmed);
  };

  const normalizeUploadErrorMessage = (error: unknown, fallback: string) => {
    const messageText =
      error instanceof Error ? error.message : typeof error === 'string' ? error : '';
    return (messageText || fallback).replace(/\s+/g, ' ').trim() || fallback;
  };

  const getUploadFailureTitle = (stage: MapUploadPhase) => {
    if (stage === 'processing') return '处理失败';
    if (stage === 'uploading') return '上传中断';
    return '上传失败';
  };

  const getUploadErrorSummary = (messageText: string) => {
    const characters = Array.from(messageText);
    return characters.length > 80 ? `${characters.slice(0, 80).join('')}…` : messageText;
  };

  const getUploadFailureLabel = (failure?: MapUploadFailure) =>
    failure
      ? `${getUploadFailureTitle(failure.stage)}：${getUploadErrorSummary(failure.message)}`
      : '上传失败';

  const getUploadFailureTooltip = (failure?: MapUploadFailure) =>
    failure ? `${getUploadFailureTitle(failure.stage)}：${failure.message}` : '上传失败';

  function startPendingUploads() {
    for (const task of pending) {
      if (transferring.size >= MAX_CONCURRENT_UPLOADS) break;
      pending.delete(task);
      transferring.add(task);
      void runUpload(task);
    }
  }

  function releaseSlot(task: UploadTask) {
    // 服务端合并不占传输名额。后续成功、失败或取消也只释放一次。
    if (transferring.delete(task)) startPendingUploads();
  }

  function enqueueFile(file: UploadTask['file']) {
    const previous = uploads.value.find((task) => task.file.name === file.name);
    if (previous?.phase === 'processing') {
      message.warning(`${file.name} 上传失败：同名文件正在服务端处理中，请等待完成后再上传`);
      return Upload.LIST_IGNORE;
    }
    if (previous) removeUpload(previous);

    const task = reactive<UploadTask>({ file, phase: 'queued', percent: 0 });
    uploads.value.push(task);
    pending.add(task);
    startPendingUploads();
    // 由面板统一管理队列和进度，避免 Ant Upload 再发请求或重建列表。
    return Upload.LIST_IGNORE;
  }

  function resumeUpload(task: UploadTask) {
    if (task.phase !== 'error' || !task.uploadId || !uploads.value.includes(task)) return;
    task.phase = 'queued';
    task.failure = undefined;
    pending.add(task);
    startPendingUploads();
  }

  async function uploadNewFile(
    task: UploadTask,
    onProgress: (event: MapUploadProgressEvent) => void,
    signal: AbortSignal
  ) {
    const { file } = task;
    const send = (force: boolean) =>
      api.uploadMap(
        file,
        onProgress,
        signal,
        (uploadId) => {
          if (signal.aborted) return;
          task.uploadId = uploadId;
          task.phase = 'uploading';
        },
        { force }
      );

    try {
      return await send(false);
    } catch (error) {
      // 仅在服务端允许管理员确认时重试一次，预判空间不足时不能强制上传。
      if (
        !signal.aborted &&
        error instanceof DiskLimitError &&
        error.info.code === 'disk_usage_exceeded' &&
        error.info.can_force &&
        (await askDiskConfirm(file, error.info)) &&
        !signal.aborted
      ) {
        return send(true);
      }
      throw error;
    }
  }

  function failUpload(task: UploadTask, error: unknown, canResume: boolean) {
    const stage = task.phase;
    const text = normalizeUploadErrorMessage(error, canResume ? '续传失败' : '上传失败');
    if (!canResume || stage === 'processing') task.uploadId = undefined;
    task.failure = {
      stage,
      message: text,
      violations: error instanceof MapImportRejectedError ? error.violations : undefined,
    };
    task.phase = 'error';
    const detail = `${task.file.name} ${getUploadFailureTitle(stage)}：${text}`;
    if (task.uploadId) message.warning(`${detail}；可点击继续上传恢复`);
    else message.error(detail);
  }

  async function runUpload(task: UploadTask) {
    const { file, uploadId } = task;
    const controller = new AbortController();
    task.controller = controller;
    task.phase = uploadId ? 'uploading' : 'initializing';
    const isCurrent = () => task.controller === controller && !controller.signal.aborted;
    const onProgress = (event: MapUploadProgressEvent) => {
      if (!isCurrent()) return;
      task.phase = event.phase;
      task.percent = event.percent;
      task.speed = event.phase === 'uploading' ? event.speed : undefined;
      if (event.phase === 'processing') releaseSlot(task);
    };

    try {
      const result = uploadId
        ? await api.resumeUpload(uploadId, file, onProgress, controller.signal)
        : await uploadNewFile(task, onProgress, controller.signal);
      if (!isCurrent()) return;
      if (result && !result.success) {
        task.uploadId = result.uploadId;
        failUpload(task, result.error, true);
        return;
      }

      task.phase = 'done';
      task.percent = 100;
      task.uploadId = undefined;
      message.success(`${file.name} 上传成功`);
      emit('uploaded', file.name);
    } catch (error) {
      if (isCurrent()) failUpload(task, error, !!uploadId);
    } finally {
      task.speed = undefined;
      task.controller = undefined;
      releaseSlot(task);
    }
  }

  function cancelTransfer(task: UploadTask) {
    pending.delete(task);
    task.controller?.abort();
    if (task.phase === 'processing') return;
    if (task.uploadId) {
      void api.cancelUpload(task.uploadId).catch((error) => {
        message.warning(`清理 ${task.file.name} 的上传临时文件失败，将由服务器定时清理: ${error.message}`);
      });
    }
    if (diskConfirmFile.value === task.file) settleDiskConfirm(false);
    releaseSlot(task);
  }

  function removeUpload(task: UploadTask) {
    if (task.phase === 'processing') {
      message.info('服务端正在处理该文件，暂时无法取消');
      return;
    }
    const index = uploads.value.indexOf(task);
    if (index < 0) return;
    uploads.value.splice(index, 1);
    cancelTransfer(task);
  }

  onBeforeUnmount(() => {
    pending.clear();
    for (const task of uploads.value) {
      if (task.controller || task.phase === 'queued') cancelTransfer(task);
    }
    settleDiskConfirm(false);
  });
</script>

<template>
  <div class="space-y-4">
    <a-upload-dragger
      name="file"
      :multiple="true"
      :before-upload="enqueueFile"
      :showUploadList="false"
      accept=".vpk,.zip,.rar,.7z"
    >
      <p class="ant-upload-drag-icon">
        <InboxOutlined />
      </p>
      <p class="ant-upload-text">点击或拖拽上传地图文件</p>
      <p class="ant-upload-hint">
        支持 .vpk, .zip, .rar, .7z 格式，同时最多上传 {{ MAX_CONCURRENT_UPLOADS }} 个文件，其余按顺序排队
      </p>
    </a-upload-dragger>

    <div v-if="uploads.length > 0" class="space-y-2 mt-4">
      <div
        v-for="task in uploads"
        :key="task.file.uid"
        class="flex flex-col gap-1 p-2 rounded border border-gray-200 dark:border-gray-700"
      >
        <div class="flex items-center justify-between">
          <div class="flex flex-1 items-center gap-2 min-w-0">
            <span class="text-sm truncate" :title="task.file.name">{{ task.file.name }}</span>
            <span
              v-if="task.phase === 'queued'"
              class="text-xs text-gray-500 whitespace-nowrap"
            >
              排队中
            </span>
            <span
              v-else-if="task.phase === 'processing'"
              class="flex items-center gap-1 text-xs text-blue-500 whitespace-nowrap"
            >
              <LoadingOutlined spin />
              服务端处理中
            </span>
            <span
              v-else-if="task.phase === 'uploading' && task.speed"
              class="text-xs text-gray-500 whitespace-nowrap"
            >
              {{ task.speed }}
            </span>
            <a-tooltip
              v-if="task.failure"
              :title="getUploadFailureTooltip(task.failure)"
            >
              <span
                class="inline-block max-w-[240px] truncate align-bottom text-xs text-red-500 md:max-w-[420px]"
              >
                {{ getUploadFailureLabel(task.failure) }}
              </span>
            </a-tooltip>
          </div>
          <a-space>
            <a-button
              v-if="task.phase === 'error' && task.uploadId"
              type="text"
              size="small"
              class="!flex !items-center"
              @click="resumeUpload(task)"
            >
              <template #icon><PlayCircleOutlined /></template>
              继续上传
            </a-button>
            <a-button
              v-if="task.phase !== 'processing'"
              type="text"
              size="small"
              danger
              @click="removeUpload(task)"
            >
              <CloseCircleOutlined v-if="task.phase === 'done' || task.phase === 'error'" />
              <template v-else>取消</template>
            </a-button>
          </a-space>
        </div>
        <MapImportRejectionDetails
          v-if="task.failure?.violations?.length"
          :violations="task.failure.violations"
        />
        <a-progress
          v-if="task.phase !== 'queued'"
          :percent="Number(task.percent.toFixed(1))"
          size="small"
          :show-info="false"
          :status="
            task.phase === 'error'
              ? 'exception'
              : task.phase === 'done'
                ? 'success'
                : 'active'
          "
        />
      </div>
    </div>

    <a-modal
      v-model:open="diskConfirmOpen"
      title="磁盘使用率超过限制"
      ok-text="仍然上传"
      ok-type="danger"
      cancel-text="取消"
      centered
      width="min(520px, 95vw)"
      @ok="settleDiskConfirm(true)"
      @cancel="settleDiskConfirm(false)"
    >
      <div v-if="diskConfirmInfo && diskConfirmFile" class="space-y-3">
        <div class="flex items-start gap-2 text-sm text-gray-600 dark:text-gray-400">
          <ExclamationCircleOutlined class="mt-0.5 shrink-0 text-amber-500" />
          <span>
            服务器地图目录所在分区空间紧张，继续上传可能留下无法自动清理的临时文件。
          </span>
        </div>

        <div class="space-y-2 rounded-lg border border-gray-200 bg-gray-50/80 p-3 dark:border-slate-700 dark:bg-slate-950/40">
          <div class="flex items-center justify-between gap-3 text-sm">
            <span class="text-gray-500 dark:text-gray-400">当前使用率</span>
            <span class="font-medium text-gray-800 dark:text-gray-100">
              {{ formatPercent(diskConfirmInfo.used_percent) }}
            </span>
          </div>
          <div class="flex items-center justify-between gap-3 text-sm">
            <span class="text-gray-500 dark:text-gray-400">使用率上限</span>
            <span class="font-medium text-gray-800 dark:text-gray-100">
              {{ diskConfirmInfo.limit_percent }}%
            </span>
          </div>
          <div class="flex items-center justify-between gap-3 text-sm">
            <span class="text-gray-500 dark:text-gray-400">剩余可用空间</span>
            <span class="font-medium text-gray-800 dark:text-gray-100">
              {{ formatBytes(diskConfirmInfo.free_bytes) }}
            </span>
          </div>
          <div class="flex items-center justify-between gap-3 text-sm">
            <span class="shrink-0 text-gray-500 dark:text-gray-400">本次文件</span>
            <span class="min-w-0 truncate font-medium text-gray-800 dark:text-gray-100" :title="diskConfirmFile.name">
              {{ diskConfirmFile.name }}（{{ formatBytes(diskConfirmFile.size) }}）
            </span>
          </div>
        </div>

        <div class="rounded-lg border border-amber-200 bg-amber-50 p-3 text-xs leading-5 text-amber-700 dark:border-amber-800 dark:bg-amber-900/20 dark:text-amber-400">
          <div>上传会先保存分片再合并或解压，峰值占用可能达到文件大小的 2 倍。</div>
          <div>空间不足时上传会中途失败并留下临时文件，由服务器定时清理。</div>
          <div>本次确认会记入操作审计日志。</div>
        </div>
      </div>
    </a-modal>
  </div>
</template>

<style scoped>
  :global(.dark .ant-upload.ant-upload-drag) {
    background-color: #1f2937 !important;
    border-color: #374151 !important;
  }

  :global(.dark .ant-upload.ant-upload-drag .ant-upload-text) {
    color: #e5e7eb !important;
  }

  :global(.dark .ant-upload.ant-upload-drag .ant-upload-hint) {
    color: #9ca3af !important;
  }

  :global(.dark .ant-upload.ant-upload-drag:hover) {
    border-color: #3b82f6 !important;
  }

  :global(.dark .ant-upload.ant-upload-drag .anticon) {
    color: #3b82f6 !important;
  }
</style>
