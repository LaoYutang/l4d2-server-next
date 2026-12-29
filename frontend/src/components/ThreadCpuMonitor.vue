<script setup lang="ts">
  import { computed, ref } from 'vue';
  import {
    ClockCircleOutlined,
    DownOutlined,
    InfoCircleOutlined,
    PlayCircleOutlined,
    StopOutlined,
    UpOutlined,
  } from '@ant-design/icons-vue';
  import { useThreadCpuMonitor } from '../composables/useThreadCpuMonitor';
  import ThreadCpuTrends from './ThreadCpuTrends.vue';

  const { report, active, pending, error, run } = useThreadCpuMonitor();
  const expanded = ref(false);
  const stats = computed(() => report.value?.summary);
  const target = computed(() => report.value?.target);
  const unavailable = computed(() => report.value?.supported === false);
  const state = computed(() => report.value?.status ?? 'idle');
  const labels = {
    idle: '待检测',
    probing: '正在识别主线程',
    running: '检测中',
    stopping: '正在停止',
    completed: '已完成',
    stopped: '已停止',
    interrupted: '已中断',
    failed: '检测失败',
  };

  function toggle() {
    expanded.value = !expanded.value;
    if (expanded.value && !active.value) void run();
  }

  function clock(seconds: number) {
    return [Math.floor(seconds / 60), seconds % 60].map((v) => String(v).padStart(2, '0')).join(':');
  }

  function percent(value?: number | null) {
    return value == null ? '—' : value.toFixed(2) + '%';
  }

  const duration = computed(() => {
    const total = report.value?.duration_seconds || 300;
    const elapsed = Math.min(total, Math.floor((report.value?.elapsed_ms ?? 0) / 1000));
    if (state.value === 'idle') return '固定检测 5 分钟';
    const elapsedLabel = '已检测 ' + clock(elapsed) + ' / ' + clock(total);
    if (!active.value) return elapsedLabel;
    const remaining = '剩余 ' + clock(total - elapsed);
    return expanded.value ? elapsedLabel + ' · ' + remaining : remaining;
  });

  const figures = computed(() => [
    {
      label: '近满载窗口占比 ≥95%',
      value: stats.value?.ge95_ratio,
      color: 'text-red-600 dark:text-red-400',
    },
    {
      label: '高负荷窗口占比 ≥80%',
      value: stats.value?.ge80_ratio,
      color: 'text-amber-600 dark:text-amber-400',
    },
    { label: '平均负荷', value: stats.value?.avg_cpu },
    { label: 'P95 负荷', value: stats.value?.p95_cpu },
    { label: '峰值负荷', value: stats.value?.peak_cpu },
  ]);

  const diagnostics = computed(() => {
    const summary = stats.value;
    if (!summary) return [];
    const wait = summary.wait_ms_per_second;
    return [
      ['有效窗口', summary.valid.toLocaleString()],
      ['无效窗口', summary.invalid.toLocaleString()],
      ['漏采窗口', summary.missed.toLocaleString()],
      ['有效时间覆盖率', percent(summary.coverage_percent)],
      ['调度等待', wait == null ? '数据不可用' : wait.toFixed(2) + ' ms/s'],
      ['整机 CPU', percent(report.value?.system_cpu)],
      ['CPU Steal', percent(report.value?.steal)],
    ];
  });
</script>

<template>
  <section
    class="rounded-lg bg-white p-4 text-gray-800 shadow-sm dark:bg-gray-900 dark:text-gray-100"
    aria-labelledby="thread-cpu-title"
  >
    <header class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex min-w-0 flex-wrap items-center gap-x-4 gap-y-1">
        <h3 id="thread-cpu-title" class="flex items-center gap-2 font-bold md:text-lg">
          <svg
            viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"
            class="hidden size-9 rounded-lg bg-blue-50 p-1.5 text-blue-500 sm:block dark:bg-blue-950"
          >
            <path d="M1 12h5l4-10 4 20 4-10h5" stroke-linejoin="round" />
          </svg>
          游戏主线程 CPU 负荷检测（10ms）
        </h3>
        <span
          v-if="!expanded && state === 'idle' && !unavailable"
          class="hidden text-sm text-gray-500 lg:inline dark:text-gray-400"
        >
          按需查看主线程接近满载的频率
        </span>
        <span
          v-else
          class="text-sm"
          :class="{
            'text-blue-600 dark:text-blue-400': active,
            'text-green-600 dark:text-green-400': state === 'completed',
            'text-amber-600 dark:text-amber-400': unavailable || state === 'failed' || state === 'interrupted',
          }"
          role="status"
        >
          {{ unavailable ? '暂不可用' : labels[state] }}
        </span>
        <span v-if="active || expanded" class="text-sm tabular-nums text-gray-500 dark:text-gray-400">
          <ClockCircleOutlined /> {{ duration }}
        </span>
      </div>
      <div class="ml-auto flex items-center gap-4">
        <a-button
          v-if="active"
          danger
          class="!flex !items-center !justify-center"
          :loading="pending === 'stop' || state === 'stopping'"
          @click="run('stop')"
        >
          <template #icon><StopOutlined /></template>
          停止检测
        </a-button>
        <a-button
          v-else-if="expanded"
          type="primary"
          class="!flex !items-center !justify-center"
          :disabled="!report || unavailable || pending === 'status'"
          :loading="pending === 'start'"
          @click="run('start')"
        >
          <template #icon><PlayCircleOutlined /></template>
          开始检测
        </a-button>
        <button
          type="button"
          class="flex cursor-pointer items-center gap-1 py-1 text-sm text-blue-600 dark:text-blue-400"
          :aria-expanded="expanded"
          aria-controls="thread-cpu-body"
          @click="toggle"
        >
          {{ expanded ? '收起' : '展开' }}
          <UpOutlined v-if="expanded" />
          <DownOutlined v-else />
        </button>
      </div>
    </header>

    <div
      v-if="expanded"
      id="thread-cpu-body"
      class="mt-4 space-y-4 border-t border-gray-100 pt-4 dark:border-gray-800"
    >
      <div
        v-if="error || unavailable"
        class="flex flex-wrap items-center gap-2 text-amber-700 dark:text-amber-400"
        role="alert"
      >
        <span>{{ error || report?.reason || report?.message || '当前环境不支持线程检测' }}</span>
        <a-button size="small" :loading="pending === 'status'" @click="run()">刷新状态</a-button>
      </div>
      <p v-else-if="report?.message" class="text-sm text-gray-600 dark:text-gray-300">
        {{ report.message }}
      </p>
      <p v-else-if="!report" class="text-sm">正在获取检测状态…</p>
      <p v-else-if="state === 'idle'" class="text-sm">
        开始后每 10 ms 采样一次，每秒更新图表。可随时停止，收起或离开页面会继续检测。
      </p>

      <div
        v-if="target?.tid"
        class="flex flex-wrap gap-x-4 gap-y-1 text-sm text-gray-500 dark:text-gray-400"
      >
        <span>{{ target.identity }} · PID {{ target.pid }} / TID {{ target.tid }}</span>
        <span v-if="target.tick_rate">启动参数 {{ target.tick_rate }} Tick</span>
        <span v-if="report?.started_at">开始于 {{ new Date(report.started_at).toLocaleString() }}</span>
      </div>

      <template v-if="report && stats && (report.points.length || stats.valid || stats.invalid || stats.missed)">
        <dl class="grid grid-cols-2 items-center gap-3 tabular-nums xl:grid-cols-[1.4fr_1.3fr_1fr_1fr_1fr]">
          <div
            v-for="(item, i) in figures"
            :key="item.label"
            class="rounded-lg px-2 py-3 sm:px-3"
            :class="i === 0 ? 'bg-red-50 dark:bg-red-950/50' : ''"
          >
            <dt class="text-xs text-gray-600 sm:text-sm dark:text-gray-300">{{ item.label }}</dt>
            <dd class="mt-1 text-2xl font-semibold md:text-3xl" :class="item.color">
              {{ percent(item.value) }}
            </dd>
          </div>
        </dl>

        <ThreadCpuTrends v-if="stats.valid && report.points.length" :points="report.points" />
        <p v-else class="text-sm text-gray-500 dark:text-gray-400">暂无有效窗口，无法绘制趋势。</p>

        <dl
          class="flex flex-wrap justify-between gap-3 border-t border-gray-100 pt-3 text-sm tabular-nums dark:border-gray-800"
        >
          <div v-for="[name, value] in diagnostics" :key="name" class="flex gap-1.5">
            <dt class="text-gray-500 dark:text-gray-400">{{ name }}</dt>
            <dd class="font-medium">{{ value }}</dd>
          </div>
        </dl>
        <p v-if="stats.overruns" class="text-xs text-amber-700 dark:text-amber-400">
          受内核记账时机影响，检测到 {{ stats.overruns }} 个负荷超过 100% 的窗口。
        </p>
      </template>

      <div class="rounded-lg bg-blue-50 px-3 py-2 text-sm leading-6 text-blue-900 dark:bg-blue-950 dark:text-blue-200">
        <InfoCircleOutlined class="mr-1" />
        主线程由游戏进程首线程推定。10 ms 窗口反映该线程的 CPU 占用，无法直接判断单个 Tick 耗时或掉 Tick 率。
        <span v-if="stats?.valid">
          窗口占比按全部有效窗口计算，≥80% 包含 ≥95%。P95 是负荷的第 95 百分位数。
        </span>
      </div>
    </div>
  </section>
</template>
