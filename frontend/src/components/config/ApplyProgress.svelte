<script lang="ts" module>
  import type { LayerResult } from '../../lib/configLayer';

  const KERNEL_LABELS: Record<string, string> = { xray: 'Xray', mihomo: 'Mihomo' };

  /** Функция перевода в форме стора `t`. */
  type Translate = (key: string, params?: Record<string, string | number>) => string;

  /**
   * Пояснение итога применения по коду (ветки cfg.result.*): одна и та же строка в ходе
   * применения раздела и в блоке ошибки шага 5 мастера. Пусто — у кода нет пояснения
   * (вывод ядра показывается отдельно).
   */
  export function applyResultText(result: LayerResult, tr: Translate): string {
    const kernel = KERNEL_LABELS[result.kernel ?? ''] ?? result.kernel ?? '';
    // «Файлы возвращены» — только по флагу бэкенда, а не по имени кода: при неудачном откате
    // и при ядре, не поднявшемся после отката, говорить об этом нельзя
    const rolledBack = result.rolled_back === true;
    switch (result.code) {
      case 'validation_failed':
        return tr('cfg.result.validation', { kernel });
      case 'validation_timeout':
        return tr('cfg.result.timeout', { kernel });
      case 'validation_not_run':
        return tr('cfg.result.not_run', { kernel });
      case 'build_failed':
        return tr('cfg.result.build_failed');
      case 'state_write_failed':
        return tr('cfg.result.state_write_failed');
      case 'write_failed':
      case 'restart_failed':
        return rolledBack ? tr('cfg.result.rolled_back') : tr('cfg.result.rollback_failed');
      case 'kernel_not_recovered':
        return tr('cfg.result.kernel_not_recovered', { kernel });
      case 'rollback_failed':
        return tr('cfg.result.rollback_failed');
      case 'journal_recovery_failed':
        return tr('cfg.result.journal_recovery_failed');
      case 'interrupted':
        return tr('cfg.result.interrupted');
      case 'drift_blocked':
        return tr('cfg.result.drift_blocked');
      case 'draft_conflict':
        return tr('cfg.result.draft_conflict');
      default:
        return rolledBack ? tr('cfg.result.rolled_back') : '';
    }
  }
</script>

<script lang="ts">
  import { onDestroy } from 'svelte';
  import type { Attachment } from 'svelte/attachments';
  import { t } from '../../i18n';
  import Button from '../Button.svelte';
  import Spinner from '../Spinner.svelte';
  import Icon from '../../lib/components/Icon.svelte';
  import { motion } from '../../lib/motion.svelte';
  import {
    layerSnapshot,
    applyStartedHere,
    type LayerStep,
    type LayerRestart,
    type StepId,
    type StepState
  } from '../../lib/configLayer';

  // Порядок шагов фиксирован (D-16): недостающие в состоянии показываются ожидающими
  const STEP_ORDER: StepId[] = ['build', 'validate_xray', 'validate_mihomo', 'write', 'restart'];

  // Ход виден, пока идёт применение, и после него — до «Скрыть» или следующего запуска.
  // Свежая загрузка страницы с уже завершённым применением его не показывает.
  let seenRunning = $state(false);
  let dismissed = $state(false);

  const apply = $derived($layerSnapshot?.apply ?? null);
  const running = $derived(apply?.running ?? false);
  const result = $derived(apply?.result ?? null);

  // Фоновое обновление источника (D-29) и автоусечение хвоста лимита (limit_tail) идут
  // тем же конвейером, но тихо: панель хода не открывается ни во время запуска, ни по
  // итогу. Отказ виден в уведомлениях раздела.
  // Запуск перехвата DNS, отменённый до записи файлов, тоже тихий: исход
  // транзакции перехвата показывают её карточка и история, а не общий ход применения
  const isSilentTrigger = (trigger?: string) =>
    trigger === 'source_refresh' || trigger === 'limit_tail';

  const silent = $derived(
    isSilentTrigger(apply?.trigger) ||
      (apply?.trigger === 'dns_takeover' && !running && result?.code === 'before_write_failed')
  );

  // Фаза запуска: запущено здесь или уже бежит (не тихий фоновый триггер) — открывает ход
  // и сбрасывает «Скрыть», нажатое до начала нового прогона
  let latestTrigger: string | undefined;
  let latestRunning = false;
  let latestHere = false;

  function syncRunPhase(): void {
    if (isSilentTrigger(latestTrigger)) return;
    if (latestRunning || latestHere) {
      seenRunning = true;
      dismissed = false;
    }
  }
  onDestroy(
    layerSnapshot.subscribe((s) => {
      latestTrigger = s?.apply.trigger;
      latestRunning = s?.apply.running ?? false;
      syncRunPhase();
    })
  );
  onDestroy(
    applyStartedHere.subscribe((here) => {
      latestHere = here;
      syncRunPhase();
    })
  );

  const visible = $derived(!silent && (running || (seenRunning && !dismissed && result !== null)));

  const steps = $derived(
    STEP_ORDER.map(
      (id): LayerStep => apply?.steps.find((s) => s.id === id) ?? { id, state: 'pending' }
    )
  );
  const restartRows = $derived<LayerRestart[]>(apply?.restart ?? []);

  // Карточка появилась — прокручиваем к ней, не дёргая страницу при reduced-motion.
  // Карточка есть в разметке, только пока она видна, поэтому прокрутка — при её монтировании
  const scrollIntoViewOnShow: Attachment<HTMLElement> = (node) => {
    node.scrollIntoView({ block: 'nearest', behavior: motion.reduced ? 'auto' : 'smooth' });
  };

  const kernelLabel = (k: string) => KERNEL_LABELS[k] ?? k;

  // Способ перезапуска по факту (D-16): xkeen -restart у Xray, полный перезапуск или горячая
  // перезагрузка у Mihomo, «не нужен» — когда ядро не тронуто. Отказы и прерывание способа
  // не называют: там важен исход, а не способ
  type RestartMethod = 'xkeen' | 'mihomo_full' | 'mihomo_hot' | 'xray_hot' | 'none' | '';
  const FULL_RESTART_PREFIX = 'full_restart_';

  /** Причина полного перезапуска Mihomo из note_code (full_restart_tun | full_restart_port): tun | port. */
  function fullRestartReason(row: LayerRestart): string | undefined {
    const code = row.note_code ?? '';
    return code.startsWith(FULL_RESTART_PREFIX)
      ? code.slice(FULL_RESTART_PREFIX.length)
      : undefined;
  }

  function restartMethod(row: LayerRestart): RestartMethod {
    switch (row.outcome) {
      case 'untouched_inactive':
      case 'untouched_conflict':
      case 'deferred':
      case 'no_runtime_effect':
        return 'none';
      case 'hot_reloaded':
        return row.kernel === 'xray' ? 'xray_hot' : 'mihomo_hot';
      case 'restarted':
      case 'restarted_after_reload_failed':
        if (row.kernel === 'xray') return 'xkeen';
        // Mihomo перезапускается целиком: по причине (tun, порт) или после неудачной горячей
        // перезагрузки
        return 'mihomo_full';
      default:
        return '';
    }
  }

  function markerLabel(state: StepState): string {
    return $t('cfg.step_state.' + state);
  }

  // Заметки фолбэка видны, только пока идёт перезапуск
  const FALLBACK_NOTES = [
    'hot_reload_failed_restarting',
    'restart_failed_rolling_back',
    'xray_hot_failed_restarting'
  ];

  function stepNote(step: LayerStep): string {
    const code = step.note_code;
    if (!code) return '';
    if (FALLBACK_NOTES.includes(code)) {
      if (step.state !== 'running') return '';
      if (code === 'xray_hot_failed_restarting')
        return $t('cfg.restart_note.xray_hot_failed_restarting');
      if (code === 'hot_reload_failed_restarting') return $t('cfg.restart_note.' + code);
      // Ядро известно, только когда его строка итога уже опубликована
      const failed = restartRows.find((r) => r.outcome.startsWith('failed_'));
      return failed
        ? $t('cfg.restart_note.' + code, { kernel: kernelLabel(failed.kernel) })
        : $t('cfg.restart_note.rolling_back_generic');
    }
    const key = 'cfg.step_note.' + code;
    const text = $t(key);
    return text === key ? '' : text;
  }

  // Подсказка по коду; пустая строка, если для кода нет перевода. Параметры (group, file,
  // tag, rule) приходят вместе с проблемой проверки групп и правил и подставляются в текст
  function hintText(code: string | undefined, params?: Record<string, string>): string {
    if (!code) return '';
    const key = 'cfg.hint.' + code;
    const text = $t(key, params);
    if (text !== key) return text;
    // Проблемы проверки секций ядер живут в своём словаре
    const secKey = 'cfg.sec.issue.' + code;
    const secText = $t(secKey, params);
    return secText === secKey ? '' : secText;
  }

  const otherTab = $derived(running && !$applyStartedHere);
  const failure = $derived(result && !result.ok ? result : null);
  // Отказ до записи: файлы на диске не менялись
  const FILES_UNTOUCHED = [
    'validation_failed',
    'validation_timeout',
    'validation_not_run',
    'build_failed',
    'state_write_failed',
    'drift_blocked',
    'draft_conflict'
  ];
  const filesUntouched = $derived(failure !== null && FILES_UNTOUCHED.includes(failure.code));

  // Пояснение причины отказа по коду итога; вывод ядра идёт отдельным блоком
  const failureHeadline = $derived(failure ? applyResultText(failure, $t) : '');

  const orphans = $derived(result?.orphans_removed ?? []);
</script>

{#if visible}
  <section
    class="card apply-progress"
    data-testid="config-progress"
    aria-label={$t('cfg.progress_title')}
    {@attach scrollIntoViewOnShow}
  >
    <div class="card-title">{$t('cfg.progress_title')}</div>

    {#if otherTab}
      <span class="caption">{$t('cfg.step.other_tab')}</span>
    {/if}

    <ol class="steps" aria-live="polite">
      {#each steps as step (step.id)}
        {@const note = stepNote(step)}
        <li class="step" data-step={step.id} data-state={step.state}>
          <span class="marker marker-{step.state}" role="img" aria-label={markerLabel(step.state)}>
            {#if step.state === 'running'}
              <Spinner size={16} />
            {:else if step.state === 'done'}
              <Icon name="check" size={16} />
            {:else if step.state === 'failed'}
              <Icon name="cross" size={16} />
            {:else if step.state === 'deferred'}
              <Icon name="info" size={16} />
            {:else if step.state === 'skipped'}
              <span class="dash" aria-hidden="true">–</span>
            {:else}
              <span class="ring" aria-hidden="true"></span>
            {/if}
          </span>
          <div class="step-body">
            <span class="step-label">{$t('cfg.step.' + step.id)}</span>
            {#if note}
              <span class="step-note">{note}</span>
            {/if}
            {#if step.id === 'restart' && restartRows.length > 0}
              <ul class="restart-rows">
                {#each restartRows as row (row.kernel)}
                  {@const method = restartMethod(row)}
                  <li
                    class="restart-row"
                    data-kernel={row.kernel}
                    data-outcome={row.outcome}
                    data-method={method || undefined}
                    data-reason={fullRestartReason(row)}
                  >
                    {#if method !== ''}
                      <span class="restart-method">{$t('cfg.sec.restart_step.' + method)}</span>
                    {/if}
                    <span>
                      {$t('cfg.restart.' + row.outcome, { kernel: kernelLabel(row.kernel) })}
                    </span>
                  </li>
                {/each}
              </ul>
            {/if}
          </div>
        </li>
      {/each}
    </ol>

    {#if failure}
      <div class="alert alert-error result" role="alert" data-testid="config-apply-failure">
        <Icon name="cross" size={16} />
        <div class="result-body">
          <strong>{$t('cfg.result.failed_title')}</strong>
          {#if failureHeadline}
            <span>{failureHeadline}</span>
          {/if}
          {#if failure.message}
            <!-- Вывод ядра — только текстовый узел (T-144-48): разметка ядра не исполняется -->
            <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
            <pre
              class="kernel-output"
              role="region"
              aria-label={$t('cfg.result.output_label')}
              tabindex="0">{failure.message}</pre>
          {/if}
          {#if hintText(failure.hint_code)}
            <span>{$t('cfg.result.fix_hint', { hint: hintText(failure.hint_code) })}</span>
          {/if}
          {#if failure.issues && failure.issues.length > 0}
            <ul class="issues">
              {#each failure.issues as issue, i (issue.key + ':' + issue.code + ':' + i)}
                <li>
                  <code class="issue-key">{issue.key}</code>
                  <span>{hintText(issue.code, issue.params) || issue.detail || issue.code}</span>
                </li>
              {/each}
            </ul>
          {/if}
          {#if filesUntouched}
            <span>{$t('cfg.result.reassurance')}</span>
          {/if}
        </div>
      </div>
    {/if}

    {#if result?.ok}
      <div class="alert alert-success result" role="status" data-testid="config-apply-success">
        <Icon name="check" size={16} />
        <div class="result-body">
          <span>{$t('cfg.result.success', { n: result.written })}</span>
          {#if orphans.length > 0}
            <span class="result-line">
              {$t('cfg.result.orphans', { list: orphans.join(', ') })}
            </span>
          {/if}
        </div>
      </div>
    {/if}

    {#if !running && result}
      <div class="progress-actions">
        <Button variant="secondary" size="sm" onclick={() => (dismissed = true)}>
          {$t('cfg.hide')}
        </Button>
      </div>
    {/if}
  </section>
{/if}

<style>
  .apply-progress {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-3);
  }

  .steps {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: var(--spacing-3);
  }

  .step {
    display: flex;
    align-items: flex-start;
    gap: var(--spacing-2);
    min-width: 0;
  }

  .marker {
    flex-shrink: 0;
    width: 20px;
    height: 20px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
  }

  .marker-done {
    color: var(--success);
  }

  .marker-failed {
    color: var(--danger);
  }

  .marker-skipped {
    color: var(--fg-dim);
  }

  .marker-deferred {
    color: var(--fg-secondary);
  }

  .ring {
    box-sizing: border-box;
    width: 12px;
    height: 12px;
    border-radius: var(--radius-full);
    border: 2px solid var(--border-control);
  }

  .dash {
    font-size: var(--font-size-base);
    line-height: 1;
  }

  .step-body {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-0-5);
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .step-label {
    font-size: var(--font-size-base);
    font-weight: 600;
    line-height: var(--leading-normal);
    color: var(--fg-primary);
  }

  .step-note {
    font-size: var(--font-size-xs);
    line-height: var(--leading-normal);
    color: var(--fg-dim);
  }

  .restart-rows {
    list-style: none;
    margin: var(--spacing-1) 0 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
  }

  .restart-row {
    display: flex;
    flex-wrap: wrap;
    gap: var(--spacing-0-5) var(--spacing-2);
    min-width: 0;
    overflow-wrap: anywhere;
    font-size: var(--font-size-sm);
    line-height: var(--leading-normal);
    color: var(--fg-secondary);
  }

  .restart-method {
    font-weight: 600;
    color: var(--fg-primary);
  }

  .result {
    margin-bottom: 0;
    align-items: flex-start;
  }

  .result-body {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
    min-width: 0;
    overflow-wrap: anywhere;
    color: var(--fg-primary);
  }

  .caption {
    font-size: var(--font-size-xs);
    line-height: var(--leading-normal);
    color: var(--fg-dim);
  }

  .kernel-output {
    margin: 0;
    padding: var(--spacing-2) var(--spacing-3);
    background: var(--bg-elevated);
    border: 1px solid var(--border-light);
    border-radius: var(--radius-sm);
    color: var(--fg-primary);
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    line-height: var(--leading-mono);
    font-variant-ligatures: none;
    hyphens: none;
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    max-height: 200px;
    overflow: auto;
    user-select: text;
    scrollbar-width: thin;
  }

  .kernel-output::-webkit-scrollbar {
    width: 4px;
    height: 4px;
  }
  .kernel-output::-webkit-scrollbar-track {
    background: transparent;
  }
  .kernel-output::-webkit-scrollbar-thumb {
    background: var(--scrollbar-thumb);
    border-radius: var(--radius-sm);
  }
  .kernel-output::-webkit-scrollbar-thumb:hover {
    background: var(--scrollbar-thumb-hover);
  }

  .issues {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
  }

  .issue-key {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    margin-right: var(--spacing-1);
  }

  .progress-actions {
    display: flex;
    justify-content: flex-start;
  }

  @media (max-width: 768px) {
    .progress-actions :global(.btn) {
      flex: 1;
    }
  }
</style>
