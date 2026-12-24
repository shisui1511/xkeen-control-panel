<script lang="ts">
  import Modal from '../Modal.svelte';
  import Button from '../Button.svelte';
  import DiffView from '../config/DiffView.svelte';
  import { t } from '../../i18n';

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
</script>

<Modal
  open={isOpen}
  title={$t('editor.confirm_save_title')}
  maxWidth="700px"
  closeDisabled={saving}
  onclose={onClose}
>
  <div class="diff-preview">
    <div class="diff-preview-title">
      {$t('editor.diff_preview')}
    </div>
    <DiffView
      actual={originalContent}
      expected={currentContent}
      caption={$t('editor.diff_preview')}
      hideCaption
    />
  </div>

  {#snippet footer()}
    <div class="confirm-modal-actions">
      <Button variant="secondary" disabled={saving} onclick={onClose}>
        {$t('app.cancel')}
      </Button>
      <Button variant="primary" loading={saving} onclick={onConfirm}>
        {$t('editor.save_file')}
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

  .diff-preview :global(.diff-view) {
    flex: 1;
    min-height: 0;
  }

  .diff-preview :global(.diff-body) {
    flex: 1;
    max-height: 40vh;
    max-height: 40dvh;
    overflow-y: auto;
    overscroll-behavior: contain;
    overflow-wrap: anywhere;
  }
</style>
