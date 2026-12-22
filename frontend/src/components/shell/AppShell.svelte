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
    conflictVisible,
    activeKernelName,
    editorOpenRequest
  } from '../../stores';
  import { startConfigLayer, stopConfigLayer, layerSnapshot } from '../../lib/configLayer';
  import { legacyClosedHere } from '../../lib/configLegacy';
  import { isConfigSetupHash } from '../../lib/configSubTab';
  import { usePoller } from '../../lib/poller';
  import { apiFetch } from '../../lib/api';
  import { refreshUpdateState } from '../../lib/updateNotify';
  import { capsuleConfigStore } from '../../lib/capsuleSettings';
  import { tabFromHash, legacyRedirectHash } from '../../lib/tabFromHash';
  import { editorHash, legacyEditorFile } from '../../lib/editorRoute';
  import { swipeToDismiss } from '../../lib/gestures';
  import {
    acquireBodyScrollLock,
    getFocusableElements,
    releaseBodyScrollLock,
    resetBodyScrollLockPosition
  } from '../../lib/portal';
  import { startWizard, stopWizard } from '../../lib/configWizard';
  import { currentTheme, schemeOf, toggleThemeScheme } from '../../lib/theme';
  import { isAnySourceDirty, getDirtySources, saveAllDirtySources } from '../../lib/dirtyRegistry';
  import { loadChunk } from '../../lib/lazyChunk';
  import { shellTelemetry } from '../../lib/shellTelemetry.svelte';
  import DashboardPage from '../../DashboardPage.svelte';
  import SystemBannersSlot from './SystemBannersSlot.svelte';
  import Sidebar from '../Sidebar.svelte';
  import BottomDock from '../BottomDock.svelte';
  import ConfirmDialog from '../ConfirmDialog.svelte';
  import Icon from '../../lib/components/Icon.svelte';
  import Warning from '../../lib/components/icons/Warning.svelte';
  import BrandMark from '../BrandMark.svelte';
  import Skeleton from '../Skeleton.svelte';
  import EmptyState from '../EmptyState.svelte';
  import SystemAboutModal from '../dashboard/SystemAboutModal.svelte';
  import UnsavedChangesModal from '../UnsavedChangesModal.svelte';
  import LegacyResetModal from '../config/LegacyResetModal.svelte';
  import SystemStatusCapsule from '../status/SystemStatusCapsule.svelte';

  interface BeforeInstallPromptEvent extends Event {
    prompt: () => Promise<void>;
    userChoice: Promise<{ outcome: 'accepted' | 'dismissed' }>;
  }

  let loading = $state(false);
  let showAboutModal = $state(false);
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
  // В конфликте ядер (оба процесса запущены) вкладки ядер закрыты заглушкой под баннером
  const conflictGateActive = $derived($conflictVisible && mihomoDependentTabs.includes(currentTab));
  let pwaInstallPrompt = $state<BeforeInstallPromptEvent | null>(null);

  // Mobile drawer modal gate (D-10): drawer behaves as an accessible modal dialog
  // only when isMobile (<=768px) AND the drawer is open. Desktop keeps the sidebar
  // as a plain, non-modal neighbor of the content.
  let isMobile = $state(
    typeof window !== 'undefined' ? window.matchMedia('(max-width: 768px)').matches : false
  );
  const drawerIsModal = $derived(isMobile && $isSidebarOpen);

  let previouslyFocusedElement: HTMLElement | null = null;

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

  function handleHashChange() {
    if (applyLegacyRedirect()) return;
    const nextHash = window.location.hash;
    const targetTab = tabFromHash(nextHash);
    if (targetTab !== currentTab && isAnySourceDirty()) {
      pendingTargetTab = targetTab;
      pendingTargetHash = nextHash;
      dirtySourceNames = getDirtySources().map((s) => s.source.name || s.id);

      // Возвращаем прежний хэш (включая подраздел #/config/...) без повторного hashchange
      history.replaceState(null, '', currentHash || `/#/${currentTab}`);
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

  // Новая страница открывается сверху, а не с прокруткой предыдущей.
  // Сохранённый scrollY в общем стеке обнуляется, иначе закрытие мобильного меню
  // или диалога вернёт позицию старой страницы.
  function resetScrollForNewTab() {
    resetBodyScrollLockPosition();
    window.scrollTo(0, 0);
  }

  async function handleSaveAndLeave() {
    isSavingAndNavigating = true;
    try {
      const ok = await saveAllDirtySources();
      if (ok) {
        showUnsavedModal = false;
        const target = pendingTargetTab;
        const hash = pendingTargetHash;
        pendingTargetTab = null;
        pendingTargetHash = null;
        if (target) {
          const resolvedHash = hash || '#/' + target;
          lastChunkErrorTab = null;
          resetScrollForNewTab();
          currentTab = target;
          currentHash = resolvedHash;
          window.location.hash = resolvedHash;
        }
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
    const target = pendingTargetTab;
    const hash = pendingTargetHash;
    pendingTargetTab = null;
    pendingTargetHash = null;
    if (target) {
      const resolvedHash = hash || '#/' + target;
      lastChunkErrorTab = null;
      resetScrollForNewTab();
      currentTab = target;
      currentHash = resolvedHash;
      window.location.hash = resolvedHash;
    }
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
    return getFocusableElements(drawer);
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
      const focusables = getDrawerFocusables(e.currentTarget as HTMLElement);
      if (focusables.length === 0) {
        e.preventDefault();
        return;
      }
      const first = focusables[0];
      const last = focusables[focusables.length - 1];
      const active = document.activeElement as HTMLElement | null;
      const outsideList = !active || !focusables.includes(active);
      if (outsideList || active === (e.shiftKey ? first : last)) {
        e.preventDefault();
        (e.shiftKey ? last : first).focus();
      }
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

  // Стековая блокировка прокрутки body.drawer-locked (D-05), общая с Modal и ResponsiveSidebarPanel.
  const drawerScrollLock: Attachment<HTMLElement> = () => {
    if (!drawerIsModal) return;
    acquireBodyScrollLock();
    return () => {
      releaseBodyScrollLock();
    };
  };

  let chunkReloadKey = $state(0);
  let lastChunkErrorTab: string | null = null;

  // D-04 retry: браузеры кэшируют провалившийся динамический import() на время жизни документа,
  // поэтому мягкий повтор того же URL не запускает новый сетевой запрос. Полная перезагрузка
  // перечитывает свежий граф модулей; chunkReloadKey также сбрасывает состояние {#await}.
  function retryChunkLoad() {
    lastChunkErrorTab = null;
    chunkReloadKey++;
    window.location.reload();
  }

  function reportChunkError(err: unknown): void {
    console.error('Failed to load lazy chunk for tab', currentTab, err);
    if (lastChunkErrorTab === currentTab) return;
    lastChunkErrorTab = currentTab;
    showToast('error', $t('app.chunk_load_failed'), 0, {
      label: $t('app.retry'),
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

  function switchTab(tab: string) {
    lastChunkErrorTab = null;
    window.location.hash = '#/' + tab;
  }

  // В hash-маршрутизации (#/<tab>) переход по href="#main-content" перезаписал бы
  // location.hash и сбросил вкладку на dashboard: переводим фокус на <main> вручную.
  function skipToMainContent(e: MouseEvent) {
    e.preventDefault();
    const main = document.getElementById('main-content');
    main?.focus();
    main?.scrollIntoView({ block: 'start' });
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

  // Слой «Конфигурация» (D-02, D-06): одно SSE-соединение на вкладку на всё время работы
  // оболочки
  onMount(() => {
    startConfigLayer();
    return () => stopConfigLayer();
  });

  // Мастер первого запуска (фаза 149.1): статус шагов для карточки «Настроить VPN»
  onMount(() => {
    startWizard();
    return () => stopWizard();
  });

  // Окно чистого старта (фаза 151, D-06): после входа, пока сервер сообщает, что окно не
  // закрыто. Признак несекретный и приходит в снимке слоя (событие legacy перечитывает его
  // и в других вкладках); на странице мастера окно не показывается
  const legacyWindowOpen = $derived(
    $layerSnapshot?.legacy.pending === true && !$legacyClosedHere && !isConfigSetupHash(currentHash)
  );

  onMount(() => {
    const stopTelemetry = shellTelemetry.start();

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

    const capsPoller = usePoller((signal) => fetchCapabilities(signal), 10000);
    // Результат фоновой проверки обновлений: бэкенд проверяет раз в 6 ч
    const updatePoller = usePoller((signal) => refreshUpdateState(signal), 30 * 60 * 1000);
    const handleBeforeInstallPrompt = (e: Event) => {
      e.preventDefault();
      pwaInstallPrompt = e as BeforeInstallPromptEvent;
    };
    window.addEventListener('beforeinstallprompt', handleBeforeInstallPrompt);

    // D-04: не вызываем event.preventDefault() — иначе Vite preload helper подавляет
    // отклонение промиса import() и {#await} остаётся в вечном скелетоне вместо {:catch}.
    const handlePreloadError = (event: Event) => {
      reportChunkError((event as Event & { payload?: unknown }).payload);
    };
    window.addEventListener('vite:preloadError', handlePreloadError);
    window.addEventListener('beforeunload', handleBeforeUnload);

    return () => {
      stopTelemetry();
      capsPoller.stop();
      updatePoller.stop();
      window.removeEventListener('hashchange', handleHashChange);
      mobileMql.removeEventListener('change', handleMobileMqlChange);
      window.removeEventListener('beforeinstallprompt', handleBeforeInstallPrompt);
      window.removeEventListener('vite:preloadError', handlePreloadError);
      window.removeEventListener('beforeunload', handleBeforeUnload);
    };
  });
</script>

<div class="dashboard-layout">
  <a class="skip-link" href="#main-content" onclick={skipToMainContent}>
    {$t('nav.skip_to_content')}
  </a>

  <!-- Mobile header bar -->
  <header class="mobile-header" inert={drawerIsModal}>
    <button
      type="button"
      class="burger-btn"
      onclick={toggleSidebar}
      aria-label={$t('nav.open_menu')}
      aria-haspopup="dialog"
      aria-expanded={$isSidebarOpen}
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
    class={['sidebar', { 'sidebar-open': $isSidebarOpen, rail: $isSidebarCollapsed }]}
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
    />
  </div>

  <!-- Main content area -->
  <main
    id="main-content"
    class={['main-content', { rail: $isSidebarCollapsed }]}
    tabindex="-1"
    inert={drawerIsModal}
  >
    <SystemBannersSlot {currentTab} />

    {#key chunkReloadKey}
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
        <DashboardPage onSwitchTab={switchTab} onOpenAbout={() => (showAboutModal = true)} />
      {:else if currentTab === 'logs'}
        {#await loadChunk(() => import('../../Logs.svelte'))}
          <Skeleton type="card" height="60vh" />
        {:then { default: Logs }}
          <div in:pageIn>
            <Logs />
          </div>
        {:catch err}
          <div {@attach reportChunkErrorAttachment(err)}>
            <EmptyState
              data-testid="chunk-error-state"
              title={$t('app.chunk_load_failed')}
              description={$t('app.chunk_load_failed_desc')}
              ctaText={$t('app.retry')}
              oncta={retryChunkLoad}
            />
          </div>
        {/await}
      {:else if currentTab === 'proxies'}
        <!-- Страница групп панели для обоих ядер (фаза 150) -->
        {#await loadChunk(() => import('../../ProxiesRuntime.svelte'))}
          <Skeleton type="card" height="60vh" />
        {:then { default: ProxiesRuntime }}
          <div in:pageIn>
            <ProxiesRuntime />
          </div>
        {:catch err}
          <div {@attach reportChunkErrorAttachment(err)}>
            <EmptyState
              data-testid="chunk-error-state"
              title={$t('app.chunk_load_failed')}
              description={$t('app.chunk_load_failed_desc')}
              ctaText={$t('app.retry')}
              oncta={retryChunkLoad}
            />
          </div>
        {/await}
      {:else if currentTab === 'connections'}
        {#await loadChunk(() => import('../../Connections.svelte'))}
          <Skeleton type="card" height="60vh" />
        {:then { default: Connections }}
          <div in:pageIn>
            <Connections />
          </div>
        {:catch err}
          <div {@attach reportChunkErrorAttachment(err)}>
            <EmptyState
              data-testid="chunk-error-state"
              title={$t('app.chunk_load_failed')}
              description={$t('app.chunk_load_failed_desc')}
              ctaText={$t('app.retry')}
              oncta={retryChunkLoad}
            />
          </div>
        {/await}
      {:else if currentTab === 'rules'}
        {#await loadChunk(() => import('../../Rules.svelte'))}
          <Skeleton type="card" height="60vh" />
        {:then { default: Rules }}
          <div in:pageIn>
            <Rules />
          </div>
        {:catch err}
          <div {@attach reportChunkErrorAttachment(err)}>
            <EmptyState
              data-testid="chunk-error-state"
              title={$t('app.chunk_load_failed')}
              description={$t('app.chunk_load_failed_desc')}
              ctaText={$t('app.retry')}
              oncta={retryChunkLoad}
            />
          </div>
        {/await}
      {:else if currentTab === 'traffic'}
        {#await loadChunk(() => import('../../Traffic.svelte'))}
          <Skeleton type="card" height="60vh" />
        {:then { default: Traffic }}
          <div in:pageIn>
            <Traffic />
          </div>
        {:catch err}
          <div {@attach reportChunkErrorAttachment(err)}>
            <EmptyState
              data-testid="chunk-error-state"
              title={$t('app.chunk_load_failed')}
              description={$t('app.chunk_load_failed_desc')}
              ctaText={$t('app.retry')}
              oncta={retryChunkLoad}
            />
          </div>
        {/await}
      {:else if currentTab === 'services'}
        {#await loadChunk(() => import('../../Services.svelte'))}
          <Skeleton type="card" height="60vh" />
        {:then { default: Services }}
          <div in:pageIn>
            <Services onSwitchTab={switchTab} />
          </div>
        {:catch err}
          <div {@attach reportChunkErrorAttachment(err)}>
            <EmptyState
              data-testid="chunk-error-state"
              title={$t('app.chunk_load_failed')}
              description={$t('app.chunk_load_failed_desc')}
              ctaText={$t('app.retry')}
              oncta={retryChunkLoad}
            />
          </div>
        {/await}
      {:else if currentTab === 'console'}
        {#await loadChunk(() => import('../../Console.svelte'))}
          <Skeleton type="card" height="60vh" />
        {:then { default: Console }}
          <div in:pageIn>
            <Console />
          </div>
        {:catch err}
          <div {@attach reportChunkErrorAttachment(err)}>
            <EmptyState
              data-testid="chunk-error-state"
              title={$t('app.chunk_load_failed')}
              description={$t('app.chunk_load_failed_desc')}
              ctaText={$t('app.retry')}
              oncta={retryChunkLoad}
            />
          </div>
        {/await}
      {:else if currentTab === 'config'}
        {#await loadChunk(() => import('../../Config.svelte'))}
          <Skeleton type="card" height="60vh" />
        {:then { default: Config }}
          <div in:pageIn>
            <Config />
          </div>
        {:catch err}
          <div {@attach reportChunkErrorAttachment(err)}>
            <EmptyState
              data-testid="chunk-error-state"
              title={$t('app.chunk_load_failed')}
              description={$t('app.chunk_load_failed_desc')}
              ctaText={$t('app.retry')}
              oncta={retryChunkLoad}
            />
          </div>
        {/await}
      {:else if currentTab === 'settings'}
        {#await loadChunk(() => import('../../Settings.svelte'))}
          <Skeleton type="card" height="60vh" />
        {:then { default: Settings }}
          <div in:pageIn>
            <Settings />
          </div>
        {:catch err}
          <div {@attach reportChunkErrorAttachment(err)}>
            <EmptyState
              data-testid="chunk-error-state"
              title={$t('app.chunk_load_failed')}
              description={$t('app.chunk_load_failed_desc')}
              ctaText={$t('app.retry')}
              oncta={retryChunkLoad}
            />
          </div>
        {/await}
      {/if}
    {/key}
  </main>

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
<SystemAboutModal
  open={showAboutModal}
  onclose={() => (showAboutModal = false)}
  systemStats={shellTelemetry.systemStats}
/>

<style>
  /* Пустое место справа в мобильной шапке, пока капсула статуса скрыта:
     логотип остаётся по центру (симметрично кнопке .burger-btn 44px) */
  .mhdr-spacer {
    width: 44px;
    flex-shrink: 0;
  }
</style>
