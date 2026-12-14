<script lang="ts">
  import { tick } from 'svelte';
  import Select from '../../../Select.svelte';
  import { t } from '../../../../i18n';
  import Icon from '../../../../lib/components/Icon.svelte';
  import type {
    CoreKernel,
    ForceProxyView,
    KeyIssue,
    PinnedValue,
    SectionView
  } from '../../../../lib/configCores';
  import { dnsTakeover } from '../../../../lib/configDns';
  import AdvancedBlock from '../AdvancedBlock.svelte';
  import MihomoField, { describedBy } from '../MihomoField.svelte';
  import MihomoToggle from '../MihomoToggle.svelte';
  import PinnedValues from '../PinnedValues.svelte';
  import { KERNEL_DEFAULTS, commitSection, fieldTestId, getPath, setPath } from '../sectionForm';

  // Форма DNS Mihomo (D-09, DNSF-01): «Включить DNS», режим, IPv6, адрес слушателя,
  // списки серверов nameserver, default-nameserver и proxy-server-nameserver, диапазон
  // fake-ip и исключения fake-ip-filter. nameserver-policy полем формы не стал: свои записи
  // правятся в «Дополнительно», а то, что панель пишет сама при перехвате DNS, показывает
  // «Закреплено». Чужая секция (readonly) показывает действующие значения полями только
  // для чтения. При перехвате DNS на Mihomo (D-19) «Адрес слушателя» держит панель: поле
  // уходит из формы, значение приходит строкой «Закреплено» с сервера, как и сводка
  // nameserver-policy и автодобавленные зоны fake-ip-filter; выбор fake-ip сопровождается
  // предупреждением (D-12) без блокировки сохранения.
  let {
    kernel,
    section,
    readonly
  }: {
    kernel: CoreKernel;
    section: SectionView;
    readonly: boolean;
    forceProxy?: ForceProxyView | undefined;
    routingTaken?: boolean;
  } = $props();

  const ID = 'dns';
  const uid = $props.id();
  const defaults = KERNEL_DEFAULTS['mihomo.dns'] ?? {};
  const MODES = ['fake-ip', 'redir-host', 'normal'];

  const SERVER = { add: 'cfg.sec.f.add_server', remove: 'cfg.sec.f.remove_server' } as const;
  const LISTS = [
    { path: 'nameserver', label: 'cfg.sec.f.nameserver', hint: '', ...SERVER },
    { path: 'default-nameserver', label: 'cfg.sec.f.default_nameserver', hint: '', ...SERVER },
    {
      path: 'proxy-server-nameserver',
      label: 'cfg.sec.f.proxy_server_ns',
      hint: 'cfg.sec.f.proxy_server_ns_hint',
      ...SERVER
    },
    {
      path: 'fake-ip-filter',
      label: 'cfg.sec.f.fake_ip_filter',
      hint: 'cfg.sec.f.fake_ip_filter_hint',
      add: 'cfg.sec.f.add_domain',
      remove: 'cfg.sec.f.remove_domain'
    }
  ] as const;
  type ListSpec = (typeof LISTS)[number];
  type ListPath = ListSpec['path'];

  function formObject(): Record<string, unknown> {
    return section.form !== null && typeof section.form === 'object' && !Array.isArray(section.form)
      ? (section.form as Record<string, unknown>)
      : {};
  }

  function stringsOf(obj: unknown, path: string): string[] {
    const v = getPath(obj, path);
    return Array.isArray(v) ? v.map((x) => String(x)) : [];
  }

  // Несохранённые пустые строки, добавленные кнопкой «Добавить»: фоновое обновление
  // пропа section после сохранения предыдущей строки не должно удалять только что
  // открытое пустое поле.
  let pendingEmpty = $state<Record<ListPath, number>>({
    nameserver: 0,
    'default-nameserver': 0,
    'proxy-server-nameserver': 0,
    'fake-ip-filter': 0
  });

  function listWithPending(path: ListPath): string[] {
    const base = stringsOf(formObject(), path);
    const extra = pendingEmpty[path];
    return extra > 0 ? [...base, ...Array<string>(extra).fill('')] : base;
  }

  // Значения формы: производные от вида секции, правка их переопределяет, новый вид
  // секции (после записи в черновик) сбрасывает к нему
  let local = $derived<Record<string, unknown>>(formObject());
  let lists = $derived<Record<ListPath, string[]>>({
    nameserver: listWithPending('nameserver'),
    'default-nameserver': listWithPending('default-nameserver'),
    'proxy-server-nameserver': listWithPending('proxy-server-nameserver'),
    'fake-ip-filter': listWithPending('fake-ip-filter')
  });
  let advanced = $derived(section.advanced);
  let issues = $state<KeyIssue[]>([]);
  // Неверный ввод текстового поля: текст остаётся в поле, в черновик не уходит
  let bad = $state<Record<string, string>>({});

  function str(path: string): string {
    const v = getPath(local, path);
    return v === undefined || v === null ? '' : String(v);
  }

  // Перехват DNS держит Mihomo: состояние и ядро считает сервер (стор dnsTakeover)
  const TAKEOVER_STATES = ['on', 'window', 'applying'];
  const takeover = $derived(
    $dnsTakeover !== null &&
      $dnsTakeover.kernel === 'mihomo' &&
      TAKEOVER_STATES.includes($dnsTakeover.state)
  );
  // Адрес слушателя закреплён: строка listen пришла в «Закреплено» или перехват включён
  const listenPinned = $derived(
    !readonly && (takeover || section.pinned.some((p) => p.key === 'listen'))
  );
  const fakeIPWarn = $derived(takeover && !readonly && str('enhanced-mode') === 'fake-ip');
  const fakeIPRange = $derived(str('fake-ip-range') || (defaults['fake-ip-range'] ?? ''));

  // Сводка nameserver-policy приходит с сервера JSON-числами зон и direct-правил: в
  // «Закреплено» она показывается фразой; прочие строки — как пришли
  const pinned = $derived<PinnedValue[]>(section.pinned.map(pinnedRow));

  function pinnedRow(item: PinnedValue): PinnedValue {
    if (item.key !== 'nameserver-policy' || typeof item.value !== 'string') return item;
    try {
      const v = JSON.parse(item.value) as { zones?: unknown; direct?: unknown };
      return {
        key: item.key,
        value: $t('cfg.dns.pinned_policy', {
          zones: String(Number(v.zones) || 0),
          direct: String(Number(v.direct) || 0)
        })
      };
    } catch {
      return item;
    }
  }

  // Режим вне списка (значение, заданное в профиле вручную) остаётся выбираемым
  const modeOptions = $derived(
    str('enhanced-mode') !== '' && !MODES.includes(str('enhanced-mode'))
      ? [...MODES, str('enhanced-mode')]
      : MODES
  );

  function hintOf(path: string): string {
    if (str(path) !== '') return '';
    const value = defaults[path];
    return value === undefined ? '' : $t('cfg.sec.default_hint', { value });
  }

  /** Форма целиком: скаляры и списки без пустых строк; опустевший список снимает ключ. */
  function build(scalars: Record<string, unknown>, all: Record<ListPath, string[]>) {
    let next = scalars;
    for (const { path } of LISTS) {
      const clean = all[path].map((s) => s.trim()).filter((s) => s !== '');
      next = setPath(next, path, clean.length > 0 ? clean : undefined);
    }
    return next;
  }

  async function save(next: Record<string, unknown>, text: string): Promise<void> {
    issues = await commitSection(kernel, ID, next, text);
  }

  function setField(path: string, value: unknown): void {
    local = setPath(local, path, value);
    void save(build(local, lists), advanced);
  }

  function setRows(path: ListPath, rows: string[], commit: boolean): void {
    const emptyCount = rows.filter((r) => r.trim() === '').length;
    pendingEmpty = { ...pendingEmpty, [path]: emptyCount };
    lists = { ...lists, [path]: rows };
    if (commit) void save(build(local, lists), advanced);
  }

  async function addRow(path: ListPath): Promise<void> {
    const rows = [...lists[path], ''];
    setRows(path, rows, false);
    await tick();
    document.getElementById(`${uid}-${path}-${rows.length - 1}`)?.focus();
  }

  /** Подсказка текстового поля: постоянная подпись и «по умолчанию: …», пока ключа нет. */
  function textHint(path: string, fixed: string): string {
    return [fixed === '' ? '' : $t(fixed), hintOf(path)].filter((s) => s !== '').join(' ');
  }

  /** Порт адреса: целое 1–65535 без знака и ведущих нулей. */
  function validPort(port: string): boolean {
    if (!/^[1-9][0-9]{0,4}$/.test(port)) return false;
    return Number(port) <= 65535;
  }

  /** Адрес слушателя: host:port, [IPv6]:port или :port. */
  function validListen(text: string): boolean {
    const m = /^\[([0-9A-Fa-f:.]+)\]:([^:]+)$/.exec(text);
    if (m) return validIPv6(m[1]) && validPort(m[2]);
    const at = text.lastIndexOf(':');
    if (at < 0) return false;
    const host = text.slice(0, at);
    return /^[A-Za-z0-9._-]*$/.test(host) && validPort(text.slice(at + 1));
  }

  function validIPv4(addr: string): boolean {
    const parts = addr.split('.');
    return (
      parts.length === 4 && parts.every((p) => /^(0|[1-9][0-9]{0,2})$/.test(p) && Number(p) <= 255)
    );
  }

  function validIPv6(addr: string): boolean {
    const halves = addr.split('::');
    if (halves.length > 2) return false;
    const groups = halves.flatMap((h) => (h === '' ? [] : h.split(':')));
    const v4 = groups.length > 0 && groups[groups.length - 1].includes('.');
    if (v4 && !validIPv4(groups.pop() ?? '')) return false;
    if (!groups.every((g) => /^[0-9A-Fa-f]{1,4}$/.test(g))) return false;
    const size = groups.length + (v4 ? 2 : 0);
    return halves.length === 2 ? size < 8 : size === 8;
  }

  /** Диапазон: адрес IPv4 или IPv6 с маской сети. */
  function validCIDR(text: string): boolean {
    const m = /^([^/]+)\/(0|[1-9][0-9]{0,2})$/.exec(text);
    if (!m) return false;
    const bits = Number(m[2]);
    if (m[1].includes(':')) return validIPv6(m[1]) && bits <= 128;
    return validIPv4(m[1]) && bits <= 32;
  }

  const CHECKS: Record<string, { valid: (text: string) => boolean; error: string }> = {
    listen: { valid: validListen, error: 'cfg.sec.err_listen' },
    'fake-ip-range': { valid: validCIDR, error: 'cfg.sec.err_cidr' }
  };

  function errorOf(path: string): string {
    const check = CHECKS[path];
    return bad[path] === undefined || check === undefined ? '' : $t(check.error);
  }

  function setText(path: string, raw: string): void {
    const text = raw.trim();
    const check = CHECKS[path];
    if (text !== '' && check !== undefined && !check.valid(text)) {
      bad = { ...bad, [path]: raw };
      return;
    }
    bad = Object.fromEntries(Object.entries(bad).filter(([key]) => key !== path));
    setField(path, text === '' ? undefined : text);
  }

  async function saveAdvanced(text: string): Promise<void> {
    advanced = text;
    await save(build(local, lists), text);
  }
</script>

<div class="mdf" data-testid="section-form-mihomo-{ID}">
  <div class="mdf-fields">
    <MihomoToggle
      id="{uid}-enable"
      label={$t('cfg.sec.f.dns_enable')}
      checked={getPath(local, 'enable') === true}
      {readonly}
      hint={hintOf('enable')}
      testid={fieldTestId(kernel, ID, 'enable')}
      onchange={(v) => setField('enable', v)}
    />

    <MihomoField id="{uid}-enhanced-mode" label={$t('cfg.sec.f.enhanced_mode')}>
      {#if readonly}
        <input
          id="{uid}-enhanced-mode"
          class="input"
          readonly
          aria-readonly="true"
          data-testid={fieldTestId(kernel, ID, 'enhanced-mode')}
          value={str('enhanced-mode')}
        />
      {:else}
        <Select
          id="{uid}-enhanced-mode"
          value={str('enhanced-mode')}
          data-testid={fieldTestId(kernel, ID, 'enhanced-mode')}
          onchange={(e) => setField('enhanced-mode', e.currentTarget.value)}
        >
          <option value="">
            {$t('cfg.sec.default_option', { value: defaults['enhanced-mode'] ?? '' })}
          </option>
          {#each modeOptions as m (m)}
            <option value={m}>{m}</option>
          {/each}
        </Select>
      {/if}
      {#if fakeIPWarn}
        <p class="warning-text mdf-warn" data-testid="dns-fake-ip-warn">
          <Icon name="warning" size={14} />
          <span>{$t('cfg.sec.fake_ip_warn', { range: fakeIPRange })}</span>
        </p>
      {/if}
    </MihomoField>

    <MihomoToggle
      id="{uid}-ipv6"
      label={$t('cfg.sec.f.ipv6')}
      checked={getPath(local, 'ipv6') === true}
      {readonly}
      hint={hintOf('ipv6')}
      testid={fieldTestId(kernel, ID, 'ipv6')}
      onchange={(v) => setField('ipv6', v)}
    />

    {#if !listenPinned}
      {@render textField('listen', 'cfg.sec.f.listen', '')}
    {/if}
    {@render listField(LISTS[0])}
    {@render listField(LISTS[1])}
    {@render listField(LISTS[2])}
    {@render textField('fake-ip-range', 'cfg.sec.f.fake_ip_range', 'cfg.sec.f.fake_ip_range_hint')}
    {@render listField(LISTS[3])}
  </div>

  <PinnedValues {kernel} id={ID} items={pinned} />
  <AdvancedBlock
    {kernel}
    id={ID}
    text={section.advanced}
    {readonly}
    {issues}
    oncommit={saveAdvanced}
  />
</div>

{#snippet textField(path: string, label: string, fixed: string)}
  {@const id = `${uid}-${path}`}
  {@const hint = textHint(path, fixed)}
  {@const error = errorOf(path)}
  <MihomoField {id} label={$t(label)} {hint}>
    <input
      {id}
      class="input mdf-mono"
      class:input-error={error !== ''}
      type="text"
      spellcheck="false"
      autocomplete="off"
      {readonly}
      aria-readonly={readonly ? 'true' : undefined}
      aria-invalid={error !== '' ? 'true' : 'false'}
      aria-describedby={describedBy(id, error, hint)}
      data-testid={fieldTestId(kernel, ID, path)}
      value={bad[path] ?? str(path)}
      onchange={(e) => setText(path, e.currentTarget.value)}
    />
    {#if error !== ''}
      <p
        class="error-text mdf-error"
        id="{id}-error"
        role="alert"
        data-testid="section-error-mihomo-{ID}-{path}"
      >
        {error}
      </p>
    {/if}
  </MihomoField>
{/snippet}

{#snippet listField(list: ListSpec)}
  {@const rows = lists[list.path]}
  {@const hint = list.hint === '' ? '' : $t(list.hint)}
  <MihomoField id="{uid}-{list.path}" label={$t(list.label)} {hint} group>
    {#if rows.length === 0 && !readonly}
      <span class="mdf-empty" data-testid="section-list-empty-mihomo-{ID}-{list.path}">
        {$t('cfg.sec.list_empty')}
      </span>
    {/if}
    {#each rows as row, i (i)}
      <div class="mdf-row">
        <input
          id="{uid}-{list.path}-{i}"
          class="input mdf-mono"
          type="text"
          spellcheck="false"
          autocomplete="off"
          {readonly}
          aria-readonly={readonly ? 'true' : undefined}
          aria-label="{$t(list.label)} {i + 1}"
          aria-describedby={hint === '' ? undefined : `${uid}-${list.path}-hint`}
          data-testid="{fieldTestId(kernel, ID, list.path)}-{i}"
          value={row}
          onchange={(e) =>
            setRows(
              list.path,
              rows.map((v, j) => (j === i ? e.currentTarget.value : v)),
              true
            )}
        />
        {#if !readonly}
          <button
            type="button"
            class="btn btn-secondary btn-sm mdf-btn"
            data-testid="section-remove-mihomo-{ID}-{list.path}-{i}"
            onclick={() =>
              setRows(
                list.path,
                rows.filter((_, j) => j !== i),
                true
              )}
          >
            {$t(list.remove)}
          </button>
        {/if}
      </div>
    {/each}
    {#if !readonly}
      <div>
        <button
          type="button"
          class="btn btn-secondary btn-sm mdf-btn"
          data-testid="section-add-mihomo-{ID}-{list.path}"
          onclick={() => addRow(list.path)}
        >
          {$t(list.add)}
        </button>
      </div>
    {/if}
  </MihomoField>
{/snippet}

<style>
  .mdf {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-4);
    min-width: 0;
  }

  .mdf-fields {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }

  .mdf-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-2);
    min-width: 0;
  }

  .mdf-row .input {
    flex: 1 1 12rem;
    min-width: 0;
  }

  .mdf-mono {
    font-family: var(--font-family-mono);
    overflow-wrap: anywhere;
  }

  .mdf-error {
    margin: 0;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .mdf-warn {
    display: flex;
    align-items: flex-start;
    gap: var(--spacing-2);
    margin: 0;
    min-width: 0;
    line-height: 1.4;
    overflow-wrap: anywhere;
  }

  .mdf-warn :global(svg) {
    flex-shrink: 0;
    margin-top: var(--spacing-0-5);
  }

  .mdf-empty {
    font-size: var(--font-size-xs);
    line-height: 1.5;
    color: var(--fg-secondary);
    overflow-wrap: anywhere;
  }

  @media (pointer: coarse), (max-width: 768px) {
    .mdf :global(.input),
    .mdf :global(.xcp-select select),
    .mdf-btn {
      min-height: 44px;
    }
  }
</style>
