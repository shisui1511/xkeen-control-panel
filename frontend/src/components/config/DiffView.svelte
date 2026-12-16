<script lang="ts">
  import { t } from '../../i18n';
  import { getDiffGroups } from '../editor/diff';

  let {
    id,
    expected,
    actual,
    missing = false,
    truncated = false,
    caption: captionOverride
  }: {
    id?: string;
    /** Что запишет панель (добавленные строки «+»). */
    expected: string;
    /** Что лежит на диске сейчас (удалённые строки «−»). */
    actual: string;
    /** Файла на диске нет: все строки ожидаемого содержимого — добавленные. */
    missing?: boolean;
    truncated?: boolean;
    /** Своя подпись сравнения, если «−» и «+» значат не «на диске» и «запишет панель». */
    caption?: string;
  } = $props();

  // Строки выводятся текстовыми узлами Svelte: содержимое файла не исполняется (T-144-46)
  const missingLines = $derived.by(() => {
    const lines = expected.split('\n');
    if (lines.length > 0 && lines[lines.length - 1] === '') lines.pop();
    return lines;
  });
  const groups = $derived(missing ? [] : getDiffGroups(actual, expected));
  const caption = $derived(
    captionOverride ?? (missing ? $t('cfg.diff.missing') : $t('cfg.diff.caption'))
  );
</script>

<div class="diff-view" {id} data-testid="config-diff">
  <p class="diff-caption">{caption}</p>
  <!-- Блок прокручивается сам: фокус нужен, чтобы листать его клавиатурой (WCAG 2.1.1) -->
  <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
  <div class="diff-body" role="region" aria-label={caption} tabindex="0">
    {#if missing}
      {#each missingLines as line, li (li)}
        <div class="diff-line diff-line-added">+ {line}</div>
      {/each}
    {:else}
      {#each groups as group, gi (gi)}
        {#if group.type === 'added'}
          {#each group.lines as line, li (li)}
            <div class="diff-line diff-line-added">+ {line}</div>
          {/each}
        {:else if group.type === 'removed'}
          {#each group.lines as line, li (li)}
            <div class="diff-line diff-line-removed">- {line}</div>
          {/each}
        {:else if group.type === 'collapsed'}
          <div class="diff-line diff-line-collapsed">{group.lines[0]}</div>
        {:else}
          {#each group.lines as line, li (li)}
            <div class="diff-line diff-line-unchanged">{line}</div>
          {/each}
        {/if}
      {/each}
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
</style>
