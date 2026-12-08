<script setup lang="ts">
  import { computed, ref, watch } from 'vue';
  import { UserOutlined } from '@ant-design/icons-vue';
  import { theme } from 'ant-design-vue';
  import { api, type SteamPlayerLookup } from '../services/api';
  import { getSteamWeaponRows } from '../utils/steamWeapons';

  const player = defineModel<{ name: string; steamId64: string } | null>('player', { required: true });
  const { token } = theme.useToken();
  const detailsColors = computed(() => ({
    '--steam-player-surface': token.value.colorBgContainer,
    '--steam-player-border': token.value.colorBorder,
    '--steam-player-divider': token.value.colorBorderSecondary,
    '--steam-player-table-header': token.value.colorFillSecondary,
    '--steam-player-label': token.value.colorTextSecondary,
    '--steam-player-avatar-bg': token.value.colorPrimaryBg,
    '--steam-player-avatar-icon': token.value.colorPrimaryText,
    '--steam-player-focus': token.value.colorPrimary,
  }));
  const lookup = ref<SteamPlayerLookup | null>(null);
  const loading = ref(false);
  const requestError = ref('');

  watch(player, async (selected, _, onCleanup) => {
    lookup.value = null;
    requestError.value = '';
    loading.value = Boolean(selected);
    if (!selected) return;

    const controller = new AbortController();
    const timeout = window.setTimeout(() => {
      controller.abort();
      requestError.value = '查询 Steam 玩家资料超时，请稍后重试。';
      loading.value = false;
    }, 15000);
    onCleanup(() => {
      window.clearTimeout(timeout);
      controller.abort();
    });

    try {
      const data = await api.getSteamPlayer(selected.steamId64, controller.signal);
      if (!controller.signal.aborted) lookup.value = data;
    } catch {
      if (!controller.signal.aborted) requestError.value = '查询 Steam 玩家资料失败，请稍后重试。';
    } finally {
      window.clearTimeout(timeout);
      if (!controller.signal.aborted) loading.value = false;
    }
  });

  const overviewLabels: Record<string, string> = {
    games_played: '游戏场次',
    finales_survived: '幸存结局',
    infected_killed: '击杀感染者',
    first_aid_kits_used: '使用急救包',
    first_aid_kits_shared: '分享急救包',
    pills_used: '使用止痛药',
    pills_shared: '分享止痛药',
    adrenaline_used: '使用肾上腺素',
    adrenaline_shared: '分享肾上腺素',
    defibrillators_used: '使用除颤器',
    teammates_revived: '救起队友',
    teammates_protected: '保护队友',
    times_revived: '被队友救起',
    times_protected: '被队友保护',
    friendly_fire_damage: '友军伤害',
  };
  const weaponStatLabels: Record<string, string> = {
    shots: '开火', hits: '命中', kills: '击杀', headshots: '爆头', damage: '伤害',
  };
  const weaponRateLabels = new Map([
    ['accuracy_percent', '命中率'],
    ['headshot_rate_percent', '爆头率'],
  ]);
  const statusNotices = {
    profile_private: { type: 'info', message: '该玩家的 Steam 资料未公开。' },
    player_not_found: { type: 'info', message: 'Steam 未找到该玩家。' },
    upstream_rate_limited: { type: 'warning', message: '查询过于频繁，请稍后重试。' },
    upstream_failure: { type: 'error', message: 'Steam 服务查询失败，请稍后重试。' },
    service_unavailable: { type: 'error', message: 'Steam 玩家资料服务暂不可用，请稍后重试。' },
  } as const;

  const profile = computed(() => lookup.value?.player);
  const game = computed(() => lookup.value?.game);
  const overview = computed(() => {
    const values = game.value?.overview ?? {};
    return [...new Set([...Object.keys(overviewLabels), ...Object.keys(values)])]
      .filter((key) => Object.prototype.hasOwnProperty.call(values, key))
      .map((key) => ({ key, label: overviewLabels[key] ?? key, value: values[key] }));
  });
  const weapons = computed(() => getSteamWeaponRows(game.value?.weapons));
  const weaponStats = computed(() => {
    const fields = new Set(weapons.value.flatMap(({ stats }) => Object.keys(stats)));
    return [...new Set([...Object.keys(weaponStatLabels), ...fields])]
      .filter((field) => fields.has(field) && !weaponRateLabels.has(field));
  });
  const hasStats = computed(() => game.value?.playtime_seconds != null || overview.value.length > 0 || weapons.value.length > 0);
  const notice = computed(() => {
    if (requestError.value) return { type: 'error' as const, message: requestError.value };
    const status = lookup.value?.status;
    if (status === 'game_stats_unavailable') {
      return { type: 'info' as const, message: hasStats.value ? '部分《求生之路 2》统计暂不可用。' : '暂无可用的《求生之路 2》统计。' };
    }
    if (status && status !== 'ok') return statusNotices[status];
    return null;
  });

  const avatar = computed(() => {
    try {
      const url = new URL(profile.value?.avatar_url ?? '');
      if (url.protocol === 'https:') return url.href;
    } catch {
      // An absent or invalid avatar uses the default icon.
    }
    return undefined;
  });

  const numberFormat = new Intl.NumberFormat('zh-CN');
  const playtime = computed(() => {
    const seconds = game.value?.playtime_seconds;
    if (seconds == null) return '—';
    const hours = Math.floor(seconds / 3600);
    const minutes = Math.floor(seconds / 60) % 60;
    return [
      hours ? `${numberFormat.format(hours)}\u00a0小时` : '',
      minutes ? `${minutes}\u00a0分钟` : '',
      seconds % 60 || seconds === 0 ? `${seconds % 60}\u00a0秒` : '',
    ].filter(Boolean).join(' ');
  });

  const formatCount = (value: number | undefined) => value == null ? '—' : numberFormat.format(value);
  const formatRate = (value: number | undefined) => value == null ? '—' : `${numberFormat.format(value)}%`;
</script>

<template>
  <a-modal
    :open="Boolean(player)"
    title="Steam 玩家资料"
    width="760px"
    wrap-class-name="steam-player-modal"
    :footer="null"
    @cancel="player = null"
  >
    <div v-if="player" :style="detailsColors" class="steam-player-details flex flex-col gap-4 overflow-y-auto pr-1">
      <div class="steam-player-surface flex items-center gap-3 rounded-xl p-4">
        <div class="steam-player-avatar flex size-12 shrink-0 items-center justify-center overflow-hidden rounded-full text-xl">
          <img v-if="avatar" :src="avatar" alt="" referrerpolicy="no-referrer" class="size-full object-cover" />
          <UserOutlined v-else />
        </div>
        <div class="min-w-0">
          <div class="break-words text-base font-semibold">{{ profile?.nickname || player.name }}</div>
          <div class="steam-player-label break-all text-xs">SteamID64 {{ player.steamId64 }}</div>
          <a
            v-if="profile"
            :href="`https://steamcommunity.com/profiles/${profile.steamid64}`"
            target="_blank"
            rel="noopener noreferrer"
            class="text-xs"
          >Steam 社区资料</a>
        </div>
      </div>

      <div v-if="loading" role="status" class="flex items-center justify-center gap-3 py-8">
        <a-spin />
        <span>正在查询 Steam 玩家资料…</span>
      </div>
      <a-alert v-if="notice" :type="notice.type" :message="notice.message" show-icon />

      <template v-if="hasStats">
        <section>
          <h3 class="mb-2 font-semibold">求生之路 2 统计</h3>
          <dl class="!mb-0 grid grid-cols-2 gap-2 sm:grid-cols-4">
            <div class="steam-player-surface rounded-lg p-3">
              <dt class="steam-player-label text-xs">游戏内累计时长</dt>
              <dd class="!mb-0 mt-1 font-semibold tabular-nums">{{ playtime }}</dd>
            </div>
            <div v-for="item in overview" :key="item.key" class="steam-player-surface rounded-lg p-3">
              <dt class="steam-player-label break-words text-xs">{{ item.label }}</dt>
              <dd class="!mb-0 mt-1 font-semibold tabular-nums">{{ formatCount(item.value) }}</dd>
            </div>
          </dl>
        </section>

        <section v-if="weapons.length">
          <div class="mb-2 flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
            <h3 id="steam-player-weapon-heading" class="!mb-0 font-semibold">武器统计</h3>
            <p class="steam-player-label !mb-0 text-xs">— 表示 Steam 查询接口未返回该项数据。</p>
          </div>
          <p class="steam-player-label mb-2 text-sm sm:hidden">左右滑动查看数据，武器名称固定。</p>
          <div
            class="steam-player-surface steam-player-weapon-scroll overflow-x-auto rounded-lg"
            role="region"
            aria-labelledby="steam-player-weapon-heading"
            tabindex="0"
          >
            <table class="steam-player-weapon-table w-full whitespace-nowrap text-sm">
              <thead class="steam-player-table-header">
                <tr>
                  <th scope="col" class="steam-player-weapon-name px-3 py-2 text-left">武器</th>
                  <th v-for="[field, label] in weaponRateLabels" :key="field" scope="col" class="px-3 py-2 text-right">
                    {{ label }}
                  </th>
                  <th v-for="field in weaponStats" :key="field" scope="col" class="px-3 py-2 text-right">
                    {{ weaponStatLabels[field] ?? field }}
                  </th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="{ id, label, stats } in weapons" :key="id" class="steam-player-table-row">
                  <th :title="id" scope="row" class="steam-player-weapon-name px-3 py-2 text-left font-medium">{{ label }}</th>
                  <td v-for="[field] in weaponRateLabels" :key="field" class="steam-player-label px-3 py-2 text-right tabular-nums">
                    {{ formatRate(stats[field]) }}
                  </td>
                  <td v-for="field in weaponStats" :key="field" class="px-3 py-2 text-right tabular-nums">
                    {{ formatCount(stats[field]) }}
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </section>
      </template>
    </div>
  </a-modal>
</template>

<style scoped>
  .steam-player-details {
    max-height: 65vh;
  }

  .steam-player-surface {
    background-color: var(--steam-player-surface);
    border: 1px solid var(--steam-player-border);
  }

  .steam-player-label {
    color: var(--steam-player-label);
  }

  .steam-player-avatar {
    background-color: var(--steam-player-avatar-bg);
    color: var(--steam-player-avatar-icon);
  }

  .steam-player-table-header {
    background-color: var(--steam-player-table-header);
  }

  .steam-player-weapon-scroll {
    overscroll-behavior-inline: contain;
  }

  .steam-player-weapon-scroll:focus-visible {
    outline: 2px solid var(--steam-player-focus);
    outline-offset: -2px;
  }

  .steam-player-weapon-table {
    border-collapse: separate;
    border-spacing: 0;
  }

  .steam-player-table-row > * {
    border-top: 1px solid var(--steam-player-divider);
  }

  .steam-player-weapon-name {
    position: sticky;
    inset-inline-start: 0;
    z-index: 1;
    min-inline-size: 5.5rem;
    max-inline-size: 8.5rem;
    white-space: normal;
    overflow-wrap: anywhere;
    background-color: var(--steam-player-surface);
    box-shadow: 1px 0 0 var(--steam-player-border);
  }

  .steam-player-table-header .steam-player-weapon-name {
    z-index: 2;
    background-image: linear-gradient(var(--steam-player-table-header), var(--steam-player-table-header));
  }

  @media (max-width: 575px) {
    :global(.steam-player-modal .ant-modal) {
      top: 0;
      max-width: calc(100vw - 16px);
      margin: 8px auto;
      padding-bottom: 0;
    }

    :global(.steam-player-modal .ant-modal-content) {
      padding: 16px 14px;
    }

    .steam-player-details {
      max-height: calc(100vh - 80px);
      max-height: calc(100dvh - 80px);
    }

    .steam-player-weapon-name {
      inline-size: 5rem;
      min-inline-size: 5rem;
      padding-inline: 10px;
    }
  }
</style>
