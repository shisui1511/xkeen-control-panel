<script lang="ts">
  import { onDestroy } from 'svelte';
  import { pageIn } from './lib/motion.svelte';
  import { t, currentLang } from './i18n';
  import { capabilities, showToast, isMihomo, activeKernelName } from './stores';
  import { serviceAction } from './lib/serviceControl';
  import { staleBadgeVisible, snapshotTimeLabel } from './lib/serviceStatus';
  import { xkeenState } from './lib/xkeenState';
  import { nextStep } from './lib/nextStep';
  import { anyKernelInstalled } from './lib/navCaps';
  import { constructorHash } from './lib/editorRoute';
  import { pullToRefresh } from './lib/gestures';
  import { wizardView } from './lib/configWizard';
  import {
    shellTelemetry,
    fetchLiveStatus,
    handleRefresh,
    handleResetWatchdog,
    scheduleLiveStatusRefresh,
    clearScheduledStatusRefresh
  } from './lib/shellTelemetry.svelte';
  import Button from './components/Button.svelte';
  import Icon from './lib/components/Icon.svelte';
  import PageHeader from './PageHeader.svelte';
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
  import SystemAboutModal from './components/dashboard/SystemAboutModal.svelte';

  let { onSwitchTab }: { onSwitchTab: (tab: string) => void } = $props();

  interface WatchdogBadgeConfig {
    cssClass: string;
    labelKey: string;
    hintKey: string;
  }

  const WATCHDOG_BADGES: Record<string, WatchdogBadgeConfig> = {
    armed: {
      cssClass: 'badge badge--tag badge-success',
      labelKey: 'watchdog.state_armed',
      hintKey: 'watchdog.state_armed_hint'
    },
    idle: {
      cssClass: 'badge badge--tag',
      labelKey: 'watchdog.state_idle',
      hintKey: 'watchdog.state_idle_hint'
    },
    degraded: {
      cssClass: 'badge badge--tag badge-danger',
      labelKey: 'watchdog.state_degraded',
      hintKey: 'watchdog.state_degraded_hint'
    },
    disarmed: {
      cssClass: 'badge badge--tag badge-warning',
      labelKey: 'watchdog.state_disarmed',
      hintKey: 'watchdog.state_disarmed_hint'
    }
  };

  let showAboutModal = $state(false);

  const xkeenStateValue = $derived(xkeenState($capabilities, shellTelemetry.svcSnapshot));

  // Возраст кэшированного статуса: бейдж «данные от HH:MM» только после порога
  const statusAgeSeconds = $derived(shellTelemetry.svcSnapshot?.age_seconds);
  const staleBadgeText = $derived(
    shellTelemetry.svcSnapshot &&
      staleBadgeVisible(shellTelemetry.svcSnapshot) &&
      statusAgeSeconds !== undefined
      ? $t('svc.status_stale', {
          time: snapshotTimeLabel(statusAgeSeconds, Date.now(), $currentLang)
        })
      : null
  );
  const staleBadgeTitle = $derived(
    statusAgeSeconds !== undefined
      ? $t('svc.status_stale_title', { seconds: String(statusAgeSeconds) })
      : ''
  );

  const isWatchdogIncident = $derived(
    shellTelemetry.watchdogStatus?.state === 'degraded' ||
      shellTelemetry.watchdogStatus?.state === 'disarmed'
  );

  const watchdogBadge = $derived(
    shellTelemetry.watchdogStatus?.state
      ? (WATCHDOG_BADGES[shellTelemetry.watchdogStatus.state] ?? null)
      : null
  );

  // Один следующий шаг для чистой системы (лестница). Пока capabilities не
  // загружены или статус неизвестен, шаг не выдаётся.
  const currentNextStep = $derived(
    $capabilities === null
      ? null
      : nextStep({
          xkeen: xkeenStateValue,
          kernelsInstalled: anyKernelInstalled($capabilities),
          configReady:
            shellTelemetry.preflightCache !== null &&
            shellTelemetry.preflightCache.kernel === $activeKernelName
              ? shellTelemetry.preflightCache.ready
              : null,
          isRunning: shellTelemetry.serviceStatus.xkeen === 'running'
        })
  );
  const nextStepKernelName = $derived($isMihomo ? 'Mihomo' : 'Xray');

  // Пустое имя (нет ядра, конфликт, ответа ещё не было) — «ядро упало» не показывается.
  const isKernelCrashed = $derived(
    shellTelemetry.serviceStatus.xkeen === 'running' &&
      (($activeKernelName === 'mihomo' &&
        (shellTelemetry.serviceStatus.mihomo === 'stopped' ||
          shellTelemetry.serviceStatus.mihomo === 'error')) ||
        ($activeKernelName === 'xray' &&
          (shellTelemetry.serviceStatus.xray === 'stopped' ||
            shellTelemetry.serviceStatus.xray === 'error')))
  );

  const isDiskLow = $derived(
    shellTelemetry.systemStats !== null &&
      shellTelemetry.systemStats.disk &&
      shellTelemetry.systemStats.disk.free < 10 * 1024 * 1024
  );

  const isSSLExpiring = $derived(
    shellTelemetry.systemStats !== null &&
      shellTelemetry.systemStats.ssl_cert_days >= 0 &&
      shellTelemetry.systemStats.ssl_cert_days < 7
  );

  const pulseKernelStatus = $derived.by(() => {
    if ($activeKernelName === 'mihomo') return shellTelemetry.serviceStatus.mihomo;
    if ($activeKernelName === 'xray') return shellTelemetry.serviceStatus.xray;
    return shellTelemetry.statusLoading ? 'loading' : 'not_installed';
  });

  const resolvedXkeenVersion = $derived(
    shellTelemetry.versionStatus === 'ready' ? shellTelemetry.version : ''
  );

  const displayVersion = $derived(
    shellTelemetry.versionStatus === 'ready'
      ? shellTelemetry.version
      : $t(shellTelemetry.versionStatus === 'error' ? 'app.error' : 'app.loading')
  );

  const displayPanelVersion = $derived(
    shellTelemetry.versionStatus === 'ready'
      ? shellTelemetry.panelVersion
      : $t(shellTelemetry.versionStatus === 'error' ? 'app.error' : 'app.loading')
  );

  function buildSparklinePath(values: number[]): { line: string; fill: string } | null {
    if (values.length < 2) return null;
    const w = 200;
    const h = 42;
    // Headroom above the peak so the highest sample never glues to the top edge.
    const max = Math.max(...values, 0.01) * 1.15;
    const pts = values.map((v, i) => {
      const x = (i / (values.length - 1)) * w;
      const y = h - 4 - (v / max) * (h - 10);
      return `${x.toFixed(1)},${y.toFixed(1)}`;
    });
    const line = `M${pts.join(' L')}`;
    const fill = `${line} L${w},${h} L0,${h} Z`;
    return { line, fill };
  }

  const sparklineData = $derived(buildSparklinePath(shellTelemetry.loadHistory));

  // Число замечаний для «пульта» на телефоне — те же условия, что у панели проблем
  const problemCount = $derived(
    [
      shellTelemetry.systemStats?.invalid_config,
      currentNextStep !== null,
      $capabilities !== null &&
        !$capabilities?.mihomo?.api_reachable &&
        $capabilities?.mihomo?.process_running,
      $capabilities !== null && $capabilities?.mihomo?.is_insecure_lan,
      isKernelCrashed,
      isDiskLow,
      isSSLExpiring,
      isWatchdogIncident
    ].filter(Boolean).length
  );

  // Шаг «установить XKeen / ядро / запустить» на телефоне уже назван «пультом» вместе с кнопкой
  // перехода в «Сервисы»: в списке замечаний ниже он не повторяется и не входит в счётчик
  const pulseCoversStep = $derived(
    currentNextStep === 'install_xkeen' ||
      currentNextStep === 'install_kernel' ||
      currentNextStep === 'start'
  );

  function scrollToProblems() {
    document.querySelector('.dash-alerts')?.scrollIntoView({ behavior: 'smooth', block: 'start' });
  }

  // Сокет управления Mihomo настраивается в профиле ядра: карточка «Профили» вкладки
  // секций ядер раздела «Конфигурация»
  function openCoreProfiles() {
    window.location.hash = constructorHash();
  }

  async function restartXkeen() {
    try {
      await serviceAction('restart');
      showToast('success', $t('app.restart') + ' XKeen...');
      scheduleLiveStatusRefresh(3000);
    } catch (e: unknown) {
      const err = e as { status?: number; message?: string } | null;
      if (err?.status === 401) return;
      showToast('error', err?.message || $t('app.error'));
    }
  }

  onDestroy(() => {
    clearScheduledStatusRefresh();
  });
</script>

<div
  class="container"
  data-testid="dashboard-page"
  in:pageIn
  {@attach pullToRefresh(handleRefresh)}
>
  <!-- Page header -->
  <PageHeader title={$t('dash.title')} subtitle={$t('dash.welcome')}>
    <Button
      variant="secondary"
      onclick={handleRefresh}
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
    kernelStatus={pulseKernelStatus}
    xkeenInstalled={shellTelemetry.serviceStatus.xkeen !== 'not_installed'}
    problemCount={problemCount - (pulseCoversStep ? 1 : 0)}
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

  <DashboardProblems
    invalidConfig={shellTelemetry.systemStats?.invalid_config === true}
    diskFree={shellTelemetry.systemStats?.disk?.free ?? null}
    sslCertDays={shellTelemetry.systemStats?.ssl_cert_days ?? null}
    watchdogStatus={shellTelemetry.watchdogStatus}
    {isWatchdogIncident}
    isResettingWatchdog={shellTelemetry.isResettingWatchdog}
    statusStale={shellTelemetry.statusError}
    {isKernelCrashed}
    {isDiskLow}
    {isSSLExpiring}
    nextStep={currentNextStep}
    {nextStepKernelName}
    {pulseCoversStep}
    onResetWatchdog={handleResetWatchdog}
    onRestartXkeen={restartXkeen}
    onMigrateMihomo={openCoreProfiles}
    {onSwitchTab}
  />

  <!-- Live Service Status cards (DASH-03) -->
  <!-- Dashboard 60/40 Layout Grid (DASH-01) -->
  <div class="dashboard-grid-scope">
    <div class="dashboard-layout-grid">
      <!-- Left Column (60%): Service Status, System Resources, Traffic Telemetry -->
      <div class="dash-col-left">
        <!-- Service Status Group (DASH-03) -->
        <div class="dash-section">
          <Section title={$t('dash.service_status')}>
            {#snippet meta()}
              {#if watchdogBadge}
                <div class="dash-watchdog-row" title={$t(watchdogBadge.hintKey)}>
                  <span class="dash-watchdog-label">{$t('watchdog.section_title')}</span>
                  <span class={watchdogBadge.cssClass}>{$t(watchdogBadge.labelKey)}</span>
                </div>
              {/if}
            {/snippet}
            <ServiceStatusGroup
              serviceStatus={shellTelemetry.serviceStatus}
              capabilities={$capabilities}
              xkeenVersion={resolvedXkeenVersion}
              statusLoading={shellTelemetry.statusLoading}
              statusError={shellTelemetry.statusError}
              staleLabel={staleBadgeText}
              staleTitle={staleBadgeTitle}
              onRefresh={fetchLiveStatus}
              onShowMihomoMigrateModal={openCoreProfiles}
            />
          </Section>
        </div>

        <!-- System Resources (DASH-01, DASH-04) -->
        <div class="dash-section">
          <SystemResourcesWidget
            systemStats={shellTelemetry.systemStats}
            loadHistory={shellTelemetry.loadHistory}
            {sparklineData}
          />
        </div>

        <!-- Traffic & Network Telemetry (DASH-01) -->
        <div class="dash-section">
          <TrafficTelemetryWidget {onSwitchTab} />
        </div>
      </div>

      <!-- Right Column (40%): Quick Actions, System Info -->
      <div class="dash-col-right">
        <!-- Quick Actions (DASH-02) -->
        <div class="dash-section">
          <QuickActionsWidget {onSwitchTab} />
        </div>

        <!-- System Info (DASH-04, D-08) -->
        <div class="dash-section">
          <SystemInfoWidget
            systemStats={shellTelemetry.systemStats}
            version={displayVersion}
            panelVersion={displayPanelVersion}
            statsLastFetched={shellTelemetry.statsLastFetched}
            xkeenState={xkeenStateValue}
            onOpenAbout={() => (showAboutModal = true)}
          />
        </div>
      </div>
    </div>
  </div>
</div>

<SystemAboutModal
  open={showAboutModal}
  onclose={() => (showAboutModal = false)}
  systemStats={shellTelemetry.systemStats}
  panelVersion={displayPanelVersion}
/>

<style>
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

  /* D-13: Адаптивная раскладка для сверхшироких экранов (>2400px / 4K/8K) */
  @container dashgrid (min-width: 2400px) {
    .dashboard-layout-grid {
      grid-template-columns: repeat(auto-fit, minmax(min(100%, 340px), 1fr));
    }
  }

  @media (min-width: 2401px) {
    .dashboard-layout-grid {
      grid-template-columns: repeat(auto-fit, minmax(min(100%, 340px), 1fr));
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

  .dash-watchdog-row {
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
