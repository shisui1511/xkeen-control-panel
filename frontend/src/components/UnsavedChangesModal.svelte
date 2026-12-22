<script lang="ts">
  import Modal from './Modal.svelte';
  import Button from './Button.svelte';
  import Icon from '../lib/components/Icon.svelte';
  import { t } from '../i18n';

  let {
    open: isOpen = false,
    dirtySources = [],
    isSaving = false,
    onSaveAndLeave,
    onLeaveWithoutSaving,
    onStay
  }: {
    open: boolean;
    dirtySources?: string[];
    isSaving?: boolean;
    onSaveAndLeave: () => void;
    onLeaveWithoutSaving: () => void;
    onStay: () => void;
  } = $props();
</script>

<Modal
  open={isOpen}
  title={$t('nav.unsaved_title')}
  maxWidth="500px"
  closeDisabled={isSaving}
  onclose={onStay}
  testid="unsaved-changes-modal"
>
  <div class="unsaved-modal-body">
    <div class="warning-section">
      <div class="warning-icon-wrapper">
        <Icon name="warning" size={24} />
      </div>
      <div class="unsaved-warning-content">
        <p class="main-msg">{$t('nav.unsaved_message')}</p>
        {#if dirtySources && dirtySources.length > 0}
          <div class="sources-list">
            <span class="sources-label">
              {$t('nav.unsaved_sources', { sources: dirtySources.join(', ') })}
            </span>
            <div class="sources-tags">
              {#each dirtySources as source, i (i)}
                <span class="source-badge">{source}</span>
              {/each}
            </div>
          </div>
        {/if}
      </div>
    </div>
  </div>

  {#snippet footer()}
    <div class="confirm-modal-actions modal-actions-3way">
      <Button variant="secondary" data-initial-focus disabled={isSaving} onclick={onStay}>
        {$t('nav.stay')}
      </Button>
      <Button variant="danger-soft" disabled={isSaving} onclick={onLeaveWithoutSaving}>
        {$t('nav.leave_without_saving')}
      </Button>
      <Button variant="primary" loading={isSaving} onclick={onSaveAndLeave}>
        {$t('nav.save_and_leave')}
      </Button>
    </div>
  {/snippet}
</Modal>

<style>
  .unsaved-modal-body {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-5);
  }

  .warning-section {
    display: flex;
    gap: var(--spacing-4);
    align-items: flex-start;
  }

  .warning-icon-wrapper {
    flex-shrink: 0;
    width: 42px;
    height: 42px;
    border-radius: var(--radius-md);
    background: var(--warning-soft);
    border: 1px solid color-mix(in srgb, var(--warning) 30%, transparent);
    display: flex;
    align-items: center;
    justify-content: center;
    color: var(--warning);
  }

  .unsaved-warning-content {
    flex: 1;
  }

  .main-msg {
    margin: 0;
    font-size: var(--font-size-base);
    line-height: var(--leading-normal);
    color: var(--fg-primary);
  }

  .sources-list {
    margin-top: var(--spacing-3);
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1-5);
  }

  .sources-label {
    font-size: var(--font-size-sm);
    color: var(--fg-secondary);
  }

  .sources-tags {
    display: flex;
    flex-wrap: wrap;
    gap: var(--spacing-1-5);
  }

  .source-badge {
    display: inline-block;
    padding: var(--spacing-1) var(--spacing-2);
    font-size: var(--font-size-xs);
    font-weight: 500;
    border-radius: var(--radius-sm);
    background: var(--hover);
    border: 1px solid var(--border);
    color: var(--fg-primary);
    overflow-wrap: anywhere;
  }

  .modal-actions-3way {
    width: 100%;
    display: flex;
    flex-wrap: wrap;
    justify-content: flex-end;
    gap: var(--spacing-3);
  }

  @media (max-width: 480px) {
    .modal-actions-3way {
      flex-direction: column;
    }
    .modal-actions-3way :global(button) {
      width: 100%;
    }
  }
</style>
