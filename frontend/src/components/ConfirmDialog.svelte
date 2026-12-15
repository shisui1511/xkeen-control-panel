<script lang="ts">
  import { confirmStore } from '../stores';
  import { t } from '../i18n';
  import Icon from '../lib/components/Icon.svelte';
  import Modal from './Modal.svelte';
  import Button from './Button.svelte';

  const variant = $derived($confirmStore?.variant || 'danger');
  const confirmButtonVariant = $derived(
    variant === 'danger' ? 'danger' : variant === 'warning' ? 'warning' : 'primary'
  );

  function confirm() {
    if ($confirmStore) {
      $confirmStore.resolve(true);
      confirmStore.set(null);
    }
  }

  function cancel() {
    if ($confirmStore) {
      $confirmStore.resolve(false);
      confirmStore.set(null);
    }
  }
</script>

<Modal
  open={$confirmStore !== null}
  title={$confirmStore?.title || ''}
  testid={$confirmStore?.testid || 'confirm-dialog'}
  onclose={cancel}
>
  {#if $confirmStore}
    <div class="confirm-body">
      {#if $confirmStore.objectName}
        <div class={['confirm-object', { mono: $confirmStore.objectMono }]}>
          {$confirmStore.objectName}
        </div>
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
          <Icon name="warning" size={14} class="icon-first-line" />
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
      <div class="confirm-actions">
        <Button variant="secondary" class="confirm-btn" onclick={cancel}>
          {$confirmStore.cancelLabel || $t('app.cancel')}
        </Button>
        <Button variant={confirmButtonVariant} class="confirm-btn" onclick={confirm}>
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
    font-size: var(--font-size-base);
    font-weight: 600;
    color: var(--fg-primary);
    overflow-wrap: anywhere;
    padding: var(--spacing-2) var(--spacing-3);
    background: var(--bg-card);
    border-radius: var(--radius-sm);
    border: 1px solid var(--border);
  }

  .confirm-message {
    margin: 0;
    font-size: var(--font-size-sm);
    color: var(--fg-secondary);
    line-height: 1.5;
    overflow-wrap: anywhere;
  }

  .confirm-consequence {
    display: flex;
    align-items: flex-start;
    gap: var(--spacing-2);
    font-size: var(--font-size-sm);
    line-height: 1.4;
    padding: var(--spacing-2-5) var(--spacing-3);
    border-radius: var(--radius-sm);
    background: color-mix(in srgb, var(--danger) 12%, transparent);
    color: var(--danger);
    border: 1px solid color-mix(in srgb, var(--danger) 30%, transparent);
  }

  .confirm-consequence.warning {
    background: var(--warning-soft);
    color: var(--warning);
    border-color: color-mix(in srgb, var(--warning) 30%, transparent);
  }

  .confirm-actions {
    display: flex;
    gap: var(--spacing-2);
    justify-content: flex-end;
    width: 100%;
  }

  @media (pointer: coarse), (max-width: 768px) {
    .confirm-actions {
      flex-wrap: wrap;
    }
  }

  @media (max-width: 480px) {
    .confirm-actions :global(.confirm-btn) {
      flex: 1 1 auto;
    }
  }
</style>
