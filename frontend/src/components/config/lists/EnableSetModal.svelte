<script module lang="ts">
  import type { EnableTarget as SetEnableTarget } from './EnableSetForm.svelte';
  export type EnableTarget = SetEnableTarget;
</script>

<script lang="ts">
  import { t } from '../../../i18n';
  import Modal from '../../Modal.svelte';
  import Button from '../../Button.svelte';
  import EnableSetForm from './EnableSetForm.svelte';

  // Диалог включения набора из вкладки «Списки»: тонкая обёртка вокруг EnableSetForm
  // со sticky footer в Modal.svelte.
  let {
    open,
    target,
    onadded,
    onclose
  }: {
    open: boolean;
    /** Набор для включения; пока диалог открыт, не меняется. */
    target: EnableTarget | null;
    /** Запись выполнена (в том числе при сбое запуска xkeen -ug): списки нужно перечитать. */
    onadded: () => void;
    onclose: () => void;
  } = $props();

  let formRef = $state<ReturnType<typeof EnableSetForm>>();
  let busy = $state(false);
  let written = $state(false);
  let loading = $state(false);
  let hasPreview = $state(false);

  const title = $derived($t('cfg.geo.enable_title', { name: target?.name ?? '' }));
  const canAdd = $derived(hasPreview && !written && !busy && !loading);

  function close() {
    // Пока идёт запись, диалог не закрывается: ответ определит, что лежит в xkeen.json
    if (busy) return;
    onclose();
  }
</script>

<Modal
  {open}
  {title}
  maxWidth="640px"
  testid="geodata-add-modal"
  closeDisabled={busy}
  onclose={close}
>
  <EnableSetForm
    bind:this={formRef}
    active={open}
    {target}
    bind:busy
    bind:written
    bind:loading
    bind:hasPreview
    {onadded}
    ondone={onclose}
  />

  {#snippet footer()}
    <div class="es-footer">
      <Button variant="secondary" disabled={busy} data-testid="geodata-add-cancel" onclick={close}>
        {written ? $t('app.close') : $t('app.cancel')}
      </Button>
      <Button
        variant="primary"
        disabled={!canAdd}
        loading={busy}
        data-testid="geodata-add-confirm"
        onclick={() => void formRef?.submit()}
      >
        {$t('cfg.geo.enable_submit')}
      </Button>
    </div>
  {/snippet}
</Modal>

<style>
  .es-footer {
    width: 100%;
    display: flex;
    flex-wrap: wrap;
    justify-content: flex-end;
    gap: var(--spacing-2);
  }

  @media (pointer: coarse), (max-width: 768px) {
    .es-footer :global(button) {
      min-height: 44px;
    }
  }

  @media (max-width: 480px) {
    .es-footer {
      flex-direction: column;
    }

    .es-footer :global(button) {
      width: 100%;
    }
  }
</style>
