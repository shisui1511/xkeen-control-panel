<script lang="ts">
  import Modal from '../Modal.svelte';
  import Button from '../Button.svelte';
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

<Modal
  open={isOpen}
  title={$t('editor.confirm_save_title')}
  maxWidth="700px"
  closeDisabled={saving}
  onclose={onClose}
>
  <!-- Diff Preview -->
  <div class="diff-preview">
    <div class="diff-preview-title">
      {$t('editor.diff_preview')}
    </div>
    <div class="diff-body diff-preview-body">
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

  {#snippet footer()}
    <div class="confirm-modal-actions">
      <Button variant="secondary" disabled={saving} onclick={onClose}>
        {$t('app.cancel')}
      </Button>
      <Button variant="primary" disabled={saving} onclick={onConfirm}>
        {saving ? $t('app.loading') : $t('editor.save_file')}
      </Button>
    </div>
  {/snippet}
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
    max-height: 40vh;
    max-height: 40dvh;
    overflow-y: auto;
    overscroll-behavior: contain;
    overflow-wrap: anywhere;
  }

  .confirm-modal-actions {
    margin-top: 0;
    width: 100%;
    flex-wrap: wrap;
  }
</style>
