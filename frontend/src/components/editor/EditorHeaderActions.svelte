<script lang="ts">
  import { t } from '../../i18n';
  import { isConflict } from '../../stores';
  import Icon from '../../lib/components/Icon.svelte';
  import ActionMenu, { type ActionMenuItem } from '../ActionMenu.svelte';
  import Button from '../Button.svelte';
  import StatusBadge from '../StatusBadge.svelte';
  import LiveIndicator from '../LiveIndicator.svelte';
  import ImmediateMark from '../config/ImmediateMark.svelte';

  export type SaveBadgeVariant = 'running' | 'warning' | 'stopped';

  export interface SaveStatusState {
    kind: 'live' | 'badge';
    label: string;
    variant?: SaveBadgeVariant;
  }

  interface Props {
    saveStatusState: SaveStatusState;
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
      label: $t('app.save'),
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
    <Button
      variant="secondary"
      class="eph-compact btn-desktop-only"
      onclick={onReloadFile}
      disabled={loading}
      title={$t('editor.reload')}
    >
      <Icon name="refresh" size={13} />
      {$t('editor.reload')}
    </Button>
    <Button
      variant="secondary"
      class="eph-compact btn-desktop-only"
      onclick={onSaveFile}
      loading={saving}
      disabled={applyLoading || isSaveDisabled}
      title={effectiveSaveTitle}
    >
      {#if !saving}
        <Icon name="save" size={13} />
      {/if}
      {$t('app.save')}
    </Button>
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

    <Button
      variant={embedded ? 'secondary' : 'primary'}
      class="eph-compact btn-save-apply"
      onclick={onSaveAndApply}
      loading={applyLoading}
      disabled={saving || $isConflict || isSaveDisabled}
      title={effectiveSaveAndApplyTitle}
      ariaLabel={saveAndApplyLabel}
    >
      {#if !applyLoading}
        <Icon name="save-apply" size={13} />
      {/if}
      {$t('editor.save_and_apply')}
    </Button>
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
    gap: var(--spacing-1-5);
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
    height: 30px;
    min-height: 30px;
  }

  .eph-right :global(.eph-compact) {
    padding: var(--spacing-1) var(--spacing-2-5);
    font-size: var(--font-size-xs);
    height: 30px;
    min-height: 30px;
    gap: var(--spacing-1-5);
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

  @media (max-width: 768px), (pointer: coarse) {
    .eph-right :global(.eph-compact),
    .overflow-wrap :global(.btn-overflow-trigger) {
      height: var(--btn-h);
      min-height: 44px;
      touch-action: manipulation;
    }

    .overflow-wrap :global(.btn-overflow-trigger) {
      min-width: 44px;
    }
  }

  @media (max-width: 768px) {
    .eph-right {
      width: 100%;
      gap: var(--spacing-1-5);
      justify-content: flex-start;
    }

    .eph-right :global(.btn-desktop-only) {
      display: none !important;
    }

    .overflow-wrap {
      display: inline-flex;
      margin-left: auto;
    }

    .immediate-wrap {
      display: none !important;
    }

    .immediate-mobile-bar {
      display: flex !important;
    }
  }
</style>
