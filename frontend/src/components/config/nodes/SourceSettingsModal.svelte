<script lang="ts">
  import { untrack } from 'svelte';
  import { t } from '../../../i18n';
  import { showToast } from '../../../stores';
  import Modal from '../../Modal.svelte';
  import Button from '../../Button.svelte';
  import Input from '../../Input.svelte';
  import Select from '../../Select.svelte';
  import Disclosure from '../../Disclosure.svelte';
  import Icon from '../../../lib/components/Icon.svelte';
  import { handleLayerError, refetchLayerState } from '../../../lib/configLayer';
  import {
    revealUrl,
    updateSource,
    type SourcePatch,
    type SourceView
  } from '../../../lib/configSources';
  import { writeErrorText } from '../../../lib/sourceErrors';

  // Настройки подписки пишутся в черновик одним запросом update, только изменёнными полями
  // (D-04, D-05, D-06, D-09). Единственный фильтр — «Исключить узлы по имени»; настроек
  // сокетов и флажков ядер нет. Полный адрес запрашивается только по «Показать» (D-33).
  const EXCLUDE_MIN_ROWS = 3;
  const EXCLUDE_MAX_ROWS = 8;

  let {
    open,
    source,
    onclose
  }: {
    open: boolean;
    source: SourceView;
    onclose: () => void;
  } = $props();

  const uid = $props.id();

  let name = $state('');
  let exclude = $state('');
  let interval = $state('provider');
  let hwid = $state('');
  let hwidReset = $state(false);
  // Полный адрес: null — показан замаскированный; строка — после «Показать»
  let urlFull = $state<string | null>(null);
  let urlEdit = $state('');
  let urlBusy = $state(false);
  let saving = $state(false);
  let saveError = $state('');
  // Исходные значения на момент открытия: в запрос уходят только отличающиеся поля
  let init = $state({ name: '', exclude: [] as string[], interval: 'provider' });

  const options = $derived([
    { value: 'provider', label: $t('cfg.nodes.interval_provider') },
    { value: '1', label: $t('cfg.nodes.interval_1') },
    { value: '3', label: $t('cfg.nodes.interval_3') },
    { value: '6', label: $t('cfg.nodes.interval_6') },
    { value: '12', label: $t('cfg.nodes.interval_12') },
    { value: '24', label: $t('cfg.nodes.interval_24') },
    { value: 'off', label: $t('cfg.nodes.interval_off') }
  ]);

  const excludeRows = $derived(
    Math.min(EXCLUDE_MAX_ROWS, Math.max(EXCLUDE_MIN_ROWS, exclude.split('\n').length))
  );
  const hwidCustom = $derived(source.settings?.hwid_custom === true);

  // Пустые строки списка исключений игнорируются
  function excludeList(raw: string): string[] {
    return raw
      .split('\n')
      .map((line) => line.trim())
      .filter((line) => line !== '');
  }

  function intervalValue(): string {
    const iv = source.settings?.interval;
    if (!iv || iv.mode === 'provider') return 'provider';
    if (iv.mode === 'off') return 'off';
    return String(iv.hours ?? 12);
  }

  const patch = $derived.by(() => {
    const p: SourcePatch = {};
    if (name.trim() !== init.name) p.name = name.trim();
    const list = excludeList(exclude);
    if (JSON.stringify(list) !== JSON.stringify(init.exclude)) p.exclude = list;
    if (interval !== init.interval) {
      p.interval =
        interval === 'provider' || interval === 'off'
          ? { mode: interval }
          : { mode: 'hours', hours: Number(interval) };
    }
    if (hwidReset) p.hwid = '';
    else if (hwid.trim() !== '') p.hwid = hwid.trim();
    if (urlFull !== null && urlEdit.trim() !== urlFull) p.url = urlEdit.trim();
    return p;
  });
  const changed = $derived(Object.keys(patch).length > 0);

  function initialize() {
    name = source.name;
    const list = source.settings?.exclude ?? [];
    exclude = list.join('\n');
    interval = intervalValue();
    hwid = '';
    hwidReset = false;
    urlFull = null;
    urlEdit = '';
    urlBusy = false;
    saving = false;
    saveError = '';
    init = { name: source.name, exclude: [...list], interval: intervalValue() };
  }

  function wipe() {
    // Полный адрес не остаётся в состоянии закрытой модали
    urlFull = null;
    urlEdit = '';
    hwid = '';
    saveError = '';
  }

  $effect(() => {
    if (open) untrack(initialize);
    else untrack(wipe);
  });

  async function toggleReveal() {
    if (urlFull !== null) {
      urlFull = null;
      urlEdit = '';
      return;
    }
    urlBusy = true;
    try {
      const url = await revealUrl(source.id);
      urlFull = url;
      urlEdit = url;
    } catch (err) {
      handleLayerError(err);
    } finally {
      urlBusy = false;
    }
  }

  function fallbackCopyText(text: string): boolean {
    const prevFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    ta.style.pointerEvents = 'none';
    document.body.appendChild(ta);
    ta.select();
    let ok = false;
    try {
      ok = document.execCommand('copy');
    } catch {
      ok = false;
    }
    document.body.removeChild(ta);
    if (prevFocus?.isConnected) {
      prevFocus.focus({ preventScroll: true });
    }
    return ok;
  }

  async function copyUrl() {
    urlBusy = true;
    let url = '';
    try {
      url = urlFull !== null ? urlEdit : await revealUrl(source.id);
    } catch (err) {
      handleLayerError(err);
      urlBusy = false;
      return;
    }
    try {
      let copied = false;
      if (navigator.clipboard?.writeText) {
        try {
          await navigator.clipboard.writeText(url);
          copied = true;
        } catch {
          copied = false;
        }
      }
      if (!copied) copied = fallbackCopyText(url);
      if (copied) showToast('success', $t('cfg.nodes.copied'));
      else showToast('error', $t('rules.clipboard_error'));
    } finally {
      urlBusy = false;
    }
  }

  function close() {
    // Пока идёт запись, модаль не закрывается: ответ определит, остаются ли значения
    if (saving) return;
    onclose();
  }

  async function save() {
    if (!changed || saving) return;
    saving = true;
    saveError = '';
    try {
      await updateSource(source.id, patch);
      saving = false;
      onclose();
    } catch (e) {
      saveError = writeErrorText(e, $t);
      if ((e as { code?: unknown })?.code === 'draft_conflict') void refetchLayerState();
    } finally {
      saving = false;
    }
  }
</script>

<Modal
  {open}
  title={$t('cfg.nodes.settings_title')}
  maxWidth="560px"
  testid="nodes-settings-modal"
  closeDisabled={saving}
  onclose={close}
>
  <div class="ss-body">
    <div>
      <Input
        id="{uid}-name"
        name="{uid}-name"
        label={$t('cfg.nodes.settings_name')}
        hint={$t('cfg.nodes.settings_name_hint')}
        bind:value={name}
      />
    </div>

    <div class="ss-field">
      <span class="form-label">{$t('cfg.nodes.settings_url')}</span>
      {#if urlFull === null}
        <code class="ss-url" data-testid="nodes-settings-url">
          {source.url_masked ?? ''}
        </code>
        <p class="form-hint">{$t('cfg.nodes.settings_url_hint')}</p>
      {:else}
        <textarea
          id="{uid}-url"
          name="{uid}-url"
          class="input input-mono ss-mono"
          rows="2"
          spellcheck="false"
          autocomplete="off"
          autocapitalize="off"
          aria-label={$t('cfg.nodes.settings_url_edit')}
          bind:value={urlEdit}
          data-testid="nodes-settings-url-input"></textarea>
      {/if}
      <div class="ss-row">
        <Button
          variant="secondary"
          size="sm"
          disabled={urlBusy}
          aria-pressed={urlFull !== null}
          data-testid="nodes-settings-url-reveal"
          onclick={toggleReveal}
        >
          <Icon name={urlFull !== null ? 'eye-off' : 'eye'} size={14} />
          {urlFull !== null ? $t('cfg.nodes.hide') : $t('cfg.nodes.reveal')}
        </Button>
        <Button
          variant="secondary"
          size="sm"
          disabled={urlBusy}
          data-testid="nodes-settings-url-copy"
          onclick={copyUrl}
        >
          <Icon name="copy" size={14} />
          {$t('cfg.nodes.copy')}
        </Button>
      </div>
    </div>

    <div class="ss-field">
      <label class="form-label" for="{uid}-exclude">{$t('cfg.nodes.settings_exclude')}</label>
      <textarea
        id="{uid}-exclude"
        name="{uid}-exclude"
        class="input input-mono ss-mono"
        rows={excludeRows}
        spellcheck="false"
        autocomplete="off"
        autocapitalize="off"
        aria-describedby="{uid}-exclude-hint"
        bind:value={exclude}
        data-testid="nodes-settings-exclude"></textarea>
      <p class="form-hint" id="{uid}-exclude-hint">{$t('cfg.nodes.settings_exclude_hint')}</p>
    </div>

    <div class="ss-field">
      <label class="form-label" for="{uid}-interval">{$t('cfg.nodes.settings_interval')}</label>
      <Select
        id="{uid}-interval"
        bind:value={interval}
        {options}
        class="ss-interval-select"
        title={options.find((o) => o.value === interval)?.label ?? ''}
        data-testid="nodes-settings-interval"
      />
    </div>

    <Disclosure
      class="ss-advanced"
      bodyClass="ss-advanced-body"
      testid="nodes-settings-advanced"
      label={$t('cfg.nodes.advanced')}
    >
      <Input
        id="{uid}-hwid"
        name="{uid}-hwid"
        mono
        autocomplete="off"
        label={$t('cfg.nodes.hwid_label')}
        placeholder={$t('cfg.nodes.hwid_placeholder')}
        hint={$t('cfg.nodes.hwid_hint')}
        aria-describedby={hwidCustom ? `${uid}-hwid-custom` : undefined}
        disabled={hwidReset}
        bind:value={hwid}
      />
      {#if hwidCustom}
        <p class="form-hint" id="{uid}-hwid-custom" data-testid="nodes-settings-hwid-custom">
          {$t('cfg.nodes.hwid_custom_set')}
        </p>
        <div class="ss-row">
          <Button
            variant="secondary"
            size="sm"
            aria-pressed={hwidReset}
            data-testid="nodes-settings-hwid-reset"
            onclick={() => (hwidReset = !hwidReset)}
          >
            {$t('cfg.nodes.hwid_reset')}
          </Button>
          {#if hwidReset}
            <span class="form-hint">{$t('cfg.nodes.hwid_reset_on')}</span>
          {/if}
        </div>
      {/if}
    </Disclosure>

    {#if saveError}
      <div class="alert alert-error ss-alert" role="alert" data-testid="nodes-settings-error">
        <Icon name="warning" size={16} class="ss-alert-icon" />
        <span>{saveError}</span>
      </div>
    {/if}
  </div>

  {#snippet footer()}
    <div class="ss-footer">
      <Button variant="secondary" disabled={saving} onclick={close}>
        {$t('cfg.nodes.cancel')}
      </Button>
      <Button
        variant="primary"
        disabled={!changed}
        loading={saving}
        title={changed ? undefined : $t('cfg.nodes.settings_no_changes')}
        data-testid="nodes-settings-save"
        onclick={save}
      >
        {$t('cfg.nodes.save_draft')}
      </Button>
    </div>
  {/snippet}
</Modal>

<style>
  .ss-body {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-4);
    min-width: 0;
  }

  .ss-body :global(.form-group) {
    margin-bottom: 0;
  }

  .ss-field {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    min-width: 0;
  }

  :global(.ss-interval-select) {
    text-overflow: ellipsis;
    white-space: nowrap;
    overflow: hidden;
  }

  .ss-body :global(.form-hint) {
    margin-bottom: 0;
    line-height: var(--leading-normal);
    overflow-wrap: anywhere;
  }

  .ss-field > .form-hint,
  .ss-row > .form-hint {
    margin-top: 0;
  }

  .ss-url {
    display: block;
    min-width: 0;
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    color: var(--fg-secondary);
    overflow-wrap: anywhere;
    word-break: break-word;
  }

  .ss-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-2);
  }

  textarea.ss-mono {
    width: 100%;
    height: auto;
    min-height: 0;
    padding: var(--spacing-2) var(--spacing-3);
    resize: vertical;
    overflow-y: auto;
    font-size: var(--font-size-xs);
    font-weight: 400;
    line-height: var(--leading-mono);
    overflow-wrap: anywhere;
    word-break: break-word;
    white-space: pre-wrap;
  }

  .ss-body :global(.ss-advanced-body) {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    padding-top: var(--spacing-2);
  }

  .ss-alert {
    margin: 0;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .ss-alert :global(.ss-alert-icon) {
    flex-shrink: 0;
    margin-top: var(--spacing-0-5);
  }

  .ss-footer {
    width: 100%;
    display: flex;
    flex-wrap: wrap;
    justify-content: flex-end;
    gap: var(--spacing-3);
  }

  @media (pointer: coarse), (max-width: 768px) {
    .ss-footer :global(.btn) {
      min-height: 44px;
    }
  }

  @media (max-width: 480px) {
    .ss-footer :global(.btn) {
      flex: 1 1 auto;
    }
  }
</style>
