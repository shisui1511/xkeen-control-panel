<script module lang="ts">
  /** Набор, который включает форма. */
  export interface EnableTarget {
    /** Идентификатор набора: стандартного XKeen или каталога панели. */
    id: string;
    /** Название в заголовке диалога. */
    name: string;
    /** Имя файла набора. */
    file: string;
    /** standard — временная запись (D-01), panel — постоянная запись каталога. */
    origin: 'standard' | 'panel';
  }
</script>

<script lang="ts">
  import { onDestroy, untrack } from 'svelte';
  import { get } from 'svelte/store';
  import { t } from '../../../i18n';
  import { showConfirm, showToast } from '../../../stores';
  import Icon from '../../../lib/components/Icon.svelte';
  import DiffView from '../DiffView.svelte';
  import ImmediateMark from '../ImmediateMark.svelte';
  import {
    previewOp,
    writeOp,
    geodataErrorText,
    type PreviewView,
    type WriteOp
  } from '../../../lib/configGeodata';

  // Общая форма включения набора geodata: используется в EnableSetModal (вкладка «Списки»)
  // и встроенным шагом в ListPickerModal (выбор списка в правилах, без 3-й модалки).
  // Показывает diff записи в xkeen.json до подтверждения и спрашивает, обновить базы сейчас
  // (xkeen -ug перезапустит ядро) или дождаться расписания.
  let {
    active,
    target,
    busy = $bindable(false),
    written = $bindable(false),
    loading = $bindable(false),
    hasPreview = $bindable(false),
    onadded,
    ondone
  }: {
    active: boolean;
    /** Набор для включения; пока шаг открыт, не меняется. */
    target: EnableTarget | null;
    busy?: boolean;
    written?: boolean;
    loading?: boolean;
    hasPreview?: boolean;
    /** Запись выполнена (в том числе при сбое запуска xkeen -ug): списки нужно перечитать. */
    onadded: () => void;
    /** Успешное завершение: родитель закрывает диалог или возвращается к списку. */
    ondone: () => void;
  } = $props();

  const uid = $props.id();
  // Разделитель, по которому текст со словом «файл» режется на часть до и после имени файла
  const FILE_TOKEN = '\u0001file\u0001';

  let preview = $state<PreviewView | null>(null);
  let previewFailure = $state('');
  let writeFailure = $state('');
  let updateMode = $state<'later' | 'now'>('later');
  // Растёт с каждым чтением: устаревший ответ не затирает более свежий
  let seq = 0;
  let disposed = false;

  onDestroy(() => {
    disposed = true;
    seq++;
  });

  const op = $derived<WriteOp>({ kind: 'enable_set', set: target?.id ?? '' });

  async function load(next: WriteOp) {
    const mine = ++seq;
    loading = true;
    previewFailure = '';
    preview = null;
    hasPreview = false;
    try {
      const data = await previewOp(next);
      if (disposed || mine !== seq) return;
      preview = data;
      hasPreview = true;
    } catch (e) {
      if (disposed || mine !== seq) return;
      previewFailure = geodataErrorText(e);
    } finally {
      if (!disposed && mine === seq) loading = false;
    }
  }

  function reset() {
    seq++;
    preview = null;
    hasPreview = false;
    loading = false;
    previewFailure = '';
    writeFailure = '';
    busy = false;
    written = false;
    updateMode = 'later';
  }

  $effect(() => {
    if (active && target) {
      const id = target.id;
      untrack(() => {
        reset();
        void load({ kind: 'enable_set', set: id });
      });
    } else {
      untrack(reset);
    }
  });

  const bodyKey = $derived(
    target?.origin === 'standard' ? 'cfg.geo.enable_body_standard' : 'cfg.geo.enable_body_panel'
  );
  const bodyParts = $derived.by((): [string, string] => {
    const [before, after = ''] = $t(bodyKey, { file: FILE_TOKEN }).split(FILE_TOKEN);
    return [before, after];
  });

  async function handleSubmitError(e: unknown): Promise<void> {
    if (disposed) return;
    const err = e as { code?: string } | null;
    writeFailure = geodataErrorText(e);
    if (err?.code === 'update_failed') {
      // Запись выполнена, не удался только xkeen -ug: файл уже изменён
      written = true;
      onadded();
      return;
    }
    if (err?.code === 'geodata_changed') {
      // Файл изменился после показанного предпросмотра: показывается новый diff
      await load(op);
    }
  }

  export async function submit(): Promise<void> {
    if (disposed || !target || !preview || written || busy || loading) return;
    writeFailure = '';
    let acceptCommentLoss = false;
    if (!preview.comments_kept) {
      const ok = await showConfirm({
        title: get(t)('cfg.geodata.comments_lost_title'),
        message: get(t)('cfg.geodata.comments_lost_body'),
        confirmLabel: get(t)('cfg.geodata.comments_lost_confirm'),
        variant: 'warning'
      });
      if (!ok || disposed) return;
      acceptCommentLoss = true;
    }
    busy = true;
    try {
      await writeOp(op, preview.base, acceptCommentLoss, updateMode === 'now');
      if (disposed) return;
      busy = false;
      showToast('success', get(t)('cfg.geo.enable_done'));
      onadded();
      ondone();
    } catch (e) {
      await handleSubmitError(e);
    } finally {
      if (!disposed) busy = false;
    }
  }
</script>

<div class="es-body">
  <ImmediateMark />
  {#if target}
    <p class="es-text" id="{uid}-body" data-testid="geodata-add-body">
      {bodyParts[0]}<span class="es-mono">{target.file}</span>{bodyParts[1]}
    </p>
  {/if}

  {#if loading}
    <div class="es-state" role="status" data-testid="geodata-add-loading">
      <span class="spinner" aria-hidden="true"></span>
      <span>{$t('cfg.list.loading')}</span>
    </div>
  {:else if previewFailure !== ''}
    <div class="alert alert-error es-alert" role="alert" data-testid="geodata-add-preview-error">
      <Icon name="warning" size={16} firstLine />
      <span>{previewFailure}</span>
    </div>
  {:else if preview}
    <div class="es-diff" data-testid="geodata-add-diff">
      <DiffView
        id="{uid}-diff"
        expected={preview.after}
        actual={preview.before}
        missing={preview.before.trim() === ''}
      />
    </div>
  {/if}

  <div class="es-radios" role="radiogroup" aria-labelledby="{uid}-body">
    <label class="es-radio">
      <input
        type="radio"
        name="{uid}-update"
        value="later"
        checked={updateMode === 'later'}
        disabled={busy || written}
        data-testid="geodata-update-later"
        onchange={() => (updateMode = 'later')}
      />
      <span>{$t('cfg.geodata.update_later')}</span>
    </label>
    <label class="es-radio">
      <input
        type="radio"
        name="{uid}-update"
        value="now"
        checked={updateMode === 'now'}
        disabled={busy || written}
        data-testid="geodata-update-now"
        onchange={() => (updateMode = 'now')}
      />
      <span>{$t('cfg.geodata.update_now')}</span>
    </label>
  </div>

  {#if writeFailure !== ''}
    <div class="alert alert-error es-alert" role="alert" data-testid="geodata-add-error">
      <Icon name="warning" size={16} firstLine />
      <span>{writeFailure}</span>
    </div>
  {/if}
</div>

<style>
  .es-body {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-4);
    min-width: 0;
  }

  .es-text {
    margin: 0;
    color: var(--fg-secondary);
    overflow-wrap: anywhere;
  }

  .es-mono {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    color: var(--fg-primary);
    overflow-wrap: anywhere;
  }

  /* Высота области не прыгает между чтением, ошибкой и diff */
  .es-state {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: var(--spacing-2);
    min-height: 120px;
    color: var(--fg-secondary);
  }

  .es-diff {
    min-width: 0;
  }

  .es-alert {
    margin: 0;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .es-radios {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
  }

  .es-radio {
    display: flex;
    align-items: flex-start;
    gap: var(--spacing-2);
    min-height: 32px;
    padding: var(--spacing-1) var(--spacing-2);
    border-radius: var(--radius-sm);
    color: var(--fg-primary);
    cursor: pointer;
    overflow-wrap: anywhere;
  }

  @media (hover: hover) {
    .es-radio:hover {
      background: var(--hover);
    }
  }

  .es-radio input {
    flex-shrink: 0;
    margin-top: var(--spacing-1);
    accent-color: var(--accent);
  }

  @media (pointer: coarse), (max-width: 768px) {
    .es-radio {
      min-height: 44px;
      align-items: center;
    }

    .es-radio input {
      margin-top: 0;
    }
  }
</style>
