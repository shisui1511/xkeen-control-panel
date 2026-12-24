<script lang="ts">
  import { t } from '../../i18n';
  import Spinner from '../Spinner.svelte';
  import { getDiffGroups, type DiffGroup } from '../editor/diff';

  let {
    id,
    expected = '',
    actual = '',
    groups: externalGroups,
    missing = false,
    truncated = false,
    loading = false,
    caption: captionOverride,
    hideCaption = false,
    horizontalMobileScroll = false,
    fill = false
  }: {
    id?: string;
    /** Что запишет панель (добавленные строки «+»). */
    expected?: string;
    /** Что лежит на диске сейчас (удалённые строки «−»). */
    actual?: string;
    /** Предвычисленные группы diff вместо пары expected/actual. */
    groups?: DiffGroup[];
    /** Файла на диске нет: все строки ожидаемого содержимого — добавленные. */
    missing?: boolean;
    truncated?: boolean;
    /** Состояние загрузки содержимого сравнения. */
    loading?: boolean;
    /** Своя подпись сравнения, если «−» и «+» значат не «на диске» и «запишет панель». */
    caption?: string;
    /** Скрывает внешнюю подпись <p>, сохраняя aria-label и role="region" на .diff-body. */
    hideCaption?: boolean;
    /** Горизонтальная прокрутка длинных строк и sticky-подпись свёрнутых блоков на <=768px. */
    horizontalMobileScroll?: boolean;
    /** Растягивает область diff на всю высоту flex-контейнера без внешней рамки. */
    fill?: boolean;
  } = $props();

  // Строки выводятся текстовыми узлами Svelte: содержимое файла не исполняется (T-144-46)
  const missingLines = $derived.by(() => {
    if (!missing) return [];
    const lines = expected.split('\n');
    if (lines.length > 0 && lines[lines.length - 1] === '') lines.pop();
    return lines;
  });

  const resolvedGroups = $derived.by<DiffGroup[]>(() => {
    if (externalGroups !== undefined) return externalGroups;
    if (missing) return [];
    return getDiffGroups(actual, expected);
  });

  const caption = $derived(
    captionOverride ?? (missing ? $t('cfg.diff.missing') : $t('cfg.diff.caption'))
  );
</script>

<div
  class={['diff-view', { 'is-fill': fill, 'is-horizontal-mobile': horizontalMobileScroll }]}
  {id}
  data-testid="config-diff"
>
  {#if !hideCaption}
    <p class="diff-caption">{caption}</p>
  {/if}
  <!-- Блок прокручивается сам: фокус нужен, чтобы листать его клавиатурой (WCAG 2.1.1) -->
  <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
  <div class="diff-body" role="region" aria-label={caption} tabindex="0">
    {#if loading}
      <div class="diff-loading" role="status" aria-busy="true">
        <Spinner size={24} />
      </div>
    {:else}
      <div class="diff-lines">
        {#if missing}
          {#each missingLines as line, li (li)}
            <div class="diff-line diff-line-added">+ {line}</div>
          {/each}
        {:else}
          {#each resolvedGroups as group, gi (gi)}
            {#if group.type === 'added'}
              {#each group.lines as line, li (li)}
                <div class="diff-line diff-line-added">+ {line}</div>
              {/each}
            {:else if group.type === 'removed'}
              {#each group.lines as line, li (li)}
                <div class="diff-line diff-line-removed">- {line}</div>
              {/each}
            {:else if group.type === 'collapsed'}
              <div class="diff-line diff-line-collapsed">
                <span class="diff-collapsed-label">{group.lines[0]}</span>
              </div>
            {:else}
              {#each group.lines as line, li (li)}
                <div class="diff-line diff-line-unchanged">{line}</div>
              {/each}
            {/if}
          {/each}
        {/if}
      </div>
    {/if}
  </div>
  {#if truncated}
    <p class="diff-note">{$t('cfg.diff.truncated')}</p>
  {/if}
</div>

<style>
  .diff-view {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    min-width: 0;
  }

  .diff-view.is-fill {
    flex: 1;
    min-height: 0;
    height: 100%;
    gap: 0;
  }

  .diff-caption,
  .diff-note {
    margin: 0;
    font-size: var(--font-size-xs);
    line-height: 1.4;
    color: var(--fg-dim);
    overflow-wrap: anywhere;
  }

  /* Оформление контейнера и строк (.diff-body, .diff-line*) наследуется из styles/primitives.css */
  .diff-body {
    max-height: 320px;
    overflow: auto;
    overscroll-behavior: contain;
    overflow-wrap: anywhere;
  }

  .diff-view.is-fill .diff-body {
    flex: 1;
    min-height: 0;
    max-height: none;
    border: none;
    border-radius: 0;
  }

  .diff-loading {
    display: grid;
    place-items: center;
    height: 100px;
  }

  @media (max-width: 768px) {
    .diff-view.is-horizontal-mobile .diff-body {
      overflow-x: auto;
    }

    /* Строки растягиваются до самой длинной: фон добавленных и удалённых строк идёт на всю ширину
       прокрутки, а короткое сравнение по-прежнему занимает весь лист */
    .diff-view.is-horizontal-mobile .diff-lines {
      width: max-content;
      min-width: 100%;
    }

    /* Код в сравнении не переносится: длинная строка прокручивается внутри .diff-body
       (G-142-2, D-25, UI-SPEC E5); перебивает базовые правила переноса, которые остаются для ПК */
    .diff-view.is-horizontal-mobile .diff-line {
      white-space: pre;
      word-break: normal;
      overflow-wrap: normal;
    }

    /* Подпись свёрнутых строк прижата к левому видимому краю при горизонтальной прокрутке */
    .diff-view.is-horizontal-mobile .diff-line-collapsed {
      text-align: left;
    }

    .diff-view.is-horizontal-mobile .diff-collapsed-label {
      position: sticky;
      left: 0;
      display: inline-block;
      padding-left: var(--spacing-2-5);
    }
  }
</style>
