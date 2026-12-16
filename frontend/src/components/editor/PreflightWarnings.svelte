<script lang="ts">
  import { t } from '../../i18n';

  export interface PreflightWarning {
    code?: string;
    message?: string;
    params?: Record<string, string | number>;
  }

  let {
    warnings = [],
    title,
    onDismiss
  }: {
    warnings?: PreflightWarning[];
    title?: string;
    onDismiss?: () => void;
  } = $props();

  function getWarningText(w: PreflightWarning): string {
    if (w.message) return w.message;
    if (w.code) {
      const translated = $t(w.code, w.params);
      if (translated && translated !== w.code) {
        return translated;
      }
    }
    return w.code || '';
  }

  function formatWarningParts(text: string): { text: string; isCode: boolean }[] {
    const parts: { text: string; isCode: boolean }[] = [];
    const regex = /'([^']+)'/g;
    let lastIndex = 0;
    let match: RegExpExecArray | null;
    while ((match = regex.exec(text)) !== null) {
      if (match.index > lastIndex) {
        parts.push({ text: text.slice(lastIndex, match.index), isCode: false });
      }
      parts.push({ text: match[1], isCode: true });
      lastIndex = regex.lastIndex;
    }
    if (lastIndex < text.length) {
      parts.push({ text: text.slice(lastIndex), isCode: false });
    }
    return parts.length > 0 ? parts : [{ text, isCode: false }];
  }

  let activeWarnings = $derived.by(() => {
    const entries = (warnings || [])
      .map((w) => ({ w, text: getWarningText(w).trim() }))
      .filter((e) => e.text)
      .map((e) => ({ w: e.w, key: (e.w.code || '') + '::' + e.text }));
    return entries
      .filter((e, i) => entries.findIndex((o) => o.key === e.key) === i)
      .map((e) => e.w);
  });
</script>

{#if activeWarnings.length > 0}
  <div class="alert alert-warning alert-dismissible preflight-warnings" role="alert">
    <div class="preflight-warnings-content">
      <strong>{title || $t('editor.save_warnings_title')}</strong>
      <ul class="preflight-warnings-list">
        {#each activeWarnings as warning, i (i)}
          <li>
            {#each formatWarningParts(getWarningText(warning)) as part, pi (pi)}
              {#if part.isCode}
                <code class="warning-code-token mono">{part.text}</code>
              {:else}
                {part.text}
              {/if}
            {/each}
          </li>
        {/each}
      </ul>
    </div>
    {#if onDismiss}
      <button
        type="button"
        class="alert-close-btn"
        onclick={onDismiss}
        aria-label={$t('app.close')}
      >
        &times;
      </button>
    {/if}
  </div>
{/if}

<style>
  .preflight-warnings {
    margin-bottom: var(--spacing-2);
    flex-shrink: 0;
    max-height: 140px;
    overflow-y: auto;
    scrollbar-width: thin;
  }

  .preflight-warnings-content {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
    width: 100%;
  }

  .preflight-warnings-list {
    margin: 0;
    padding-left: var(--spacing-5);
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
  }

  .preflight-warnings-list li {
    line-height: 1.4;
    overflow-wrap: anywhere;
  }

  .warning-code-token {
    font-family: var(--font-family-mono);
    font-size: 0.85em;
    padding: 1px var(--spacing-1);
    border-radius: var(--radius-xs);
    background: color-mix(in srgb, var(--warning) 18%, transparent);
    color: var(--warning);
  }
</style>
