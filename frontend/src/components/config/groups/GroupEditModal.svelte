<script lang="ts">
  import { untrack } from 'svelte';
  import { t } from '../../../i18n';
  import Toggle from '../../Toggle.svelte';
  import Modal from '../../Modal.svelte';
  import Button from '../../Button.svelte';
  import Badge from '../../Badge.svelte';
  import Input from '../../Input.svelte';
  import SegmentedControl from '../../SegmentedControl.svelte';
  import Icon from '../../../lib/components/Icon.svelte';
  import { handleLayerError, layerSnapshot } from '../../../lib/configLayer';
  import { loadSources, sourcesView, type KernelName } from '../../../lib/configSources';
  import {
    previewGroup,
    routingErrorText,
    saveGroup,
    type FeatureView,
    type GroupMode,
    type GroupPreview,
    type GroupView,
    type Member
  } from '../../../lib/configRouting';
  import { PAGE_FIRST, PAGE_STEP } from '../../../lib/nodesView';
  import GroupFilterFields from './GroupFilterFields.svelte';
  import GroupPreviewPane from './GroupPreviewPane.svelte';

  // Диалог группы: имя, режим, состав (GroupFilterFields) и предпросмотр состава по каждому
  // ядру (GroupPreviewPane). Состав считает сервер (previewGroup); правка пишется в черновик
  // одним запросом saveGroup.
  const PREVIEW_DELAY_MS = 250;

  let {
    open,
    group,
    groups,
    features,
    onclose
  }: {
    open: boolean;
    /** Правимая группа; null — новая. */
    group: GroupView | null;
    groups: GroupView[];
    features: Record<string, FeatureView>;
    onclose: () => void;
  } = $props();

  const uid = $props.id();

  // --- Открытие и закрытие ---
  // Исходные значения пересчитываются при каждом открытии и закрытии диалога. Поля ниже —
  // записываемые $derived: ввод пользователя и ответы сервера переопределяют значение до
  // следующего пересчёта. Группа читается без отслеживания: её обновление при открытом
  // диалоге введённое не сбрасывает. Массивы и словари в полях только заменяются целиком
  const initial = $derived.by(() => {
    void open;
    return untrack(() => ({
      name: group?.name ?? '',
      mode: (group?.mode ?? 'manual') as GroupMode,
      allSources: group ? group.sources.all : true,
      sourceIds: group ? [...group.sources.ids] : [],
      expert: group?.regex ?? false,
      includeText: (group?.include ?? []).join('\n'),
      excludeText: (group?.exclude ?? []).join('\n'),
      picks: [...(group?.picks ?? [])],
      members: (group?.members ?? []).map((m: Member) => ({ ...m })),
      reserve: group?.reserve ?? '',
      addValue: '',
      pickQuery: '',
      pickLimit: PAGE_FIRST,
      previewData: null as GroupPreview | null,
      previewError: '',
      previewBusy: false,
      previewLimits: { xray: PAGE_FIRST, mihomo: PAGE_FIRST } as Record<KernelName, number>,
      saving: false,
      nameServerError: '',
      reserveServerError: '',
      cycleError: '',
      generalError: '',
      filterErrors: {} as Record<string, string>
    }));
  });

  let name = $derived(initial.name);
  let mode = $derived(initial.mode);
  let allSources = $derived(initial.allSources);
  let sourceIds = $derived<string[]>(initial.sourceIds);
  let includeText = $derived(initial.includeText);
  let excludeText = $derived(initial.excludeText);
  let expert = $derived(initial.expert);
  let picks = $derived<string[]>(initial.picks);
  let members = $derived<Member[]>(initial.members);
  let reserve = $derived(initial.reserve);
  let addValue = $derived(initial.addValue);
  let pickQuery = $derived(initial.pickQuery);
  let pickLimit = $derived(initial.pickLimit);

  // Предпросмотр
  let previewData = $derived(initial.previewData);
  let previewBusy = $derived(initial.previewBusy);
  let previewError = $derived(initial.previewError);
  let retryTick = $state(0);
  let previewLimits = $derived(initial.previewLimits);

  // Запись
  let saving = $derived(initial.saving);
  let nameServerError = $derived(initial.nameServerError);
  let reserveServerError = $derived(initial.reserveServerError);
  let cycleError = $derived(initial.cycleError);
  let generalError = $derived(initial.generalError);
  let filterErrors = $derived(initial.filterErrors);

  // Список источников перечитывается при каждом открытии
  $effect(() => {
    if (open) void untrack(loadSources);
  });

  // --- Данные источников ---
  const sourceList = $derived(
    ($sourcesView?.sources ?? []).map((s) => ({
      id: s.id,
      label: s.kind === 'my' ? $t('cfg.nodes.my_name') : s.name
    }))
  );
  const allNodes = $derived(
    ($sourcesView?.sources ?? []).flatMap((s) =>
      s.nodes.map((n) => ({
        ref: n.ref,
        name: n.name,
        source: s.kind === 'my' ? $t('cfg.nodes.my_name') : s.name
      }))
    )
  );

  const modeItems = $derived([
    { value: 'manual', label: $t('cfg.groups.mode_manual') },
    { value: 'auto', label: $t('cfg.groups.mode_auto') },
    { value: 'fallback', label: $t('cfg.groups.mode_fallback') }
  ]);

  // --- Группа к отправке ---
  // Подстроки: через запятую или с новой строки; в режиме «Эксперт» запятая может быть
  // частью выражения, поэтому делится только по строкам
  function splitFilter(text: string, regex: boolean): string[] {
    return text
      .split(regex ? /\n/ : /[,\n]/)
      .map((v) => v.trim())
      .filter((v) => v !== '');
  }

  const draftGroup = $derived({
    id: group?.id ?? '',
    name: name.trim(),
    mode,
    sources: { all: allSources, ids: allSources ? [] : sourceIds },
    include: splitFilter(includeText, expert),
    exclude: splitFilter(excludeText, expert),
    regex: expert,
    picks,
    members: mode === 'manual' ? members : [],
    reserve: mode === 'fallback' ? reserve : ''
  });
  // Имя на состав не влияет: набор имени запросов предпросмотра не вызывает
  const payloadKey = $derived(JSON.stringify({ ...draftGroup, name: '' }));

  // --- Проверки полей ---
  const trimmedName = $derived(name.trim());
  const nameError = $derived.by(() => {
    if (nameServerError) return nameServerError;
    if (trimmedName === '') return $t('cfg.groups.name_required');
    const dup = groups.some(
      (g: GroupView) => g.id !== group?.id && g.name.toLowerCase() === trimmedName.toLowerCase()
    );
    return dup ? $t('cfg.groups.name_dup') : '';
  });
  const reserveError = $derived(
    reserveServerError ||
      (mode === 'fallback' && reserve === '' ? $t('cfg.groups.reserve_required') : '')
  );
  const hasError = $derived(nameError !== '' || reserveError !== '');

  // Режим ниже порога версии ядра: предупреждение, сохранение не блокируется
  const versionWarnings = $derived.by(() => {
    const out: string[] = [];
    const kernels = $layerSnapshot?.kernels ?? [];
    const version = (k: string) => kernels.find((x) => x.name === k)?.version || '?';
    const modeName = $t(`cfg.groups.mode_${mode}`);
    const xrayFeature =
      mode === 'auto' ? 'xray_auto_group' : mode === 'fallback' ? 'xray_fallback_group' : '';
    const xf = xrayFeature ? features[xrayFeature] : undefined;
    if (xf?.status === 'unavailable') {
      out.push(
        $t('cfg.groups.version_threshold', {
          kernel: 'Xray',
          version: version('xray'),
          mode: modeName,
          min: xf.min
        })
      );
    }
    const mf = features.mihomo_groups;
    if (mf?.status === 'unavailable') {
      out.push(
        $t('cfg.groups.version_threshold', {
          kernel: 'Mihomo',
          version: version('mihomo'),
          mode: modeName,
          min: mf.min
        })
      );
    }
    return out;
  });

  function onMode(v: string) {
    mode = v as GroupMode;
    reserveServerError = '';
  }

  // --- Предпросмотр: через 250 мс после последнего изменения ---
  // Прежний запрос не обрывается: расчёт короткий, а ответ устаревшего ввода или
  // закрытого диалога просто отбрасывается
  async function loadPreview(key: string, isStale: () => boolean) {
    try {
      const res = await previewGroup(JSON.parse(key));
      if (isStale()) return;
      previewData = res;
      previewError = '';
    } catch (err) {
      if (isStale()) return;
      const e = err as { code?: string; params?: Record<string, string>; message?: string };
      previewError = e.code ? routingErrorText($t, e.code, e.params) : (e.message ?? '');
    }
    previewBusy = false;
  }

  /** Ставит расчёт состава `key` после паузы; возвращает отмену для смены ввода и закрытия. */
  function schedulePreview(key: string): () => void {
    let stale = false;
    previewBusy = true;
    const timer = setTimeout(() => void loadPreview(key, () => stale), PREVIEW_DELAY_MS);
    return () => {
      clearTimeout(timer);
      stale = true;
    };
  }

  $effect(() => {
    if (!open) return;
    const key = payloadKey;
    void retryTick;
    return schedulePreview(key);
  });

  function showMorePreview(k: KernelName) {
    previewLimits = { ...previewLimits, [k]: previewLimits[k] + PAGE_STEP };
  }

  function close() {
    // Пока идёт запись, диалог не закрывается: ответ определит, остаются ли значения
    if (saving) return;
    onclose();
  }

  function clearServerErrors() {
    nameServerError = '';
    reserveServerError = '';
    cycleError = '';
    generalError = '';
    filterErrors = {};
  }

  function applyInvalidInputError(
    e: { code?: string; params?: Record<string, string> },
    field: string,
    reason: string
  ): boolean {
    if (field === 'name') {
      nameServerError =
        reason === 'name_empty'
          ? $t('cfg.groups.name_required')
          : reason === 'name_dup'
            ? $t('cfg.groups.name_dup')
            : $t('cfg.groups.group_name_invalid');
      return true;
    }
    if (field === 'reserve' && reason === 'reserve_required') {
      reserveServerError = $t('cfg.groups.reserve_required');
      return true;
    }
    if (field === 'include' || field === 'exclude') {
      filterErrors = { ...filterErrors, [field]: routingErrorText($t, e.code, e.params) };
      return true;
    }
    return false;
  }

  function showSaveError(err: unknown) {
    const e = err as { code?: string; params?: Record<string, string>; message?: string };
    if (e.code === 'draft_conflict' || e.code === 'apply_busy') {
      // Конфликт ревизии: тост и тихое перечитывание; диалог остаётся с введённым
      handleLayerError(err);
      return;
    }
    if (e.code === 'group_name_taken') {
      nameServerError = $t('cfg.groups.name_dup');
      return;
    }
    if (e.code === 'group_cycle') {
      cycleError = $t('cfg.groups.err_cycle', { group: e.params?.group ?? '?' });
      return;
    }
    if (
      e.code === 'invalid_input' &&
      applyInvalidInputError(e, e.params?.field ?? '', e.params?.reason ?? '')
    ) {
      return;
    }
    generalError = e.code ? routingErrorText($t, e.code, e.params) : (e.message ?? '');
  }

  async function save() {
    if (hasError || saving) return;
    saving = true;
    clearServerErrors();
    try {
      await saveGroup(draftGroup);
      saving = false;
      onclose();
    } catch (err) {
      showSaveError(err);
    } finally {
      saving = false;
    }
  }
</script>

<Modal
  {open}
  title={group ? $t('cfg.groups.modal_edit') : $t('cfg.groups.modal_new')}
  maxWidth={mode === 'manual' ? '720px' : '640px'}
  testid="group-modal"
  closeDisabled={saving}
  onclose={close}
>
  <div class="gm-body">
    <!-- Имя -->
    <Input
      id="{uid}-name"
      label={$t('cfg.groups.field_name')}
      maxlength={64}
      bind:value={name}
      error={nameError}
      oninput={() => (nameServerError = '')}
    />

    <!-- Режим -->
    <div class="gm-field">
      <span class="form-label" id="{uid}-mode-label">{$t('cfg.groups.field_mode')}</span>
      <div class="gm-mode" data-testid="group-mode">
        <SegmentedControl
          items={modeItems}
          value={mode}
          ariaLabel={$t('cfg.groups.mode_aria')}
          onchange={onMode}
        />
      </div>
      <p class="gm-hint" data-testid="group-mode-desc">{$t(`cfg.groups.mode_${mode}_desc`)}</p>
      {#each versionWarnings as text (text)}
        <p class="gm-warn" data-testid="group-version-warning">
          <Badge tone="warning" class="gm-warn-wrap">{text}</Badge>
        </p>
      {/each}
    </div>

    <!-- Состав -->
    <GroupFilterFields
      {uid}
      {mode}
      groupId={group?.id ?? ''}
      {groups}
      {expert}
      bind:allSources
      bind:sourceIds
      bind:includeText
      bind:excludeText
      bind:picks
      bind:members
      bind:reserve
      bind:addValue
      bind:pickQuery
      bind:pickLimit
      {sourceList}
      {allNodes}
      {filterErrors}
      {cycleError}
      {reserveError}
      onclearcycle={() => (cycleError = '')}
      onclearreserve={() => (reserveServerError = '')}
    />

    <!-- Предпросмотр -->
    <GroupPreviewPane
      {uid}
      {previewData}
      {previewBusy}
      {previewError}
      {previewLimits}
      onretry={() => (retryTick += 1)}
      onshowmore={showMorePreview}
    />

    <!-- Эксперт -->
    <div class="gm-expert">
      <Toggle id="{uid}-expert" bind:checked={expert} data-testid="group-expert" />
      <label class="gm-expert-label" for="{uid}-expert">{$t('cfg.groups.expert')}</label>
    </div>

    {#if generalError}
      <div class="alert alert-error gm-alert" role="alert" data-testid="group-save-error">
        <Icon name="warning" size={16} class="gm-alert-icon" />
        <span>{generalError}</span>
      </div>
    {/if}
  </div>

  {#snippet footer()}
    <div class="gm-footer">
      <Button variant="secondary" disabled={saving} data-testid="group-cancel" onclick={close}>
        {$t('cfg.nodes.cancel')}
      </Button>
      <Button
        variant="primary"
        disabled={hasError}
        loading={saving}
        data-testid="group-save"
        onclick={save}
      >
        {$t('cfg.nodes.save_draft')}
      </Button>
    </div>
  {/snippet}
</Modal>

<style>
  .gm-body {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-4);
    min-width: 0;
  }

  .gm-body :global(.form-group) {
    margin-bottom: 0;
  }

  .gm-field {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    min-width: 0;
  }

  .gm-hint {
    margin: 0;
    font-size: var(--font-size-xs);
    font-weight: 400;
    line-height: var(--leading-normal);
    color: var(--fg-dim);
    overflow-wrap: anywhere;
  }

  .gm-warn {
    margin: 0;
    font-size: var(--font-size-xs);
    overflow-wrap: anywhere;
  }

  .gm-warn :global(.gm-warn-wrap) {
    white-space: normal;
    max-width: 100%;
    overflow-wrap: anywhere;
  }

  .gm-mode {
    max-width: 100%;
    overflow-x: auto;
  }

  .gm-alert {
    margin: 0;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .gm-alert :global(.gm-alert-icon) {
    flex-shrink: 0;
    margin-top: var(--spacing-0-5);
  }

  .gm-expert {
    display: flex;
    align-items: center;
    gap: var(--spacing-3);
  }

  .gm-expert-label {
    font-size: var(--font-size-base);
    color: var(--fg-secondary);
    cursor: pointer;
  }

  .gm-footer {
    width: 100%;
    display: flex;
    flex-wrap: wrap;
    justify-content: flex-end;
    gap: var(--spacing-3);
  }

  @media (pointer: coarse), (max-width: 768px) {
    .gm-footer :global(button) {
      min-height: 44px;
    }
  }

  @media (max-width: 480px) {
    .gm-footer :global(button) {
      flex: 1 1 auto;
    }
  }
</style>
