<script lang="ts">
  import Modal from '../Modal.svelte';
  import { t } from '../../i18n';
  import { getDiffGroups } from './diff';

  interface Props {
    open: boolean;
    originalContent: string;
    currentContent: string;
    saving?: boolean;
    onConfirm: () => void;
    onclose: () => void;
  }

  let {
    open: isOpen,
    originalContent,
    currentContent,
    saving = false,
    onConfirm,
    onclose: onClose
  }: Props = $props();

  let diffGroups = $derived(getDiffGroups(originalContent, currentContent));
</script>

<Modal open={isOpen} title={$t('editor.confirm_save_title')} maxWidth="700px" onclose={onClose}>
  <!-- Diff Preview -->
  <div class="diff-preview" style="margin-top: 12px;">
    <div class="diff-preview-title">
      {$t('editor.diff_preview')}
    </div>
    <div class="diff-preview-body" style="max-height: 40vh; overflow-y: auto;">
      {#each diffGroups as group, gi (gi)}
        {#if group.type === 'added'}
          {#each group.lines as line, li (li)}
            <div class="diff-line diff-line-added">+ {line}</div>
          {/each}
        {:else if group.type === 'removed'}
          {#each group.lines as line, li (li)}
            <div class="diff-line diff-line-removed">- {line}</div>
          {/each}
        {:else if group.type === 'collapsed'}
          <div class="diff-line diff-line-collapsed">{group.lines[0]}</div>
        {:else}
          {#each group.lines as line, li (li)}
            <div class="diff-line diff-line-unchanged">{line}</div>
          {/each}
        {/if}
      {/each}
    </div>
  </div>

  <div class="confirm-modal-actions">
    <button onclick={onClose} class="btn btn-secondary">
      {$t('app.cancel')}
    </button>
    <button onclick={onConfirm} class="btn btn-primary" disabled={saving}>
      {saving ? $t('app.loading') : $t('app.save')}
    </button>
  </div>
</Modal>

<style>
  .diff-preview {
    flex: 1;
    overflow: hidden;
    display: flex;
    flex-direction: column;
    min-height: 0;
  }

  .diff-preview-title {
    font-size: var(--font-size-xs);
    font-weight: 600;
    color: var(--fg-dim);
    margin-bottom: var(--spacing-1-5);
    flex-shrink: 0;
  }

  .diff-preview-body {
    flex: 1;
    overflow-y: auto;
    background: var(--cm-bg);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    padding: var(--spacing-2-5);
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    line-height: 1.5;
  }

  .diff-line {
    white-space: pre-wrap;
    word-break: break-all;
  }

  .diff-line-added {
    color: var(--success);
    background: color-mix(in srgb, var(--success) 6%, transparent);
  }

  .diff-line-removed {
    color: var(--danger);
    background: color-mix(in srgb, var(--danger) 6%, transparent);
  }

  .diff-line-collapsed {
    color: var(--fg-dim);
    font-style: italic;
  }

  .diff-line-unchanged {
    color: var(--fg-secondary);
  }

  .confirm-modal-actions {
    margin-top: var(--spacing-4);
  }
</style>
