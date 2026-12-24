<script lang="ts">
  import { get } from 'svelte/store';
  import { t, tp, currentLang } from '../../../i18n';
  import { showConfirm, showToast } from '../../../stores';
  import Button from '../../Button.svelte';
  import Section from '../../Section.svelte';
  import Input from '../../Input.svelte';
  import Select from '../../Select.svelte';
  import Toggle from '../../Toggle.svelte';
  import Icon from '../../../lib/components/Icon.svelte';
  import { applyRunning, geodataHolder } from '../../../lib/configLayer';
  import {
    geodataView,
    loadGeodata,
    runUpdate,
    saveSchedule,
    geodataErrorText,
    type FileResultView,
    type LastRunView
  } from '../../../lib/configGeodata';
  import OutputLog from './OutputLog.svelte';
  import ImmediateMark from '../ImmediateMark.svelte';

  // Карточка «Обновление баз»: запуск xkeen -ug по кнопке, статус, итог последнего запуска и
  // живой вывод. Итог по файлам здесь не дублируется: он живёт в строках источников.
  const uid = $props.id();

  const view = $derived($geodataView);
  const run = $derived(view?.run);
  const ugRunning = $derived(run?.running === true && run.job === 'ug');
  const removeRunning = $derived(run?.running === true && run.job === 'remove');

  // Причина, по которой «Обновить сейчас» неактивна: видимым текстом под кнопкой и в title
  const busyReason = $derived.by(() => {
    if ($applyRunning || $geodataHolder === 'geodata_remove' || removeRunning) {
      return $t('cfg.routing.apply_busy_hint');
    }
    if ($geodataHolder === 'geodata_write') return $t('cfg.geo.write_busy');
    if (run?.running === true && run.job === 'jq') return $t('cfg.geo.jq_busy');
    if ($geodataHolder !== '' || run?.running === true || run?.waiting_apply === true) {
      return $t('cfg.geo.ug_busy');
    }
    return '';
  });

  let starting = $state(false);
  // Блок вывода раскрыт кнопкой или сам, когда идёт запуск
  let showOutput = $state(false);
  const outputOpen = $derived(showOutput);

  // Идёт запуск: блок вывода раскрывается сам, после этого его можно свернуть
  $effect(() => {
    if (ugRunning) showOutput = true;
  });

  // Пока карточка показывает идущее задание, снимок перечитывается сам: события SSE могут
  // потеряться (обрыв потока в конце запуска, пока XKeen перезапускает ядро), и без опроса
  // «Идёт обновление баз…» осталось бы до перезагрузки страницы
  const VIEW_POLL_MS = 5000;
  const jobActive = $derived(ugRunning || removeRunning || run?.waiting_apply === true);
  $effect(() => {
    if (!jobActive) return;
    const id = setInterval(() => void loadGeodata(), VIEW_POLL_MS);
    return () => clearInterval(id);
  });

  // --- Расписание (формат XKeen: день, час, минута; день -1 — ежедневно) ---

  const sched = $derived(view?.schedule);
  const savedEnabled = $derived(sched?.enabled ?? false);
  const savedDay = $derived(String(sched?.day ?? -1));
  const savedHour = $derived(sched?.hour ?? 4);
  const savedMinute = $derived(sched?.minute ?? 15);

  // Поля — производные от записанного: ввод их переопределяет, новое сохранённое значение сбрасывает к нему
  let enabled = $derived(savedEnabled);
  let day = $derived(savedDay);
  let hour = $derived<string | number>(savedHour);
  let minute = $derived<string | number>(savedMinute);
  let saving = $state(false);

  const DAY_ORDER = [-1, 1, 2, 3, 4, 5, 6, 0];
  const dayOptions = $derived(
    DAY_ORDER.map((d) => ({
      value: String(d),
      label: $t(d === -1 ? 'cfg.geo.day_daily' : `cfg.geo.day_${d}`)
    }))
  );

  /** Целое из поля number: пустое или дробное значение — null. */
  function whole(v: string | number | null | undefined, max: number): number | null {
    if (v === null || v === undefined || String(v).trim() === '') return null;
    const n = Number(v);
    return Number.isInteger(n) && n >= 0 && n <= max ? n : null;
  }

  const hourNum = $derived(whole(hour, 23));
  const minuteNum = $derived(whole(minute, 59));
  const valid = $derived(hourNum !== null && minuteNum !== null);
  const dirty = $derived(
    enabled !== savedEnabled ||
      day !== savedDay ||
      hourNum !== savedHour ||
      minuteNum !== savedMinute
  );
  const canSaveSched = $derived(dirty && (!enabled || valid) && busyReason === '');

  async function saveSched() {
    if (saving || !canSaveSched) return;
    const nextHour = enabled ? hourNum : (hourNum ?? savedHour);
    const nextMinute = enabled ? minuteNum : (minuteNum ?? savedMinute);
    if (nextHour === null || nextMinute === null) return;
    saving = true;
    try {
      await saveSchedule({ enabled, day: Number(day), hour: nextHour, minute: nextMinute });
      showToast('success', get(t)('cfg.geo.sched_saved'));
    } catch (e) {
      showToast('error', get(t)('cfg.geo.sched_save_failed', { reason: geodataErrorText(e) }));
    } finally {
      saving = false;
    }
  }

  /** Число, месяц и время из RFC3339 как есть: время роутера, без пересчёта в пояс браузера. */
  function routerWhen(iso: string | undefined): string {
    const m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})/.exec(iso ?? '');
    if (m === null) return iso ?? '';
    const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]), Number(m[4]), Number(m[5]));
    return d.toLocaleString($currentLang, {
      day: 'numeric',
      month: 'short',
      hour: '2-digit',
      minute: '2-digit'
    });
  }

  /** Время RFC3339 как «число, время» по часам браузера. */
  function localWhen(iso: string | undefined): string {
    if (iso === undefined || iso === '') return '';
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return iso;
    return d.toLocaleString($currentLang, { dateStyle: 'short', timeStyle: 'short' });
  }

  /** Часы и минуты из RFC3339 как есть: показывается время роутера, а не часового пояса браузера. */
  function routerClock(iso: string | undefined): string {
    const m = /T(\d{2}:\d{2})/.exec(iso ?? '');
    return m !== null ? m[1] : (iso ?? '');
  }

  /** Текст причины: известный код словаря либо сам код. */
  function reasonText(code: string): string {
    const key = `cfg.geo.reason_${code}`;
    const text = $t(key);
    return text === key ? code : text;
  }

  function lastRunResult(r: LastRunView): string {
    if (r.outcome === 'ok') return $t('cfg.geo.outcome_ok');
    if (r.outcome === 'partial') return $tp('cfg.geo.outcome_partial', r.not_updated);
    if (r.outcome === 'failed') {
      const base = $t('cfg.geo.outcome_failed');
      return r.reason !== undefined && r.reason !== '' ? `${base}: ${reasonText(r.reason)}` : base;
    }
    return $t('cfg.geo.parse_unknown');
  }

  function resultText(r: FileResultView): string {
    if (r.status === 'updated') return $t('cfg.geo.res_updated');
    if (r.status === 'unchanged') return $t('cfg.geo.res_same');
    if (r.status === 'kept') {
      return $t('cfg.geo.res_kept', { reason: reasonText(r.reason ?? '') });
    }
    return $t('cfg.geo.outcome_failed');
  }

  async function runNow() {
    if (starting || busyReason !== '') return;
    const ok = await showConfirm({
      variant: 'warning',
      title: get(t)('cfg.geo.run_confirm_title'),
      consequence: get(t)('cfg.geo.run_confirm_body'),
      confirmLabel: get(t)('cfg.geo.run_confirm_ok')
    });
    if (!ok) return;
    starting = true;
    try {
      await runUpdate();
      showOutput = true;
    } catch (e) {
      showToast('error', get(t)('cfg.geo.run_failed', { reason: geodataErrorText(e) }));
    } finally {
      starting = false;
    }
  }

  const lastRun = $derived(view?.last_run);
</script>

{#if view}
  <Section title={$t('cfg.geo.upd_title')} testid="geo-update-card">
    {#snippet meta()}
      <Button
        variant="secondary"
        size="sm"
        loading={starting || ugRunning}
        disabled={busyReason !== ''}
        title={busyReason !== '' ? busyReason : undefined}
        data-testid="geo-run-now"
        onclick={runNow}
      >
        <Icon name="refresh" size={14} />
        {$t('cfg.geo.run_now')}
      </Button>
    {/snippet}

    <ImmediateMark />
    <div class="card card-rows geo-card">
      {#if ugRunning || removeRunning || run?.waiting_apply || view.schedule.retry_at}
        <div class="card-block geo-status" role="status" data-testid="geo-run-status">
          {#if ugRunning}
            <span class="geo-status-line">
              <span class="spinner" aria-hidden="true"></span>
              {$t('cfg.geo.run_running')}
            </span>
          {:else if removeRunning}
            {#each view.draft as d (d.file)}
              <span class="geo-status-line">
                <span class="spinner" aria-hidden="true"></span>
                <span class="geo-mono-wrap">{$t('cfg.geo.step_remove', { file: d.file })}</span>
              </span>
            {/each}
          {/if}
          {#if run?.waiting_apply}
            <span class="geo-status-line">{$t('cfg.geo.waiting_apply')}</span>
          {/if}
          {#if view.schedule.retry_at}
            <span class="geo-status-line">
              {$t('cfg.geo.retry_planned', { time: routerClock(view.schedule.retry_at) })}
            </span>
          {/if}
        </div>
      {/if}

      <div class="card-block geo-sched" data-testid="geo-schedule">
        <div class="geo-sched-toggle">
          <Toggle
            id="{uid}-sched-enabled"
            bind:checked={enabled}
            disabled={saving}
            data-testid="geo-sched-enabled"
          />
          <label class="toggle-label" for="{uid}-sched-enabled">{$t('cfg.geo.sched_enable')}</label>
        </div>

        {#if enabled || dirty}
          <div class="geo-sched-fields">
            {#if enabled}
              <div class="geo-field geo-field-day">
                <label class="form-label" for="{uid}-day">{$t('cfg.geo.sched_day')}</label>
                <Select
                  id="{uid}-day"
                  bind:value={day}
                  options={dayOptions}
                  disabled={saving}
                  data-testid="geo-sched-day"
                />
              </div>
              <div class="geo-field geo-field-num" data-testid="geo-sched-hour">
                <Input
                  id="{uid}-hour"
                  type="number"
                  label={$t('cfg.geo.sched_hour')}
                  bind:value={hour}
                  disabled={saving}
                />
              </div>
              <div class="geo-field geo-field-num" data-testid="geo-sched-minute">
                <Input
                  id="{uid}-minute"
                  type="number"
                  label={$t('cfg.geo.sched_minute')}
                  bind:value={minute}
                  disabled={saving}
                />
              </div>
            {/if}
            <div class="geo-sched-save">
              <Button
                variant="primary"
                loading={saving}
                disabled={!canSaveSched}
                title={busyReason !== '' ? busyReason : undefined}
                data-testid="geo-sched-save"
                onclick={saveSched}
              >
                {$t('cfg.geo.sched_save')}
              </Button>
            </div>
          </div>
        {/if}

        {#if enabled && !valid}
          <p class="geo-hint geo-hint-error" role="alert">{$t('cfg.geo.err.schedule_invalid')}</p>
        {/if}
        {#if busyReason !== ''}
          <p class="geo-hint">{busyReason}</p>
        {/if}
        {#if enabled}
          <p class="geo-hint geo-tabular">
            {$t('cfg.geo.sched_tz_hint', { time: routerClock(view.schedule.now) })}
          </p>
        {:else}
          <p class="geo-hint" data-testid="geo-sched-off-hint">{$t('cfg.geo.sched_off_hint')}</p>
        {/if}
        {#if view.schedule.enabled && view.schedule.next}
          <p class="geo-next geo-tabular" data-testid="geo-next-run">
            {$t('cfg.geo.sched_next', { when: routerWhen(view.schedule.next) })}
          </p>
        {/if}
      </div>

      <div class="card-block geo-last">
        <p class="geo-last-text geo-tabular" role="status" data-testid="geo-last-run">
          {#if lastRun}
            {$t('cfg.geo.last_run', {
              when: localWhen(lastRun.at),
              result: lastRunResult(lastRun)
            })}
          {:else}
            {$t('cfg.geo.last_run_none')}
          {/if}
        </p>
        <Button
          variant="secondary"
          size="sm"
          disabled={!lastRun && !ugRunning}
          aria-expanded={outputOpen}
          aria-controls="{uid}-output"
          data-testid="geo-output-toggle"
          onclick={() => (showOutput = !showOutput)}
        >
          <Icon name={outputOpen ? 'chevron-up' : 'chevron-down'} size={14} />
          {outputOpen ? $t('cfg.geo.output_hide') : $t('cfg.geo.output_show')}
        </Button>
      </div>

      {#if outputOpen}
        <div id="{uid}-output" class="card-block geo-output-wrap">
          <OutputLog job="ug" active={ugRunning || starting} />
        </div>
      {/if}

      {#if view.geoipset}
        <p class="card-note geo-gips" data-testid="geo-gips">
          {$t('cfg.geo.gips_status', { status: resultText(view.geoipset) })}
        </p>
      {/if}
    </div>
  </Section>
{/if}

<style>
  .geo-card {
    min-width: 0;
  }

  .geo-hint {
    font-size: var(--font-size-xs);
    line-height: 1.5;
    color: var(--fg-dim);
    overflow-wrap: anywhere;
  }

  /* Ход запуска — полоса между строками карточки, а не рамка внутри неё */
  .geo-status {
    background: var(--surface-tint);
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
    font-size: var(--font-size-base);
    line-height: 1.5;
    color: var(--fg-secondary);
  }

  .geo-status-line {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-2);
    min-width: 0;
  }

  .geo-mono-wrap {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    overflow-wrap: anywhere;
  }

  .geo-sched {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    min-width: 0;
  }

  .geo-sched-toggle {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-2);
    align-self: flex-start;
    font-size: var(--font-size-base);
    color: var(--fg-primary);
  }

  .geo-tabular {
    font-variant-numeric: tabular-nums;
  }

  .geo-sched-fields {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-end;
    gap: var(--spacing-2) var(--spacing-4);
    min-width: 0;
  }

  .geo-field {
    min-width: 0;
  }

  .geo-field-day {
    flex: 0 1 160px;
  }

  .geo-field-num {
    flex: 0 1 96px;
  }

  .geo-field :global(.form-group) {
    margin: 0;
  }

  .geo-field :global(input),
  .geo-field :global(.xcp-select) {
    width: 100%;
    min-width: 0;
  }

  .geo-next {
    margin: 0;
    font-size: var(--font-size-base);
    line-height: 1.5;
    color: var(--fg-secondary);
  }

  .geo-hint-error {
    color: var(--danger);
  }

  .geo-last {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-2) var(--spacing-4);
    min-width: 0;
  }

  .geo-last-text {
    margin: 0;
    flex: 1 1 240px;
    min-width: 0;
    font-size: var(--font-size-base);
    line-height: 1.5;
    color: var(--fg-secondary);
    overflow-wrap: anywhere;
  }

  .geo-output-wrap {
    min-width: 0;
  }

  .geo-gips {
    overflow-wrap: anywhere;
  }

  @media (pointer: coarse), (max-width: 768px) {
    :global([data-testid='geo-update-card'] button),
    .geo-card :global(input:not([type='checkbox'])),
    .geo-card :global(.xcp-select select) {
      min-height: 44px;
    }
  }
</style>
