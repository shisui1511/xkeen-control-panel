<script lang="ts">
  import { onMount, untrack } from 'svelte';
  import type { Attachment } from 'svelte/attachments';
  import { pageIn } from '../../lib/motion.svelte';
  import { t } from '../../i18n';
  import {
    isSidebarOpen,
    isSidebarCollapsed,
    fetchCapabilities,
    showToast,
    mihomoOfflineReason,
    conflictVisible,
    activeKernelName,
    runningKernels,
    editorOpenRequest
  } from '../../stores';
  import { startConfigLayer, stopConfigLayer, layerSnapshot } from '../../lib/configLayer';
  import { legacyClosedHere } from '../../lib/configLegacy';
  import { isConfigSetupHash } from '../../lib/configSubTab';
  import { usePoller } from '../../lib/poller';
  import { apiFetch } from '../../lib/api';
  import { serviceAction, switchKernel, notifySwitchOutcome } from '../../lib/serviceControl';
  import { refreshUpdateState } from '../../lib/updateNotify';
  import { capsuleConfigStore } from '../../lib/capsuleSettings';
  import { tabFromHash, legacyRedirectHash } from '../../lib/tabFromHash';
  import { editorHash, legacyEditorFile } from '../../lib/editorRoute';
  import { swipeToDismiss } from '../../lib/gestures';
  import { startWizard, stopWizard } from '../../lib/configWizard';
  import { currentTheme, schemeOf, toggleThemeScheme } from '../../lib/theme';
  import { isAnySourceDirty, getDirtySources, saveAllDirtySources } from '../../lib/dirtyRegistry';
  import {
    shellTelemetry,
    fetchLiveStatus,
    fetchSystemStats,
    fetchVersion,
    resetShellTelemetry
  } from '../../lib/shellTelemetry.svelte';
  import DashboardPage from '../../DashboardPage.svelte';
  import Sidebar from '../Sidebar.svelte';
  import BottomDock from '../BottomDock.svelte';
  import ConfirmDialog from '../ConfirmDialog.svelte';
  import Icon from '../../lib/components/Icon.svelte';
  import Warning from '../../lib/components/icons/Warning.svelte';
  import BrandMark from '../BrandMark.svelte';
  import Skeleton from '../Skeleton.svelte';
  import EmptyState from '../EmptyState.svelte';
  import UnsavedChangesModal from '../UnsavedChangesModal.svelte';
  import LegacyResetModal from '../config/LegacyResetModal.svelte';
  import SystemStatusCapsule from '../status/SystemStatusCapsule.svelte';
  import SystemBannersSlot from './SystemBannersSlot.svelte';

  interface BeforeInstallPromptEvent extends Event {
    prompt: () => Promise<void>;
    userChoice: Promise<{ outcome: 'accepted' | 'dismissed' }>;
  }

  let loading = $state(false);
  let showUnsavedModal = $state(false);
  let pendingTargetTab = $state<string | null>(null);
  let pendingTargetHash = $state<string | null>(null);
  let isSavingAndNavigating = $state(false);
  let dirtySourceNames = $state<string[]>([]);

  // Маршрут берётся из адреса при создании, чтобы первый кадр сразу рисовал нужную страницу
  const initialHash = typeof window !== 'undefined' ? window.location.hash : '';
  let currentTab = $state(tabFromHash(initialHash));
  let currentHash = $state(initialHash);

  // Вкладки, которым нужен API Mihomo. «Трафик» под Xray показывает статистику Xray и сам
  // объясняет блоки только для Mihomo, поэтому при активном Xray в список не входит.
  // В конфликте имя активного ядра пустое — «Трафик» остаётся под заглушкой конфликта
  const mihomoDependentTabs = $derived(
    $activeKernelName === 'xray'
      ? ['proxies', 'connections', 'rules']
      : ['proxies', 'connections', 'rules', 'traffic']
  );

  // Причина плашки «Mihomo API оффлайн» по состоянию ядер: при активном Xray страница
  // просто показывает данные другого ядра — запуск Mihomo не предлагается
  const apiOfflineReason = $derived(
    $activeKernelName === 'xray' ? 'xray' : ($mihomoOfflineReason ?? 'api_down')
  );
  const apiOfflineCanStart = $derived($runningKernels.length === 0);
  const conflictGateActive = $derived($conflictVisible && mihomoDependentTabs.includes(currentTab));

  let pwaInstallPrompt = $state<BeforeInstallPromptEvent | null>(null);

  // Mobile drawer modal gate (D-10): drawer behaves as an accessible modal dialog
  // only when isMobile (≤768px) AND the drawer is open. Desktop keeps the sidebar
  // as a plain, non-modal neighbor of the content.
  let isMobile = $state(window.matchMedia('(max-width: 768px)').matches);
  const drawerIsModal = $derived(isMobile && $isSidebarOpen);

  let previouslyFocusedElement: HTMLElement | null = null;
  let lockedScrollY = 0;

  let lastChunkErrorTab: string | null = null;

  // Защитная обёртка для ленивых чанков: если модуль разрешился без default-экспорта
  // (например, при несогласованном ответе после переустановки), переводит {#await} в {:catch}.
  async function assertChunk<T>(promise: Promise<{ default?: T } | undefined>): Promise<T> {
    const mod = await promise;
    if (!mod || typeof mod.default !== 'function') {
      throw new Error('Lazy chunk resolved without default export');
    }
    return mod.default;
  }

  // Полная перезагрузка страницы — единственный надёжный способ сбросить закэшированный
  // браузером отклонённый динамический import() для модуля.
  function retryChunkLoad() {
    window.location.reload();
  }

  function reportChunkError(err: unknown): void {
    console.error('Failed to load lazy chunk for tab', currentTab, err);
    if (lastChunkErrorTab === currentTab) return;
    lastChunkErrorTab = currentTab;
    showToast('error', $t('app.chunk_load_failed'), 0, {
      label: $t('app.chunk_retry_btn'),
      onClick: retryChunkLoad
    });
  }

  // Вложение для блока {:catch err}: сообщает об ошибке один раз при монтировании блока.
  // untrack — чтобы смена вкладки или языка не запускала вложение повторно.
  function reportChunkErrorAttachment(err: unknown): Attachment<HTMLElement> {
    return () => {
      untrack(() => reportChunkError(err));
    };
  }

  async function handleLogout() {
    loading = true;
    try {
      await apiFetch('/api/auth/logout', {
        method: 'POST'
      });
      localStorage.removeItem('csrf_token');
      window.location.href = '/';
    } catch (e: unknown) {
      console.error('Logout error:', e);
    } finally {
      loading = false;
    }
  }

  // Прежние адреса настройки ведут в подразделы «Конфигурации» по одной таблице (D-10).
  // Единственная точка перенаправления: и первый вход, и каждый hashchange. Адрес
  // заменяется без записи в историю, «Назад» не возвращает на перенаправление. Путь файла
  // из прежнего адреса Редактора открывается во вкладке «Файлы». Возвращает true, если
  // хэш был переписан (вкладку выставит следующий hashchange).
  function applyLegacyRedirect(): boolean {
    const hash = window.location.hash;
    const redirect = legacyRedirectHash(hash);
    if (redirect === null) return false;
    if (redirect === editorHash()) {
      const file = legacyEditorFile(hash);
      if (file !== null) editorOpenRequest.set(file);
    }
    window.location.replace(redirect);
    return true;
  }

  // Новая страница открывается сверху, а не с прокруткой предыдущей.
  // lockedScrollY обнуляется, иначе закрытие мобильного меню вернёт
  // позицию старой страницы.
  function resetScrollForNewTab() {
    lockedScrollY = 0;
    window.scrollTo(0, 0);
  }

  function handleHashChange() {
    if (applyLegacyRedirect()) return;
    const nextHash = window.location.hash;
    const targetTab = tabFromHash(nextHash);
    if (targetTab !== currentTab && isAnySourceDirty()) {
      pendingTargetTab = targetTab;
      pendingTargetHash = nextHash;
      dirtySourceNames = getDirtySources().map((s) => s.source.name || s.id);

      // Revert hash in URL without re-triggering hashchange handling
      const revertUrl = currentHash.startsWith('#') ? `/${currentHash}` : `/#/${currentTab}`;
      history.replaceState(null, '', revertUrl);
      showUnsavedModal = true;
      return;
    }
    currentHash = nextHash;
    if (targetTab !== currentTab) {
      lastChunkErrorTab = null;
      resetScrollForNewTab();
    }
    currentTab = targetTab;
  }

  function applyPendingNavigation() {
    const target = pendingTargetTab;
    const hash = pendingTargetHash;
    pendingTargetTab = null;
    pendingTargetHash = null;
    if (!target) return;
    const targetHash = hash || '#/' + target;
    lastChunkErrorTab = null;
    resetScrollForNewTab();
    currentTab = target;
    currentHash = targetHash;
    window.location.hash = targetHash;
  }

  async function handleSaveAndLeave() {
    isSavingAndNavigating = true;
    try {
      const ok = await saveAllDirtySources();
      if (ok) {
        showUnsavedModal = false;
        applyPendingNavigation();
      } else {
        showToast('error', $t('nav.save_error'));
      }
    } catch (e: unknown) {
      console.error('Save error during navigation:', e);
      showToast('error', $t('nav.save_error'));
    } finally {
      isSavingAndNavigating = false;
    }
  }

  function handleLeaveWithoutSaving() {
    showUnsavedModal = false;
    applyPendingNavigation();
  }

  function handleStay() {
    showUnsavedModal = false;
    pendingTargetTab = null;
    pendingTargetHash = null;
  }

  function handleBeforeUnload(e: BeforeUnloadEvent) {
    if (isAnySourceDirty()) {
      e.preventDefault();
      e.returnValue = '';
      return '';
    }
  }

  function getDrawerFocusables(drawer: HTMLElement): HTMLElement[] {
    const selectors =
      'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';
    return Array.from(drawer.querySelectorAll<HTMLElement>(selectors)).filter((el) => {
      if (el.hidden || el.getClientRects().length === 0) return false;
      const style = getComputedStyle(el);
      return style.display !== 'none' && style.visibility !== 'hidden';
    });
  }

  function trapDrawerTab(e: KeyboardEvent, drawer: HTMLElement) {
    const focusables = getDrawerFocusables(drawer);
    if (focusables.length === 0) {
      e.preventDefault();
      return;
    }
    const first = focusables[0];
    const last = focusables[focusables.length - 1];
    const active = document.activeElement;
    if (e.shiftKey && active === first) {
      last.focus();
      e.preventDefault();
    } else if (!e.shiftKey && active === last) {
      first.focus();
      e.preventDefault();
    }
  }

  function handleDrawerKeydown(e: KeyboardEvent) {
    // Gate on drawerIsModal (single gate, D-10 prohibition #2): on desktop the
    // sidebar is a persistent, non-modal panel — Escape-close and Tab-trap must
    // stay inert there so desktop keyboard navigation never regresses.
    if (!drawerIsModal) return;
    if (e.key === 'Escape') {
      closeSidebar();
      return;
    }
    if (e.key === 'Tab') {
      trapDrawerTab(e, e.currentTarget as HTMLElement);
    }
  }

  // Focus save/restore for the mobile drawer-as-modal (mirrors Modal.svelte).
  // Вложение на элементе боковой панели: перезапускается при смене drawerIsModal.
  const drawerFocus: Attachment<HTMLElement> = (drawer) => {
    if (drawerIsModal) {
      previouslyFocusedElement = document.activeElement as HTMLElement;
      const timerId = setTimeout(() => {
        const focusables = getDrawerFocusables(drawer);
        if (focusables.length > 0) focusables[0].focus();
        else drawer.focus();
      }, 0);
      return () => clearTimeout(timerId);
    } else if (previouslyFocusedElement) {
      previouslyFocusedElement.focus();
      previouslyFocusedElement = null;
    }
  };

  // scrollY-preserving body scroll-lock (RESEARCH §2), reactive on drawerIsModal so
  // it auto-releases on close and on nav-item auto-close (pitfall 6 — no stuck state).
  const drawerScrollLock: Attachment<HTMLElement> = () => {
    if (drawerIsModal) {
      lockedScrollY = window.scrollY;
      document.body.style.top = `-${lockedScrollY}px`;
      document.body.classList.add('drawer-locked');
    } else {
      document.body.classList.remove('drawer-locked');
      document.body.style.top = '';
      window.scrollTo(0, lockedScrollY);
    }
    return () => {
      document.body.classList.remove('drawer-locked');
      document.body.style.top = '';
    };
  };

  function switchTab(tab: string) {
    lastChunkErrorTab = null;
    window.location.hash = '#/' + tab;
  }

  function toggleSidebar() {
    isSidebarOpen.update((v) => !v);
  }

  function closeSidebar() {
    isSidebarOpen.set(false);
  }

  // Телефон: открытое меню смахивается влево, как системные выдвижные панели
  const drawerSwipe = swipeToDismiss({
    direction: 'left',
    onDismiss: closeSidebar,
    threshold: 70,
    enabled: () => isMobile && $isSidebarOpen
  });

  async function installPWA() {
    if (!pwaInstallPrompt) return;
    await pwaInstallPrompt.prompt();
    const { outcome } = await pwaInstallPrompt.userChoice;
    if (outcome === 'accepted') {
      pwaInstallPrompt = null;
    }
  }

  async function startMihomoFromBanner() {
    try {
      const res = await switchKernel('mihomo');
      if (res.outcome !== 'switched') notifySwitchOutcome(res);
      await fetchCapabilities();
    } catch (e: unknown) {
      const err = e as { status?: number; message?: string } | null;
      if (err?.status === 401) return;
      showToast('error', err?.message || $t('app.error'));
    }
  }

  async function restartMihomoFromBanner() {
    try {
      await serviceAction('restart');
      showToast('success', $t('app.restart') + ' Mihomo...');
      await fetchCapabilities();
    } catch (e: unknown) {
      const err = e as { status?: number; message?: string } | null;
      if (err?.status === 401) return;
      showToast('error', err?.message || $t('app.error'));
    }
  }

  // Окно чистого старта (фаза 151, D-06): после входа, пока сервер сообщает, что окно не
  // закрыто. Признак несекретный и приходит в снимке слоя (событие legacy перечитывает его
  // и в других вкладках); на странице мастера окно не показывается
  const legacyWindowOpen = $derived(
    $layerSnapshot?.legacy.pending === true && !$legacyClosedHere && !isConfigSetupHash(currentHash)
  );

  // Слой «Конфигурация» (D-02, D-06): одно SSE-соединение на вкладку на всё время работы
  // оболочки
  onMount(() => {
    startConfigLayer();
    return () => stopConfigLayer();
  });

  onMount(() => {
    // Мастер первого запуска (фаза 149.1): статус шагов для карточки «Настроить VPN»
    startWizard();
    const versionAbort = new AbortController();
    void fetchVersion(versionAbort.signal);

    applyLegacyRedirect();
    currentHash = window.location.hash;
    currentTab = tabFromHash(window.location.hash);
    window.addEventListener('hashchange', handleHashChange);
    if (!window.location.hash) {
      window.location.hash = '#/' + currentTab;
    }

    const mobileMql = window.matchMedia('(max-width: 768px)');
    const handleMobileMqlChange = (e: MediaQueryListEvent) => {
      isMobile = e.matches;
      if (!isMobile) {
        isSidebarOpen.set(false);
      }
    };
    mobileMql.addEventListener('change', handleMobileMqlChange);

    const pollers = [
      usePoller((signal) => fetchLiveStatus(signal), 10000),
      usePoller((signal) => fetchSystemStats(signal), 5000),
      usePoller((signal) => fetchCapabilities(signal), 10000),
      // Результат фоновой проверки обновлений: бэкенд проверяет раз в 6 ч
      usePoller((signal) => refreshUpdateState(signal), 30 * 60 * 1000)
    ];

    const handleBeforeInstallPrompt = (e: Event) => {
      e.preventDefault();
      pwaInstallPrompt = e as BeforeInstallPromptEvent;
    };
    window.addEventListener('beforeinstallprompt', handleBeforeInstallPrompt);

    // Событие vite:preloadError сообщает об обрыве предзагрузки чанка.
    // По умолчанию Vite отклоняет промис import(), что переводит {#await} в ветку {:catch}
    // и показывает экран chunk-error-state; здесь лишь дублируем уведомление в тост и лог.
    const handlePreloadError = (event: Event) => {
      reportChunkError((event as Event & { payload?: unknown }).payload);
    };
    window.addEventListener('vite:preloadError', handlePreloadError);
    window.addEventListener('beforeunload', handleBeforeUnload);

    return () => {
      versionAbort.abort();
      for (const poller of pollers) {
        poller.stop();
      }
      resetShellTelemetry();
      stopWizard();
      window.removeEventListener('hashchange', handleHashChange);
      mobileMql.removeEventListener('change', handleMobileMqlChange);
      window.removeEventListener('beforeinstallprompt', handleBeforeInstallPrompt);
      window.removeEventListener('vite:preloadError', handlePreloadError);
      window.removeEventListener('beforeunload', handleBeforeUnload);
    };
  });
</script>

{#snippet chunkErrorFallback(err: unknown)}
  <div class="container" data-testid="chunk-error-state" {@attach reportChunkErrorAttachment(err)}>
    <EmptyState
      icon={Warning}
      tone="warning"
      title={$t('app.chunk_load_failed')}
      description={$t('app.chunk_load_failed_desc')}
      ctaText={$t('app.chunk_retry_btn')}
      oncta={retryChunkLoad}
    />
  </div>
{/snippet}

<div class="dashboard-layout">
  <!-- Mobile header bar -->
  <header class="mobile-header" inert={drawerIsModal}>
    <button
      type="button"
      class="burger-btn"
      onclick={toggleSidebar}
      aria-label={$t('nav.open_menu')}
      title={$t('nav.open_menu')}
    >
      <Icon name="menu" size={22} />
    </button>
    <span class="mobile-brand">
      <span class="brand-mark" aria-hidden="true"><BrandMark size={18} /></span>
      <span id="mobile-header-title">XKeen</span>
    </span>
    {#if $capsuleConfigStore.visible}
      <SystemStatusCapsule
        variant="mobile"
        systemStats={shellTelemetry.systemStats}
        activeKernel={$activeKernelName}
        isXkeenRunning={shellTelemetry.xkeenRunningForCapsule}
        onSwitchTab={switchTab}
      />
    {:else}
      <span class="mhdr-spacer" aria-hidden="true"></span>
    {/if}
  </header>

  <!-- Off-canvas overlay (mobile only) -->
  <div
    class={['sidebar-overlay', { hidden: !$isSidebarOpen }]}
    onclick={closeSidebar}
    role="presentation"
  ></div>

  <!-- Sidebar -->
  <div
    class={['sidebar', { 'sidebar-open': $isSidebarOpen, rail: $isSidebarCollapsed && !isMobile }]}
    {@attach drawerFocus}
    {@attach drawerScrollLock}
    {@attach drawerSwipe}
    onkeydown={handleDrawerKeydown}
    role={drawerIsModal ? 'dialog' : undefined}
    aria-modal={drawerIsModal ? 'true' : undefined}
    aria-labelledby={drawerIsModal ? 'mobile-header-title' : undefined}
    tabindex="-1"
    inert={isMobile && !$isSidebarOpen}
  >
    <Sidebar
      {currentTab}
      onSwitchTab={switchTab}
      theme={schemeOf($currentTheme)}
      onToggleTheme={toggleThemeScheme}
      onLogout={handleLogout}
      {loading}
      {pwaInstallPrompt}
      onInstallPWA={installPWA}
      systemStats={shellTelemetry.systemStats}
      isXkeenRunning={shellTelemetry.xkeenRunningForCapsule}
      {isMobile}
    />
  </div>

  <!-- Main content area -->
  <div class={['main-content', { rail: $isSidebarCollapsed && !isMobile }]} inert={drawerIsModal}>
    <SystemBannersSlot
      {currentTab}
      {mihomoDependentTabs}
      {apiOfflineReason}
      {apiOfflineCanStart}
      onStartMihomo={startMihomoFromBanner}
      onRestartMihomo={restartMihomoFromBanner}
    />

    {#if conflictGateActive}
      <div class="container" data-testid="kernel-conflict-gate">
        <EmptyState
          plain
          icon={Warning}
          title={$t('kernel.conflict_empty_title')}
          description={$t('kernel.conflict_empty_desc')}
        />
      </div>
    {:else if currentTab === 'dashboard'}
      <DashboardPage onSwitchTab={switchTab} />
    {:else if currentTab === 'logs'}
      {#await assertChunk(import('../../Logs.svelte'))}
        <Skeleton type="card" height="60vh" />
      {:then Comp}
        <div in:pageIn>
          <Comp />
        </div>
      {:catch err}
        {@render chunkErrorFallback(err)}
      {/await}
    {:else if currentTab === 'proxies'}
      <!-- Страница групп панели для обоих ядер (фаза 150) -->
      {#await assertChunk(import('../../ProxiesRuntime.svelte'))}
        <Skeleton type="card" height="60vh" />
      {:then Comp}
        <div in:pageIn>
          <Comp />
        </div>
      {:catch err}
        {@render chunkErrorFallback(err)}
      {/await}
    {:else if currentTab === 'connections'}
      {#await assertChunk(import('../../Connections.svelte'))}
        <Skeleton type="card" height="60vh" />
      {:then Comp}
        <div in:pageIn>
          <Comp />
        </div>
      {:catch err}
        {@render chunkErrorFallback(err)}
      {/await}
    {:else if currentTab === 'rules'}
      {#await assertChunk(import('../../Rules.svelte'))}
        <Skeleton type="card" height="60vh" />
      {:then Comp}
        <div in:pageIn>
          <Comp onSwitchTab={switchTab} />
        </div>
      {:catch err}
        {@render chunkErrorFallback(err)}
      {/await}
    {:else if currentTab === 'traffic'}
      {#await assertChunk(import('../../Traffic.svelte'))}
        <Skeleton type="card" height="60vh" />
      {:then Comp}
        <div in:pageIn>
          <Comp />
        </div>
      {:catch err}
        {@render chunkErrorFallback(err)}
      {/await}
    {:else if currentTab === 'services'}
      {#await assertChunk(import('../../Services.svelte'))}
        <Skeleton type="card" height="60vh" />
      {:then Comp}
        <div in:pageIn>
          <Comp onSwitchTab={switchTab} />
        </div>
      {:catch err}
        {@render chunkErrorFallback(err)}
      {/await}
    {:else if currentTab === 'console'}
      {#await assertChunk(import('../../Console.svelte'))}
        <Skeleton type="card" height="60vh" />
      {:then Comp}
        <div in:pageIn>
          <Comp onSwitchTab={switchTab} />
        </div>
      {:catch err}
        {@render chunkErrorFallback(err)}
      {/await}
    {:else if currentTab === 'config'}
      {#await assertChunk(import('../../Config.svelte'))}
        <Skeleton type="card" height="60vh" />
      {:then Comp}
        <div in:pageIn>
          <Comp onSwitchTab={switchTab} />
        </div>
      {:catch err}
        {@render chunkErrorFallback(err)}
      {/await}
    {:else if currentTab === 'settings'}
      {#await assertChunk(import('../../Settings.svelte'))}
        <Skeleton type="card" height="60vh" />
      {:then Comp}
        <div in:pageIn>
          <Comp onSwitchTab={switchTab} />
        </div>
      {:catch err}
        {@render chunkErrorFallback(err)}
      {/await}
    {/if}
  </div>

  <!-- Нижняя панель разделов (только телефон, ≤768 px) -->
  <div class="bottom-dock-slot" inert={drawerIsModal}>
    <BottomDock {currentTab} onOpenMenu={toggleSidebar} />
  </div>
</div>

<ConfirmDialog />
<UnsavedChangesModal
  open={showUnsavedModal}
  dirtySources={dirtySourceNames}
  isSaving={isSavingAndNavigating}
  onSaveAndLeave={handleSaveAndLeave}
  onLeaveWithoutSaving={handleLeaveWithoutSaving}
  onStay={handleStay}
/>
{#if legacyWindowOpen}
  <LegacyResetModal />
{/if}
