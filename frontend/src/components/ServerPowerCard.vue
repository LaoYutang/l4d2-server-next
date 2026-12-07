<script setup lang="ts">
  import { LoadingOutlined, ReloadOutlined } from '@ant-design/icons-vue';

  const getTooltipContainer = () => document.body;

  defineProps<{
    showPower: boolean;
    busy: boolean;
    running: 'start' | 'stop' | 'restart' | null;
  }>();

  defineEmits<{
    restart: [];
    start: [];
    stop: [];
  }>();
</script>

<template>
  <a-card
    :hoverable="!showPower && !busy"
    :body-style="{ padding: 0, height: '100%' }"
    class="power-card shadow-sm rounded-xl border-none bg-gradient-to-br from-red-50 to-white dark:from-red-900/20 dark:to-gray-800"
  >
    <div class="power-card-layout" :class="{ 'power-card-layout--split': showPower }">
      <button
        type="button"
        class="power-restart"
        :class="{ 'power-restart--standalone': !showPower }"
        :disabled="busy"
        @click="$emit('restart')"
      >
        <span class="power-restart-content flex flex-col items-center justify-center gap-2 text-center">
          <span
            class="power-restart-icon flex items-center justify-center bg-white dark:bg-gray-700 rounded-full shadow-sm text-red-500"
            aria-hidden="true"
          >
            <LoadingOutlined v-if="running === 'restart'" class="text-lg" />
            <ReloadOutlined v-else class="text-lg" />
          </span>
          <span class="power-restart-labels">
            <span class="power-restart-title block font-bold text-gray-800 dark:text-gray-100 text-sm">
              重启服务器
            </span>
            <span class="power-restart-description block text-[10px] text-gray-500 dark:text-gray-400 mt-0.5">
              断开所有连接并重启
            </span>
          </span>
        </span>
      </button>

      <div v-if="showPower" class="power-card-controls" role="group" aria-label="服务器启停">
        <a-tooltip
          title="启动"
          placement="right"
          :trigger="['hover', 'focus']"
          :get-popup-container="getTooltipContainer"
          :overlay-style="{ pointerEvents: 'none' }"
        >
          <button
            type="button"
            class="power-control power-start"
            aria-label="启动服务器"
            :disabled="busy"
            @click="$emit('start')"
          >
            <LoadingOutlined v-if="running === 'start'" aria-hidden="true" />
            <svg v-else class="power-control-icon" viewBox="0 0 20 20" aria-hidden="true">
              <path d="M5 2.75 17 10 5 17.25Z" />
            </svg>
          </button>
        </a-tooltip>

        <a-tooltip
          title="停止"
          placement="right"
          :trigger="['hover', 'focus']"
          :get-popup-container="getTooltipContainer"
          :overlay-style="{ pointerEvents: 'none' }"
        >
          <button
            type="button"
            class="power-control power-stop"
            aria-label="停止服务器"
            :disabled="busy"
            @click="$emit('stop')"
          >
            <LoadingOutlined v-if="running === 'stop'" aria-hidden="true" />
            <svg v-else class="power-control-icon" viewBox="0 0 20 20" aria-hidden="true">
              <rect x="2.75" y="2.75" width="14.5" height="14.5" rx="2.5" />
            </svg>
          </button>
        </a-tooltip>
      </div>
    </div>
  </a-card>
</template>

<style scoped>
  @reference "../style.css";

  .power-card {
    --power-controls-width: 45px;
    container-type: inline-size;
    overflow: hidden;
  }

  .power-card-layout {
    display: flex;
    height: 100%;
  }

  .power-restart,
  .power-control {
    @apply border-0 bg-transparent transition-colors duration-300 motion-reduce:transition-none;
    cursor: pointer;
  }

  .power-restart {
    min-width: 0;
    flex: 1;
    padding: 12px;
  }

  .power-card-layout--split .power-restart {
    /* Match the right rail with left inset so the content stays on the card's midline. */
    padding-inline: calc(var(--power-controls-width) + 1px) 1px;
  }

  .power-restart-labels {
    max-width: 100%;
    overflow-wrap: anywhere;
    text-wrap: balance;
  }

  .power-restart-icon {
    @apply transition-transform duration-300 motion-reduce:transition-none;
    width: min(2.5rem, 100%);
    aspect-ratio: 1;
  }

  .power-card-controls {
    @apply border-l border-slate-200/80 dark:border-slate-600/50;
    display: grid;
    grid-template-rows: repeat(2, minmax(44px, 1fr));
    flex: 0 0 var(--power-controls-width);
  }

  .power-control {
    @apply grid place-items-center text-lg text-slate-500 dark:text-slate-400;
    width: 100%;
    min-width: 44px;
    min-height: 44px;
    height: 100%;
  }

  .power-start {
    @apply border-b border-slate-200/80 dark:border-slate-600/50;
  }

  .power-control-icon {
    width: 18px;
    height: 18px;
    fill: none;
    stroke: currentColor;
    stroke-width: 1.6;
    stroke-linecap: round;
    stroke-linejoin: round;
  }

  .power-restart:focus-visible,
  .power-control:focus-visible {
    @apply outline-2 -outline-offset-2 outline-blue-500 dark:outline-blue-400;
  }

  .power-restart:disabled,
  .power-control:disabled {
    cursor: default;
    opacity: 0.6;
  }

  @media (hover: hover) and (pointer: fine) {
    .power-restart:not(:disabled):hover {
      @apply bg-red-100/70 dark:bg-red-900/20;
    }

    .power-control:not(:disabled):hover {
      @apply bg-slate-100/80 dark:bg-slate-700/35;
    }
  }

  @container (max-width: 165px) {
    .power-card-layout--split .power-restart-content {
      gap: 4px;
    }

    .power-card-layout--split .power-restart-title {
      font-size: 10.75px;
      line-height: 1.25;
      letter-spacing: -0.03em;
    }

    .power-card-layout--split .power-restart-description {
      line-height: 1.25;
    }
  }

  @media (hover: hover) and (pointer: fine) and (prefers-reduced-motion: no-preference) {
    .power-restart--standalone:not(:disabled):hover .power-restart-icon {
      transform: scale(1.1);
    }
  }
</style>
