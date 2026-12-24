<script lang="ts">
  import { get } from 'svelte/store';
  import { t, tp } from '../../i18n';
  import { showConfirm } from '../../stores';
  import Button from '../Button.svelte';
  import Spinner from '../Spinner.svelte';
  import Icon from '../../lib/components/Icon.svelte';
  import {
    applyFailed,
    draftChanges,
    driftCount,
    layerStatus,
    applyNow,
    resetDraft,
    handleLayerError
  } from '../../lib/configLayer';
  import { routingView, loadRouting } from '../../lib/configRouting';
  import { geodataView, loadGeodata } from '../../lib/configGeodata';
  import TakeRoutingModal from './routing/TakeRoutingModal.svelte';
  import { ownerState } from './routing/routingOwner';
  import ApplyPreviewModal from './ApplyPreviewModal.svelte';
  import { applyPreviewOpen, openApplyPreview } from '../../lib/configPreview';
  import { applyCheckHint, applyGate, applyGateHint, applyHolderHint } from './applyGate';

  interface Props {
    /** Без полосы: остаются только перехват взятия и окно изменений (страница мастера, 149 D-23 шаг 5). */
    bare?: boolean;
  }

  let { bare = false }: Props = $props();

  let resetting = $state(false);

  // Причины блокировки считает общий стор applyGate: полоса и шаг 5 мастера читают один
  // источник, а не свои копии (149 D-08, D-15)
  const ready = $derived($applyGate.ready);
  const firstLoad = $derived($applyGate.firstLoad);
  const refreshing = $derived($applyGate.refreshing);
  const shown = $derived(ready || refreshing);
  const dirty = $derived($applyGate.dirty);
  const lost = $derived($applyGate.lost);
  const failed = $derived($applyFailed);
  // Применение идёт из этой вкладки (флаг ставится до ответа сервера) или из другой (D-16)
  const applyingHere = $derived($applyGate.applyingHere);
  const applyingOther = $derived($applyGate.applyingOther);
  // Менеджер geodata держит общий замок (D-11): -ug, установка jq, уборка записи или запись
  // xkeen.json по кнопке. Пока замок занят, «Применить» неактивна и рядом видна причина
  const holderHint = $derived(applyHolderHint($applyGate, $t));
  // Локальный «идёт сброс» складывается только в занятость полосы, не в общий стор
  const busy = $derived($applyGate.busy || resetting);
  // В чистом состоянии без правок, активного хода, потери связи, занятости замка и ошибки
  // применения полоса не рендерится и занимает 0px sticky-высоты (CFG2-01, D097)
  const showDraftBar = $derived(!bare && (dirty || busy || lost || holderHint !== '' || failed));
  // Кнопки появляются вместе с первой правкой или идущим применением
  const showActions = $derived(!firstLoad && (dirty || busy));
  const blockedByDrift = $derived($applyGate.blockedByDrift);
  // Проблемы проверки черновика (пустая группа, нет списка, цикл): «Применить» отказывает,
  // пока их не исправят (GRP-05, SRC-07)
  const checkCount = $derived($applyGate.checkCount);
  const conflictText = $derived($t('cfg.apply_blocked_conflict'));
  const driftText = $derived($t('cfg.apply_blocked_drift', { k: $driftCount }));
  // Связь со слоем потеряна: состояние черновика на сервере неизвестно, поэтому обе кнопки
  // неактивны, а «Применить» в title называет ту же причину, что и строка статуса
  const applyHint = $derived(applyGateHint($applyGate, $t));
  const checkHint = $derived(applyCheckHint($applyGate, $t));
  const showReasons = $derived(
    (shown && dirty && ($applyGate.blockedByConflict || blockedByDrift || checkCount > 0)) ||
      (failed && dirty && !busy)
  );

  // «Применить» при группах или правилах в черновике, пока маршрутизацией управляет XKeen:
  // сначала диалог взятия с тремя исходами (D-01)
  let interceptOpen = $state(false);

  async function shouldIntercept(): Promise<boolean> {
    if ($ownerState.kind !== 'xkeen') return false;
    if (get(routingView) === null) await loadRouting();
    const view = get(routingView);
    return (view?.groups.length ?? 0) > 0 || (view?.rules.length ?? 0) > 0;
  }

  // «Применить» открывает окно изменений, а не конвейер (D-08): конвейер запускает только
  // «Применить изменения» в окне, с ревизией черновика, которую окно показало
  async function onApply() {
    // Конфликт ядер (D-18): правки в черновик принимаются, а окно изменений не открывается
    if ($applyGate.blockedByConflict) return;
    if (await shouldIntercept()) {
      interceptOpen = true;
      return;
    }
    openApplyPreview();
  }

  /**
   * Единственный вход шага 5 мастера в «Применить»: тот же путь, что у кнопки полосы —
   * перехват взятия маршрутизации, затем окно изменений. Конвейер запускает только
   * «Применить изменения» в окне, с ревизией черновика, которую окно показало (149 D-08).
   */
  export function apply(): void {
    void onApply();
  }

  async function onReset() {
    const confirmed = await showConfirm({
      variant: 'warning',
      title: $t('cfg.confirm.reset_title'),
      message: $t('cfg.confirm.reset_message', { n: $draftChanges }),
      consequence: $t('cfg.confirm.reset_consequence'),
      confirmLabel: $t('cfg.confirm.reset_ok')
    });
    if (!confirmed) return;
    resetting = true;
    try {
      await resetDraft();
      // Пометки менеджера тоже сброшены: «Списки» перечитываются, не дожидаясь события
      if (get(geodataView) !== null) void loadGeodata();
    } catch (err) {
      handleLayerError(err);
    } finally {
      resetting = false;
    }
  }
</script>

{#if showDraftBar}
  <section
    class="draft-bar"
    data-testid="config-draftbar"
    aria-label={$t('cfg.draftbar_label')}
    aria-busy={refreshing || $layerStatus === 'loading'}
  >
    <div class="draft-bar-status" aria-live="polite">
      {#if lost}
        <span class="status-line status-muted">
          <span class="spinner" aria-hidden="true"></span>
          <span class="status-text">{$t('cfg.sse_lost')}</span>
        </span>
      {:else if applyingHere}
        <span class="status-line">
          <span class="spinner" aria-hidden="true"></span>
          <span class="status-text">{$t('cfg.applying')}</span>
        </span>
      {:else if applyingOther}
        <span class="status-line">
          <span class="status-icon status-icon-info"><Icon name="info" size={14} /></span>
          <span class="status-text">{$t('cfg.applying_other_tab')}</span>
        </span>
      {:else if shown && dirty}
        <span class="status-line">
          <span class="status-icon status-icon-accent"><Icon name="edit" size={14} /></span>
          <span class="status-text label-long">{$t('cfg.draft_dirty', { n: $draftChanges })}</span>
          <span class="status-text label-short">
            {$t('cfg.draft_dirty_short', { n: $draftChanges })}
          </span>
          {#if refreshing}<Spinner size={16} />{/if}
        </span>
      {:else if failed}
        <span class="status-line" data-testid="config-apply-failed">
          <span class="status-icon status-icon-danger"><Icon name="warning" size={14} /></span>
          <span class="status-text">{$t('cfg.apply_failed_bar')}</span>
        </span>
      {:else if shown}
        <span class="status-line">
          <span class="status-icon status-icon-info"><Icon name="info" size={14} /></span>
          <span class="status-text">{$t('cfg.draft_clean')}</span>
          {#if refreshing}<Spinner size={16} />{/if}
        </span>
      {/if}
    </div>
    {#if showActions}
      <div class="draft-bar-actions">
        <Button
          variant="secondary"
          class="draft-bar-btn"
          ariaLabel={$t('cfg.reset_aria')}
          title={lost ? $t('cfg.sse_lost') : $t('cfg.reset_aria')}
          disabled={!ready || !dirty || busy || lost}
          onclick={onReset}
        >
          {$t('cfg.reset')}
        </Button>
        <Button
          variant="primary"
          class="draft-bar-btn"
          data-testid="config-apply"
          ariaLabel={$t('cfg.apply_aria')}
          disabled={!$applyGate.canApply || resetting}
          loading={applyingHere}
          title={applyHint}
          onclick={onApply}
        >
          {$t('cfg.apply')}
        </Button>
      </div>
    {/if}
    {#if showReasons || holderHint !== ''}
      <div class="draft-bar-reasons">
        {#if failed && dirty && !busy}
          <span class="status-sub status-sub-danger" data-testid="config-apply-failed">
            {$t('cfg.apply_failed_bar')}
          </span>
        {/if}
        {#if $applyGate.blockedByConflict}
          <span class="status-sub" data-testid="config-apply-blocked-conflict">{conflictText}</span>
        {/if}
        {#if shown && dirty && blockedByDrift}
          <span class="status-sub" data-testid="config-apply-blocked-drift">{driftText}</span>
        {/if}
        {#if shown && dirty && checkCount > 0}
          <span class="status-sub" title={checkHint} data-testid="config-apply-blocked">
            {$tp('cfg.apply_blocked_checks', checkCount)}
            {#if $applyGate.checkSection}{checkHint}{/if}
          </span>
        {/if}
        {#if holderHint !== ''}
          <span class="status-sub status-holder" title={holderHint} data-testid="config-geo-busy">
            {holderHint}
          </span>
        {/if}
      </div>
    {/if}
  </section>
{/if}

<TakeRoutingModal open={interceptOpen} mode="intercept" onclose={() => (interceptOpen = false)} />

<ApplyPreviewModal
  open={$applyPreviewOpen}
  onclose={() => applyPreviewOpen.set(false)}
  onconfirm={(rev) => applyNow(rev)}
/>

<style>
  .draft-bar {
    position: sticky;
    /* Под приклеенным баннером окна подтверждения DNS (--dns-banner-h, 0 без окна) */
    top: calc(0px + var(--dns-banner-h, 0px));
    z-index: var(--z-sticky-banner);
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    column-gap: var(--spacing-4);
    row-gap: var(--spacing-1);
    min-height: 44px;
    padding: var(--spacing-3) calc(var(--spacing-4) + var(--safe-right)) var(--spacing-3)
      calc(var(--spacing-4) + var(--safe-left));
    border-radius: var(--radius-lg);
    background: var(--bg-card);
    border: 1px solid var(--border);
    box-shadow: var(--shadow-sm);
    font-size: var(--font-size-base);
    line-height: 1.5;
  }

  @supports (backdrop-filter: blur(1px)) {
    .draft-bar {
      background: color-mix(in srgb, var(--bg-card) 88%, var(--bg-elevated));
      backdrop-filter: blur(var(--blur-chrome)) saturate(1.2);
      -webkit-backdrop-filter: blur(var(--blur-chrome)) saturate(1.2);
    }
  }

  @media (forced-colors: active) {
    .draft-bar {
      backdrop-filter: none;
      -webkit-backdrop-filter: none;
      background: var(--bg-card);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .draft-bar {
      backdrop-filter: none;
      -webkit-backdrop-filter: none;
      background: var(--bg-card);
    }
  }

  :global(:root[data-motion='reduced']) .draft-bar {
    backdrop-filter: none;
    -webkit-backdrop-filter: none;
    background: var(--bg-card);
  }

  .draft-bar-status {
    display: flex;
    align-items: center;
    flex: 1;
    min-width: 0;
  }

  .status-line {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-2);
    min-width: 0;
    color: var(--fg-primary);
    font-variant-numeric: tabular-nums;
  }

  .status-text {
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .label-short {
    display: none;
  }

  .status-muted {
    color: var(--fg-dim);
    font-size: var(--font-size-xs);
  }

  .status-icon {
    display: inline-flex;
    flex-shrink: 0;
  }

  .status-icon-accent {
    color: var(--accent);
  }

  .status-icon-danger {
    color: var(--danger);
  }

  .status-icon-info {
    color: var(--fg-secondary);
  }

  /* Причины блокировки — второй строкой под рядом статуса и кнопок */
  .draft-bar-reasons {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
    flex-basis: 100%;
    min-width: 0;
  }

  .status-sub {
    color: var(--warning);
    font-size: var(--font-size-base);
    font-variant-numeric: tabular-nums;
    overflow-wrap: anywhere;
  }

  .status-sub-danger {
    color: var(--danger);
  }

  .status-holder {
    color: var(--fg-secondary);
  }

  .draft-bar-actions {
    display: flex;
    gap: var(--spacing-2);
    flex-shrink: 0;
  }

  .draft-bar-actions :global(.draft-bar-btn) {
    flex-shrink: 0;
    white-space: nowrap;
  }

  @media (max-width: 768px) {
    /* Один ряд: статус слева, кнопки по содержимому справа; высота с правками ≤ 64 px */
    .draft-bar {
      column-gap: var(--spacing-2);
      padding: var(--spacing-2) calc(var(--spacing-3) + var(--safe-right)) var(--spacing-2)
        calc(var(--spacing-3) + var(--safe-left));
      /* Липкая мобильная шапка (.mobile-header, 69 px + safe-area) иначе перекрыла бы полосу */
      top: calc(var(--mhdr-total) + var(--dns-banner-h, 0px));
    }
  }

  @media (max-width: 480px) {
    .label-long {
      display: none;
    }

    .label-short {
      display: inline;
    }
  }
</style>
