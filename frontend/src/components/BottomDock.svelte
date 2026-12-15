<script lang="ts">
  import { t } from '../i18n';
  import { isSidebarOpen, isMihomo, mihomoApiAvailable } from '../stores';
  import { navBadgeCount, badgeTotal } from '../lib/configLayer';
  import Icon from '../lib/components/Icon.svelte';

  // Нижняя панель разделов на телефоне (≤768 px): 4 постоянных раздела под большим
  // пальцем (Дашборд, Прокси, Конфигурация, Логи) и «Ещё» — открывает выдвижное меню.
  // Активный раздел подсвечен «светодиодом» над иконкой — как порт на корпусе роутера.
  let {
    currentTab = 'dashboard',
    onOpenMenu = () => {}
  }: {
    currentTab?: string;
    onOpenMenu?: () => void;
  } = $props();

  const showApiBadge = $derived($isMihomo && !$mihomoApiAvailable);

  const items = $derived([
    {
      tab: 'dashboard',
      icon: 'dashboard',
      label: $t('nav.dashboard'),
      testid: 'dock-item-dashboard',
      badge: false,
      badgeAccent: false,
      badgeAria: ''
    },
    {
      tab: 'proxies',
      icon: 'proxies',
      label: $t('nav.proxies'),
      testid: 'dock-item-proxies',
      badge: showApiBadge,
      badgeAccent: false,
      badgeAria: $t('dash.quickstart.sidebar_badge_aria')
    },
    {
      tab: 'config',
      icon: 'config',
      label: $t('nav.config'),
      testid: 'dock-item-config',
      badge: Boolean($navBadgeCount),
      badgeAccent: true,
      badgeAria: $t('nav.config_badge_aria', { n: $badgeTotal })
    },
    {
      tab: 'logs',
      icon: 'logs',
      label: $t('nav.logs'),
      testid: 'dock-item-logs',
      badge: false,
      badgeAccent: false,
      badgeAria: ''
    }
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
      data-testid={item.testid}
      aria-current={currentTab === item.tab ? 'page' : undefined}
      onclick={() => isSidebarOpen.set(false)}
    >
      <span class="dock-led" aria-hidden="true"></span>
      <span class="dock-icon">
        <Icon name={item.icon} size={20} />
        {#if item.badge}
          <span
            class={['dock-badge', { 'dock-badge--accent': item.badgeAccent }]}
            role="img"
            aria-label={item.badgeAria}
          ></span>
        {/if}
      </span>
      <span class="dock-label">{item.label}</span>
    </a>
  {/each}
  <button
    type="button"
    class={['dock-item', { 'is-lit': inMenu }]}
    data-testid="dock-item-more"
    aria-haspopup="dialog"
    aria-expanded={$isSidebarOpen}
    onclick={onOpenMenu}
  >
    <span class="dock-led" aria-hidden="true"></span>
    <span class="dock-icon">
      <Icon name="more" size={20} />
    </span>
    <span class="dock-label">{$t('nav.more')}</span>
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
      height: calc(var(--dock-h) + env(safe-area-inset-bottom));
      padding: 0 max(var(--spacing-1), env(safe-area-inset-left)) env(safe-area-inset-bottom)
        max(var(--spacing-1), env(safe-area-inset-right));
      /* Тёмная во всех темах, как шапка: светлые чернила задаются здесь, а не
         токенами текста, которые в «Тумане» тёмные */
      background: var(--bg-deep);
      border-top: 1px solid var(--on-deep-line);
      color: var(--on-deep-dim);
    }

    /* Тёмное стекло, как у шапки: список, уходящий под панель, просвечивает */
    @supports (backdrop-filter: blur(1px)) or (-webkit-backdrop-filter: blur(1px)) {
      .bottom-dock {
        background: color-mix(in srgb, var(--bg-deep) 88%, transparent);
        -webkit-backdrop-filter: blur(18px) saturate(1.6);
        backdrop-filter: blur(18px) saturate(1.6);
      }
    }
  }

  /* Телефон боком: панель ниже (--dock-h 44 px), подпись встаёт рядом со значком */
  @media (max-width: 768px) and (max-height: 480px) {
    .bottom-dock .dock-item {
      flex-direction: row;
      gap: var(--spacing-1);
      min-height: 44px;
      padding: 0 var(--spacing-1);
    }
  }

  .dock-item {
    position: relative;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: var(--spacing-1);
    min-width: 0;
    min-height: 44px;
    padding: var(--spacing-1-5) var(--spacing-0-5) var(--spacing-1);
    border: 0;
    background: none;
    color: inherit;
    font: inherit;
    text-decoration: none;
    cursor: pointer;
    -webkit-tap-highlight-color: transparent;
    transition: color var(--transition-fast);
  }

  .dock-item:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -4px;
    border-radius: var(--radius-md);
  }

  /* Светодиод: в покое — тусклая метка порта, у активного раздела — горит акцентом */
  .dock-led {
    position: absolute;
    top: -1px;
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
    font-size: var(--font-size-2xs);
    font-weight: 600;
    line-height: 1.2;
  }

  .dock-item[aria-current='page'],
  .dock-item.is-lit {
    color: var(--on-deep);
  }

  .dock-item[aria-current='page'] .dock-led,
  .dock-item.is-lit .dock-led {
    width: 32px;
    background: var(--accent);
    box-shadow:
      0 0 8px var(--accent),
      0 0 18px rgba(var(--accent-rgb), 0.45);
  }

  .dock-item:active .dock-icon {
    transform: scale(0.9);
  }

  @media (prefers-reduced-motion: reduce) {
    .dock-led,
    .dock-icon {
      transition: none;
    }
  }
</style>
