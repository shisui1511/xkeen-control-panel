<script lang="ts">
  import { t } from '../../i18n';
  import { isConflict } from '../../stores';
  import Icon from '../../lib/components/Icon.svelte';
  import ActionMenu, { type ActionMenuItem } from '../ActionMenu.svelte';
  import StatusBadge from '../StatusBadge.svelte';
  import LiveIndicator from '../LiveIndicator.svelte';
  import ImmediateMark from '../config/ImmediateMark.svelte';

  type SaveBadgeVariant = 'running' | 'warning' | 'stopped';

  interface Props {
    saveStatusState: {
      kind: 'live' | 'badge';
      label: string;
      variant?: SaveBadgeVariant;
    };
    selectedFile?: string;
    loading?: boolean;
    saving?: boolean;
    applyLoading?: boolean;
    onReloadFile: () => void;
    onSaveFile: () => void;
    onSaveAndApply: () => void;
    /** Файл панели под управлением слоя: сохранение недоступно (D-12) */
    managedReadOnly?: boolean;
    /** Прямая запись на диск сразу, мимо черновика слоя (D-02, D-14) */
    immediate?: boolean;
    /** Причина, по которой запись отключена (например, стоп-список) */
    saveDisabledReason?: string;
    /** Встроенный Редактор раздела «Конфигурация»: акцент там только у «Применить» полосы
        черновика (UI-SPEC), поэтому «Сохранить и применить» — вторичная кнопка */
    embedded?: boolean;
  }

  let {
    saveStatusState,
    selectedFile = '',
    loading = false,
    saving = false,
    applyLoading = false,
    onReloadFile,
    onSaveFile,
    onSaveAndApply,
    managedReadOnly = false,
    immediate = false,
    saveDisabledReason = '',
    embedded = false
  }: Props = $props();

  let showOverflowMenu = $state(false);

  // В конфликте ядер применять нечего: сохранение файла (данные) остаётся доступным.
  const saveAndApplyLabel = $derived(
    $isConflict ? $t('kernel.conflict_blocked') : $t('editor.save_and_apply')
  );

  const isSaveDisabled = $derived(managedReadOnly || Boolean(saveDisabledReason));
  const effectiveSaveTitle = $derived(
    saveDisabledReason || (managedReadOnly ? $t('editor.managed_readonly_hint') : $t('app.save'))
  );
  const effectiveSaveAndApplyTitle = $derived(
    saveDisabledReason || (managedReadOnly ? $t('editor.managed_readonly_hint') : saveAndApplyLabel)
  );

  const overflowItems = $derived<ActionMenuItem[]>([
    {
      id: 'save',
      label: saving ? $t('app.loading') : $t('app.save'),
      icon: 'check',
      disabled: saving || applyLoading || isSaveDisabled,
      title: effectiveSaveTitle,
      onclick: onSaveFile
    },
    {
      id: 'reload',
      label: $t('editor.reload'),
      icon: 'refresh',
      disabled: loading,
      onclick: onReloadFile
    }
  ]);
</script>

<div class="eph-right">
  {#if saveStatusState.kind === 'live'}
    <LiveIndicator live={true} label={saveStatusState.label} />
  {:else if selectedFile}
    <!-- Without an open file there is nothing to be saved or unsaved. -->
    <StatusBadge variant={saveStatusState.variant || 'idle'} label={saveStatusState.label} />
  {/if}
  {#if selectedFile}
    <button
      type="button"
      class="btn btn-secondary btn-compact btn-desktop-only"
      onclick={onReloadFile}
      disabled={loading}
      title={$t('editor.reload')}
    >
      <svg
        width="13"
        height="13"
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        stroke-width="2"
        aria-hidden="true"
      >
        <path d="M21 12a9 9 0 1 1-3-6.7L21 8" /><path d="M21 3v5h-5" />
      </svg>
      {$t('editor.reload')}
    </button>
    <button
      type="button"
      class="btn btn-secondary btn-compact btn-desktop-only"
      onclick={onSaveFile}
      disabled={saving || applyLoading || isSaveDisabled}
      title={effectiveSaveTitle}
    >
      <svg
        width="13"
        height="13"
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        stroke-width="2"
        aria-hidden="true"
      >
        <path d="M19 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11l5 5v11a2 2 0 0 1-2 2Z" /><polyline
          points="17 21 17 13 7 13 7 21"
        /><polyline points="7 3 7 8 15 8" />
      </svg>
      {saving ? $t('app.loading') : $t('app.save')}
    </button>
    {#if immediate}
      <span class="immediate-wrap btn-desktop-only">
        <ImmediateMark />
      </span>
    {/if}

    <div class="overflow-wrap">
      <ActionMenu
        bind:open={showOverflowMenu}
        ariaLabel={$t('editor.save_more_actions')}
        triggerClass="btn-overflow-trigger"
        menuClass="overflow-dropdown"
        itemClass="dropdown-item"
        items={overflowItems}
      >
        {#snippet trigger()}
          <span>{$t('editor.more_short')}</span>
          <Icon name="chevron-down" size={12} />
        {/snippet}
      </ActionMenu>
    </div>

    <button
      type="button"
      class={['btn btn-compact btn-save-apply', embedded ? 'btn-secondary' : 'btn-accent']}
      onclick={onSaveAndApply}
      disabled={saving || applyLoading || $isConflict || isSaveDisabled}
      title={effectiveSaveAndApplyTitle}
      aria-label={saveAndApplyLabel}
    >
      {#if applyLoading}
        <span class="ks-dot-spin">
          <span class="ks-dot"></span><span class="ks-dot"></span><span class="ks-dot"></span>
        </span>
        {$t('app.loading')}
      {:else}
        <svg
          width="13"
          height="13"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          stroke-width="2.5"
          aria-hidden="true"
        >
          <path d="M19 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11l5 5v11a2 2 0 0 1-2 2Z" /><polyline
            points="17 21 17 13 7 13 7 21"
          /><polyline points="7 3 7 8 15 8" /><path d="m14 11-2 2-2-2" /><path d="M12 7v6" />
        </svg>
        {$t('editor.save_and_apply')}
      {/if}
    </button>
  {/if}
  {#if immediate && selectedFile}
    <div class="immediate-mobile-bar">
      <ImmediateMark />
    </div>
  {/if}
</div>

<style>
  .eph-right {
    display: inline-flex;
    align-items: center;
    flex-wrap: wrap;
    max-width: 100%;
    gap: var(--spacing-2);
    position: relative;
  }

  .overflow-wrap {
    position: relative;
    display: none;
  }

  .overflow-wrap :global(.btn-overflow-trigger) {
    padding: var(--spacing-1) var(--spacing-2-5);
    gap: var(--spacing-1);
    font-size: var(--font-size-xs);
  }

  @media (hover: hover) {
    .btn-accent:hover:not(:disabled) {
      background: var(--accent-hover);
      box-shadow: 0 0 10px var(--accent-soft);
    }
  }

  .btn-compact {
    padding: var(--spacing-1) var(--spacing-2-5);
    font-size: var(--font-size-xs);
    height: 30px;
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
  }

  .btn-accent {
    background: linear-gradient(180deg, var(--accent), var(--accent-2));
    border: 1px solid var(--accent);
    color: var(--btn-primary-text);
    font-weight: 600;
  }
  .btn-accent:disabled {
    opacity: 0.6;
    cursor: not-allowed;
  }

  .ks-dot-spin {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1);
    margin-right: var(--spacing-1-5);
  }
  .ks-dot {
    width: 6px;
    height: 6px;
    background-color: currentColor;
    border-radius: 50%;
    animation: ks-dot-bounce var(--duration-pulse) infinite ease-in-out both;
  }
  .ks-dot:nth-child(1) {
    animation-delay: -0.32s;
  }
  .ks-dot:nth-child(2) {
    animation-delay: -0.16s;
  }

  @keyframes ks-dot-bounce {
    0%,
    80%,
    100% {
      transform: scale(0);
    }
    40% {
      transform: scale(1);
    }
  }

  .immediate-wrap {
    display: inline-flex;
    align-items: center;
  }

  .immediate-mobile-bar {
    display: none;
    width: 100%;
    padding: var(--spacing-0-5) 0;
  }

  @media (prefers-reduced-motion: reduce) {
    .ks-dot {
      animation: none;
    }
  }

  :global(:root[data-motion='reduced']) .ks-dot {
    animation: none;
  }

  @media (max-width: 768px), (pointer: coarse) {
    .btn-compact {
      height: var(--btn-h);
      min-height: 44px;
    }
  }

  @media (max-width: 768px) {
    .btn-desktop-only {
      display: none !important;
    }
    .overflow-wrap {
      display: inline-flex;
    }
    .immediate-wrap {
      display: none !important;
    }
    .immediate-mobile-bar {
      display: flex !important;
    }
  }
</style>
