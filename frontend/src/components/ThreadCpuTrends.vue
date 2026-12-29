<script setup lang="ts">
  import { computed } from 'vue';
  import VChart from 'vue-echarts';
  import { use } from 'echarts/core';
  import { LineChart } from 'echarts/charts';
  import { GridComponent, LegendComponent, TooltipComponent } from 'echarts/components';
  import { CanvasRenderer } from 'echarts/renderers';
  import { useThemeStore } from '../stores/theme';
  import type { ThreadCpuPoint } from '../services/api';

  use([LineChart, GridComponent, LegendComponent, TooltipComponent, CanvasRenderer]);

  const props = defineProps<{ points: ThreadCpuPoint[] }>();
  const theme = useThemeStore();

  const trends = [
    {
      title: '高负荷窗口占比趋势',
      lines: [
        { name: '近满载 ≥95%', key: 'ge95_ratio', color: '#f0523b' },
        { name: '高负荷 ≥80%', key: 'ge80_ratio', color: '#f59e0b' },
      ],
    },
    {
      title: '主线程 CPU 负荷趋势',
      lines: [
        { name: '平均负荷', key: 'avg_cpu', color: '#3982ff' },
        { name: 'P95 负荷', key: 'p95_cpu', color: '#9575fa' },
      ],
    },
  ] as const;

  const options = computed(() => {
    const color = theme.isDark ? '#cbd5e1' : '#475569';
    const gridColor = theme.isDark ? '#374151' : '#e2e8f0';
    const bySecond = new Map(props.points.map((point) => [point.seq, point]));
    const seconds = Array.from({ length: props.points[props.points.length - 1]?.seq ?? 0 }, (_, i) => i + 1);
    const times = seconds.map((s) =>
      [Math.floor(s / 60), s % 60].map((v) => String(v).padStart(2, '0')).join(':')
    );
    return trends.map(({ title, lines }) => ({
      title,
      option: {
        animation: false,
        tooltip: {
          trigger: 'axis',
          confine: true,
          renderMode: 'richText',
          formatter: (items: { dataIndex: number }[]) => {
            const index = items[0]?.dataIndex;
            if (index == null) return '';
            const point = bySecond.get(index + 1);
            if (!point) return times[index] + '  缺少采样数据';
            const values = lines.map(({ name, key }) => {
              const value = point[key];
              return name + '   ' + (value == null ? '—' : value.toFixed(2) + '%');
            });
            const counts = '有效 ' + point.valid + '   无效 ' + point.invalid + '   漏采 ' + point.missed;
            return [times[index], ...values, counts].join('\n');
          },
        },
        legend: { top: 0, right: 0, textStyle: { color }, itemWidth: 18, itemHeight: 9 },
        grid: { top: 44, left: 44, right: 22, bottom: 28 },
        xAxis: {
          type: 'category',
          data: times,
          boundaryGap: false,
          axisTick: { show: false },
          axisLabel: { color, hideOverlap: true },
          axisLine: { lineStyle: { color: gridColor } },
        },
        yAxis: {
          type: 'value',
          min: 0,
          max: 100,
          axisLabel: { color, formatter: '{value}%' },
          splitLine: { lineStyle: { color: gridColor, type: 'dashed' } },
        },
        series: lines.map(({ name, key, color }) => ({
          name,
          type: 'line',
          color,
          showSymbol: seconds.length === 1,
          connectNulls: false,
          areaStyle: key === 'p95_cpu' ? undefined : { opacity: 0.1 },
          // 漏掉的秒和无有效窗口的秒都留空，不把采样中断画成空闲。
          data: seconds.map((s) => bySecond.get(s)?.[key] ?? null),
        })),
      },
    }));
  });
</script>

<template>
  <section v-for="trend in options" :key="trend.title" class="min-w-0">
    <h4 class="mb-1 font-semibold text-gray-800 dark:text-gray-100">
      {{ trend.title }}
      <span class="ml-1 text-xs font-normal text-gray-500 dark:text-gray-400">每秒汇总</span>
    </h4>
    <div class="h-52 w-full">
      <VChart :option="trend.option" autoresize />
    </div>
  </section>
</template>
