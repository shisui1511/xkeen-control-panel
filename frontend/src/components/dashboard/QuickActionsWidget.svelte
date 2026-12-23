<script lang="ts">
  import { t } from '../../i18n';
  import { apiFetch, apiFetchJSON } from '../../lib/api';
  import {
    showToast,
    showConfirm,
    mihomoApiReady,
    mihomoOfflineReason,
    isConflict,
    isXray,
    kernelKnown
  } from '../../stores';
  import Icon from '../../lib/components/Icon.svelte';
  import Card from '../Card.svelte';
  import Section from '../Section.svelte';
  import Spinner from '../Spinner.svelte';
  import { summarizeGroupDelay } from '../../lib/groupDelay';
  import { handleLayerError, post } from '../../lib/configLayer';
  // Только типы: клиент источников с его сторами подключает раздел «Конфигурация»
  import type { RefreshOutcome, SourcesView } from '../../lib/configSources';
  import { refreshToast } from '../../lib/nodesView';

  let isRefreshingSubs = $state(false);
  let isTestingLatency = $state(false);
  let isResettingSessions = $state(false);
  let isCreatingBackup = $state(false);

  // Тест задержки и сброс сессий ходят в API Mihomo: пока он не отвечает, кнопки неактивны,
  // а title объясняет причину. Подписки и резервная копия от API ядра не зависят.
  const offlineTitle = $derived(
    $mihomoOfflineReason ? $t(`dash.mihomo_offline_${$mihomoOfflineReason}`) : null
  );
  // Причина видна прямо в подписи строки, а не только во всплывающей подсказке:
  // серая кнопка без объяснения выглядит сломанной.
  const unavailableReason = $derived.by(() => {
    if ($mihomoApiReady || !$kernelKnown) return null;
    if ($isConflict) return $t('kernel.conflict_blocked');
    if ($isXray) return $t('dash.mihomo_offline_xray_active');
    return offlineTitle ?? $t('dash.mihomo_offline_not_running');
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

  async function handleLatencyTest() {
    if (isTestingLatency) return;
    isTestingLatency = true;
    showToast('info', $t('dash.qa_latency_test_progress'));
    try {
      const targetUrl = encodeURIComponent('http://www.gstatic.com/generate_204');
      const global = await apiFetchJSON<{ all?: string[]; now?: string }>(
        '/api/mihomo/proxy/proxies/GLOBAL'
      );
      const res = await apiFetch(
        `/api/mihomo/proxy/group/GLOBAL/delay?url=${targetUrl}&timeout=5000`
      );
      if (res.ok) {
        // The group endpoint returns { member: delayMs } for every member.
        const s = summarizeGroupDelay(await res.json(), global.all ?? [], global.now);
        if (s.current !== null && global.now) {
          showToast(
            'success',
            $t('dash.qa_latency_test_current', {
              name: global.now,
              delay: String(s.current),
              alive: String(s.alive),
              total: String(s.total)
            })
          );
        } else if (s.best !== null) {
          showToast(
            'success',
            $t('dash.qa_latency_test_summary', {
              alive: String(s.alive),
              total: String(s.total),
              best: String(s.best)
            })
          );
        } else {
          showToast('error', $t('dash.qa_latency_test_none_alive'));
        }
        return;
      }
      // Older cores without group delay: measure GLOBAL itself.
      const data = await apiFetchJSON<{ delay?: number }>(
        `/api/mihomo/proxy/proxies/GLOBAL/delay?url=${targetUrl}&timeout=5000`
      );
      if (data?.delay) {
        showToast('success', $t('dash.qa_latency_test_success', { delay: String(data.delay) }));
      } else {
        showToast('error', $t('dash.qa_latency_test_err'));
      }
    } catch (e: any) {
      if (e?.status === 401) return;
      showToast('error', e?.message || $t('dash.qa_latency_test_err'));
    } finally {
      isTestingLatency = false;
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
          onclick={handleLatencyTest}
          disabled={isTestingLatency || !$mihomoApiReady}
          aria-busy={isTestingLatency || undefined}
          title={unavailableReason ?? $t('dash.qa_latency_test_sub')}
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
            {#if unavailableReason}
              <div class="qa-sub qa-reason">{unavailableReason}</div>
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
          onclick={handleResetSessions}
          disabled={isResettingSessions || !$mihomoApiReady}
          aria-busy={isResettingSessions || undefined}
          title={unavailableReason ?? $t('dash.qa_reset_sessions_sub')}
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
            {#if unavailableReason}
              <div class="qa-sub qa-reason">{unavailableReason}</div>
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
