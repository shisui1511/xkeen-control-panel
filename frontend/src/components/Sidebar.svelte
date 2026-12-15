<script lang="ts">
  import type { Attachment } from 'svelte/attachments';
  import { t } from '../i18n';
  import {
    isSidebarOpen,
    isSidebarCollapsed,
    navCaps,
    mihomoApiAvailable,
    isConflict,
    isMihomo,
    activeKernelName
  } from '../stores';
  import { navBadgeCount, badgeTotal } from '../lib/configLayer';
  import { showMihomoNavFor, showProxiesNavFor, showTrafficNavFor } from '../lib/navCaps';
  import Skeleton from './Skeleton.svelte';
  import BrandMark from './BrandMark.svelte';
  import { capsuleConfigStore } from '../lib/capsuleSettings';
  import Icon from '../lib/components/Icon.svelte';
  import SystemStatusCapsule from './status/SystemStatusCapsule.svelte';
  import { updateState } from '../lib/updateNotify';

  let {
    currentTab = 'dashboard',
    onSwitchTab = () => {},
    theme = 'light',
    onToggleTheme = () => {},
    onLogout = () => {},
    loading = false,
    pwaInstallPrompt = null,
    onInstallPWA = () => {},
    systemStats = null,
    isXkeenRunning = true,
    isMobile = false
  }: {
    currentTab?: string;
    onSwitchTab?: (tab: string) => void;
    theme?: string;
    onToggleTheme?: () => void;
    onLogout?: () => void;
    loading?: boolean;
    pwaInstallPrompt?: unknown;
    onInstallPWA?: () => void;
    systemStats?: any;
    isXkeenRunning?: boolean;
    isMobile?: boolean;
  } = $props();

  // Режим узкого rail действует только на десктопе (>768px): на мобильном drawer
  // всегда полноширинный, независимо от сохранённого в localStorage $isSidebarCollapsed.
  const railActive = $derived($isSidebarCollapsed && !isMobile);

  // Докручивает меню до активного пункта: при невысоком окне пункты
  // «Система» уходят под подвал, и открытая страница не видна в меню.
  // Скроллится только сам список — не окно и не выдвижная панель.
  function revealActiveItem(nav: HTMLElement) {
    void currentTab;
    const reveal = () => {
      const item = nav.querySelector<HTMLElement>('[aria-current="page"]');
      if (!item) return;
      const navRect = nav.getBoundingClientRect();
      const itemRect = item.getBoundingClientRect();
      // У краёв списка пункты растворяются маской (см. nav-edge-fade): докручиваем с
      // запасом на её высоту, иначе открытый пункт оказывается в бледной зоне и
      // выглядит неактивным. Прокрутка до конца списка маску снизу снимает целиком.
      const fadeTop = 24;
      const fadeBottom = 36;
      if (itemRect.top < navRect.top + fadeTop) {
        nav.scrollTop -= navRect.top + fadeTop - itemRect.top;
      } else if (itemRect.bottom > navRect.bottom - fadeBottom) {
        nav.scrollTop += itemRect.bottom - (navRect.bottom - fadeBottom);
      }
    };
    reveal();
    // Высота списка меняется после первой отрисовки (подвал, капсула статуса)
    // и при изменении размера окна — пересчитываем положение.
    const observer = new ResizeObserver(reveal);
    observer.observe(nav);
    return () => observer.disconnect();
  }

  // Page-global Ctrl+B / Cmd+B hotkey toggles icon-rail collapse (D-13),
  // ignored while a text input/textarea/select/contenteditable has focus.
  function handleGlobalKeydown(e: KeyboardEvent) {
    if (!(e.ctrlKey || e.metaKey) || (e.key !== 'b' && e.key !== 'B')) {
      return;
    }
    const target = e.target as HTMLElement | null;
    const tag = target?.tagName;
    const isTextInput =
      tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || target?.isContentEditable;
    if (isTextInput) {
      return;
    }
    e.preventDefault();
    isSidebarCollapsed.update((v) => !v);
  }

  // Single source of truth for "does this nav item/group belong to the Mihomo
  // kernel" gating — hoisted so the group-level and item-level checks can
  // never drift apart (WR-01 / IN-05).
  // Строится по кэшированному срезу navCaps (D-16): true — показать, false — скрыть,
  // null — срез неизвестен (холодный первый вход), вместо групп рисуется скелетон.
  // В конфликте ядер группы Mihomo скрыты (нейтральные пункты и «Сервисы» остаются).
  const showMihomoNav = $derived($isConflict ? false : showMihomoNavFor($navCaps));
  // «Прокси» — страница групп панели для обоих ядер
  const showProxiesNav = $derived($isConflict ? false : showProxiesNavFor($navCaps, true));
  // «Трафик» — при любом ядре: под Xray страница читает статистику самого Xray
  const showTrafficNav = $derived($isConflict ? false : showTrafficNavFor($navCaps));

  // Same hoist for the "Mihomo API unreachable" nav-item badge (72-REVIEW WR-05)
  // — was copy-pasted verbatim at 3 call sites, risking condition drift.
  const showMihomoApiBadge = $derived($isMihomo && !$mihomoApiAvailable);

  // CR-01: rail-mode (collapsed) nav-item labels used to rely on a CSS-only
  // `.nav-item::after` tooltip, which never rendered — `.sidebar` clips any
  // overflowing absolutely-positioned descendant regardless of an
  // `overflow-x: visible` override (see global.css comment). Fixed by
  // portaling a single JS-positioned tooltip element to <body>, entirely
  // outside `.sidebar`'s clipping box, driven by delegated pointer/focus
  // listeners so every `.nav-item` (inside <nav> and in the footer actions
  // below it) gets a working tooltip without per-element handlers.
  let railTooltip = $state<{ label: string; top: number; left: number } | null>(null);

  function showRailTooltipFor(target: EventTarget | null) {
    if (!railActive) {
      railTooltip = null;
      return;
    }
    const navItem = (target as HTMLElement | null)?.closest?.(
      '.nav-item[data-label]'
    ) as HTMLElement | null;
    if (!navItem) {
      railTooltip = null;
      return;
    }
    const rect = navItem.getBoundingClientRect();
    railTooltip = {
      label: navItem.getAttribute('data-label') ?? '',
      top: rect.top + rect.height / 2,
      left: rect.right + 6
    };
  }

  function handleRailPointerOver(e: PointerEvent) {
    showRailTooltipFor(e.target);
  }
  function handleRailPointerOut() {
    if (railTooltip !== null) {
      queueMicrotask(() => {
        railTooltip = null;
      });
    }
  }
  function handleRailFocusIn(e: FocusEvent) {
    showRailTooltipFor(e.target);
  }
  function handleRailFocusOut() {
    if (railTooltip !== null) {
      queueMicrotask(() => {
        railTooltip = null;
      });
    }
  }

  // Minimal portal attachment — moves the tooltip node to <body> on mount so it
  // paints outside .sidebar's overflow clipping box, and cleans it up on
  // teardown (the tooltip is only ever mounted while railTooltip is set).
  const portalToBody: Attachment<HTMLElement> = (node) => {
    document.body.appendChild(node);
    return () => node.remove();
  };
</script>

<svelte:window
  onkeydown={handleGlobalKeydown}
  onpointerover={handleRailPointerOver}
  onpointerout={handleRailPointerOut}
  onfocusin={handleRailFocusIn}
  onfocusout={handleRailFocusOut}
/>

<!-- Brand block -->
<div class="sidebar-logo">
  <span class="brand-mark" aria-hidden="true"><BrandMark size={24} /></span>
  <span class="brand-text">
    <span class="b1"><span class="x">X</span>Keen</span>
    <span class="b2">Control&nbsp;Panel</span>
  </span>
</div>

<nav class="sidebar-nav" aria-label={$t('nav.sidebar_aria')} {@attach revealActiveItem}>
  <!-- Основные разделы верхнего уровня -->
  <div class="nav-section nav-section--primary">
    <a
      href="#/dashboard"
      class="nav-item"
      aria-current={currentTab === 'dashboard' ? 'page' : undefined}
      data-label={$t('nav.dashboard')}
      onclick={() => isSidebarOpen.set(false)}
      title={railActive ? undefined : $t('nav.dashboard')}
    >
      <Icon name="dashboard" size={16} />
      <span class="lbl">{$t('nav.dashboard')}</span>
    </a>
    {#if showProxiesNav === true}
      <a
        href="#/proxies"
        class="nav-item"
        aria-current={currentTab === 'proxies' ? 'page' : undefined}
        data-label={$t('nav.proxies')}
        onclick={() => isSidebarOpen.set(false)}
        title={railActive ? undefined : $t('nav.proxies')}
      >
        <Icon name="proxies" size={16} />
        <span class="lbl">{$t('nav.proxies')}</span>
        {#if showMihomoApiBadge}
          <span
            class="nav-badge-warn"
            role="img"
            aria-label={$t('dash.quickstart.sidebar_badge_aria')}
          >
            !
          </span>
        {/if}
      </a>
    {/if}
    <a
      href="#/config"
      class="nav-item"
      aria-current={currentTab === 'config' ? 'page' : undefined}
      data-label={$t('nav.config')}
      onclick={() => isSidebarOpen.set(false)}
      title={railActive ? undefined : $t('nav.config')}
    >
      <Icon name="config" size={16} />
      <span class="lbl">{$t('nav.config')}</span>
      {#if $navBadgeCount}
        <span
          class={['nav-badge-config', { dot: railActive }]}
          role="img"
          aria-label={$t('nav.config_badge_aria', { n: $badgeTotal })}
        >
          {$navBadgeCount}
        </span>
      {/if}
    </a>
    {#if showMihomoNav === null}
      <div
        class="nav-skeleton"
        data-testid="nav-skeleton"
        role="status"
        aria-label={$t('nav.loading_menu')}
      >
        <Skeleton type="text-line" width="70%" />
        <Skeleton type="text-line" width="55%" />
        <Skeleton type="text-line" width="62%" />
      </div>
    {/if}
  </div>

  <!-- Плоская секция «Наблюдение» (включает #/rules «Маршруты») -->
  <div class="nav-section" role="group" aria-labelledby="nav-sec-observability">
    <div id="nav-sec-observability" class="nav-section-label">
      {$t('nav.group_observability')}
    </div>
    {#if showMihomoNav === true}
      <a
        href="#/connections"
        class="nav-item"
        aria-current={currentTab === 'connections' ? 'page' : undefined}
        data-label={$t('nav.connections')}
        onclick={() => isSidebarOpen.set(false)}
        title={railActive ? undefined : $t('nav.connections')}
      >
        <Icon name="connections" size={16} />
        <span class="lbl">{$t('nav.connections')}</span>
        {#if showMihomoApiBadge}
          <span
            class="nav-badge-warn"
            role="img"
            aria-label={$t('dash.quickstart.sidebar_badge_aria')}
          >
            !
          </span>
        {/if}
      </a>
    {/if}
    {#if showTrafficNav === true}
      <a
        href="#/traffic"
        class="nav-item"
        aria-current={currentTab === 'traffic' ? 'page' : undefined}
        data-label={$t('nav.traffic')}
        onclick={() => isSidebarOpen.set(false)}
        title={railActive ? undefined : $t('nav.traffic')}
      >
        <Icon name="traffic" size={16} />
        <span class="lbl">{$t('nav.traffic')}</span>
      </a>
    {/if}
    {#if showMihomoNav === true}
      <a
        href="#/rules"
        class="nav-item"
        aria-current={currentTab === 'rules' ? 'page' : undefined}
        data-label={$t('nav.rules')}
        onclick={() => isSidebarOpen.set(false)}
        title={railActive ? undefined : $t('nav.rules')}
      >
        <Icon name="rules" size={16} />
        <span class="lbl">{$t('nav.rules')}</span>
        {#if showMihomoApiBadge}
          <span
            class="nav-badge-warn"
            role="img"
            aria-label={$t('dash.quickstart.sidebar_badge_aria')}
          >
            !
          </span>
        {/if}
      </a>
    {/if}
    <a
      href="#/logs"
      class="nav-item"
      aria-current={currentTab === 'logs' ? 'page' : undefined}
      data-label={$t('nav.logs')}
      onclick={() => isSidebarOpen.set(false)}
      title={railActive ? undefined : $t('nav.logs')}
    >
      <Icon name="logs" size={16} />
      <span class="lbl">{$t('nav.logs')}</span>
    </a>
  </div>

  <!-- Плоская секция «Система» — сервисы, консоль, настройки.
       Файлы живут только в «Конфигурация → Файлы» (D-11). -->
  <div class="nav-section" role="group" aria-labelledby="nav-sec-system">
    <div id="nav-sec-system" class="nav-section-label">
      {$t('nav.group_system')}
    </div>
    <a
      href="#/services"
      class="nav-item"
      aria-current={currentTab === 'services' ? 'page' : undefined}
      data-label={$t('nav.services')}
      onclick={() => isSidebarOpen.set(false)}
      title={railActive ? undefined : $t('nav.services')}
    >
      <Icon name="services" size={16} />
      <span class="lbl">{$t('nav.services')}</span>
    </a>
    <a
      href="#/console"
      class="nav-item"
      aria-current={currentTab === 'console' ? 'page' : undefined}
      data-label={$t('nav.console')}
      onclick={() => isSidebarOpen.set(false)}
      title={railActive ? undefined : $t('nav.console')}
    >
      <Icon name="console" size={16} />
      <span class="lbl">{$t('nav.console')}</span>
    </a>
    <a
      href="#/settings"
      class="nav-item"
      aria-current={currentTab === 'settings' ? 'page' : undefined}
      data-label={$t('nav.settings')}
      onclick={() => isSidebarOpen.set(false)}
      title={railActive ? undefined : $t('nav.settings')}
    >
      <Icon name="settings" size={16} />
      <span class="lbl">{$t('nav.settings')}</span>
      {#if $updateState?.has_update}
        <span
          class="nav-badge-update"
          role="img"
          aria-label={$t('nav.update_available_aria', {
            version: $updateState.latest_version ?? ''
          })}
        ></span>
      {/if}
    </a>
  </div>
</nav>

{#if $capsuleConfigStore.visible}
  <div class={['sidebar-status-section', { rail: railActive }]}>
    <SystemStatusCapsule
      variant={railActive ? 'rail' : 'sidebar'}
      {systemStats}
      activeKernel={$activeKernelName}
      {isXkeenRunning}
      {onSwitchTab}
    />
  </div>
{/if}

<div class="sidebar-footer">
  {#if pwaInstallPrompt}
    <button
      type="button"
      class="nav-item"
      onclick={onInstallPWA}
      title={railActive ? undefined : $t('nav.install_pwa')}
      data-label={$t('nav.install_pwa')}
    >
      <Icon name="pwa" size={16} />
      <span class="lbl">{$t('nav.install_pwa')}</span>
    </button>
  {/if}
  <button
    type="button"
    class="nav-item"
    onclick={onToggleTheme}
    title={railActive
      ? undefined
      : $t('nav.theme_toggle_hint', {
          label: theme === 'dark' ? $t('nav.theme_light') : $t('nav.theme_dark')
        })}
    data-label={theme === 'dark' ? $t('nav.theme_light') : $t('nav.theme_dark')}
  >
    <Icon name={theme === 'dark' ? 'sun' : 'moon'} size={16} />
    <span class="lbl">{theme === 'dark' ? $t('nav.theme_light') : $t('nav.theme_dark')}</span>
  </button>
  <button
    type="button"
    class="nav-item"
    onclick={onLogout}
    disabled={loading}
    title={railActive ? undefined : $t('auth.logout')}
    data-label={$t('auth.logout')}
  >
    <Icon name="logout" size={16} />
    <span class="lbl">{loading ? $t('auth.logging_out') : $t('auth.logout')}</span>
  </button>
  <button
    type="button"
    class="nav-item sidebar-collapse-toggle"
    onclick={() => isSidebarCollapsed.update((v) => !v)}
    title={railActive ? undefined : $t('nav.collapse_sidebar')}
    data-label={$t($isSidebarCollapsed ? 'nav.expand_sidebar' : 'nav.collapse_sidebar')}
  >
    <Icon
      name="chevron-right"
      size={16}
      class={$isSidebarCollapsed ? 'collapse-toggle-icon' : 'collapse-toggle-icon is-expanded'}
    />
    <span class="lbl">
      {$t($isSidebarCollapsed ? 'nav.expand_sidebar' : 'nav.collapse_sidebar')}
    </span>
  </button>
</div>

{#if railTooltip}
  <div
    class="rail-tooltip"
    {@attach portalToBody}
    role="tooltip"
    style="top: {railTooltip.top}px; left: {railTooltip.left}px;"
  >
    {railTooltip.label}
  </div>
{/if}

<style>
  :global(.collapse-toggle-icon) {
    flex-shrink: 0;
    transition: transform var(--transition-move);
  }
  :global(.collapse-toggle-icon.is-expanded) {
    transform: rotate(180deg);
  }

  /* Холодный первый вход: место переменной части меню до ответа capabilities. */
  .nav-skeleton {
    padding: var(--spacing-2) var(--spacing-3);
  }

  .sidebar-nav {
    flex: 1;
    overflow-y: auto;
    padding: var(--spacing-1) 0 var(--spacing-2-5);
    /* CR-02: this list can overflow the viewport (e.g. the System/Tools
       groups push "Настройки" past the fold on short windows). A hidden
       scrollbar left zero affordance that more items existed below — the
       item was simply unreachable-looking. Use the app's standard thin
       themed scrollbar (see global.css `*` rule) instead of hiding it. */
    scrollbar-width: thin;
    scrollbar-color: var(--scrollbar-thumb) transparent;
  }

  /* Пункт меню у края прокрутки не обрезается на полуслове, а растворяется: видно, что
     список продолжается. Без прокрутки шкала неактивна и маски нет (как у полосы вкладок) */
  @supports (animation-timeline: scroll()) {
    .sidebar-nav {
      mask-image: linear-gradient(
        to bottom,
        transparent 0,
        black var(--tabs-fade-l),
        black calc(100% - var(--tabs-fade-r)),
        transparent 100%
      );
      animation: nav-edge-fade linear both;
      animation-timeline: scroll(self block);
    }
  }

  @keyframes nav-edge-fade {
    0% {
      --tabs-fade-l: 0px;
      --tabs-fade-r: 36px;
    }
    6%,
    94% {
      --tabs-fade-l: 24px;
      --tabs-fade-r: 36px;
    }
    100% {
      --tabs-fade-l: 24px;
      --tabs-fade-r: 0px;
    }
  }

  .sidebar-nav::-webkit-scrollbar {
    width: 4px;
  }

  .sidebar-nav::-webkit-scrollbar-thumb {
    background: var(--scrollbar-thumb);
    border-radius: var(--radius-sm);
  }

  .sidebar-footer {
    border-top: 1px solid var(--border);
    padding: var(--spacing-2) 0;
    background: var(--bg-card);
    flex-shrink: 0;
  }

  @media (max-width: 768px) {
    .sidebar-nav .nav-item,
    .sidebar-footer .nav-item {
      padding: var(--spacing-2) var(--spacing-4);
      min-height: 44px;
    }
    .sidebar-footer {
      padding: var(--spacing-1-5) 0;
    }
  }

  /* CR-01: portaled to <body> (see portalToBody in <script>) so it paints
     outside .sidebar's overflow clipping box. Positioned imperatively via
     getBoundingClientRect(), not CSS-anchored to its former .nav-item
     ancestor, since it no longer lives inside it in the DOM. */
  .rail-tooltip {
    position: fixed;
    transform: translateY(-50%);
    background: var(--bg-deep);
    color: var(--on-deep);
    padding: var(--spacing-1-5) var(--spacing-2-5);
    border-radius: var(--radius-md);
    font-size: var(--font-size-xs);
    font-weight: 600;
    line-height: 1.2;
    white-space: nowrap;
    pointer-events: none;
    box-shadow: var(--shadow-lg);
    z-index: calc(var(--z-sidebar) + 100);
  }
</style>
