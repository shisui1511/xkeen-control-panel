<script lang="ts">
  import { confirmStore, resolveActiveConfirm } from '../stores';
  import { t } from '../i18n';
  import Modal from './Modal.svelte';
  import Button from './Button.svelte';
  import Icon from '../lib/components/Icon.svelte';

  function confirm() {
    if (!$confirmStore) return;
    resolveActiveConfirm(true);
  }

  function cancel() {
    if (!$confirmStore) return;
    resolveActiveConfirm(false);
  }
  const hasBody = $derived(
    Boolean(
      $confirmStore?.objectName ||
      $confirmStore?.message ||
      $confirmStore?.consequence ||
      $confirmStore?.extra
    )
  );
</script>

<Modal
  open={$confirmStore !== null}
  title={$confirmStore?.title || ''}
  class={$confirmStore && !hasBody ? 'confirm-modal-no-body' : ''}
  onclose={cancel}
>
  {#if $confirmStore && hasBody}
    {@const variant = $confirmStore.variant || 'danger'}
    <div class="confirm-body">
      {#if $confirmStore.objectName}
        <div class="confirm-object">{$confirmStore.objectName}</div>
      {/if}

      {#if $confirmStore.message}
        <p class="confirm-message">{$confirmStore.message}</p>
      {/if}

      {#if $confirmStore.consequence}
        <div
          class={[
            'confirm-consequence',
            { danger: variant === 'danger', warning: variant === 'warning' }
          ]}
        >
          <Icon name="warning" size={14} />
          <span>{$confirmStore.consequence}</span>
        </div>
      {/if}

      {#if $confirmStore.extra}
        {@const extra = $confirmStore.extra}
        <extra.component {...extra.props} />
      {/if}
    </div>
  {/if}

  {#snippet footer()}
    {#if $confirmStore}
      {@const variant = $confirmStore.variant || 'danger'}
      <div class="confirm-actions">
        <Button
          variant="secondary"
          data-initial-focus={variant === 'danger' || variant === 'warning' ? '' : undefined}
          onclick={cancel}
        >
          {$confirmStore.cancelLabel || $t('app.cancel')}
        </Button>
        <Button
          variant={variant === 'danger' ? 'danger' : variant === 'warning' ? 'warning' : 'primary'}
          onclick={confirm}
        >
          {$confirmStore.confirmLabel || $t('app.confirm')}
        </Button>
      </div>
    {/if}
  {/snippet}
</Modal>

<style>
  .confirm-body {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-3);
  }

  .confirm-object {
    min-width: 0;
    font-size: var(--font-size-base);
    font-weight: 600;
    color: var(--fg-primary);
    overflow-wrap: anywhere;
    padding: var(--spacing-2) var(--spacing-3);
    background: var(--bg-elevated);
    border-radius: var(--radius-sm);
    border: 1px solid var(--border);
  }

  .confirm-message {
    margin: 0;
    font-size: var(--font-size-sm);
    color: var(--fg-secondary);
    line-height: var(--leading-normal);
    overflow-wrap: anywhere;
  }

  .confirm-consequence {
    display: flex;
    align-items: flex-start;
    gap: var(--spacing-2);
    font-size: var(--font-size-sm);
    line-height: var(--leading-normal);
    padding: var(--spacing-2-5) var(--spacing-3);
    border-radius: var(--radius-sm);
    background: var(--danger-soft);
    color: var(--danger);
    border: 1px solid color-mix(in srgb, var(--danger) 30%, transparent);
    overflow-wrap: anywhere;
  }

  .confirm-consequence.warning {
    background: var(--warning-soft);
    color: var(--warning);
    border-color: color-mix(in srgb, var(--warning) 30%, transparent);
  }

  .confirm-consequence :global(svg) {
    flex-shrink: 0;
    margin-top: var(--spacing-0-5);
  }

  .confirm-actions {
    width: 100%;
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: var(--spacing-3);
    flex-wrap: wrap;
  }

  :global(.modal-container.confirm-modal-no-body > .modal-content) {
    display: none;
  }

  :global(.modal-container.confirm-modal-no-body > .modal-footer) {
    border-top: 0;
  }
</style>
