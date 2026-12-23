<script lang="ts">
  import { t } from '../i18n';
  import { isSidebarOpen } from '../stores';
  import { badgeTotal } from '../lib/configLayer';
  import { updateState } from '../lib/updateNotify';
  import Icon, { type IconName } from '../lib/components/Icon.svelte';

  // Нижняя панель разделов на телефоне (≤768 px): четыре постоянных раздела под большим
  // пальцем и «Ещё» — открывает то же выдвижное меню, что и кнопка в шапке.
  // Активный раздел подсвечен «светодиодом» над иконкой — как порт на корпусе роутера.
  let {
    currentTab = 'dashboard',
    onOpenMenu = () => {}
  }: {
    currentTab?: string;
    onOpenMenu?: () => void;
  } = $props();

  const items: { tab: string; icon: IconName; label: string; badgeAria?: string }[] = $derived([
    { tab: 'dashboard', icon: 'dashboard', label: $t('nav.dashboard') },
    { tab: 'proxies', icon: 'proxies', label: $t('nav.proxies') },
    {
      tab: 'config',
      icon: 'config',
      label: $t('nav.config_dock'),
      badgeAria: $badgeTotal > 0 ? $t('nav.config_badge_aria', { n: $badgeTotal }) : ''
    },
    { tab: 'logs', icon: 'logs', label: $t('nav.logs') }
  ]);

  // Страница, которой нет в панели, — значит, она в меню: «Ещё» горит, чтобы было видно,
  // откуда пришли.
  const inMenu = $derived(!items.some((i) => i.tab === currentTab));
</script>

<nav class="bottom-dock" aria-label={$t('nav.dock_aria')}>
  {#each items as item (item.tab)}
    <a
      href="#/{item.tab}"
      class="dock-item"
      aria-current={currentTab === item.tab ? 'page' : undefined}
      onclick={() => isSidebarOpen.set(false)}
    >
      <span class="dock-led" aria-hidden="true"></span>
      <span class="dock-icon">
        <Icon name={item.icon} size={20} />
        {#if item.badgeAria}
          <span class="dock-badge" aria-hidden="true"></span>
        {/if}
      </span>
      <span class="dock-label">{item.label}</span>
      {#if item.badgeAria}
        <span class="sr-only"> ({item.badgeAria})</span>
      {/if}
    </a>
  {/each}
  <button
    type="button"
    class={['dock-item', inMenu && 'is-lit']}
    aria-haspopup="dialog"
    aria-expanded={$isSidebarOpen}
    onclick={onOpenMenu}
  >
    <span class="dock-led" aria-hidden="true"></span>
    <span class="dock-icon">
      <Icon name="more" size={20} />
      {#if $updateState?.has_update}
        <span class="dock-badge" aria-hidden="true"></span>
      {/if}
    </span>
    <span class="dock-label">{$t('nav.more')}</span>
    {#if $updateState?.has_update}
      <span class="sr-only">
        ({$t('nav.update_available_aria', {
          version: $updateState.latest_version ?? ''
        })})
      </span>
    {/if}
  </button>
</nav>

<style>
  .bottom-dock {
    display: none;
  }

  @media (max-width: 768px) {
    .bottom-dock {
      position: fixed;
      left: 0;
      right: 0;
      bottom: 0;
      z-index: var(--z-dock);
      display: grid;
      grid-template-columns: repeat(5, 1fr);
      height: calc(var(--dock-h) + var(--safe-bottom));
      padding: 0 max(var(--spacing-1), var(--safe-right)) var(--safe-bottom)
        max(var(--spacing-1), var(--safe-left));
      /* Тёмная во всех темах, как шапка: светлые чернила задаются здесь, а не
         токенами текста, которые в «Тумане» тёмные */
      background: var(--bg-deep);
      border-top: 1px solid var(--on-deep-line);
      color: var(--on-deep-dim);
      overflow: hidden;
    }

    /* Тёмное стекло, как у шапки: список, уходящий под панель, просвечивает */
    @supports (backdrop-filter: blur(1px)) or (-webkit-backdrop-filter: blur(1px)) {
      .bottom-dock {
        background: color-mix(in srgb, var(--bg-deep) 88%, transparent);
        -webkit-backdrop-filter: blur(var(--blur-chrome));
        backdrop-filter: blur(var(--blur-chrome));
      }
    }

    @media (forced-colors: active) {
      .bottom-dock {
        background: Canvas;
        color: CanvasText;
        border-top: 1px solid CanvasText;
        -webkit-backdrop-filter: none;
        backdrop-filter: none;
      }
    }
  }

  /* Телефон боком: панель ниже (--dock-h 44 px), подпись встаёт рядом со значком */
  @media (max-width: 768px) and (max-height: 480px) {
    .bottom-dock .dock-item {
      flex-direction: row;
      gap: var(--spacing-1-5);
      padding: 0 var(--spacing-1);
    }
  }

  .dock-item {
    position: relative;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: var(--spacing-0-5);
    min-width: 0;
    padding: var(--spacing-1-5) 0 var(--spacing-1);
    border: 0;
    background: none;
    color: inherit;
    font: inherit;
    text-decoration: none;
    cursor: pointer;
    touch-action: manipulation;
    -webkit-tap-highlight-color: transparent;
    transition: color var(--transition-fast);
  }

  .dock-item:focus-visible {
    outline: 2px solid var(--on-deep-accent);
    outline-offset: -4px;
    border-radius: var(--radius-md);
  }

  /* Светодиод: в покое — тусклая метка порта, у активного раздела — горит акцентом */
  .dock-led {
    position: absolute;
    top: 0;
    left: 50%;
    width: 12px;
    height: 3px;
    border-radius: 0 0 var(--radius-xs) var(--radius-xs);
    background: var(--on-deep-led);
    transform: translateX(-50%);
    transition:
      width var(--duration-move) var(--ease-out),
      background-color var(--transition-fast),
      box-shadow var(--transition-fast);
  }

  .dock-icon {
    position: relative;
    display: grid;
    place-items: center;
    width: 28px;
    height: 24px;
    transition: transform var(--transition-fast);
  }

  .dock-label {
    max-width: 100%;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: var(--font-size-xs);
    font-weight: 600;
    line-height: var(--leading-tight);
  }

  .dock-item[aria-current='page'],
  .dock-item.is-lit {
    color: var(--on-deep);
  }

  .dock-item[aria-current='page'] .dock-led,
  .dock-item.is-lit .dock-led {
    width: 32px;
    background: var(--on-deep-accent);
    box-shadow:
      0 0 8px var(--on-deep-accent),
      0 0 18px color-mix(in srgb, var(--on-deep-accent) 45%, transparent);
  }

  .dock-item:active .dock-icon {
    transform: scale(0.9);
  }

  @media (prefers-reduced-motion: reduce) {
    .dock-item:active .dock-icon {
      transform: none;
    }
  }

  :global(:root[data-motion='reduced']) .dock-item:active .dock-icon {
    transform: none;
  }

  .dock-badge {
    position: absolute;
    top: 0;
    right: 0;
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: var(--on-deep-accent);
    box-shadow: 0 0 0 2px var(--bg-deep);
  }
</style>
