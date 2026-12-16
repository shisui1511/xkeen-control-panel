<script lang="ts">
  import { t, currentLang } from '../i18n';
  import Button from './Button.svelte';

  let {
    timestamp,
    onRestore,
    onDiscard
  }: {
    timestamp: number;
    onRestore: () => void;
    onDiscard: () => void;
  } = $props();

  let formattedTime = $derived.by(() => {
    if (!timestamp) return '';
    try {
      const date = new Date(timestamp);
      return (
        date.toLocaleTimeString($currentLang === 'ru' ? 'ru-RU' : 'en-US', {
          hour: '2-digit',
          minute: '2-digit',
          second: '2-digit'
        }) +
        ' (' +
        date.toLocaleDateString($currentLang === 'ru' ? 'ru-RU' : 'en-US', {
          day: '2-digit',
          month: '2-digit'
        }) +
        ')'
      );
    } catch {
      return new Date(timestamp).toLocaleTimeString();
    }
  });
</script>

<div class="draft-restore-banner" role="alert">
  <div class="banner-content">
    <svg
      class="warning-icon"
      viewBox="0 0 24 24"
      width="18"
      height="18"
      fill="none"
      stroke="currentColor"
      stroke-width="2"
      stroke-linecap="round"
      stroke-linejoin="round"
      aria-hidden="true"
    >
      <path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3Z" />
      <line x1="12" y1="9" x2="12" y2="13" />
      <line x1="12" y1="17" x2="12.01" y2="17" />
    </svg>
    <div class="banner-text">
      {$t('draft.detected', { time: formattedTime })}
    </div>
  </div>
  <div class="banner-actions">
    <Button variant="primary" onclick={onRestore}>
      {$t('draft.restore')}
    </Button>
    <Button variant="secondary" onclick={onDiscard}>
      {$t('draft.discard')}
    </Button>
  </div>
</div>

<style>
  .draft-restore-banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-4);
    padding: var(--spacing-3) var(--spacing-4);
    background: color-mix(in srgb, var(--warning) 12%, transparent);
    border: 1px solid var(--warning);
    border-radius: var(--radius-md);
    margin-bottom: var(--spacing-4);
    box-shadow: var(--shadow-sm);
    animation: fadeIn var(--duration-enter) var(--ease-out);
  }

  .banner-content {
    display: flex;
    align-items: center;
    gap: var(--spacing-3);
    color: var(--fg-primary);
    font-size: var(--font-size-base);
    font-weight: 500;
  }

  .warning-icon {
    flex-shrink: 0;
    color: var(--warning);
  }

  .banner-text {
    line-height: 1.4;
    overflow-wrap: anywhere;
  }

  .banner-actions {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    flex-shrink: 0;
  }

  @media (max-width: 768px) {
    .draft-restore-banner {
      flex-direction: column;
      align-items: flex-start;
    }
    .banner-actions {
      display: grid;
      grid-template-columns: 1fr 1fr;
      gap: var(--spacing-2);
      width: 100%;
    }
    :global(.banner-actions .btn) {
      width: 100%;
      min-height: var(--btn-h);
      justify-content: center;
    }
  }

  @keyframes fadeIn {
    from {
      opacity: 0;
      transform: translateY(-4px);
    }
    to {
      opacity: 1;
      transform: translateY(0);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .draft-restore-banner {
      animation: none;
    }
  }

  :global(:root[data-motion='reduced']) .draft-restore-banner {
    animation: none;
  }
</style>
