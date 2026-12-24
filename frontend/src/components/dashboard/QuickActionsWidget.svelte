<script lang="ts">
  import { onDestroy } from 'svelte';
  import { t } from '../../i18n';
  import { apiFetch, apiFetchJSON } from '../../lib/api';
  import {
    showToast,
    showConfirm,
    activeKernelName,
    mihomoApiReady,
    mihomoOfflineReason,
    isConflict,
    isXray,
    kernelKnown
  } from '../../stores';
  import { kernelLabel } from '../../lib/kernelState';
  import Icon from '../../lib/components/Icon.svelte';
  import Card from '../Card.svelte';
  import Section from '../Section.svelte';
  import Spinner from '../Spinner.svelte';
  import { handleLayerError, onLayerEvent, post } from '../../lib/configLayer';
  // Только типы: клиенты источников и «Прокси» со сторами подключаются только своими разделами
  import type { RefreshOutcome, SourcesView } from '../../lib/configSources';
  import type {
    PingBatch,
    PingMemory,
    PingProfile,
    PingResult,
    PingSnapshot,
    PingStart
  } from '../../lib/configProxies';
  import { refreshToast } from '../../lib/nodesView';

  let isRefreshingSubs = $state(false);
  let isTestingLatency = $state(false);
  let latencyProgress = $state<{ done: number; total: number } | null>(null);
  let isResettingSessions = $state(false);
  let isCreatingBackup = $state(false);

  // Ресурсы отслеживания текущей пачки пинга вне реактивности
  let pingOff: (() => void) | null = null;
  let pingPollTimer: ReturnType<typeof setInterval> | null = null;
  let pingGuardTimer: ReturnType<typeof setTimeout> | null = null;
  let pingDebounceTimer: ReturnType<typeof setTimeout> | null = null;
  let trackedBatch: PingBatch | null = null;
  let pingPollInFlight = false;
  let destroyed = false;

  const PING_POLL_MS = 1500;
  const PING_DEBOUNCE_MS = 250;
  const PING_GUARD_MS = 120_000;

  // «Тест задержки» работает для обоих ядер (Xray и Mihomo) через общий сервис пинга панели:
  // блокируется только при конфликте ядер или до определения ядра.
  const latencyUnavailableReason = $derived($isConflict ? $t('kernel.conflict_blocked') : null);

  // «Сбросить сессии» ходит в Clash API Mihomo: при Xray или недоступном API объясняем причину.
  const offlineTitle = $derived(
    $mihomoOfflineReason ? $t(`dash.mihomo_offline_${$mihomoOfflineReason}`) : null
  );
  const sessionsUnavailableReason = $derived.by(() => {
    if ($mihomoApiReady || !$kernelKnown) return null;
    if ($isConflict) return $t('kernel.conflict_blocked');
    if ($isXray) return $t('dash.mihomo_offline_xray_active');
    return offlineTitle ?? $t('dash.mihomo_offline_not_running');
  });

  function stopLatencyTracking() {
    pingOff?.();
    pingOff = null;
    if (pingPollTimer !== null) {
      clearInterval(pingPollTimer);
      pingPollTimer = null;
    }
    if (pingGuardTimer !== null) {
      clearTimeout(pingGuardTimer);
      pingGuardTimer = null;
    }
    if (pingDebounceTimer !== null) {
      clearTimeout(pingDebounceTimer);
      pingDebounceTimer = null;
    }
    trackedBatch = null;
    pingPollInFlight = false;
    latencyProgress = null;
    isTestingLatency = false;
  }

  onDestroy(() => {
    destroyed = true;
    stopLatencyTracking();
  });

  // Итоги, после которых набор узлов ядер новый или прежний без ошибки
  const REFRESH_OK = new Set(['unchanged', 'applied', 'pending_updated']);

  /**
   * «Обновить подписки»: каждая включённая подписка обновляется тем же маршрутом, что и
   * «Обновить» на «Конфигурация → Узлы», по одной за раз (общий замок конвейера). Список
   * берётся из представления источников (GET /api/configlayer/sources); вкладка «Узлы» и
   * другие окна узнают об итоге из события sources.
   * Занятый конвейер или конфликт черновика останавливают обход с тостом слоя.
   */
  async function handleRefreshSubs() {
    if (isRefreshingSubs) return;
    isRefreshingSubs = true;
    try {
      let view: SourcesView;
      try {
        view = await apiFetchJSON<SourcesView>('/api/configlayer/sources');
      } catch (e: any) {
        if (e?.status === 401) return;
        showToast('error', e?.message || $t('cfg.nodes.refresh_failed'));
        return;
      }
      const ids = (Array.isArray(view?.sources) ? view.sources : [])
        .filter((s) => s.kind === 'subscription' && s.enabled)
        .map((s) => s.id);
      if (ids.length === 0) {
        showToast('info', $t('dash.qa_refresh_subs_none'));
        return;
      }
      showToast('info', $t('dash.qa_refresh_subs_progress'));
      const outcomes: RefreshOutcome[] = [];
      for (const id of ids) {
        try {
          outcomes.push(
            await post<RefreshOutcome>(
              '/api/configlayer/sources/refresh',
              { id },
              { timeoutMs: 90_000 }
            )
          );
        } catch (e: any) {
          if (e?.status === 401) return;
          handleLayerError(e);
          return;
        }
      }
      if (outcomes.length === 1) {
        const toast = refreshToast(outcomes[0]);
        let message = $t(toast.key, toast.params);
        if (toast.extra) message += `; ${$t(toast.extra.key, toast.extra.params)}`;
        showToast(toast.kind, message);
      } else {
        const ok = outcomes.filter(
          (o) => REFRESH_OK.has(o.outcome) && refreshToast(o).kind !== 'warning'
        ).length;
        const sum = (pick: (o: RefreshOutcome) => number) =>
          String(outcomes.reduce((n, o) => n + (pick(o) || 0), 0));
        showToast(
          ok === outcomes.length ? 'success' : 'warning',
          $t('dash.qa_refresh_subs_done', {
            ok: String(ok),
            total: String(outcomes.length),
            a: sum((o) => o.added),
            b: sum((o) => o.removed)
          })
        );
      }
    } finally {
      isRefreshingSubs = false;
    }
  }

  function summarizePingResults(
    batch: PingBatch,
    results: Record<string, PingResult>
  ): { alive: number; total: number; best: number | null } {
    const all = Object.values(results ?? {});
    const byKernel = batch.kernel ? all.filter((r) => r.kernel === batch.kernel) : all;
    const startedMs = batch.started_at ? Date.parse(batch.started_at) : Number.NaN;
    const sample = Number.isNaN(startedMs)
      ? byKernel
      : byKernel.filter((r) => {
          const at = Date.parse(r.at);
          return !Number.isNaN(at) && at >= startedMs;
        });

    let alive = 0;
    let best: number | null = null;
    for (const r of sample) {
      if (r.status === 'ok' && r.ms > 0) {
        alive++;
        if (best === null || r.ms < best) best = r.ms;
      }
    }
    const total = batch.total > 0 ? batch.total : sample.length;
    if (total > 0 && alive > total) {
      alive = total;
    }
    return { alive, total, best };
  }

  function finishLatencyBatch(batch: PingBatch, results: Record<string, PingResult>) {
    stopLatencyTracking();
    if (destroyed) return;
    if (batch.state === 'done') {
      const s = summarizePingResults(batch, results);
      if (s.best !== null) {
        showToast(
          'success',
          $t('dash.qa_latency_test_summary', {
            alive: String(s.alive),
            total: String(s.total),
            best: String(s.best)
          })
        );
      } else if (s.total === 0) {
        showToast('info', $t('dash.qa_latency_test_no_nodes'));
      } else {
        showToast('error', $t('dash.qa_latency_test_none_alive'));
      }
      return;
    }
    if (batch.state === 'cancelled') {
      showToast(
        'warning',
        $t('proxies.rt.ping.cancelled', {
          done: String(batch.done),
          total: String(batch.total)
        })
      );
      return;
    }
    if (batch.state === 'kernel_changed') {
      const k = kernelLabel($activeKernelName || batch.kernel) || batch.kernel;
      showToast('warning', $t('proxies.rt.ping.kernel_changed', { kernel: k }));
      return;
    }
    if (batch.reason_code === 'low_memory' && batch.memory_error) {
      showToast(
        'error',
        $t('proxies.rt.ping.low_memory', {
          need: String(batch.memory_error.need_mb),
          free: String(batch.memory_error.free_mb)
        })
      );
      return;
    }
    showToast('error', $t('dash.qa_latency_test_err'));
  }

  async function pollLatencyResults() {
    if (!trackedBatch || pingPollInFlight || destroyed) return;
    const expectedBatch = trackedBatch;
    const expectedId = expectedBatch.id;
    pingPollInFlight = true;
    try {
      const snap = await apiFetchJSON<PingSnapshot>('/api/configlayer/proxies/results');
      if (destroyed || trackedBatch?.id !== expectedId) return;
      const b = snap?.batch;
      if (!b) {
        stopLatencyTracking();
        showToast('error', $t('dash.qa_latency_test_err'));
        return;
      }
      if (b.id !== expectedId) {
        // На сервере одновременно активна максимум одна пачка: смена ID означает,
        // что запущенная нами пачка уже завершилась. Если следом стартовала чужая
        // пачка другого охвата (group / repick), не переподписываемся на неё.
        if (b.scope !== 'all') {
          finishLatencyBatch(
            { ...expectedBatch, state: 'done', done: expectedBatch.total },
            snap.results ?? {}
          );
          return;
        }
        if (b.state !== 'running') {
          finishLatencyBatch(b, snap.results ?? {});
        } else {
          trackedBatch = b;
          latencyProgress = { done: b.done, total: b.total };
        }
        return;
      }
      trackedBatch = b;
      latencyProgress = { done: b.done, total: b.total };
      if (b.state !== 'running') {
        finishLatencyBatch(b, snap.results ?? {});
      }
    } catch (e: unknown) {
      if ((e as { status?: number } | null)?.status === 401) {
        stopLatencyTracking();
      }
    } finally {
      pingPollInFlight = false;
    }
  }

  function scheduleLatencyPoll() {
    if (!trackedBatch || destroyed || pingDebounceTimer !== null) return;
    pingDebounceTimer = setTimeout(() => {
      pingDebounceTimer = null;
      void pollLatencyResults();
    }, PING_DEBOUNCE_MS);
  }

  function startLatencyTracking(batch: PingBatch) {
    trackedBatch = batch;
    pingOff = onLayerEvent('proxies', (data) => {
      if (!trackedBatch || destroyed) return;
      const kind = (data as { kind?: unknown } | null | undefined)?.kind;
      if (
        kind === undefined ||
        kind === 'ping' ||
        kind === 'batch' ||
        kind === 'heavy' ||
        kind === 'speedtest'
      ) {
        scheduleLatencyPoll();
      }
    });
    pingPollTimer = setInterval(() => {
      void pollLatencyResults();
    }, PING_POLL_MS);
    pingGuardTimer = setTimeout(() => {
      if (!trackedBatch || destroyed) return;
      stopLatencyTracking();
      showToast('warning', $t('dash.qa_latency_test_timeout'));
    }, PING_GUARD_MS);
  }

  function handleLatencyStartError(err: unknown) {
    const e = err as {
      status?: number;
      code?: string;
      message?: string;
      params?: PingMemory & { operation?: string };
    } | null;
    if (e?.status === 401) return;
    switch (e?.code) {
      case 'ping_no_targets':
        showToast('info', $t('dash.qa_latency_test_no_nodes'));
        return;
      case 'low_memory':
        if (e.params && e.params.need_mb !== undefined && e.params.free_mb !== undefined) {
          showToast(
            'error',
            $t('proxies.rt.ping.low_memory', {
              need: String(e.params.need_mb),
              free: String(e.params.free_mb)
            })
          );
          return;
        }
        break;
      case 'heavy_busy':
        showToast(
          'warning',
          e.params?.operation === 'speedtest'
            ? $t('proxies.rt.ping.busy_speed')
            : $t('proxies.rt.ping.busy')
        );
        return;
      case 'ping_busy':
        showToast('warning', $t('proxies.rt.ping.busy'));
        return;
      case 'kernel_restarting':
      case 'kernel_op_in_progress':
        showToast('warning', $t('proxies.rt.ping.restarting'));
        return;
      case 'ping_unavailable':
        showToast('error', $t('cfg.routing.err.ping_unavailable'));
        return;
    }
    showToast('error', e?.message || $t('dash.qa_latency_test_err'));
  }

  async function requestPingStart(confirmed?: true): Promise<PingStart> {
    const body: { scope: 'all'; confirmed?: true } = confirmed
      ? { scope: 'all', confirmed: true }
      : { scope: 'all' };
    return post<PingStart>('/api/configlayer/proxies/ping', body);
  }

  async function startLatencyWithConfirm(): Promise<PingStart | null> {
    try {
      return await requestPingStart();
    } catch (err: unknown) {
      const e = err as { status?: number; code?: string; data?: PingProfile } | null;
      if (e?.status === 401) {
        stopLatencyTracking();
        return null;
      }
      const pingLimits = e?.data?.limits?.ping;
      if (e?.status === 409 && e?.code === 'confirmation_required' && pingLimits) {
        const confirmed = await showConfirm({
          variant: 'warning',
          title: $t('proxies.rt.ping.confirm_title'),
          message: $t('proxies.rt.ping.confirm_message', {
            parallel: pingLimits.parallel,
            mem: pingLimits.mem_need_mb
          }),
          consequence: $t('speed.confirm.consequence'),
          confirmLabel: $t('speed.confirm.confirm')
        });
        if (!confirmed || destroyed) {
          stopLatencyTracking();
          return null;
        }
        return requestPingStart(true);
      }
      throw err;
    }
  }

  async function loadPingSnapshotResults(): Promise<Record<string, PingResult>> {
    try {
      const snap = await apiFetchJSON<PingSnapshot>('/api/configlayer/proxies/results');
      return snap?.results ?? {};
    } catch {
      // Если снимок не прочитался — покажем итог по данным пачки
      return {};
    }
  }

  async function handleLatencyTest() {
    if (isTestingLatency) return;
    isTestingLatency = true;
    latencyProgress = null;
    try {
      const start = await startLatencyWithConfirm();
      if (!start || destroyed) return;
      const batch = start.batch;
      if (!batch) {
        stopLatencyTracking();
        showToast('error', $t('dash.qa_latency_test_err'));
        return;
      }
      latencyProgress = { done: batch.done, total: batch.total };
      if (batch.state !== 'running') {
        const results = await loadPingSnapshotResults();
        finishLatencyBatch(batch, results);
        return;
      }
      showToast(
        'info',
        start.joined ? $t('proxies.rt.ping.joined') : $t('dash.qa_latency_test_progress')
      );
      startLatencyTracking(batch);
    } catch (err: unknown) {
      stopLatencyTracking();
      if (!destroyed) {
        handleLatencyStartError(err);
      }
    }
  }

  async function handleResetSessions() {
    if (isResettingSessions) return;
    const confirmed = await showConfirm({
      title: $t('dash.qa_reset_sessions_confirm_title'),
      message: $t('dash.qa_reset_sessions_confirm_msg'),
      confirmLabel: $t('dash.qa_reset_sessions_btn'),
      cancelLabel: $t('app.cancel'),
      variant: 'danger'
    });
    if (!confirmed) return;

    isResettingSessions = true;
    try {
      const res = await apiFetch('/api/mihomo/proxy/connections', { method: 'DELETE' });
      if (!res.ok) {
        const txt = await res.text();
        throw new Error(txt);
      }
      showToast('success', $t('dash.qa_reset_sessions_success'));
    } catch (e: any) {
      if (e?.status === 401) return;
      showToast('error', e?.message || $t('app.error'));
    } finally {
      isResettingSessions = false;
    }
  }

  async function handleDownloadBackup() {
    if (isCreatingBackup) return;
    isCreatingBackup = true;
    showToast('info', $t('dash.qa_backup_progress'));
    try {
      const dateStr = new Date().toISOString().slice(0, 10);
      const meta = await apiFetchJSON<{ id: string }>('/api/snapshots/create', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ label: `dashboard-backup-${dateStr}` }),
        timeoutMs: 120_000
      });
      if (meta && meta.id) {
        window.location.href = `/api/snapshots/${meta.id}/download`;
        showToast('success', $t('dash.qa_backup_success'));
      } else {
        showToast('error', $t('dash.qa_backup_err_id'));
      }
    } catch (e: any) {
      if (e?.status === 401) return;
      showToast('error', e?.message || $t('dash.qa_backup_err'));
    } finally {
      isCreatingBackup = false;
    }
  }
</script>

<div class="quick-actions-widget">
  <Section title={$t('dash.quick_actions')}>
    <Card flush>
      <div class="qa-grid">
        <!-- 1. Refresh Subscriptions -->
        <button
          type="button"
          class="qa-btn"
          data-testid="qa-refresh-subs"
          onclick={handleRefreshSubs}
          disabled={isRefreshingSubs}
          aria-busy={isRefreshingSubs || undefined}
          title={$t('dash.qa_refresh_subs_sub')}
        >
          <div class={['qa-icon-wrap', { 'is-loading': isRefreshingSubs }]}>
            {#if isRefreshingSubs}
              <Spinner size={14} tone="current" />
            {:else}
              <Icon name="subscriptions" size={16} color="var(--accent)" />
            {/if}
          </div>
          <div class="qa-content">
            <div class="qa-title">{$t('dash.qa_refresh_subs_title')}</div>
            <div class="qa-sub">{$t('dash.qa_refresh_subs_sub')}</div>
          </div>
          <span class="qa-chevron" aria-hidden="true"><Icon name="chevron-right" size={14} /></span>
        </button>

        <!-- 2. Latency Test -->
        <button
          type="button"
          class="qa-btn"
          data-testid="qa-latency-test"
          onclick={handleLatencyTest}
          disabled={isTestingLatency || !$kernelKnown || $isConflict}
          aria-busy={isTestingLatency || undefined}
          title={latencyUnavailableReason ?? $t('dash.qa_latency_test_sub')}
        >
          <div class={['qa-icon-wrap', { 'is-loading': isTestingLatency }]}>
            {#if isTestingLatency}
              <Spinner size={14} tone="current" />
            {:else}
              <Icon name="traffic" size={16} color="var(--accent)" />
            {/if}
          </div>
          <div class="qa-content">
            <div class="qa-title">{$t('dash.qa_latency_test_title')}</div>
            {#if isTestingLatency && latencyProgress && latencyProgress.total > 0}
              <div class="qa-sub">
                {$t('proxies.rt.ping.progress', {
                  done: String(latencyProgress.done),
                  total: String(latencyProgress.total)
                })}
              </div>
            {:else if isTestingLatency}
              <div class="qa-sub">{$t('dash.qa_latency_test_progress')}</div>
            {:else if latencyUnavailableReason}
              <div class="qa-sub qa-reason">{latencyUnavailableReason}</div>
            {:else}
              <div class="qa-sub">{$t('dash.qa_latency_test_sub')}</div>
            {/if}
          </div>
          <span class="qa-chevron" aria-hidden="true"><Icon name="chevron-right" size={14} /></span>
        </button>

        <!-- 3. Reset Sessions -->
        <button
          type="button"
          class="qa-btn qa-btn-destructive"
          data-testid="qa-reset-sessions"
          onclick={handleResetSessions}
          disabled={isResettingSessions || !$mihomoApiReady}
          aria-busy={isResettingSessions || undefined}
          title={sessionsUnavailableReason ?? $t('dash.qa_reset_sessions_sub')}
        >
          <div class={['qa-icon-wrap', 'icon-wrap-danger', { 'is-loading': isResettingSessions }]}>
            {#if isResettingSessions}
              <Spinner size={14} tone="current" />
            {:else}
              <Icon name="stop" size={16} color="var(--danger)" />
            {/if}
          </div>
          <div class="qa-content">
            <div class="qa-title title-danger">{$t('dash.qa_reset_sessions_title')}</div>
            {#if sessionsUnavailableReason}
              <div class="qa-sub qa-reason">{sessionsUnavailableReason}</div>
            {:else}
              <div class="qa-sub">{$t('dash.qa_reset_sessions_sub')}</div>
            {/if}
          </div>
          <span class="qa-chevron" aria-hidden="true"><Icon name="chevron-right" size={14} /></span>
        </button>

        <!-- 4. Download Backup -->
        <button
          type="button"
          class="qa-btn"
          data-testid="qa-download-backup"
          onclick={handleDownloadBackup}
          disabled={isCreatingBackup}
          aria-busy={isCreatingBackup || undefined}
          title={$t('dash.qa_backup_sub')}
        >
          <div class={['qa-icon-wrap', { 'is-loading': isCreatingBackup }]}>
            {#if isCreatingBackup}
              <Spinner size={14} tone="current" />
            {:else}
              <Icon name="download" size={16} color="var(--accent)" />
            {/if}
          </div>
          <div class="qa-content">
            <div class="qa-title">{$t('dash.qa_backup_title')}</div>
            <div class="qa-sub">{$t('dash.qa_backup_sub')}</div>
          </div>
          <span class="qa-chevron" aria-hidden="true"><Icon name="chevron-right" size={14} /></span>
        </button>
      </div>
    </Card>
  </Section>
</div>

<style>
  .quick-actions-widget {
    width: 100%;
  }

  /* Действия — строки одного списка: иконка, текст, шеврон. Без рамки у каждой плитки. */
  .qa-grid {
    display: flex;
    flex-direction: column;
  }

  .qa-grid > :global(* + *) {
    border-top: 1px solid var(--border);
  }

  .qa-btn {
    display: flex;
    align-items: center;
    gap: var(--spacing-3);
    width: 100%;
    min-height: 60px;
    padding: var(--spacing-3) var(--card-pad);
    border: 0;
    border-radius: 0;
    background: transparent;
    color: inherit;
    font-family: inherit;
    text-align: left;
    cursor: pointer;
    transition: background-color var(--transition-fast);
  }

  @media (hover: hover) {
    .qa-btn:hover:not(:disabled) {
      background: var(--surface-tint-faint);
    }

    .qa-btn:hover:not(:disabled) .qa-chevron {
      color: var(--fg-secondary);
      transform: translateX(2px);
    }
  }

  .qa-btn:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -2px;
  }

  .qa-btn:disabled {
    cursor: not-allowed;
  }

  /* Неактивная строка: гаснут значок и шеврон, а текст остаётся читаемым
     (вторичный цвет, не прозрачность) — в подписи написано, почему действие недоступно. */
  .qa-btn:disabled .qa-icon-wrap,
  .qa-btn:disabled .qa-chevron {
    opacity: 0.5;
  }

  .qa-btn:disabled .qa-title {
    color: var(--fg-secondary);
  }

  .qa-icon-wrap {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 32px;
    height: 32px;
    flex-shrink: 0;
    border-radius: var(--radius-md);
    background: var(--accent-soft);
    color: var(--accent);
  }

  .icon-wrap-danger {
    background: var(--danger-soft);
    color: var(--danger);
  }

  .qa-content {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-0-5);
    flex: 1;
    min-width: 0;
  }

  .qa-title {
    font-size: var(--font-size-base);
    font-weight: 600;
    color: var(--fg-primary);
    line-height: var(--leading-tight);
  }

  .title-danger {
    color: var(--danger);
  }

  .qa-sub {
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    line-height: var(--leading-normal);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .qa-reason {
    color: var(--fg-secondary);
    white-space: normal;
    overflow: visible;
    text-overflow: clip;
    overflow-wrap: anywhere;
  }

  .qa-chevron {
    display: flex;
    flex-shrink: 0;
    color: var(--fg-dim);
    transition:
      color var(--transition-fast),
      transform var(--transition-fast);
  }

  @media (max-width: 768px), (pointer: coarse) {
    .qa-btn {
      touch-action: manipulation;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .qa-chevron {
      transition: none;
    }

    .qa-btn:hover:not(:disabled) .qa-chevron {
      transform: none;
    }
  }

  :global(:root[data-motion='reduced']) .qa-chevron {
    transition: none;
  }

  :global(:root[data-motion='reduced']) .qa-btn:hover:not(:disabled) .qa-chevron {
    transform: none;
  }
</style>
