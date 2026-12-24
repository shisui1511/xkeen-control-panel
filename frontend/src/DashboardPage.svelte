<script lang="ts">
  import { onMount, tick } from 'svelte';
  import { pageIn, motion } from './lib/motion.svelte';
  import { t } from './i18n';
  import { activeKernelName, capabilities, showToast } from './stores';
  import { wizardView } from './lib/configWizard';
  import { pullToRefresh } from './lib/gestures';
  import { shellTelemetry } from './lib/shellTelemetry.svelte';
  import {
    CRITICAL_WIDGET_IDS,
    cloneDashboardLayout,
    fetchServerDashboardLayout,
    isDefaultDashboardLayout,
    layoutsEqual,
    readCachedDashboardLayout,
    saveServerDashboardLayout,
    writeCachedDashboardLayout,
    type DashboardLayoutState,
    type DashboardWidgetId
  } from './lib/dashboardLayout';
  import PageHeader from './PageHeader.svelte';
  import Badge from './components/Badge.svelte';
  import Button from './components/Button.svelte';
  import Checkbox from './components/Checkbox.svelte';
  import Icon from './lib/components/Icon.svelte';
  import Section from './components/Section.svelte';
  import DashboardPulse from './components/dashboard/DashboardPulse.svelte';
  import SetupChecklistCard from './components/dashboard/SetupChecklistCard.svelte';
  import UpdateBanner from './components/dashboard/UpdateBanner.svelte';
  import DashboardProblems from './components/dashboard/DashboardProblems.svelte';
  import ServiceStatusGroup from './components/dashboard/ServiceStatusGroup.svelte';
  import SystemResourcesWidget from './components/dashboard/SystemResourcesWidget.svelte';
  import TrafficTelemetryWidget from './components/dashboard/TrafficTelemetryWidget.svelte';
  import QuickActionsWidget from './components/dashboard/QuickActionsWidget.svelte';
  import SystemInfoWidget from './components/dashboard/SystemInfoWidget.svelte';

  let {
    onSwitchTab,
    onOpenAbout
  }: {
    onSwitchTab: (tab: string) => void;
    onOpenAbout: () => void;
  } = $props();

  const initialLayout = readCachedDashboardLayout();
  let savedLayout = $state<DashboardLayoutState>(initialLayout);
  let draftLayout = $state<DashboardLayoutState>(cloneDashboardLayout(initialLayout));
  let isCustomizing = $state(false);
  let isSavingLayout = $state(false);
  let reorderAnnouncement = $state('');
  let layoutMutationSeq = 0;

  const isDefaultSaved = $derived(isDefaultDashboardLayout(savedLayout));
  const isDefaultDraft = $derived(isDefaultDashboardLayout(draftLayout));

  // Условие 1:1 с рендером {#if watchdogShown || problems.length > 0} в DashboardProblems.svelte
  const hasActiveProblems = $derived(
    (shellTelemetry.isWatchdogIncident && shellTelemetry.watchdogStatus !== null) ||
      shellTelemetry.isKernelCrashed ||
      (shellTelemetry.isDiskLow && (shellTelemetry.systemStats?.disk?.free ?? null) !== null) ||
      (shellTelemetry.isSSLExpiring &&
        (shellTelemetry.systemStats?.ssl_cert_days ?? null) !== null) ||
      shellTelemetry.systemStats?.invalid_config === true ||
      ($capabilities !== null &&
        !$capabilities?.mihomo?.api_reachable &&
        $capabilities?.mihomo?.process_running === true) ||
      ($capabilities !== null && $capabilities?.mihomo?.is_insecure_lan === true) ||
      shellTelemetry.currentNextStep !== null
  );

  const problemsFirst = $derived(savedLayout.order[0] === 'problems');

  const gridWidgets = $derived.by((): DashboardWidgetId[] => {
    if (problemsFirst) {
      return savedLayout.order.filter(
        (id) => id !== 'problems' && !savedLayout.hidden.includes(id)
      );
    }
    return savedLayout.order.filter((id) => {
      if (id === 'problems') return hasActiveProblems;
      return !savedLayout.hidden.includes(id);
    });
  });

  const splitIndex = $derived(Math.ceil(gridWidgets.length / 2));
  const leftWidgets = $derived(gridWidgets.slice(0, splitIndex));
  const rightWidgets = $derived(gridWidgets.slice(splitIndex));

  onMount(() => {
    let cancelled = false;
    const startSeq = layoutMutationSeq;
    const syncLayout = async () => {
      try {
        const remote = await fetchServerDashboardLayout();
        if (cancelled || layoutMutationSeq !== startSeq) return;
        if (!layoutsEqual(savedLayout, remote)) {
          savedLayout = remote;
          writeCachedDashboardLayout(remote);
          if (!isCustomizing) {
            draftLayout = cloneDashboardLayout(remote);
          }
        }
      } catch {
        // При сетевом сбое остаёмся на локальном кэше без срыва рендера
      }
    };
    void syncLayout();
    return () => {
      cancelled = true;
    };
  });

  // Сокет управления Mihomo настраивается в профиле ядра: карточка «Профили» вкладки
  // секций ядер раздела «Конфигурация»
  function openCoreProfiles() {
    onSwitchTab('config/cores');
  }

  function scrollToProblems() {
    document
      .querySelector('.dash-alerts')
      ?.scrollIntoView({ behavior: motion.reduced ? 'auto' : 'smooth', block: 'start' });
  }

  function widgetTitle(id: DashboardWidgetId): string {
    switch (id) {
      case 'problems':
        return $t('dash.layout.widget_problems');
      case 'services':
        return $t('dash.service_status');
      case 'resources':
        return $t('dash.system_stats');
      case 'traffic':
        return $t('nav.traffic');
      case 'quick_actions':
        return $t('dash.quick_actions');
      case 'system_info':
        return $t('dash.system_info');
    }
  }

  async function exitCustomizeMode(forceFocusTrigger = false) {
    const active = document.activeElement;
    const focusInsideCustomize =
      active instanceof HTMLElement &&
      (active.closest('.dash-customize-bar') !== null ||
        active.closest('.dashboard-edit-stack') !== null);
    isCustomizing = false;
    reorderAnnouncement = '';
    if (forceFocusTrigger || focusInsideCustomize) {
      await tick();
      document.querySelector<HTMLButtonElement>('[data-testid="dash-customize-btn"]')?.focus();
    }
  }

  function toggleCustomize() {
    if (isCustomizing) {
      if (!isSavingLayout) void cancelCustomize();
      return;
    }
    draftLayout = cloneDashboardLayout(savedLayout);
    reorderAnnouncement = '';
    isCustomizing = true;
  }

  async function cancelCustomize(forceFocusTrigger = false) {
    if (isSavingLayout) return;
    draftLayout = cloneDashboardLayout(savedLayout);
    await exitCustomizeMode(forceFocusTrigger);
  }

  function handleCustomizeKeydown(event: KeyboardEvent) {
    if (!isCustomizing || isSavingLayout || event.key !== 'Escape' || event.defaultPrevented) {
      return;
    }
    if (
      document.querySelector(
        '.modal-backdrop > .modal-container[aria-modal="true"], [role="dialog"][aria-modal="true"], [role="menu"]'
      )
    ) {
      return;
    }
    event.preventDefault();
    void cancelCustomize(true);
  }

  function toggleWidgetVisible(id: DashboardWidgetId, visible: boolean) {
    if (CRITICAL_WIDGET_IDS.has(id)) return;
    const nextHidden = visible
      ? draftLayout.hidden.filter((item) => item !== id)
      : draftLayout.hidden.includes(id)
        ? draftLayout.hidden
        : [...draftLayout.hidden, id];
    draftLayout = {
      order: [...draftLayout.order],
      hidden: nextHidden
    };
  }

  async function moveWidget(id: DashboardWidgetId, dir: -1 | 1) {
    const currentIndex = draftLayout.order.indexOf(id);
    if (currentIndex === -1) return;
    const targetIndex = currentIndex + dir;
    if (targetIndex < 0 || targetIndex >= draftLayout.order.length) return;

    const nextOrder = [...draftLayout.order];
    [nextOrder[currentIndex], nextOrder[targetIndex]] = [
      nextOrder[targetIndex],
      nextOrder[currentIndex]
    ];
    draftLayout = {
      order: nextOrder,
      hidden: [...draftLayout.hidden]
    };

    reorderAnnouncement = $t('dash.layout.moved_status', {
      widget: widgetTitle(id),
      pos: targetIndex + 1,
      total: nextOrder.length
    });

    await tick();

    const reachedEdge =
      (dir === -1 && targetIndex === 0) || (dir === 1 && targetIndex === nextOrder.length - 1);
    const focusTestId =
      dir === -1
        ? reachedEdge
          ? `dash-widget-down-${id}`
          : `dash-widget-up-${id}`
        : reachedEdge
          ? `dash-widget-up-${id}`
          : `dash-widget-down-${id}`;
    const targetButton = document.querySelector<HTMLButtonElement>(
      `[data-testid="${focusTestId}"]`
    );
    targetButton?.focus();
  }

  async function handleSaveLayout() {
    if (isSavingLayout) return;
    layoutMutationSeq += 1;
    isSavingLayout = true;
    try {
      const next = await saveServerDashboardLayout(draftLayout);
      savedLayout = next;
      draftLayout = cloneDashboardLayout(next);
      await exitCustomizeMode();
      showToast('success', $t('dash.layout.save_success'));
    } catch (err: unknown) {
      const message = err instanceof Error && err.message ? err.message : '';
      showToast('error', message || $t('dash.layout.save_error'));
    } finally {
      isSavingLayout = false;
    }
  }

  async function handleResetLayout() {
    if (isSavingLayout || (isDefaultSaved && isDefaultDraft)) return;
    layoutMutationSeq += 1;
    isSavingLayout = true;
    try {
      const next = await saveServerDashboardLayout(null);
      savedLayout = next;
      draftLayout = cloneDashboardLayout(next);
      await exitCustomizeMode();
      showToast('success', $t('dash.layout.reset_success'));
    } catch (err: unknown) {
      const message = err instanceof Error && err.message ? err.message : '';
      showToast('error', message || $t('dash.layout.save_error'));
    } finally {
      isSavingLayout = false;
    }
  }
</script>

<svelte:window onkeydown={handleCustomizeKeydown} />

{#snippet renderWidget(id: DashboardWidgetId)}
  {#if id === 'problems'}
    <DashboardProblems
      invalidConfig={shellTelemetry.systemStats?.invalid_config === true}
      diskFree={shellTelemetry.systemStats?.disk?.free ?? null}
      sslCertDays={shellTelemetry.systemStats?.ssl_cert_days ?? null}
      watchdogStatus={shellTelemetry.watchdogStatus}
      isWatchdogIncident={shellTelemetry.isWatchdogIncident}
      isResettingWatchdog={shellTelemetry.isResettingWatchdog}
      statusStale={shellTelemetry.statusError}
      isKernelCrashed={shellTelemetry.isKernelCrashed}
      isDiskLow={shellTelemetry.isDiskLow}
      isSSLExpiring={shellTelemetry.isSSLExpiring}
      nextStep={shellTelemetry.currentNextStep}
      nextStepKernelName={shellTelemetry.nextStepKernelName}
      pulseCoversStep={shellTelemetry.pulseCoversStep}
      setupActive={Boolean($wizardView?.card_visible || $wizardView?.auto_open)}
      onResetWatchdog={shellTelemetry.handleResetWatchdog}
      onRestartXkeen={shellTelemetry.restartXkeen}
      onMigrateMihomo={openCoreProfiles}
      {onSwitchTab}
    />
  {:else if id === 'services'}
    <Section title={$t('dash.service_status')}>
      {#snippet meta()}
        {#if shellTelemetry.watchdogBadge}
          <div class="dash-watchdog-meta" title={$t(shellTelemetry.watchdogBadge.hintKey)}>
            <span class="dash-watchdog-label">{$t('watchdog.section_title')}</span>
            <Badge variant="tag" tone={shellTelemetry.watchdogBadge.tone}>
              {$t(shellTelemetry.watchdogBadge.labelKey)}
            </Badge>
          </div>
        {/if}
      {/snippet}
      <ServiceStatusGroup
        serviceStatus={shellTelemetry.serviceStatus}
        capabilities={$capabilities}
        xkeenVersion={shellTelemetry.xkeenVersion}
        statusLoading={shellTelemetry.statusLoading}
        statusError={shellTelemetry.statusError}
        staleLabel={shellTelemetry.staleBadgeText}
        staleTitle={shellTelemetry.staleBadgeTitle}
        onRefresh={shellTelemetry.fetchLiveStatus}
        onShowMihomoMigrateModal={openCoreProfiles}
      />
    </Section>
  {:else if id === 'resources'}
    <SystemResourcesWidget
      systemStats={shellTelemetry.systemStats}
      sparklineData={shellTelemetry.sparklineData}
    />
  {:else if id === 'traffic'}
    <TrafficTelemetryWidget {onSwitchTab} />
  {:else if id === 'quick_actions'}
    <QuickActionsWidget />
  {:else if id === 'system_info'}
    <SystemInfoWidget
      systemStats={shellTelemetry.systemStats}
      version={shellTelemetry.version}
      panelVersion={shellTelemetry.panelVersion}
      xkeenState={shellTelemetry.xkeenStateValue}
      {onOpenAbout}
    />
  {/if}
{/snippet}

<div
  class="container"
  data-testid="dashboard-page"
  in:pageIn
  {@attach pullToRefresh(shellTelemetry.handleRefresh)}
>
  <!-- Page header -->
  <PageHeader title={$t('dash.title')} subtitle={$t('dash.welcome')}>
    <Button
      variant={isCustomizing ? 'primary' : 'secondary'}
      onclick={toggleCustomize}
      aria-pressed={isCustomizing}
      testid="dash-customize-btn"
    >
      <Icon name="settings" size={14} />
      {$t('dash.layout.customize_btn')}
    </Button>
    <Button
      variant="secondary"
      onclick={shellTelemetry.handleRefresh}
      loading={shellTelemetry.isRefreshing}
      disabled={shellTelemetry.isRefreshing}
      title={$t('app.refresh')}
    >
      <Icon name="refresh" size={14} />
      {$t('app.refresh')}
    </Button>
  </PageHeader>

  <DashboardPulse
    kernel={$activeKernelName ?? ''}
    kernelStatus={$activeKernelName === 'mihomo'
      ? shellTelemetry.serviceStatus.mihomo
      : $activeKernelName === 'xray'
        ? shellTelemetry.serviceStatus.xray
        : shellTelemetry.statusLoading
          ? 'loading'
          : 'not_installed'}
    xkeenInstalled={shellTelemetry.serviceStatus.xkeen !== 'not_installed'}
    problemCount={shellTelemetry.problemCount - (shellTelemetry.pulseCoversStep ? 1 : 0)}
    onShowProblems={scrollToProblems}
    {onSwitchTab}
  />

  <!-- Чек-лист первого запуска (149 D-27): карточка «Настроить VPN» для любого ядра по
       ответу сервера. До первого ответа, при сбое запроса, после «пройдено» и «Скрыть»
       card_visible нет, и не рисуется ничего -->
  {#if $wizardView?.card_visible}
    <SetupChecklistCard />
  {/if}

  <UpdateBanner />

  {#if isCustomizing}
    <div
      class="dash-customize-bar"
      role="region"
      aria-label={$t('dash.layout.region_aria')}
      data-testid="dash-customize-bar"
    >
      <p class="dash-customize-hint">{$t('dash.layout.bar_hint')}</p>
      <div class="dash-customize-actions">
        <Button
          variant="ghost"
          size="sm"
          onclick={handleResetLayout}
          disabled={isSavingLayout || (isDefaultSaved && isDefaultDraft)}
          testid="dash-layout-reset"
        >
          {$t('dash.layout.reset_btn')}
        </Button>
        <Button
          variant="secondary"
          size="sm"
          onclick={() => cancelCustomize()}
          disabled={isSavingLayout}
          testid="dash-layout-cancel"
        >
          {$t('dash.layout.cancel_btn')}
        </Button>
        <Button
          variant="primary"
          size="sm"
          onclick={handleSaveLayout}
          loading={isSavingLayout}
          testid="dash-layout-save"
        >
          {$t('dash.layout.save_btn')}
        </Button>
      </div>
    </div>

    <p class="sr-only" role="status">{reorderAnnouncement}</p>

    <div class="dashboard-edit-stack">
      {#each draftLayout.order as id, index (id)}
        {@const isCritical = CRITICAL_WIDGET_IDS.has(id)}
        {@const isHidden = !isCritical && draftLayout.hidden.includes(id)}
        <div class={['dash-edit-item', { 'is-hidden': isHidden }]} data-widget-id={id}>
          <div class="dash-edit-strip" data-testid="dash-widget-controls-{id}">
            <div class="dash-edit-meta">
              <span class="dash-edit-order">{index + 1}</span>
              <span class="dash-edit-title">{widgetTitle(id)}</span>
              {#if isHidden}
                <Badge variant="tag" tone="neutral">{$t('dash.layout.hidden_badge')}</Badge>
              {/if}
            </div>

            <div class="dash-edit-controls">
              {#if isCritical}
                <Badge variant="tag" tone="neutral">{$t('dash.layout.required_badge')}</Badge>
              {:else}
                <Checkbox
                  checked={!isHidden}
                  onchange={(e) => toggleWidgetVisible(id, e.currentTarget.checked)}
                  label={$t('dash.layout.show_widget')}
                  ariaLabel={$t('dash.layout.show_widget_aria', { widget: widgetTitle(id) })}
                  disabled={isSavingLayout}
                  testid="dash-widget-visible-{id}"
                />
              {/if}

              <div class="dash-edit-move-group">
                <Button
                  variant="secondary"
                  size="sm"
                  iconOnly
                  class="dash-move-btn"
                  disabled={isSavingLayout || index === 0}
                  onclick={() => moveWidget(id, -1)}
                  ariaLabel={$t('dash.layout.move_up_aria', { widget: widgetTitle(id) })}
                  title={$t('dash.layout.move_up_aria', { widget: widgetTitle(id) })}
                  testid="dash-widget-up-{id}"
                >
                  <Icon name="chevron-up" size={16} />
                </Button>
                <Button
                  variant="secondary"
                  size="sm"
                  iconOnly
                  class="dash-move-btn"
                  disabled={isSavingLayout || index === draftLayout.order.length - 1}
                  onclick={() => moveWidget(id, 1)}
                  ariaLabel={$t('dash.layout.move_down_aria', { widget: widgetTitle(id) })}
                  title={$t('dash.layout.move_down_aria', { widget: widgetTitle(id) })}
                  testid="dash-widget-down-{id}"
                >
                  <Icon name="chevron-down" size={16} />
                </Button>
              </div>
            </div>
          </div>

          {#if !isHidden}
            {#if id === 'problems' && !hasActiveProblems}
              <div class="dash-problems-empty-hint" data-testid="dash-problems-empty-hint">
                <Icon name="check" size={14} />
                <span>{$t('dash.layout.problems_empty_hint')}</span>
              </div>
            {:else}
              <div class="dash-edit-body">
                {@render renderWidget(id)}
              </div>
            {/if}
          {/if}
        </div>
      {/each}
    </div>
  {:else}
    {#if problemsFirst}
      {@render renderWidget('problems')}
    {/if}

    <!-- Dashboard 60/40 Layout Grid (DASH-01, DASH2-05) -->
    <div class="dashboard-grid-scope">
      <div class={['dashboard-layout-grid', { 'is-single': gridWidgets.length <= 1 }]}>
        <div class="dash-col-left">
          {#each leftWidgets as id (id)}
            <div class="dash-section" data-widget-id={id}>
              {@render renderWidget(id)}
            </div>
          {/each}
        </div>

        {#if rightWidgets.length > 0}
          <div class="dash-col-right">
            {#each rightWidgets as id (id)}
              <div class="dash-section" data-widget-id={id}>
                {@render renderWidget(id)}
              </div>
            {/each}
          </div>
        {/if}
      </div>
    </div>
  {/if}
</div>

<style>
  .dash-customize-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: var(--spacing-3) var(--spacing-4);
    padding: var(--spacing-3) var(--spacing-4);
    margin-bottom: var(--spacing-6);
    background: var(--accent-soft);
    border: 1px solid var(--accent-line);
    border-radius: var(--radius-md);
  }

  .dash-customize-hint {
    margin: 0;
    flex: 1 1 280px;
    min-width: 0;
    max-width: 68ch;
    font-size: var(--font-size-sm);
    line-height: var(--leading-normal);
    color: var(--fg-primary);
  }

  .dash-customize-actions {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: var(--spacing-2);
  }

  .dashboard-edit-stack {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-6);
  }

  .dash-edit-item {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-3);
    min-width: 0;
  }

  .dash-edit-strip {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: var(--spacing-2) var(--spacing-3);
    padding: var(--spacing-2) var(--spacing-3-5);
    background: var(--bg-elevated);
    border: 1px dashed var(--border-control);
    border-radius: var(--radius-md);
  }

  .dash-edit-item.is-hidden .dash-edit-strip {
    background: var(--bg-card);
  }

  .dash-edit-meta {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: var(--spacing-2);
    min-width: 0;
  }

  .dash-edit-order {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-width: 24px;
    height: 24px;
    padding: 0 var(--spacing-1-5);
    border-radius: var(--radius-sm);
    background: var(--surface-tint-strong);
    color: var(--fg-secondary);
    font-size: var(--font-size-xs);
    font-weight: 600;
    font-variant-numeric: tabular-nums;
  }

  .dash-edit-title {
    font-size: var(--font-size-base);
    font-weight: 600;
    color: var(--fg-primary);
  }

  .dash-edit-controls {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: var(--spacing-3);
    margin-left: auto;
  }

  .dash-edit-move-group {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
  }

  .dash-edit-move-group :global(.dash-move-btn) {
    --btn-h: 44px;
    min-width: 44px;
    min-height: 44px;
  }

  .dash-edit-body {
    min-width: 0;
  }

  .dash-edit-body > :global(.dash-alerts) {
    margin-bottom: 0;
  }

  .dash-problems-empty-hint {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    padding: var(--spacing-3) var(--spacing-4);
    border: 1px dashed var(--border);
    border-radius: var(--radius-md);
    background: var(--bg-card);
    color: var(--fg-secondary);
    font-size: var(--font-size-sm);
    line-height: var(--leading-normal);
  }

  /* Dashboard 60/40 Layout Grid (DASH-01) */
  /* Раскладка переключается по фактической ширине области контента
     (container query), а не по ширине окна браузера. Порог 940px:
     левой колонке нужно ~520px (виджеты используют minmax(180px,1fr)),
     правой — ~360px, плюс gap 24px. */
  .dashboard-grid-scope {
    container: dashgrid / inline-size;
  }

  .dashboard-layout-grid {
    display: grid;
    grid-template-columns: minmax(0, 1.4fr) minmax(0, 1fr);
    gap: var(--spacing-8) var(--spacing-6);
    align-items: start;
  }

  .dashboard-layout-grid.is-single {
    grid-template-columns: 1fr;
  }

  @container dashgrid (max-width: 940px) {
    .dashboard-layout-grid {
      grid-template-columns: 1fr;
      gap: var(--spacing-8);
    }
  }

  /* Fallback для движков без поддержки container queries: при окне
     <=1024px область контента заведомо уже 940px, оба правила совпадают. */
  @media (max-width: 1024px) {
    .dashboard-layout-grid {
      grid-template-columns: 1fr;
      gap: var(--spacing-8);
    }
  }

  /* Секции отделяются воздухом и заголовком, а не рамкой — отступ между ними больше. */
  .dash-col-left,
  .dash-col-right {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-8);
    min-width: 0;
  }

  .dash-section {
    width: 100%;
    min-width: 0;
  }

  .dash-section > :global(.dash-alerts) {
    margin-bottom: 0;
  }

  .dash-section:not(:has(*)) {
    display: none;
  }

  @media (max-width: 768px) {
    .dash-section:has(:global(.dash-alerts:not(:has(.problem-item:not(.in-pulse))))) {
      display: none;
    }

    .dash-customize-actions {
      width: 100%;
      justify-content: flex-end;
    }
  }

  .dash-watchdog-meta {
    display: flex;
    align-items: center;
    gap: var(--spacing-1-5);
  }

  .dash-watchdog-label {
    font-size: var(--font-size-xs);
    font-weight: 600;
    color: var(--fg-dim);
  }
</style>
