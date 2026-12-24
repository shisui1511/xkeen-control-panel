<script lang="ts">
  import { tick, untrack } from 'svelte';
  import { t, tp, currentLang } from '../../../i18n';
  import Modal from '../../Modal.svelte';
  import Button from '../../Button.svelte';
  import Input from '../../Input.svelte';
  import Checkbox from '../../Checkbox.svelte';
  import Badge from '../../Badge.svelte';
  import SegmentedControl from '../../SegmentedControl.svelte';
  import Icon from '../../../lib/components/Icon.svelte';
  import { fetchLists } from '../../../lib/configRouting';
  import type {
    CatalogView,
    ExtendedSet,
    ListEntry,
    ListRef,
    ServiceView
  } from '../../../lib/configRouting';
  import { reasonOf } from '../routing/routingOwner';
  import EnableSetForm, { type EnableTarget } from '../lists/EnableSetForm.svelte';
  import { geodataView, loadGeodata, type SourceView } from '../../../lib/configGeodata';

  // Выбор списка для условия geosite или geoip (D-19…D-21): каталог читается с роутера, а не
  // вводится вручную. «Сервисы» — человеческие имена каталога, за каждым «файл · тег»;
  // «Все списки» — каждый тег установленных dat с числом записей и примерами. Под списком —
  // расширенные наборы встроенного каталога и стандартные наборы XKeen, которых нет на
  // роутере (D-26): включаются встроенным шагом EnableSetForm внутри той же модалки (без
  // 3-го уровня role="dialog", D097). Всё, что приходит из dat и из каталога наборов,
  // выводится только интерполяцией.
  let {
    open,
    kind,
    selected,
    hideFiles = [],
    single = false,
    onpick,
    onclose
  }: {
    open: boolean;
    /** site — условие geosite, ip — условие geoip. */
    kind: 'site' | 'ip';
    /** Ссылки, уже выбранные в условии. */
    selected: ListRef[];
    /** Файлы, списки которых скрыты (замена списка удаляемого файла). */
    hideFiles?: string[];
    /** Выбирается один список: без сервисов, новый выбор заменяет прежний. */
    single?: boolean;
    onpick: (refs: ListRef[]) => void;
    onclose: () => void;
  } = $props();

  const uid = $props.id();

  /** Тяжёлый список: больше этого числа записей (cfg.list.heavy). */
  const HEAVY = 50000;
  /** Строк «Всех списков» на экране; остальные — по «Показать ещё». */
  const PAGE_FIRST = 200;
  const PAGE_STEP = 100;
  const EXAMPLES_SHOWN = 3;

  let catalog = $state<CatalogView | null>(null);
  let loading = $state(false);
  let failure = $state('');
  // Выбор, вкладка и поиск начинаются заново при каждом открытии и закрытии: поля —
  // записываемые $derived, ввод их переопределяет. Выбранное в условии читается без
  // отслеживания, а выбор заменяется целиком, а не правится на месте
  const initial = $derived.by(() => {
    void open;
    return untrack(() => ({
      picked: selected.map((r: ListRef) => ({ ...r })),
      seg: single ? 'all' : 'services',
      query: '',
      limit: PAGE_FIRST
    }));
  });
  let seg = $derived(initial.seg);
  let query = $derived(initial.query);
  let picked = $derived<ListRef[]>(initial.picked);
  let limit = $derived(initial.limit);
  // Наборы последнего успешного чтения каталога: ошибка повторного чтения их не стирает
  let extended = $state<ExtendedSet[]>([]);

  // Внутренний шаг включения набора (без 3-й модалки поверх ListPickerModal)
  let step = $state<'browse' | 'enable-set'>('browse');
  let enableTarget = $state<EnableTarget | null>(null);
  let enableTriggerTestId = $state<string | null>(null);
  let enableFormRef = $state<ReturnType<typeof EnableSetForm>>();
  let enableBusy = $state(false);
  let enableWritten = $state(false);
  let enableLoading = $state(false);
  let enableHasPreview = $state(false);
  const enableCanAdd = $derived(
    enableHasPreview && !enableWritten && !enableBusy && !enableLoading
  );

  // Растёт с каждым чтением: устаревший ответ не затирает более свежий
  let seq = 0;

  async function load() {
    const mine = ++seq;
    loading = true;
    failure = '';
    try {
      const data = await fetchLists();
      if (mine !== seq) return;
      catalog = {
        ...data,
        services: Array.isArray(data.services) ? data.services : [],
        lists: Array.isArray(data.lists) ? data.lists : []
      };
      extended = Array.isArray(data.extended) ? data.extended : [];
      void loadGeodata();
      // Нет сервисов нужного вида — сразу полный каталог, а не пустой список сервисов
      const hasServices = catalog.services.some((sv: ServiceView) => refsOf(sv).length > 0);
      if (!hasServices || single) seg = 'all';
    } catch (e) {
      if (mine === seq) failure = reasonOf(e);
    } finally {
      if (mine === seq) loading = false;
    }
  }

  function reset() {
    seq++;
    catalog = null;
    extended = [];
    step = 'browse';
    enableTarget = null;
    enableTriggerTestId = null;
    enableBusy = false;
    enableWritten = false;
    enableLoading = false;
    enableHasPreview = false;
    loading = false;
    failure = '';
  }

  $effect(() => {
    if (open) void untrack(load);
    else untrack(reset);
  });

  const keyOf = (r: Pick<ListRef, 'file' | 'tag'>) => `${r.file}\u0000${r.tag}`;

  const pickedKeys = $derived(new Set(picked.map(keyOf)));
  const ready = $derived(!loading && failure === '' && catalog !== null);
  const needle = $derived(query.trim().toLowerCase());

  /** Наборы нужного вида; список диалога и без того ограничен этим видом. */
  const extendedSets = $derived(extended.filter((e: ExtendedSet) => e.kind === kind));

  /** Стандартные наборы XKeen нужного вида, которых нет на роутере (D-26). */
  const standardMissing = $derived(
    ($geodataView?.sources ?? []).filter(
      (s: SourceView) =>
        s.origin === 'standard' &&
        s.kind === (kind === 'site' ? 'geosite' : 'geoip') &&
        !s.present &&
        !s.pending &&
        !s.entry
    )
  );

  /** Все наборы блока уже включены: предлагать больше нечего. */
  const allEnabled = $derived(
    standardMissing.length === 0 && extendedSets.every((e: ExtendedSet) => e.in_xkeen)
  );

  function addPanel(set: ExtendedSet) {
    enableTriggerTestId = `list-ext-add-${set.id}`;
    enableTarget = { id: set.id, name: set.name, file: set.file, origin: 'panel' };
    step = 'enable-set';
  }

  function addStandard(s: SourceView) {
    const id = s.set_id ?? s.id;
    enableTriggerTestId = `list-std-add-${id}`;
    enableTarget = { id, name: s.file, file: s.file, origin: 'standard' };
    step = 'enable-set';
  }

  async function backToBrowse(force = false) {
    if (!force && enableBusy) return;
    const triggerId = enableTriggerTestId;
    step = 'browse';
    enableTarget = null;
    enableTriggerTestId = null;
    enableBusy = false;
    enableWritten = false;
    enableLoading = false;
    enableHasPreview = false;
    if (!triggerId) return;
    await tick();
    const btn = document.querySelector<HTMLElement>(`[data-testid="${CSS.escape(triggerId)}"]`);
    btn?.focus();
  }

  function handleModalClose() {
    if (step === 'enable-set') {
      if (enableBusy) return;
      void backToBrowse();
      return;
    }
    onclose();
  }

  const modalTitle = $derived(
    step === 'enable-set'
      ? $t('cfg.geo.enable_title', { name: enableTarget?.name ?? '' })
      : $t('cfg.list.title')
  );

  const catalogLists = $derived(
    (catalog?.lists ?? []).filter((l: ListEntry) => l.kind === kind && !hideFiles.includes(l.file))
  );

  /** Ссылки каталога нужного вида: по ним определяется, что из выбранного пропало. */
  const knownKeys = $derived(
    new Set<string>([
      ...catalogLists.map(keyOf),
      ...(catalog?.services ?? []).flatMap((sv: ServiceView) => refsOf(sv).map(keyOf))
    ])
  );

  const missing = $derived(ready ? picked.filter((r) => !knownKeys.has(keyOf(r))) : []);

  function refsOf(sv: ServiceView): ListRef[] {
    return (sv.refs ?? []).filter((r) => r.kind === kind && !hideFiles.includes(r.file));
  }

  function serviceName(sv: ServiceView): string {
    const ru = sv.name_ru || sv.name_en;
    const en = sv.name_en || sv.name_ru;
    return ($currentLang === 'ru' ? ru : en) || sv.id;
  }

  const services = $derived.by(() => {
    const out: ServiceView[] = [];
    for (const sv of catalog?.services ?? []) {
      const refs = refsOf(sv);
      if (refs.length === 0) continue;
      if (needle !== '') {
        const hay = [sv.name_ru, sv.name_en, ...refs.map((r) => `${r.file} ${r.tag}`)]
          .join('\n')
          .toLowerCase();
        if (!hay.includes(needle)) continue;
      }
      out.push(sv);
    }
    return out;
  });

  const allLists = $derived.by(() => {
    if (needle === '') return catalogLists;
    const hits = catalogLists.filter((l: ListEntry) =>
      `${l.file} ${l.tag}`.toLowerCase().includes(needle)
    );
    // Точное совпадение тега — первым
    return [
      ...hits.filter((l: ListEntry) => l.tag.toLowerCase() === needle),
      ...hits.filter((l: ListEntry) => l.tag.toLowerCase() !== needle)
    ];
  });

  const shownLists = $derived(allLists.slice(0, limit));
  const catalogEmpty = $derived(
    ready && catalogLists.length === 0 && !services.length && needle === ''
  );
  const searchEmpty = $derived(
    ready &&
      !catalogEmpty &&
      (seg === 'services' ? services.length === 0 : allLists.length === 0) &&
      missing.length === 0
  );

  const segItems = $derived([
    { value: 'services', label: $t('cfg.list.seg_services') },
    { value: 'all', label: $t('cfg.list.seg_all') }
  ]);

  function isPicked(r: Pick<ListRef, 'file' | 'tag'>): boolean {
    return pickedKeys.has(keyOf(r));
  }

  function toggleRef(r: ListRef, on: boolean) {
    if (on) {
      const ref = { file: r.file, tag: r.tag, kind: r.kind };
      if (single) picked = [ref];
      else if (!isPicked(r)) picked = [...picked, ref];
    } else {
      picked = picked.filter((p) => keyOf(p) !== keyOf(r));
    }
  }

  function serviceOn(sv: ServiceView): boolean {
    const refs = refsOf(sv);
    return refs.length > 0 && refs.every(isPicked);
  }

  function toggleService(sv: ServiceView, on: boolean) {
    for (const r of refsOf(sv)) toggleRef(r, on);
  }

  function onQuery() {
    limit = PAGE_FIRST;
  }

  function choose() {
    if (picked.length === 0) return;
    onpick(picked.map((r) => ({ ...r })));
  }

  const refLabel = (r: Pick<ListRef, 'file' | 'tag'>) => `${r.file} · ${r.tag}`;
</script>

<Modal
  {open}
  title={modalTitle}
  maxWidth={step === 'enable-set' ? '640px' : '720px'}
  testid="list-picker"
  closeDisabled={step === 'enable-set' && enableBusy}
  onclose={handleModalClose}
>
  {#if step === 'enable-set'}
    <div class="lp-enable-step" data-testid="geodata-add-modal">
      <EnableSetForm
        bind:this={enableFormRef}
        active={open && step === 'enable-set'}
        target={enableTarget}
        bind:busy={enableBusy}
        bind:written={enableWritten}
        bind:loading={enableLoading}
        bind:hasPreview={enableHasPreview}
        onadded={() => void load()}
        ondone={() => void backToBrowse(true)}
      />
    </div>
  {:else}
    <div class="lp-body">
      <div class="lp-controls">
        {#if !single}
          <div data-testid="list-picker-seg" class={['lp-seg', { 'lp-off': !ready }]}>
            <SegmentedControl
              items={segItems}
              bind:value={seg}
              ariaLabel={$t('cfg.list.seg_aria')}
              onchange={() => (limit = PAGE_FIRST)}
            />
          </div>
        {/if}
        <Input
          id="{uid}-search"
          bare
          clearable
          type="search"
          wrapperClass="lp-search"
          bind:value={query}
          placeholder={$t('cfg.list.search')}
          ariaLabel={$t('cfg.list.search')}
          autocomplete="off"
          spellcheck={false}
          disabled={!ready}
          testid="list-picker-search"
          oninput={onQuery}
          onclear={onQuery}
        />
      </div>

      <div class="lp-area" data-testid="list-picker-area" aria-busy={loading}>
        {#if loading}
          <div class="lp-state" role="status" data-testid="list-picker-loading">
            <span class="spinner" aria-hidden="true"></span>
            <span>{$t('cfg.list.loading')}</span>
          </div>
        {:else if failure !== ''}
          <div class="alert alert-error lp-alert" role="alert" data-testid="list-picker-error">
            <Icon name="warning" size={16} class="lp-alert-icon" />
            <span>{$t('cfg.list.load_failed', { reason: failure })}</span>
          </div>
          <div>
            <Button variant="secondary" data-testid="list-picker-retry" onclick={() => void load()}>
              {$t('cfg.nodes.retry')}
            </Button>
          </div>
        {:else if catalogEmpty}
          <div class="lp-state lp-empty" data-testid="list-picker-empty">
            <strong>{$t('cfg.list.empty_title')}</strong>
            <span>{$t('cfg.list.empty_body')}</span>
          </div>
        {:else}
          {#if missing.length > 0}
            <ul
              class="lp-list"
              aria-label={$t('cfg.list.missing')}
              data-testid="list-picker-missing"
            >
              {#each missing as r (keyOf(r))}
                <li>
                  <Checkbox
                    checked={true}
                    testid="list-row-{r.file}:{r.tag}"
                    class="lp-row lp-row-missing"
                    onchange={(e) => toggleRef(r, e.currentTarget.checked)}
                  >
                    <span class="lp-main">
                      <span class="lp-mono">{refLabel(r)}</span>
                      <Badge tone="danger" class="lp-align-start">{$t('cfg.list.missing')}</Badge>
                    </span>
                  </Checkbox>
                </li>
              {/each}
            </ul>
          {/if}

          {#if searchEmpty}
            <p class="lp-state" role="status" data-testid="list-picker-search-empty">
              {$t('cfg.list.search_empty')}
            </p>
          {:else if seg === 'services'}
            <ul class="lp-list" data-testid="list-picker-services">
              {#each services as sv (sv.id)}
                <li>
                  <Checkbox
                    checked={serviceOn(sv)}
                    testid="list-service-{sv.id}"
                    class="lp-row"
                    onchange={(e) => toggleService(sv, e.currentTarget.checked)}
                  >
                    <span class="lp-main">
                      <span class="lp-name">{serviceName(sv)}</span>
                      <span class="lp-mono lp-dim">
                        {refsOf(sv).map(refLabel).join(', ')}
                      </span>
                    </span>
                  </Checkbox>
                </li>
              {/each}
            </ul>
          {:else}
            <ul class="lp-list" data-testid="list-picker-all">
              {#each shownLists as l (keyOf(l))}
                <li>
                  <Checkbox
                    checked={isPicked(l)}
                    testid="list-row-{l.file}:{l.tag}"
                    class="lp-row"
                    onchange={(e) => toggleRef(l, e.currentTarget.checked)}
                  >
                    <span class="lp-main">
                      <span class="lp-line">
                        <span class="lp-mono">{refLabel(l)}</span>
                        <span class="lp-count">{$tp('cfg.list.entries', l.count)}</span>
                        {#if l.count > HEAVY}
                          <Badge tone="warning" class="lp-align-start">
                            {$t('cfg.list.heavy')}
                          </Badge>
                        {/if}
                      </span>
                      {#if (l.examples ?? []).length > 0}
                        <span class="lp-mono lp-dim">
                          {(l.examples ?? []).slice(0, EXAMPLES_SHOWN).join(', ')}
                        </span>
                      {/if}
                    </span>
                  </Checkbox>
                </li>
              {/each}
            </ul>
            {#if allLists.length > limit}
              <div>
                <Button
                  variant="secondary"
                  size="sm"
                  data-testid="list-picker-more"
                  onclick={() => (limit += PAGE_STEP)}
                >
                  {$t('cfg.groups.show_more', { n: PAGE_STEP })}
                </Button>
              </div>
            {/if}
          {/if}
        {/if}
      </div>

      {#if !loading && !single}
        <section class="lp-ext" aria-labelledby="{uid}-ext" data-testid="list-picker-extended">
          <h3 class="lp-ext-title" id="{uid}-ext">{$t('cfg.list.extended_title')}</h3>
          <p class="lp-ext-desc">{$t('cfg.list.extended_desc')}</p>
          {#if extendedSets.length > 0 || standardMissing.length > 0}
            <ul class="lp-ext-list">
              {#each extendedSets as set (set.id)}
                <li class="lp-ext-card" data-testid="list-ext-{set.id}">
                  <span class="lp-main">
                    <span class="lp-line">
                      <span class="lp-name">{set.name}</span>
                      {#if set.heavy}
                        <Badge tone="warning" class="lp-align-start">{$t('cfg.list.heavy')}</Badge>
                      {/if}
                      {#if set.installed}
                        <Badge tone="neutral" class="lp-align-start">
                          {$t('setup.installed')}
                        </Badge>
                      {/if}
                    </span>
                    <span class="lp-mono lp-dim">{set.file} · {set.size_hint}</span>
                  </span>
                  {#if set.in_xkeen}
                    <Badge tone="success" class="lp-align-start" testid="list-ext-in-{set.id}">
                      {$t('cfg.list.in_xkeen')}
                    </Badge>
                  {:else}
                    <Button
                      variant="secondary"
                      size="sm"
                      class="lp-ext-add"
                      data-testid="list-ext-add-{set.id}"
                      onclick={() => addPanel(set)}
                    >
                      {$t('cfg.list.add_xkeen')}
                    </Button>
                  {/if}
                </li>
              {/each}
              {#each standardMissing as s (s.id)}
                <li class="lp-ext-card" data-testid="list-std-{s.set_id ?? s.id}">
                  <span class="lp-main">
                    <span class="lp-line">
                      <span class="lp-mono">{s.file}</span>
                    </span>
                  </span>
                  <Button
                    variant="secondary"
                    size="sm"
                    class="lp-ext-add"
                    data-testid="list-std-add-{s.set_id ?? s.id}"
                    onclick={() => addStandard(s)}
                  >
                    {$t('cfg.list.add_xkeen')}
                  </Button>
                </li>
              {/each}
            </ul>
          {/if}
          {#if allEnabled}
            <p class="lp-ext-desc" data-testid="list-picker-all-enabled">
              {$t('cfg.geo.picker_all_enabled')}
            </p>
          {/if}
          <a class="lp-ext-link" href="#/config/lists" data-testid="list-picker-manage">
            {$t('cfg.geo.picker_link')}
          </a>
        </section>
      {/if}
    </div>
  {/if}

  {#snippet footer()}
    <div class="lp-footer">
      {#if step === 'enable-set'}
        <Button
          variant="secondary"
          disabled={enableBusy}
          data-testid="geodata-add-cancel"
          onclick={() => void backToBrowse()}
        >
          {enableWritten ? $t('app.close') : $t('cfg.list.enable_back')}
        </Button>
        <Button
          variant="primary"
          disabled={!enableCanAdd}
          loading={enableBusy}
          data-testid="geodata-add-confirm"
          onclick={() => void enableFormRef?.submit()}
        >
          {$t('cfg.geo.enable_submit')}
        </Button>
      {:else}
        <Button variant="secondary" data-testid="list-picker-cancel" onclick={onclose}>
          {$t('app.cancel')}
        </Button>
        <Button
          variant="primary"
          disabled={picked.length === 0}
          data-testid="list-picker-pick"
          onclick={choose}
        >
          {$t('cfg.list.pick')}
        </Button>
      {/if}
    </div>
  {/snippet}
</Modal>

<style>
  .lp-enable-step {
    min-width: 0;
  }

  .lp-body {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-4);
    min-width: 0;
  }

  .lp-controls {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-2) var(--spacing-4);
    min-width: 0;
  }

  .lp-seg.lp-off {
    pointer-events: none;
    opacity: 0.6;
  }

  .lp-controls :global(.lp-search) {
    flex: 1 1 220px;
    min-width: 0;
  }

  /* Высота области не прыгает между чтением, ошибкой и списком */
  .lp-area {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    min-width: 0;
    min-height: 240px;
    max-height: 50dvh;
    overflow-y: auto;
    padding: var(--spacing-2);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    scrollbar-width: thin;
  }

  .lp-state {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: var(--spacing-2);
    flex: 1 1 auto;
    margin: 0;
    padding: var(--spacing-4);
    text-align: center;
    color: var(--fg-secondary);
    overflow-wrap: anywhere;
  }

  .lp-empty strong {
    color: var(--fg-primary);
  }

  .lp-alert {
    margin: 0;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .lp-alert :global(.lp-alert-icon) {
    flex-shrink: 0;
    margin-top: var(--spacing-0-5);
  }

  .lp-list {
    display: flex;
    flex-direction: column;
    margin: 0;
    padding: 0;
    list-style: none;
  }

  .lp-list :global(.lp-row) {
    display: flex;
    align-items: flex-start;
    gap: var(--spacing-2);
    min-width: 0;
    min-height: 32px;
    padding: var(--spacing-1) var(--spacing-2);
    border-radius: var(--radius-sm);
    cursor: pointer;
  }

  @media (hover: hover) {
    .lp-list :global(.lp-row:hover) {
      background: var(--hover);
    }
  }

  .lp-main {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-0-5);
    min-width: 0;
  }

  .lp-line {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--spacing-1) var(--spacing-2);
    min-width: 0;
  }

  .lp-name {
    font-size: var(--font-size-base);
    color: var(--fg-primary);
    overflow-wrap: anywhere;
  }

  .lp-mono {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-sm);
    color: var(--fg-primary);
    overflow-wrap: anywhere;
    word-break: break-word;
  }

  .lp-dim {
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
  }

  .lp-count {
    font-size: var(--font-size-xs);
    font-variant-numeric: tabular-nums;
    color: var(--fg-secondary);
  }

  :global(.lp-align-start) {
    align-self: flex-start;
  }

  .lp-list :global(.lp-row-missing) {
    border-left: 3px solid var(--danger);
  }

  .lp-ext {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    min-width: 0;
  }

  .lp-ext-title {
    margin: 0;
    font-size: var(--font-size-base);
    font-weight: 600;
    color: var(--fg-primary);
  }

  .lp-ext-desc {
    margin: 0;
    font-size: var(--font-size-sm);
    color: var(--fg-secondary);
  }

  .lp-ext-list {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    margin: 0;
    padding: 0;
    list-style: none;
  }

  .lp-ext-card {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: var(--spacing-2) var(--spacing-4);
    min-width: 0;
    padding: var(--spacing-2) var(--spacing-3);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: var(--surface-tint-faint);
  }

  .lp-ext-card :global(.lp-ext-add) {
    flex-shrink: 0;
  }

  .lp-ext-link {
    align-self: flex-start;
    font-size: var(--font-size-sm);
    color: var(--accent-text);
    text-decoration: underline;
  }

  .lp-footer {
    width: 100%;
    display: flex;
    flex-wrap: wrap;
    justify-content: flex-end;
    gap: var(--spacing-2);
  }

  @media (pointer: coarse), (max-width: 768px) {
    .lp-list :global(.lp-row) {
      min-height: 44px;
      align-items: center;
    }

    .lp-footer :global(button) {
      min-height: 44px;
    }

    .lp-ext-link {
      display: inline-flex;
      align-items: center;
      min-height: 44px;
    }
  }

  @media (max-width: 480px) {
    .lp-footer {
      flex-direction: column;
    }

    .lp-footer :global(button) {
      width: 100%;
    }
  }
</style>
