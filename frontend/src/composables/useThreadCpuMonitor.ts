import { computed, onMounted, onUnmounted, ref, shallowRef } from 'vue';
import { api, type ThreadCpuReport } from '../services/api';

type Action = 'status' | 'start' | 'stop';

export function useThreadCpuMonitor() {
  const report = shallowRef<ThreadCpuReport>();
  const pending = ref<Action>();
  const error = ref('');
  const active = computed(() =>
    ['probing', 'running', 'stopping'].includes(report.value?.status ?? '')
  );
  let request: AbortController | undefined;
  let timer: number | undefined;

  function cancelRefresh() {
    window.clearTimeout(timer);
    request?.abort();
    request = undefined;
    pending.value = undefined;
  }

  async function run(action: Action = 'status') {
    if (pending.value && (pending.value !== 'status' || action === 'status')) return;
    const previous = report.value;
    if (action === 'stop' && (!active.value || previous?.status === 'stopping')) return;

    // 启停优先于未返回的轮询，过期响应不能覆盖新任务。
    cancelRefresh();
    const controller = new AbortController();
    request = controller;
    pending.value = action;
    const { signal } = controller;
    const timeout = window.setTimeout(() => controller.abort(), 10000);
    try {
      const cursor = action === 'status' && active.value && previous?.task_id
        ? { task_id: previous.task_id, after_seq: previous.points[previous.points.length - 1]?.seq ?? 0 }
        : undefined;
      let result: ThreadCpuReport;
      if (action === 'start') {
        result = await api.startThreadCpuTest(signal);
      } else if (action === 'stop') {
        if (!previous?.task_id) return;
        result = await api.stopThreadCpuTest(previous.task_id, signal);
      } else {
        result = await api.getThreadCpuStatus(signal, cursor);
      }
      if (request !== controller) return;
      const points = result.points ?? [];
      report.value = {
        ...result,
        points: previous && cursor && result.task_id === cursor.task_id
          ? previous.points.concat(points.filter((point) => point.seq > cursor.after_seq))
          : points,
      };
      error.value = '';
    } catch (e) {
      if (request !== controller) return;
      error.value = signal.aborted ? '获取检测状态超时' : e instanceof Error ? e.message : '检测请求失败';
    } finally {
      window.clearTimeout(timeout);
      if (request === controller) {
        request = undefined;
        pending.value = undefined;
        // 开始请求可能已在服务端成功。网络中断后只补查状态，不重复发送开始请求。
        if (!document.hidden && (active.value || (action === 'start' && error.value))) {
          timer = window.setTimeout(() => run(), error.value ? 3000 : 1000);
        }
      }
    }
  }

  function onVisibilityChange() {
    // 切到后台只暂停读请求，服务端仍按原定时长检测。
    if (!document.hidden) void run();
    else if (!pending.value || pending.value === 'status') cancelRefresh();
  }

  onMounted(() => {
    document.addEventListener('visibilitychange', onVisibilityChange);
    void run();
  });
  onUnmounted(() => {
    document.removeEventListener('visibilitychange', onVisibilityChange);
    cancelRefresh();
  });

  return { report, pending, error, active, run };
}
