<script lang="ts">
  import { pullToRefresh } from './lib/gestures';
  import { onMount, untrack } from 'svelte';
  import { t, currentLang, pluralize } from './i18n';
  import {
    showToast,
    fetchCapabilities,
    showConfirm,
    isKernelChecking,
    capabilities,
    runningKernels,
    activeKernelName,
    isConflict,
    lockNav,
    mihomoOfflineReason
  } from './stores';
  import { anyKernelInstalled } from './lib/navCaps';
  import { usePoller } from './lib/poller';
  import Skeleton from './components/Skeleton.svelte';
  import Button from './components/Button.svelte';
  import PageHeader from './PageHeader.svelte';
  import StatusBadge from './components/StatusBadge.svelte';
  import SegmentedControl from './components/SegmentedControl.svelte';
  import EmptyState from './components/EmptyState.svelte';
  import Section from './components/Section.svelte';
  import { apiFetch } from './lib/api';
  import { requestKernelInstall, fetchKernelInstallStatus } from './lib/kernelInstall';
  import {
    isTransitionalStatus,
    failureMessage,
    formatKernelVersion,
    kernelBadge,
    showInstallStable,
    stageLabelKey,
    resultMessage,
    rollbackVisible,
    rollbackLabel,
    type KernelLike
  } from './lib/kernelView';
  import {
    parseServiceStatus,
    staleBadgeVisible,
    snapshotTimeLabel,
    isColdUnknown
  } from './lib/serviceStatus';
  import {
    serviceAction,
    switchKernel as switchKernelClient,
    notifySwitchOutcome,
    type KernelName
  } from './lib/serviceControl';
  import { kernelLabel } from './lib/kernelState';
  import { constructorHash, editorHash } from './lib/editorRoute';
  import XKeenSettingsCard from './components/xkeen/XKeenSettingsCard.svelte';
  import XKeenInstallCard from './components/xkeen/XKeenInstallCard.svelte';
  import Icon from './lib/components/Icon.svelte';

  let { onSwitchTab = () => {} }: { onSwitchTab?: (tab: string) => void } = $props();

  interface Kernel extends KernelLike {
    name: string;
    display_name: string;
    binary_path: string;
    current_version: string;
    latest_version: string;
    has_update: boolean;
    has_backup?: boolean;
    channel: string;
    status: string;
    process_status: string;
    message: string;
    pid?: number;
    uptime?: string;
    api_addr?: string;
  }

  interface XKeenStatusInfo {
    isRunning: boolean;
    pid: number;
    uptime: string;
    binaryPath: string;
    raw: string;
  }

  let xkeenInfo = $state<XKeenStatusInfo>({
    isRunning: false,
    pid: 0,
    uptime: '',
    binaryPath: '',
    raw: ''
  });

  let xkeenStatus = $state('');
  // Возраст кэша статуса XKeen (null — свежий или неизвестен) и «холодный» кэш,
  // когда состояние ещё не определено: не выдаём его за «остановлено»
  let statusAgeSeconds = $state<number | null>(null);
  let statusCold = $state(false);
  const staleBadge = $derived(
    statusAgeSeconds !== null &&
      staleBadgeVisible({ is_running: false, stale: true, age_seconds: statusAgeSeconds })
  );
  const staleTimeLabel = $derived(
    statusAgeSeconds === null ? '' : snapshotTimeLabel(statusAgeSeconds, Date.now(), $currentLang)
  );
  // null — статус ещё не получен: карточку установки не показываем заранее
  let xkeenInstalled = $state<boolean | null>(null);
  // Окно установщика открыто: бинарник xkeen появляется до конца установки,
  // и без этого флага карточка с терминалом пропадала посреди `xkeen -i`
  let xkeenInstallOpen = $state(false);
  let xkeenInstallerAvailable = $state(false);
  // XKeen распакован, но `xkeen -i` не дошёл до конца — установщик нужен снова
  let xkeenSetupIncomplete = $state(false);
  let actionLoading = $state<Record<string, boolean>>({});
  let pendingRestartKernel = $state<string | null>(null);
  let fileInputRefs: Record<string, HTMLInputElement | null> = {};

  let kernels = $state<Kernel[]>([]);
  let kernelsLoaded = $state(false);
  const statusTimeouts: Record<string, ReturnType<typeof setTimeout>> = {};

  // Restart log
  interface RestartLogEntry {
    timestamp: number;
    action: string;
    success: boolean;
    exit_code: number;
    output: string;
  }
  let restartLog = $state<RestartLogEntry[]>([]);
  let restartLogExpanded = $state(false);

  // Watchdog status
  interface WatchdogStatus {
    state: string;
    consecutive_failures: number;
    disarm_attempts: number;
    last_disarm_error: string;
    interception_active: boolean;
    interception_family: string;
    next_attempt_at: number;
    degraded_at: number;
  }

  let watchdogStatus = $state<WatchdogStatus | null>(null);
  let isResettingWatchdog = $state(false);
  let statusLoaded = $state(false);
  let statusPollError = $state(false);

  // Соответствие состояния watchdog и варианта StatusBadge задано таблицей
  // явно (T-120-24): деградация не должна визуально сливаться со штатной
  // работой или с намеренной остановкой — каждое состояние сопоставлено
  // варианту один к одному, а не выведено из произвольной строки.
  const watchdogBadge = $derived.by(() => {
    if (!watchdogStatus?.state) return null;
    switch (watchdogStatus.state) {
      case 'armed':
        return { variant: 'running' as const, labelKey: 'watchdog.state_armed' };
      case 'idle':
        return { variant: 'idle' as const, labelKey: 'watchdog.state_idle' };
      case 'degraded':
        return { variant: 'stopped' as const, labelKey: 'watchdog.state_degraded' };
      case 'disarmed':
        return { variant: 'warning' as const, labelKey: 'watchdog.state_disarmed' };
      default:
        return null;
    }
  });

  async function handleResetWatchdog() {
    if (isResettingWatchdog) return;
    isResettingWatchdog = true;
    try {
      const res = await apiFetch('/api/service/watchdog/reset', { method: 'POST' });
      if (!res.ok) {
        let errMessage = '';
        try {
          const errData = await res.json();
          errMessage = errData?.error || errData?.message || '';
        } catch (_) {
          errMessage = await res.text().catch(() => '');
        }
        showToast('error', $t('watchdog.reset_failed', { error: errMessage || res.statusText }));
        return;
      }
      await fetchStatus();
    } catch (e: any) {
      if (e?.status === 401) return;
      showToast('error', $t('watchdog.reset_failed', { error: e?.message || $t('app.error') }));
    } finally {
      isResettingWatchdog = false;
    }
  }

  async function fetchRestartLog() {
    try {
      const res = await apiFetch('/api/service/restart-log');
      if (res.ok) {
        const json = await res.json();
        restartLog = Array.isArray(json) ? json : Array.isArray(json?.data) ? json.data : [];
      }
    } catch (e: any) {
      if (e?.status === 401) return;
    }
  }

  // Backend reports a missing core as the literal "not installed".
  function kernelVersion(v: string | undefined): string {
    if (!v || v === 'not installed') return '';
    const bare = v.replace(/^v/, '');
    // Плавающая сборка (alpha-<sha>) — без префикса v
    return /^\d/.test(bare) ? `v${bare}` : bare;
  }

  // Подсказка под строкой ядра: причина неудачи с известным error_kind — переводом,
  // прочие ошибки — как есть. Итог завершённой операции (status done)
  // показывается отдельно по коду result_kind, английский message бэкенда
  // пользователю не выводится
  function kernelHint(k: Kernel): string {
    const failure = failureMessage(k);
    if (failure) return $t(failure.key, failure.params).trim();
    if (k.status === 'idle' && k.message.startsWith('No prerelease found'))
      return $t('svc.kernel_no_prerelease');
    return k.message;
  }

  function kernelInstalled(v: string | undefined, name: 'mihomo' | 'xray'): boolean {
    return !!kernelVersion(v) || !!$capabilities?.kernels?.[name]?.installed;
  }

  function formatAction(action: string): string {
    const map: Record<string, string> = {
      start: $t('svc.log_action_start'),
      stop: $t('svc.log_action_stop'),
      restart: $t('svc.log_action_restart'),
      watchdog_reset: $t('svc.log_action_watchdog_reset'),
      watchdog_rearm: $t('svc.log_action_watchdog_rearm')
    };
    if (action.startsWith('switch_kernel:')) {
      return $t('svc.log_action_switch') + ' ' + action.split(':')[1];
    }
    if (action.startsWith('stop_kernel:')) {
      return $t('svc.log_action_stop_kernel') + ' ' + kernelLabel(action.split(':')[1]);
    }
    return map[action] ?? action;
  }

  function formatTs(ts: number): string {
    return new Date(ts * 1000).toLocaleString();
  }

  let refreshingStatus = $state(false);

  async function handleRefreshStatus() {
    if (refreshingStatus) return;
    refreshingStatus = true;
    try {
      await fetchStatus();
      await fetchKernels();
      await fetchRestartLog();
    } finally {
      refreshingStatus = false;
    }
  }

  async function fetchStatus(signal?: AbortSignal) {
    try {
      const res = await apiFetch('/api/service/status', { signal });
      if (res.ok) {
        statusPollError = false;
        const text = await res.text();
        try {
          const d = parseServiceStatus(JSON.parse(text));
          if (d) {
            if (d.watchdog !== undefined) {
              watchdogStatus = d.watchdog as WatchdogStatus;
            }
            if (typeof d.xkeen_installed === 'boolean') {
              xkeenInstalled = d.xkeen_installed;
            }
            xkeenInstallerAvailable = d.xkeen_installer_available === true;
            xkeenSetupIncomplete = d.xkeen_setup_incomplete === true;
            statusAgeSeconds = typeof d.age_seconds === 'number' ? d.age_seconds : null;
            statusCold = isColdUnknown(d);
            xkeenInfo = {
              isRunning: d.is_running,
              pid: d.pid || 0,
              uptime: d.uptime || '',
              binaryPath: d.binary_path || '',
              raw: d.raw || ''
            };

            const lower = xkeenInfo.raw.toLowerCase();
            if (statusCold && !d.is_running) {
              xkeenStatus = $t('kernel.status.unknown');
            } else if (
              /[\u043D][\u0435]\s*[\u0437][\u0430][\u043F][\u0443][\u0449][\u0435][\u043D]/.test(
                lower
              ) ||
              lower.includes('not running')
            ) {
              xkeenStatus = $t('svc.kernel_not_selected');
            } else {
              xkeenStatus = xkeenInfo.raw;
            }
          } else {
            parseRawText(text);
          }
        } catch (_) {
          parseRawText(text);
        }
      } else {
        statusPollError = true;
        xkeenStatus = $t('app.error');
        xkeenInfo = {
          isRunning: false,
          pid: 0,
          uptime: '',
          binaryPath: '',
          raw: $t('app.error')
        };
      }
    } catch (e: any) {
      if (e?.name === 'AbortError') return;
      if (e?.status === 401) return;
      statusPollError = true;
      xkeenStatus = $t('app.unavailable');
      xkeenInfo = {
        isRunning: false,
        pid: 0,
        uptime: '',
        binaryPath: '',
        raw: $t('app.unavailable')
      };
      throw e;
    } finally {
      statusLoaded = true;
    }
  }

  function parseRawText(text: string) {
    const lower = text.toLowerCase();
    const isRunning =
      lower.includes('running') ||
      /[\u0437][\u0430][\u043F][\u0443][\u0449][\u0435][\u043D]/.test(lower);
    xkeenInfo = {
      isRunning: isRunning,
      pid: 0,
      uptime: '',
      binaryPath: '',
      raw: text
    };
    if (
      /[\u043D][\u0435]\s*[\u0437][\u0430][\u043F][\u0443][\u0449][\u0435][\u043D]/.test(lower) ||
      lower.includes('not running')
    ) {
      xkeenStatus = $t('svc.kernel_not_selected');
    } else {
      xkeenStatus = text;
    }
  }

  async function fetchKernels(signal?: AbortSignal) {
    try {
      const res = await apiFetch('/api/kernels', { signal });
      if (res.ok) {
        const envelope = await res.json();
        if (channelChanging) return;
        const list = Array.isArray(envelope)
          ? envelope
          : Array.isArray(envelope?.data)
            ? envelope.data
            : [];
        // Ядро с ещё не подтверждённым запуском установки сохраняет оптимистичное
        // состояние: устаревший ответ списка не должен сбросить «Старт…»
        kernels = list.map((k: Kernel) =>
          installStarting[k.name] ? (kernels.find((o) => o.name === k.name) ?? k) : k
        );
        // Опрос статуса нужен только пока операция идёт: done и failed
        // остаются на сервере навсегда и раньше зацикливали запросы
        kernels.forEach((k: (typeof kernels)[0]) => {
          if (isTransitionalStatus(k.status) && !statusTimeouts[k.name]) {
            // Страница открылась во время идущей установки: меню тоже замораживаем
            if (k.status !== 'checking') holdNavLock(k.name);
            startPolling(k.name);
          }
        });
      }
    } catch (e: any) {
      if (e?.name === 'AbortError') return;
      if (e?.status === 401) return;
      throw e;
    } finally {
      kernelsLoaded = true;
    }
  }

  // Тексты 409 гейта уже переведены клиентом (у ошибки есть code), прочие — с префиксом
  function actionErrorText(e: any): string {
    return e?.code ? e.message : `${$t('svc.action_error')}: ${e?.message ?? ''}`;
  }

  async function controlService(action: 'start' | 'stop' | 'restart') {
    if (action === 'start' && startBlockedReason) return;
    // Запуск и перезапуск при двух ядрах сервер всё равно отклонит (409); остановка доступна
    if (action !== 'stop' && $isConflict) return;
    isKernelChecking.set(false);
    const key = `xkeen-${action}`;
    actionLoading[key] = true;
    try {
      // Предупреждение Preflight о Mihomo без API: тост после успешного запуска
      let noApiWarning = false;
      if (action === 'start') {
        // Pre-flight check: determine kernel to validate
        const kernel = $activeKernelName || 'xray';
        try {
          const pfRes = await apiFetch(`/api/config/preflight?kernel=${kernel}`, {
            signal: AbortSignal.timeout(3000)
          });
          if (pfRes.ok) {
            const pfBody = await pfRes.json();
            const data = pfBody.data ?? pfBody;
            noApiWarning =
              kernel === 'mihomo' &&
              Array.isArray(data.warnings) &&
              data.warnings.some((w: { code?: string }) => w?.code === 'no_external_controller');
            if (Array.isArray(data.errors) && data.errors.length > 0) {
              const errList = data.errors
                .map((e: { message?: string; code?: string }) => e.message || e.code || '')
                .join('\n• ');
              const message = `${$t('svc.preflight_error_body')}\n• ${errList}`;
              const proceed = await showConfirm(
                $t('svc.preflight_error_title'),
                message,
                $t('svc.preflight_start_anyway'),
                $t('svc.preflight_fix')
              );
              if (!proceed) {
                window.location.hash = editorHash();
                actionLoading[key] = false;
                return;
              }
            }
          }
        } catch (_) {
          // Network/timeout error — fall through to silent start
        }
      }
      await serviceAction(action);
      if (noApiWarning) showToast('warning', $t('svc.mihomo_started_no_api'), 8000);
      await fetchStatus();
      await fetchKernels();
      await fetchCapabilities();
      fetchRestartLog();
    } catch (e: any) {
      if (e?.status === 401) return;
      showToast('error', actionErrorText(e));
      fetchRestartLog();
    } finally {
      actionLoading[key] = false;
    }
  }

  async function handleSwitchKernel(target: KernelName) {
    if (cardsLocked || target === activeKernel) return;
    const confirmed = await showConfirm(
      $t('svc.switch_confirm_title'),
      $t('svc.switch_confirm_msg', { from: activeKernel.toUpperCase(), to: target.toUpperCase() }),
      $t('svc.make_active'),
      $t('app.cancel')
    );
    if (!confirmed) return;
    await switchKernel(target);
  }

  // Ядро, которое после переключения не остановилось (old_still_running): бейдж
  // «Не остановлено» держится, пока capabilities показывают его запущенным
  let notStoppedKernel = $state<string | null>(null);
  // Прежнее ядро на время переключения — для подписи ожидания
  let switchingFrom = $state('');

  // Бейдж снимается, как только ядро пропало из списка запущенных, и не возвращается,
  // если оно потом запустится снова: подписка на стор — внешняя синхронизация, запись
  // состояния идёт из её колбэка
  function dropNotStoppedKernel(running: string[]) {
    if (notStoppedKernel && !running.includes(notStoppedKernel)) {
      notStoppedKernel = null;
    }
  }

  async function switchKernel(kernel: KernelName) {
    isKernelChecking.set(false);
    switchingFrom = activeKernel;
    switchingKernelTo = kernel;
    actionLoading[`switch-${kernel}`] = true;
    try {
      const result = await switchKernelClient(kernel);
      notifySwitchOutcome(result);
      await Promise.allSettled([
        fetchStatus(),
        fetchKernels(),
        fetchCapabilities(),
        fetchRestartLog()
      ]);
      // Бейдж ставится после перечитывания capabilities: иначе подписка выше сняла бы его
      // по ещё не обновлённому списку запущенных ядер
      notStoppedKernel =
        result.outcome === 'old_still_running' && $runningKernels.includes(result.old as KernelName)
          ? result.old
          : null;
    } catch (e: any) {
      if (e?.status === 401) return;
      showToast('error', actionErrorText(e));
      fetchRestartLog();
    } finally {
      actionLoading[`switch-${kernel}`] = false;
      switchingKernelTo = null;
    }
  }

  // Идущая установка (downloading/installing) не перезаписывается «проверяем…»:
  // карточка сохраняет этап, а замок меню и кнопка установки остаются на месте
  function isInstalling(k: { status?: string } | undefined): boolean {
    return !!k && isTransitionalStatus(k.status) && k.status !== 'checking';
  }

  async function checkKernelUpdate(name: string) {
    if (isInstalling(kernels.find((k) => k.name === name))) return;
    isKernelChecking.set(true);
    const idx = kernels.findIndex((k) => k.name === name);
    if (idx >= 0) {
      kernels[idx] = { ...kernels[idx], status: 'checking' };
      kernels = [...kernels];
    }
    try {
      const res = await apiFetch(`/api/kernels/${name}/check`, {
        method: 'POST'
      });
      if (!res.ok) {
        throw new Error(await res.text());
      }
      startPolling(name);
    } catch (e: any) {
      if (e?.status === 401) return;
      showToast('error', `${$t('svc.action_error')}: ${e.message || e}`);
      const idx = kernels.findIndex((k) => k.name === name);
      if (idx >= 0) {
        kernels[idx] = { ...kernels[idx], status: 'idle' };
        kernels = [...kernels];
      }
    }
  }

  // Замок бокового меню на время установки ядра: пока идёт скачивание и замена,
  // меню не перестраивается; после снятия последнего замка оно обновляется один раз.
  // Проверка обновлений (checking) замок не берёт.
  const navUnlocks: Record<string, () => void> = {};

  function holdNavLock(name: string) {
    if (!navUnlocks[name]) navUnlocks[name] = lockNav();
  }

  function releaseNavLock(name: string) {
    const unlock = navUnlocks[name];
    if (!unlock) return;
    delete navUnlocks[name];
    unlock();
  }

  // Ядра, у которых POST install отправлен, но ответа ещё нет
  const installStarting: Record<string, boolean> = {};
  // Ядро → «вид:версия» итога, о котором уже показан тост (защита от повтора)
  const lastToastedResult: Record<string, string> = {};

  async function installKernel(name: string) {
    // Оптимистичный старт: кнопка показывает «Старт…» сразу, до ответа POST;
    // прежняя запись сохраняется для возврата при ошибке
    const idx = kernels.findIndex((k) => k.name === name);
    const previous = idx >= 0 ? kernels[idx] : null;
    if (idx >= 0) {
      kernels[idx] = {
        ...kernels[idx],
        status: 'downloading',
        stage: 'starting',
        result_kind: undefined,
        result_version: undefined
      };
      kernels = [...kernels];
    }
    delete lastToastedResult[name];
    installStarting[name] = true;
    holdNavLock(name);
    try {
      // Имена ядер приходят из списка /api/kernels: только xray и mihomo
      await requestKernelInstall(name as KernelName);
      delete installStarting[name];
      startPolling(name);
    } catch (e: any) {
      delete installStarting[name];
      releaseNavLock(name);
      const at = kernels.findIndex((k) => k.name === name);
      if (at >= 0 && previous) {
        kernels[at] = previous;
        kernels = [...kernels];
      }
      if (e?.status === 401) return;
      showToast('error', `${$t('svc.action_error')}: ${e.message || e}`);
    }
  }

  async function rollbackKernel(name: string) {
    const displayName = name === 'xray' ? 'Xray' : 'Mihomo';
    const confirmed = await showConfirm({
      title: $t('settings.rollback_confirm_title'),
      message: $t('svc.rollback_confirm_msg', { name: displayName }),
      confirmLabel: $t('settings.rollback'),
      cancelLabel: $t('app.cancel'),
      variant: 'warning'
    });
    if (!confirmed) {
      return;
    }
    actionLoading[`rollback-${name}`] = true;
    try {
      const res = await apiFetch(`/api/kernels/${name}/rollback`, {
        method: 'POST'
      });
      if (!res.ok) {
        throw new Error(await res.text());
      }
      showToast('success', $t('svc.rollback_success', { name: displayName }));
      await fetchKernels();
      if (activeKernel === name && isRunning) {
        pendingRestartKernel = name;
      }
    } catch (e: any) {
      if (e?.status === 401) return;
      showToast('error', `${$t('svc.action_error')}: ${e.message || e}`);
    } finally {
      actionLoading[`rollback-${name}`] = false;
    }
  }

  async function handleUploadSelected(name: string, event: Event) {
    const target = event.target as HTMLInputElement;
    const file = target?.files?.[0];
    if (!file) return;
    target.value = '';

    const displayName = name === 'xray' ? 'Xray' : 'Mihomo';
    actionLoading[`upload-${name}`] = true;
    try {
      const formData = new FormData();
      formData.append('file', file);
      const res = await apiFetch(`/api/kernels/${name}/upload`, {
        method: 'POST',
        body: formData
      });
      if (!res.ok) {
        throw new Error(await res.text());
      }
      showToast('success', $t('svc.upload_success', { name: displayName }));
      await fetchKernels();
      if (activeKernel === name && isRunning) {
        pendingRestartKernel = name;
      }
    } catch (e: any) {
      if (e?.status === 401) return;
      showToast('error', `${$t('svc.upload_error')}: ${e.message || e}`);
    } finally {
      actionLoading[`upload-${name}`] = false;
    }
  }

  // Возвращает состояние ядра из ответа бэкенда (он сам перепроверяет релиз
  // на новом канале); 'busy' — ядро занято установкой (409), канал не изменён;
  // null, если запрос не удался либо ответ старого формата без kernel — тогда
  // вызывающий перечитывает список ядер один раз, когда оба запроса
  // завершились (раньше тянул по запросу на каждое ядро).
  async function setKernelChannel(name: string, channel: string): Promise<Kernel | 'busy' | null> {
    try {
      const res = await apiFetch(`/api/kernels/${name}/channel`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ channel })
      });
      if (res.status === 409) {
        showToast('warning', $t('svc.channel_busy', { name: name === 'xray' ? 'Xray' : 'Mihomo' }));
        return 'busy';
      }
      if (!res.ok) {
        throw new Error(await res.text());
      }
      const envelope = await res.json().catch(() => null);
      const kernel = envelope?.data?.kernel;
      return kernel && typeof kernel === 'object' && kernel.name === name ? kernel : null;
    } catch (e: any) {
      if (e?.status === 401) return null;
      showToast('error', `${$t('svc.channel_error')} (${name}): ${e.message || e}`);
      return null;
    }
  }

  // Пока идёт смена канала, опрос списка не перетирает карточки «проверяем…»
  let channelChanging = false;

  async function changeChannel(channel: string) {
    channelChanging = true;
    try {
      // Старый статус («актуально» на прежнем канале) вводит в заблуждение:
      // свободные карточки сразу показывают «проверяем…» до ответа бэкенда.
      // Ядро с идущей установкой не трогаем: иначе UI выдаст установку за
      // завершённую, снимет замок меню и включит кнопку «Установить»
      kernels = kernels.map((k) =>
        isInstalling(k)
          ? k
          : {
              ...k,
              status: 'checking',
              latest_version: '',
              has_update: false,
              ahead_of_latest: false,
              message: ''
            }
      );
      const names = ['xray', 'mihomo'];
      const results = await Promise.all(names.map((n) => setKernelChannel(n, channel)));
      const answered = results.filter((k): k is Kernel => k !== null && k !== 'busy');
      // Занятое ядро (409) сохраняет карточку как есть и ответом считается;
      // его состояние ведёт опрос установки
      const complete = results.every((k) => k !== null);
      const merged = complete && kernels.length > 0;
      if (merged) {
        kernels = kernels.map((k) => answered.find((a) => a.name === k.name) ?? k);
      }
      // Ядро, которому 409 пришёл на «проверяем…» (установка началась только
      // что), вернётся к серверному состоянию через перечитывание списка
      const staleChecking = results.some(
        (r, i) => r === 'busy' && kernels.find((k) => k.name === names[i])?.status === 'checking'
      );
      channelChanging = false;
      if (!merged || staleChecking) await fetchKernels();
    } finally {
      channelChanging = false;
    }
  }

  async function installStable(name: 'xray' | 'mihomo') {
    const k = name === 'xray' ? xray : mihomo;
    if (!k) return;
    const displayName = name === 'xray' ? 'Xray' : 'Mihomo';
    const version = formatKernelVersion(k.latest_version);
    const ok = await showConfirm({
      title: $t('svc.install_stable_confirm_title', { name: displayName }),
      message: $t('svc.install_stable_confirm_msg', {
        current: formatKernelVersion(k.current_version),
        version
      }),
      confirmLabel: $t('svc.install_stable_confirm', { version }),
      variant: 'warning'
    });
    if (ok) await installKernel(name);
  }

  function checkIfFinishedChecking() {
    const isAnyChecking =
      Object.keys(statusTimeouts).length > 0 || kernels.some((k) => k.status === 'checking');
    if (!isAnyChecking) {
      isKernelChecking.set(false);
    }
  }

  // Итог для строки ядра: по коду result_kind; ответ без кода (status done,
  // прежний формат) — «Установлено: vX», английский message не показывается
  function kernelResult(k: Kernel) {
    return (
      resultMessage(k) ??
      (k.status === 'done'
        ? { key: 'svc.kernel_installed', params: { version: kernelVersion(k.current_version) } }
        : null)
    );
  }

  // Один тост успеха на итог операции: тот же переведённый текст, что под строкой ядра
  function toastKernelResult(k: Kernel) {
    const r = resultMessage(k);
    if (!r) return;
    const key = `${k.result_kind}:${k.result_version ?? ''}`;
    if (lastToastedResult[k.name] === key) return;
    lastToastedResult[k.name] = key;
    showToast('success', $t(r.key, r.params));
  }

  async function fetchKernelStatus(name: string) {
    try {
      const data = await fetchKernelInstallStatus(name as KernelName);
      if (data !== null) {
        const idx = kernels.findIndex((k) => k.name === name);
        const wasTransitional = idx >= 0 && isTransitionalStatus(kernels[idx].status);
        if (idx >= 0) {
          kernels[idx] = { ...kernels[idx], ...data };
          kernels = [...kernels];
        }
        if (data.status === 'idle' || data.status === 'done' || data.status === 'failed') {
          clearTimeout(statusTimeouts[name]);
          delete statusTimeouts[name];
          releaseNavLock(name);
          if (wasTransitional && data.status === 'done' && idx >= 0) {
            toastKernelResult(kernels[idx]);
          }
          fetchKernels();
          checkIfFinishedChecking();
          if (data.status === 'done' && activeKernel === name && isRunning) {
            pendingRestartKernel = name;
          }
        }
      } else {
        clearTimeout(statusTimeouts[name]);
        delete statusTimeouts[name];
        releaseNavLock(name);
        const idx = kernels.findIndex((k) => k.name === name);
        if (
          idx >= 0 &&
          kernels[idx].status !== 'idle' &&
          kernels[idx].status !== 'done' &&
          kernels[idx].status !== 'failed'
        ) {
          kernels[idx] = { ...kernels[idx], status: 'failed' };
          kernels = [...kernels];
        }
        checkIfFinishedChecking();
      }
    } catch (e: any) {
      if (e?.status === 401) return;
      clearTimeout(statusTimeouts[name]);
      delete statusTimeouts[name];
      releaseNavLock(name);
      const idx = kernels.findIndex((k) => k.name === name);
      if (idx >= 0) {
        kernels[idx] = { ...kernels[idx], status: 'failed' };
        kernels = [...kernels];
      }
      checkIfFinishedChecking();
    }
  }

  function startPolling(name: string) {
    if (statusTimeouts[name]) clearTimeout(statusTimeouts[name]);
    fetchKernelStatus(name);
    const scheduleNext = () => {
      statusTimeouts[name] = setTimeout(() => {
        fetchKernelStatus(name);
        scheduleNext();
      }, 2000);
    };
    scheduleNext();
  }

  let xray = $derived(Array.isArray(kernels) ? kernels.find((k) => k.name === 'xray') : undefined);
  let mihomo = $derived(
    Array.isArray(kernels) ? kernels.find((k) => k.name === 'mihomo') : undefined
  );
  // Both kernels normally share one channel choice (the shared selector below
  // sets both at once), but a partial failure in setKernelChannel can leave
  // them out of sync. Surface that instead of silently showing only Xray's
  // value (the old `xray?.channel || mihomo?.channel` fallback masked it,
  // since channel is never an empty string once a kernel exists).
  let channelMismatch = $derived(!!xray && !!mihomo && xray.channel !== mihomo.channel);
  let sharedChannel = $derived(
    channelMismatch ? '' : (xray?.channel ?? mihomo?.channel ?? 'stable')
  );
  let isAnyKernelChecking = $derived(
    Array.isArray(kernels) ? kernels.some((k) => k.status === 'checking') : false
  );
  // Активное ядро — только из стора capabilities; в конфликте и без ядра — 'none'
  let activeKernel = $derived($activeKernelName || 'none');

  // Адрес API берётся только из реальных данных: сокет/адрес контроллера Mihomo
  // или gRPC-адрес Xray при наличии api-блока в конфиге; иначе «—».
  let apiSocketLabel = $derived.by(() => {
    if (activeKernel === 'mihomo') return mihomo?.api_addr || '—';
    if (activeKernel === 'xray') {
      return ($capabilities?.xray?.grpc_ready && $capabilities.xray.api_addr) || '—';
    }
    return '—';
  });

  let activeKernelObj = $derived(
    activeKernel === 'xray' ? xray : activeKernel === 'mihomo' ? mihomo : undefined
  );

  let isRunning = $derived(
    xray?.process_status === 'running' ||
      mihomo?.process_status === 'running' ||
      xkeenInfo.isRunning
  );

  let switchingKernelTo = $state<KernelName | null>(null);
  // Карточки-переключатели и запуск/перезапуск неактивны при конфликте и во время переключения
  const cardsLocked = $derived($isConflict || switchingKernelTo !== null);

  // Причина, по которой «Запустить» недоступна: нет XKeen или ни одного ядра.
  // Пока capabilities не загружены (null), кнопка не блокируется
  const startBlockedReason = $derived.by(() => {
    if (isRunning) return null;
    if (xkeenInstalled === false || $capabilities?.xkeen_installed === false) {
      return $t('svc.start_disabled_no_xkeen');
    }
    if (anyKernelInstalled($capabilities) === false) return $t('svc.start_disabled_no_kernel');
    return null;
  });

  const startDisabledReason = $derived(
    $isConflict ? $t('kernel.conflict_blocked') : startBlockedReason
  );

  // Подсказка установщика XKeen называет стабильную версию Xray. Если на
  // канале «Стабильный» она ещё неизвестна, проверка запускается один раз за
  // жизнь страницы; до ответа установщик показывает общую подсказку
  let stableCheckRequested = false;
  const installerShown = $derived(
    xkeenInstalled === false || xkeenSetupIncomplete || xkeenInstallOpen
  );
  $effect(() => {
    if (
      installerShown &&
      xray &&
      xray.channel === 'stable' &&
      !xray.latest_version &&
      !isTransitionalStatus(xray.status) &&
      !stableCheckRequested
    ) {
      stableCheckRequested = true;
      untrack(() => checkKernelUpdate('xray'));
    }
  });

  onMount(() => {
    fetchRestartLog();
    const unsubscribeRunning = runningKernels.subscribe(dropNotStoppedKernel);
    const kernelPoller = usePoller((signal) => fetchKernels(signal), 5000);
    const statusPoller = usePoller((signal) => fetchStatus(signal), 15000);
    return () => {
      unsubscribeRunning();
      kernelPoller.stop();
      statusPoller.stop();
      Object.values(statusTimeouts).forEach(clearTimeout);
      Object.keys(navUnlocks).forEach(releaseNavLock);
    };
  });
</script>

<div class="container" {@attach pullToRefresh(handleRefreshStatus)}>
  <PageHeader title={$t('svc.h1')} subtitle={$t('svc.h1_sub')}>
    <Button
      variant="secondary"
      loading={refreshingStatus}
      disabled={$isKernelChecking || refreshingStatus}
      title={$t('svc.refresh_status')}
      onclick={handleRefreshStatus}
    >
      <svg
        width="14"
        height="14"
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        stroke-width="2"
      >
        <path d="M21 12a9 9 0 1 1-3-6.7L21 8M21 3v5h-5" />
      </svg>
      {$t('svc.refresh_status')}
    </Button>
    <!-- Пока XKeen не установлен, главное действие страницы — установка в карточке ниже,
         и проверка обновлений не перетягивает внимание заливкой -->
    <Button
      variant={installerShown ? 'secondary' : 'primary'}
      loading={$isKernelChecking || isAnyKernelChecking}
      disabled={$isKernelChecking || isAnyKernelChecking}
      title={$t('svc.check_updates')}
      onclick={() => {
        checkKernelUpdate('xray');
        checkKernelUpdate('mihomo');
      }}
    >
      <svg
        width="14"
        height="14"
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        stroke-width="2"
      >
        <polyline points="5 12 10 17 20 7" />
      </svg>
      {$t('svc.check_updates')}
    </Button>
  </PageHeader>

  {#if installerShown}
    <XKeenInstallCard
      available={xkeenInstallerAvailable}
      incomplete={xkeenSetupIncomplete}
      onopenchange={(open) => (xkeenInstallOpen = open)}
      stableXrayVersion={xray?.channel === 'stable' && xray?.latest_version
        ? formatKernelVersion(xray.latest_version)
        : null}
      xrayChannel={xray?.channel ?? 'stable'}
      onfinished={() => {
        fetchStatus();
        fetchKernels();
      }}
    />
  {/if}

  <!-- Top 2-Section Grid (Hero 65% / Updates 35%) -->
  <div class="services-top-grid">
    <!-- HERO: Active Core & XKeen Process Card (SRV-01, SRV-02, SRV-05) -->
    <Section title={$t('svc.hero_title')} description={$t('svc.hero_desc')}>
      {#snippet meta()}
        <div class="hero-status">
          {#if statusCold && !isRunning}
            <span data-testid="status-xkeen-unknown">
              <StatusBadge variant="idle" label={$t('kernel.status.unknown')} />
            </span>
          {:else if !isRunning && (xkeenInstalled === false || $capabilities?.xkeen_installed === false)}
            <!-- Нечего «останавливать»: XKeen ещё не поставлен — нейтральный бейдж, не красный -->
            <StatusBadge variant="idle" label={$t('kernel.status.not_installed')} />
          {:else}
            <StatusBadge
              variant={isRunning ? 'running' : 'stopped'}
              label={isRunning ? $t('svc.running') : $t('svc.stopped')}
            />
          {/if}
          {#if staleBadge}
            <span
              data-testid="status-stale-badge"
              title={$t('svc.status_stale_title', { seconds: String(statusAgeSeconds) })}
            >
              <StatusBadge
                variant="idle"
                label={$t('svc.status_stale', { time: staleTimeLabel })}
              />
            </span>
          {/if}
          {#if watchdogBadge && watchdogStatus?.state !== 'idle'}
            <StatusBadge variant={watchdogBadge.variant} label={$t(watchdogBadge.labelKey)} />
          {/if}
        </div>
      {/snippet}
      <div class="card card-rows hero-card">
        <!-- Mutual Exclusive Radio Selector (SRV-02) -->
        <div class="core-radio-wrap">
          <div
            class="core-radio-grid"
            role="radiogroup"
            aria-label={$t('svc.active_kernel_label')}
            aria-busy={switchingKernelTo !== null}
          >
            <!-- Mihomo Option -->
            <div class="kernel-card-row" class:active={activeKernel === 'mihomo'}>
              <div
                role="radio"
                aria-checked={activeKernel === 'mihomo'}
                aria-disabled={cardsLocked}
                title={$isConflict ? $t('kernel.conflict_blocked') : undefined}
                tabindex="0"
                class="core-radio-card kernel-card"
                class:active={activeKernel === 'mihomo'}
                class:switching={switchingKernelTo === 'mihomo'}
                onclick={() => handleSwitchKernel('mihomo')}
                onkeydown={(e) => {
                  if (e.target !== e.currentTarget) return;
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault();
                    handleSwitchKernel('mihomo');
                  }
                }}
              >
                <div class="radio-indicator">
                  <span class="radio-dot" class:checked={activeKernel === 'mihomo'}></span>
                </div>
                <div class="radio-body k-body">
                  <div class="radio-name">
                    <span>Mihomo</span>
                    {#if kernelVersion(mihomo?.current_version)}
                      <span class="k-ver text-secondary">
                        {kernelVersion(mihomo?.current_version)}
                      </span>
                    {/if}
                    {#if activeKernel === 'mihomo'}
                      <span class="active-pill">{$t('svc.active_label')}</span>
                    {/if}
                  </div>
                  <div class="radio-desc k-meta">
                    {#if !kernelsLoaded}
                      <Skeleton type="text-line" width="90px" />
                    {:else}
                      {mihomo?.process_status === 'running'
                        ? `${$t('svc.running')} · PID ${mihomo?.pid || xkeenInfo.pid || '—'}`
                        : kernelInstalled(mihomo?.current_version, 'mihomo')
                          ? $t('svc.stopped')
                          : $t('kernel.status.not_installed')}
                    {/if}
                  </div>
                  {#if notStoppedKernel === 'mihomo'}
                    <StatusBadge variant="warning" label={$t('kernel.badge_not_stopped')} />
                  {/if}
                  {#if $mihomoOfflineReason === 'api_down'}
                    <div class="no-api-note" data-testid="mihomo-no-api-note" role="status">
                      <span class="mihomo-no-api-line">
                        <span class="mihomo-no-api-icon">
                          <Icon name="warning" size={12} color="var(--warning)" />
                        </span>
                        <span>{$t('svc.mihomo_no_api')}</span>
                      </span>
                      <span class="mihomo-no-api-hint">{$t('svc.mihomo_no_api_hint')}</span>
                    </div>
                  {/if}
                </div>
              </div>
              {#if (($capabilities?.mihomo?.process_running || mihomo?.process_status === 'running') && $capabilities?.mihomo?.reachable && !$capabilities?.mihomo?.api_reachable) || (!isRunning && kernelInstalled(mihomo?.current_version, 'mihomo'))}
                <div class="kernel-card-actions">
                  {#if ($capabilities?.mihomo?.process_running || mihomo?.process_status === 'running') && $capabilities?.mihomo?.reachable && !$capabilities?.mihomo?.api_reachable}
                    <a
                      href={editorHash()}
                      class="badge badge--tag badge-warning mihomo-api-badge-link"
                      title={$t('svc.mihomo_api_unavailable_title')}
                    >
                      <StatusBadge variant="warning" label={$t('svc.mihomo_api_unavailable')} />
                    </a>
                  {/if}
                  {#if !isRunning && kernelInstalled(mihomo?.current_version, 'mihomo')}
                    <button
                      type="button"
                      class="btn btn-primary btn-sm"
                      onclick={() => controlService('start')}
                      disabled={cardsLocked}
                      title={$isConflict ? $t('kernel.conflict_blocked') : $t('svc.action_start')}
                      aria-label={$isConflict
                        ? `${$t('svc.action_start')}: ${$t('kernel.conflict_blocked')}`
                        : undefined}
                    >
                      <svg width="12" height="12" viewBox="0 0 24 24" fill="currentColor">
                        <polygon points="5 3 19 12 5 21 5 3" />
                      </svg>
                      {$t('svc.action_start')}
                    </button>
                  {/if}
                </div>
              {/if}
            </div>

            <!-- Xray Option -->
            <div class="kernel-card-row" class:active={activeKernel === 'xray'}>
              <div
                role="radio"
                aria-checked={activeKernel === 'xray'}
                aria-disabled={cardsLocked}
                title={$isConflict ? $t('kernel.conflict_blocked') : undefined}
                tabindex="0"
                class="core-radio-card kernel-card"
                class:active={activeKernel === 'xray'}
                class:switching={switchingKernelTo === 'xray'}
                onclick={() => handleSwitchKernel('xray')}
                onkeydown={(e) => {
                  if (e.target !== e.currentTarget) return;
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault();
                    handleSwitchKernel('xray');
                  }
                }}
              >
                <div class="radio-indicator">
                  <span class="radio-dot" class:checked={activeKernel === 'xray'}></span>
                </div>
                <div class="radio-body k-body">
                  <div class="radio-name">
                    <span>Xray</span>
                    {#if kernelVersion(xray?.current_version)}
                      <span class="k-ver text-secondary">
                        {kernelVersion(xray?.current_version)}
                      </span>
                    {/if}
                    {#if activeKernel === 'xray'}
                      <span class="active-pill">{$t('svc.active_label')}</span>
                    {/if}
                  </div>
                  <div class="radio-desc k-meta">
                    {#if !kernelsLoaded}
                      <Skeleton type="text-line" width="90px" />
                    {:else}
                      {xray?.process_status === 'running'
                        ? `${$t('svc.running')} · PID ${xray?.pid || xkeenInfo.pid || '—'}`
                        : kernelInstalled(xray?.current_version, 'xray')
                          ? $t('svc.stopped')
                          : $t('kernel.status.not_installed')}
                    {/if}
                  </div>
                  {#if notStoppedKernel === 'xray'}
                    <StatusBadge variant="warning" label={$t('kernel.badge_not_stopped')} />
                  {/if}
                </div>
              </div>
              {#if !isRunning && kernelInstalled(xray?.current_version, 'xray')}
                <div class="kernel-card-actions">
                  <button
                    type="button"
                    class="btn btn-primary btn-sm"
                    onclick={() => controlService('start')}
                    disabled={cardsLocked}
                    title={$isConflict ? $t('kernel.conflict_blocked') : $t('svc.action_start')}
                    aria-label={$isConflict
                      ? `${$t('svc.action_start')}: ${$t('kernel.conflict_blocked')}`
                      : undefined}
                  >
                    <svg width="12" height="12" viewBox="0 0 24 24" fill="currentColor">
                      <polygon points="5 3 19 12 5 21 5 3" />
                    </svg>
                    {$t('svc.action_start')}
                  </button>
                </div>
              {/if}
            </div>
          </div>
          <p
            class="switch-wait-note"
            class:active={switchingKernelTo !== null}
            data-testid="kernel-switching-wait"
            aria-live="polite"
          >
            {#if switchingKernelTo !== null}
              <span class="spinner" aria-hidden="true"></span>
              {$t('kernel.switching_wait', {
                old: kernelLabel(switchingFrom === 'none' ? '—' : switchingFrom),
                new: kernelLabel(switchingKernelTo)
              })}
            {/if}
          </p>
        </div>

        <!-- Process Metadata Panel -->
        <div class="process-meta-box">
          <div class="meta-item">
            <span class="meta-lbl">{$t('svc.service_label')}:</span>
            <span class="meta-val">XKeen Supervisor</span>
          </div>
          <div class="meta-item">
            <span class="meta-lbl">PID:</span>
            <span class="meta-val monospace">{xkeenInfo.pid || activeKernelObj?.pid || '—'}</span>
          </div>
          <div class="meta-item">
            <span class="meta-lbl">
              {$t('svc.uptime_label', { time: '' }).replace(':', '').trim()}:
            </span>
            <span class="meta-val monospace">
              {activeKernelObj?.uptime || xkeenInfo.uptime || '—'}
            </span>
          </div>
          <div class="meta-item">
            <span class="meta-lbl">API / Socket:</span>
            <span class="meta-val monospace">
              {apiSocketLabel}
            </span>
          </div>
        </div>

        <!-- Actions Toolbar -->
        <div class="card-footer hero-actions">
          {#if isRunning}
            <button
              class="btn btn-danger-soft"
              onclick={() => controlService('stop')}
              disabled={actionLoading['xkeen-stop'] || switchingKernelTo !== null}
              title={$t('svc.action_stop')}
            >
              <svg
                width="14"
                height="14"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="2"
              >
                <rect x="6" y="5" width="4" height="14" rx="1" /><rect
                  x="14"
                  y="5"
                  width="4"
                  height="14"
                  rx="1"
                />
              </svg>
              {$t('svc.action_stop')}
            </button>
            <button
              class="btn btn-secondary"
              onclick={() => controlService('restart')}
              disabled={actionLoading['xkeen-restart'] || cardsLocked}
              class:btn-loading={actionLoading['xkeen-restart']}
              title={$isConflict ? $t('kernel.conflict_blocked') : $t('svc.action_restart')}
              aria-label={$isConflict
                ? `${$t('svc.action_restart')}: ${$t('kernel.conflict_blocked')}`
                : undefined}
            >
              <svg
                width="14"
                height="14"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="2"
              >
                <path d="M21 12a9 9 0 1 1-3-6.7L21 8M21 3v5h-5" />
              </svg>
              {$t('svc.action_restart')}
            </button>
          {:else}
            <button
              class="btn btn-primary"
              data-testid="hero-start"
              onclick={() => controlService('start')}
              disabled={actionLoading['xkeen-start'] || !!startBlockedReason || cardsLocked}
              class:btn-loading={actionLoading['xkeen-start']}
              title={startDisabledReason ?? $t('svc.action_start')}
              aria-label={startDisabledReason
                ? `${$t('svc.action_start')}: ${startDisabledReason}`
                : undefined}
            >
              <svg width="14" height="14" viewBox="0 0 24 24" fill="currentColor">
                <polygon points="5 3 19 12 5 21 5 3" />
              </svg>
              {$t('svc.action_start')}
            </button>
          {/if}

          {#if activeKernel === 'mihomo'}
            <button
              class="btn btn-secondary"
              onclick={() => onSwitchTab('proxies')}
              title={$t('svc.api_test')}
            >
              <svg
                width="14"
                height="14"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="2"
              >
                <circle cx="12" cy="12" r="9" /><path d="M12 3a14 14 0 0 1 0 18" />
              </svg>
              {$t('svc.api_test')}
            </button>
          {/if}

          <button
            class="btn btn-secondary"
            onclick={() => onSwitchTab('logs')}
            title={$t('svc.logs')}
          >
            <svg
              width="14"
              height="14"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="2"
            >
              <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" /><polyline
                points="14 2 14 8 20 8"
              /><line x1="16" y1="13" x2="8" y2="13" /><line
                x1="16"
                y1="17"
                x2="8"
                y2="17"
              /><polyline points="10 9 9 9 8 9" />
            </svg>
            {$t('svc.logs')}
          </button>

          {#if activeKernel === 'mihomo' && $capabilities?.mihomo?.is_insecure_lan}
            <button
              class="btn btn-warning-soft"
              onclick={() => (window.location.hash = constructorHash())}
              title={$t('mihomo.migrate_banner_body')}
            >
              ⚠ {$t('mihomo.controller_mode_insecure')}
            </button>
          {/if}
        </div>
      </div>
    </Section>

    <!-- Updates & Channels Card (35%) -->
    <Section title={$t('svc.updates_title')} description={$t('svc.updates_desc')}>
      <div class="card card-rows updates-card">
        <!-- Channel Selector -->
        <div class="channel-row">
          <span class="channel-lbl">{$t('svc.channel_label')}</span>
          <SegmentedControl
            ariaLabel={$t('svc.channel_label')}
            value={sharedChannel}
            partial={channelMismatch ? ['stable', 'preview'] : []}
            items={[
              { value: 'stable', label: $t('svc.channel_stable') },
              { value: 'preview', label: $t('svc.channel_preview') }
            ]}
            onchange={changeChannel}
          />
        </div>
        {#if channelMismatch}
          <p class="channel-mismatch-hint">
            {$t('svc.channel_mismatch_hint', {
              xray: $t(`svc.channel_${xray?.channel}`),
              mihomo: $t(`svc.channel_${mihomo?.channel}`)
            })}
          </p>
        {/if}

        {#if pendingRestartKernel}
          <div class="kernel-restart-banner">
            <div class="banner-content">
              <svg
                width="15"
                height="15"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="2"
              >
                <circle cx="12" cy="12" r="10" />
                <line x1="12" y1="8" x2="12" y2="12" />
                <line x1="12" y1="16" x2="12.01" y2="16" />
              </svg>
              <span>
                {$t('svc.restart_needed_banner', {
                  name: pendingRestartKernel === 'xray' ? 'Xray' : 'Mihomo'
                })}
              </span>
            </div>
            <button
              class="btn btn-sm btn-primary"
              onclick={async () => {
                await controlService('restart');
                pendingRestartKernel = null;
              }}
              disabled={actionLoading['xkeen-restart'] || cardsLocked}
              title={$isConflict ? $t('kernel.conflict_blocked') : undefined}
            >
              {$t('svc.restart_now')}
            </button>
          </div>
        {/if}

        <!-- Kernel Updates List -->
        <div class="kernel-updates-list">
          <!-- Mihomo Item -->
          <div class="update-item">
            <div class="update-info">
              <div class="update-name">Mihomo</div>
              <div class="update-version">
                {#if !kernelsLoaded}
                  <Skeleton type="text-line" width="70px" />
                {:else}
                  <span>{kernelVersion(mihomo?.current_version) || '—'}</span>
                  {@const badge = kernelBadge(mihomo ?? {})}
                  <StatusBadge
                    variant={badge.variant}
                    label={badge.label ?? $t(badge.key ?? '', badge.params)}
                  />
                {/if}
              </div>
              {#if kernelsLoaded && mihomo?.message && (mihomo.status === 'failed' || mihomo.status === 'idle')}
                <p class="update-hint" class:update-hint-error={mihomo.status === 'failed'}>
                  {kernelHint(mihomo)}
                </p>
              {/if}
              {#if kernelsLoaded && mihomo}
                {@const result = kernelResult(mihomo)}
                {#if result}
                  <p class="update-hint" data-testid="kernel-result-mihomo">
                    {$t(result.key, result.params)}
                  </p>
                {/if}
              {/if}
              {#if kernelsLoaded && mihomo?.status === 'checking'}
                <p class="update-hint" data-testid="kernel-checking-hint-mihomo">
                  {$t('svc.kernel_checking_hint')}
                </p>
              {/if}
            </div>
            <div class="update-actions">
              {#if mihomo && showInstallStable(mihomo)}
                <button
                  class="btn btn-sm btn-secondary"
                  data-testid="install-stable-mihomo"
                  onclick={() => installStable('mihomo')}
                  title={$t('svc.install_stable')}
                >
                  {$t('svc.install_stable')}
                </button>
              {/if}
              {#if mihomo?.has_update}
                <button
                  class="btn btn-sm btn-primary"
                  onclick={() => installKernel('mihomo')}
                  disabled={mihomo.status === 'downloading' || mihomo.status === 'installing'}
                  title={$t('svc.install_update')}
                >
                  {$t(stageLabelKey(mihomo) ?? 'svc.install_update')}
                </button>
              {:else if !mihomo?.current_version || mihomo.current_version === 'not installed'}
                <button
                  class="btn btn-sm btn-primary"
                  onclick={() => installKernel('mihomo')}
                  disabled={mihomo?.status === 'downloading' || mihomo?.status === 'installing'}
                  title={$t('svc.install_kernel')}
                >
                  {$t((mihomo ? stageLabelKey(mihomo) : null) ?? 'svc.install_kernel')}
                </button>
              {:else}
                {@const busyLabel = stageLabelKey(mihomo)}
                <button
                  class={['btn btn-sm btn-secondary', { 'btn-icon-only': !busyLabel }]}
                  onclick={() => installKernel('mihomo')}
                  disabled={mihomo?.status === 'downloading' || mihomo?.status === 'installing'}
                  title={$t(busyLabel ?? 'svc.reinstall_tooltip')}
                  aria-label={$t(busyLabel ?? 'svc.reinstall')}
                >
                  <svg
                    width="13"
                    height="13"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    stroke-width="2"
                  >
                    <path d="M21 2v6h-6" />
                    <path d="M3 12a9 9 0 0 1 15-6.7L21 8" />
                    <path d="M3 22v-6h6" />
                    <path d="M21 12a9 9 0 0 1-15 6.7L3 16" />
                  </svg>
                  {#if busyLabel}{$t(busyLabel)}{/if}
                </button>
              {/if}

              {#if mihomo && rollbackVisible(mihomo)}
                {@const rollback = rollbackLabel(mihomo)}
                <button
                  class="btn btn-sm btn-secondary"
                  data-testid="rollback-mihomo"
                  onclick={() => rollbackKernel('mihomo')}
                  disabled={mihomo.status === 'downloading' ||
                    mihomo.status === 'installing' ||
                    actionLoading['rollback-mihomo']}
                  title={mihomo.backup_version
                    ? $t('svc.rollback_to_title', {
                        version: formatKernelVersion(mihomo.backup_version)
                      })
                    : $t('svc.rollback_tooltip')}
                  aria-label={$t(rollback.key, rollback.params)}
                >
                  <svg
                    width="13"
                    height="13"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    stroke-width="2"
                  >
                    <path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8" />
                    <path d="M3 3v5h5" />
                  </svg>
                  {$t(rollback.key, rollback.params)}
                </button>
              {/if}

              <input
                type="file"
                bind:this={fileInputRefs['mihomo']}
                hidden
                onchange={(e) => handleUploadSelected('mihomo', e)}
                accept=".gz,.zip,application/octet-stream,*"
              />
              <button
                class="btn btn-sm btn-secondary btn-icon-only"
                onclick={() => fileInputRefs['mihomo']?.click()}
                disabled={mihomo?.status === 'downloading' ||
                  mihomo?.status === 'installing' ||
                  actionLoading['upload-mihomo']}
                title={$t('svc.upload_kernel_tooltip')}
                aria-label={$t('svc.upload_kernel')}
              >
                <svg
                  width="13"
                  height="13"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  stroke-width="2"
                >
                  <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" />
                  <polyline points="17 8 12 3 7 8" />
                  <line x1="12" y1="3" x2="12" y2="15" />
                </svg>
              </button>
            </div>
          </div>

          <!-- Xray Item -->
          <div class="update-item">
            <div class="update-info">
              <div class="update-name">Xray</div>
              <div class="update-version">
                {#if !kernelsLoaded}
                  <Skeleton type="text-line" width="70px" />
                {:else}
                  <span>{kernelVersion(xray?.current_version) || '—'}</span>
                  {@const badge = kernelBadge(xray ?? {})}
                  <StatusBadge
                    variant={badge.variant}
                    label={badge.label ?? $t(badge.key ?? '', badge.params)}
                  />
                {/if}
              </div>
              {#if kernelsLoaded && xray?.message && (xray.status === 'failed' || xray.status === 'idle')}
                <p class="update-hint" class:update-hint-error={xray.status === 'failed'}>
                  {kernelHint(xray)}
                </p>
              {/if}
              {#if kernelsLoaded && xray}
                {@const result = kernelResult(xray)}
                {#if result}
                  <p class="update-hint" data-testid="kernel-result-xray">
                    {$t(result.key, result.params)}
                  </p>
                {/if}
              {/if}
              {#if kernelsLoaded && xray?.status === 'checking'}
                <p class="update-hint" data-testid="kernel-checking-hint-xray">
                  {$t('svc.kernel_checking_hint')}
                </p>
              {/if}
            </div>
            <div class="update-actions">
              {#if xray && showInstallStable(xray)}
                <button
                  class="btn btn-sm btn-secondary"
                  data-testid="install-stable-xray"
                  onclick={() => installStable('xray')}
                  title={$t('svc.install_stable')}
                >
                  {$t('svc.install_stable')}
                </button>
              {/if}
              {#if xray?.has_update}
                <button
                  class="btn btn-sm btn-primary"
                  onclick={() => installKernel('xray')}
                  disabled={xray.status === 'downloading' || xray.status === 'installing'}
                  title={$t('svc.install_update')}
                >
                  {$t(stageLabelKey(xray) ?? 'svc.install_update')}
                </button>
              {:else if !xray?.current_version || xray.current_version === 'not installed'}
                <button
                  class="btn btn-sm btn-primary"
                  onclick={() => installKernel('xray')}
                  disabled={xray?.status === 'downloading' || xray?.status === 'installing'}
                  title={$t('svc.install_kernel')}
                >
                  {$t((xray ? stageLabelKey(xray) : null) ?? 'svc.install_kernel')}
                </button>
              {:else}
                {@const busyLabel = stageLabelKey(xray)}
                <button
                  class={['btn btn-sm btn-secondary', { 'btn-icon-only': !busyLabel }]}
                  onclick={() => installKernel('xray')}
                  disabled={xray?.status === 'downloading' || xray?.status === 'installing'}
                  title={$t(busyLabel ?? 'svc.reinstall_tooltip')}
                  aria-label={$t(busyLabel ?? 'svc.reinstall')}
                >
                  <svg
                    width="13"
                    height="13"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    stroke-width="2"
                  >
                    <path d="M21 2v6h-6" />
                    <path d="M3 12a9 9 0 0 1 15-6.7L21 8" />
                    <path d="M3 22v-6h6" />
                    <path d="M21 12a9 9 0 0 1-15 6.7L3 16" />
                  </svg>
                  {#if busyLabel}{$t(busyLabel)}{/if}
                </button>
              {/if}

              {#if xray && rollbackVisible(xray)}
                {@const rollback = rollbackLabel(xray)}
                <button
                  class="btn btn-sm btn-secondary"
                  data-testid="rollback-xray"
                  onclick={() => rollbackKernel('xray')}
                  disabled={xray.status === 'downloading' ||
                    xray.status === 'installing' ||
                    actionLoading['rollback-xray']}
                  title={xray.backup_version
                    ? $t('svc.rollback_to_title', {
                        version: formatKernelVersion(xray.backup_version)
                      })
                    : $t('svc.rollback_tooltip')}
                  aria-label={$t(rollback.key, rollback.params)}
                >
                  <svg
                    width="13"
                    height="13"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    stroke-width="2"
                  >
                    <path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8" />
                    <path d="M3 3v5h5" />
                  </svg>
                  {$t(rollback.key, rollback.params)}
                </button>
              {/if}

              <input
                type="file"
                bind:this={fileInputRefs['xray']}
                hidden
                onchange={(e) => handleUploadSelected('xray', e)}
                accept=".gz,.zip,application/octet-stream,*"
              />
              <button
                class="btn btn-sm btn-secondary btn-icon-only"
                onclick={() => fileInputRefs['xray']?.click()}
                disabled={xray?.status === 'downloading' ||
                  xray?.status === 'installing' ||
                  actionLoading['upload-xray']}
                title={$t('svc.upload_kernel_tooltip')}
                aria-label={$t('svc.upload_kernel')}
              >
                <svg
                  width="13"
                  height="13"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  stroke-width="2"
                >
                  <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" />
                  <polyline points="17 8 12 3 7 8" />
                  <line x1="12" y1="3" x2="12" y2="15" />
                </svg>
              </button>
            </div>
          </div>
        </div>
      </div>
    </Section>
  </div>

  <div class="services-stack">
    <!-- Настройки читаются при монтировании: после установки XKeen из панели
         карточку нужно перечитать, иначе она ждёт установки до F5 -->
    {#key xkeenInstalled === true && !xkeenSetupIncomplete}
      <XKeenSettingsCard
        onrestarted={() => {
          fetchStatus();
          fetchRestartLog();
        }}
      />
    {/key}
  </div>

  <!-- Watchdog Card (WD-06, D-31) -->
  <div class="services-watchdog">
    <Section title={$t('watchdog.section_title')}>
      {#snippet meta()}
        {#if watchdogBadge}
          <StatusBadge variant={watchdogBadge.variant} label={$t(watchdogBadge.labelKey)} />
        {/if}
      {/snippet}
      <div class="card watchdog-card">
        {#if statusPollError}
          <p class="card-subtitle watchdog-stale-text">{$t('watchdog.stale_note')}</p>
        {/if}
        {#if watchdogStatus?.state === 'idle'}
          <p class="card-subtitle">{$t('watchdog.state_idle_hint')}</p>
        {/if}

        {#if !statusLoaded && !watchdogStatus}
          <div class="watchdog-skeleton">
            <Skeleton type="text-line" width="60%" />
            <Skeleton type="text-line" width="40%" />
          </div>
        {:else if watchdogStatus}
          {#if watchdogStatus.state === 'armed' || watchdogStatus.state === 'idle'}
            <EmptyState
              title={$t('watchdog.empty_title')}
              description={$t('watchdog.empty_desc')}
            />
          {:else}
            <div class="watchdog-content">
              <div
                class="watchdog-row"
                class:watchdog-interception-alert={watchdogStatus.interception_active}
              >
                <span class="watchdog-label">
                  {$t(
                    watchdogStatus.interception_active
                      ? 'watchdog.interception_active'
                      : 'watchdog.interception_cleared'
                  )}
                </span>
              </div>
              {#if watchdogStatus.disarm_attempts > 0}
                <div class="watchdog-row">
                  <span class="watchdog-label">
                    {$t('watchdog.attempts', { n: watchdogStatus.disarm_attempts })}
                  </span>
                </div>
              {/if}
              {#if watchdogStatus.last_disarm_error}
                <div class="watchdog-row watchdog-error-row">
                  <span class="watchdog-label">
                    {$t('watchdog.last_error', { error: watchdogStatus.last_disarm_error })}
                  </span>
                </div>
              {/if}
            </div>
            <div class="watchdog-footer">
              <Button
                variant="secondary"
                loading={isResettingWatchdog}
                onclick={handleResetWatchdog}
              >
                {$t(
                  watchdogStatus.state === 'degraded' ? 'watchdog.cta_retry' : 'watchdog.cta_reset'
                )}
              </Button>
            </div>
          {/if}
        {:else}
          <p class="card-subtitle">{$t('watchdog.unavailable')}</p>
        {/if}
      </div>
    </Section>
  </div>

  <!-- Bottom Grid: Restart History & Entware System Status (SRV-03, SRV-04) -->
  <div class="services-bottom-grid">
    <!-- Restart History Card (SRV-04) -->
    <Section
      title={$t('svc.restart_log_title')}
      description={pluralize(
        restartLog.length,
        $t('svc.entries_count_one', { count: String(restartLog.length) }),
        $t('svc.entries_count_few', { count: String(restartLog.length) }),
        $t('svc.entries_count_many', { count: String(restartLog.length) }),
        $currentLang
      )}
    >
      {#snippet meta()}
        {#if restartLog.length > 0}
          <button
            class="btn btn-sm btn-secondary"
            onclick={() => (restartLogExpanded = !restartLogExpanded)}
          >
            {restartLogExpanded ? $t('svc.log_collapse') : $t('svc.log_expand')}
          </button>
        {/if}
      {/snippet}
      <div class="card card-rows restart-card">
        {#if restartLog.length === 0}
          <div class="empty-state">
            <svg
              width="32"
              height="32"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="1.5"
            >
              <circle cx="12" cy="12" r="10" /><polyline points="12 6 12 12 16 14" />
            </svg>
            <p>{$t('svc.restart_log_empty')}</p>
          </div>
        {:else}
          <div class="restart-log">
            {#each Array.isArray(restartLog) ? (restartLogExpanded ? restartLog : restartLog.slice(0, 5)) : [] as entry, i (i)}
              <div
                class="log-entry"
                class:log-success={entry.success}
                class:log-fail={!entry.success}
              >
                <div class="log-meta">
                  <span class="log-action">{formatAction(entry.action)}</span>
                  <StatusBadge
                    variant={entry.success ? 'running' : 'stopped'}
                    label={entry.success ? $t('svc.log_ok') : $t('svc.log_fail')}
                  />
                  <span class="log-ts monospace">{formatTs(entry.timestamp)}</span>
                </div>
                {#if entry.output}
                  <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
                  <pre
                    class="log-output"
                    role="region"
                    tabindex="0"
                    aria-label={$t('svc.log_output_label')}>{entry.output}</pre>
                {/if}
              </div>
            {/each}
          </div>
        {/if}
      </div>
    </Section>

    <!-- Entware System Services Status (SRV-03) -->
    <Section title={$t('svc.entware_services')} description={$t('svc.entware_desc')}>
      <div class="card card-rows entware-card">
        <div class="entware-list">
          <div class="entware-item">
            <div class="entware-info">
              <div class="entware-name monospace">/opt/etc/init.d/S99xcp</div>
              <div class="entware-desc">XKeen Control Panel</div>
            </div>
            <StatusBadge variant="running" label={$t('app.running')} />
          </div>

          <div class="entware-item">
            <div class="entware-info">
              <div class="entware-name monospace">/opt/etc/init.d/S05xkeen</div>
              <div class="entware-desc">XKeen</div>
            </div>
            <StatusBadge
              variant={isRunning ? 'running' : 'stopped'}
              label={isRunning ? $t('app.running') : $t('svc.stopped')}
            />
          </div>
        </div>
      </div>
    </Section>
  </div>
</div>

<style>
  .no-api-note {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-0-5);
    margin-top: var(--spacing-1-5);
    font-size: var(--font-size-xs);
    line-height: 1.5;
    overflow-wrap: anywhere;
  }

  .mihomo-no-api-line {
    display: flex;
    align-items: flex-start;
    gap: var(--spacing-1-5);
    color: var(--warning);
  }

  .mihomo-no-api-icon {
    display: inline-flex;
    flex-shrink: 0;
    padding-top: var(--spacing-0-5);
  }

  .mihomo-no-api-hint {
    color: var(--fg-dim);
    padding-left: var(--spacing-5);
  }

  .mihomo-api-badge-link {
    display: inline-flex;
    text-decoration: none;
  }

  /* 2-Section Grid Layout (SRV-01) */
  .services-top-grid {
    display: grid;
    grid-template-columns: minmax(0, 1.7fr) minmax(0, 1fr);
    gap: var(--spacing-6);
    margin-bottom: var(--spacing-8);
  }

  /* Карточки соседних секций одной высоты: низ сетки ровный. */
  .services-top-grid > :global(.page-section > .card),
  .services-bottom-grid > :global(.page-section > .card) {
    flex: 1;
  }

  .services-bottom-grid {
    display: grid;
    grid-template-columns: minmax(0, 1.4fr) minmax(0, 1fr);
    gap: var(--spacing-6);
    margin-bottom: var(--spacing-8);
  }

  .services-watchdog {
    margin-bottom: var(--spacing-8);
  }

  /* Hero: секция «Активное ядро» — список ядер, полоса процесса, подвал действий */
  .hero-card {
    display: flex;
    flex-direction: column;
  }

  .hero-status {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: flex-end;
    gap: var(--spacing-1-5);
  }

  /* Radio Grid for Kernel Selection (SRV-02) */
  /* Ядра — строки одного списка, выбранное отмечено акцентной полосой слева
     (как на дашборде), а не плитки с обводкой внутри карточки. */
  .core-radio-grid {
    display: flex;
    flex-direction: column;
  }

  .kernel-card-row {
    display: flex;
    align-items: stretch;
    border-bottom: 1px solid var(--border);
  }

  .kernel-card-row.active {
    box-shadow: inset 3px 0 0 var(--accent);
  }

  .core-radio-card {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    gap: var(--spacing-3);
    padding: var(--spacing-3-5) var(--card-pad);
    cursor: pointer;
    text-align: left;
    transition: background var(--transition-fast);
    font-family: inherit;
  }

  .kernel-card-row:has(.kernel-card-actions) .core-radio-card {
    padding-right: var(--spacing-3);
  }

  .kernel-card-actions {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    flex-wrap: wrap;
    gap: var(--spacing-2);
    padding: var(--spacing-2) var(--card-pad) var(--spacing-2) 0;
    flex-shrink: 0;
  }

  .core-radio-card:hover:not([aria-disabled='true']) {
    background: var(--hover);
  }

  .core-radio-card:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -2px;
  }

  .core-radio-card.switching {
    opacity: 0.7;
    cursor: wait;
  }

  /* Подпись ожидания переключения: элемент с aria-live есть всегда, пустой он не занимает места */
  .switch-wait-note {
    margin: 0;
    font-size: var(--font-size-xs);
    color: var(--fg-secondary);
  }

  .switch-wait-note.active {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    padding: var(--spacing-2-5) var(--card-pad);
    border-bottom: 1px solid var(--border);
  }

  .radio-indicator {
    display: flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
  }

  .radio-dot {
    width: 16px;
    height: 16px;
    border-radius: 50%;
    border: 2px solid var(--border-strong);
    position: relative;
    transition: border-color var(--transition-fast);
  }

  .radio-dot.checked {
    border-color: var(--accent);
  }

  .radio-dot.checked::after {
    content: '';
    position: absolute;
    width: 8px;
    height: 8px;
    top: 2px;
    left: 2px;
    border-radius: 50%;
    background: var(--accent);
  }

  .radio-body {
    flex: 1;
    min-width: 0;
  }

  .radio-name {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    font-size: var(--font-size-base);
    font-weight: 600;
    color: var(--fg-primary);
  }

  .active-pill {
    font-size: var(--font-size-xs);
    font-weight: 600;
    padding: 1px var(--spacing-2);
    border-radius: var(--radius-full);
    background: var(--accent-soft);
    color: var(--accent-text);
  }

  .radio-desc {
    font-size: var(--font-size-xs);
    color: var(--fg-secondary);
    margin-top: var(--spacing-0-5);
    font-family: var(--font-family-mono);
  }

  /* Process Meta Box */
  /* Полоса метаданных процесса: ячейки с тонкими разделителями вместо
     вложенной панели с рамкой. */
  .process-meta-box {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  }

  .meta-item {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-0-5);
    min-width: 0;
    padding: var(--spacing-3) var(--card-pad);
    border-left: 1px solid var(--border);
  }

  .meta-item:first-child {
    border-left: 0;
  }

  .meta-lbl {
    font-size: var(--font-size-xs);
    font-weight: 500;
    color: var(--fg-secondary);
  }

  .meta-val {
    font-size: var(--font-size-sm);
    color: var(--fg-primary);
    font-weight: 600;
    overflow-wrap: anywhere;
  }

  .monospace {
    font-family: var(--font-family-mono);
  }

  /* Hero Actions */
  .hero-actions {
    margin-top: auto;
  }

  /* Updates Card */
  .updates-card {
    min-width: 0;
  }

  .card-subtitle {
    margin: var(--spacing-0-5) 0 0;
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
  }

  .channel-row :global(.seg) {
    max-width: 100%;
  }

  .channel-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-2);
    padding: var(--spacing-3) var(--card-pad);
  }

  .channel-lbl {
    font-size: var(--font-size-sm);
    font-weight: 500;
    color: var(--fg-primary);
  }

  .channel-mismatch-hint {
    margin: calc(-1 * var(--spacing-1)) 0 0;
    padding: 0 var(--card-pad) var(--spacing-3);
    font-size: var(--font-size-xs);
    color: var(--warning);
  }

  .update-hint {
    margin: var(--spacing-0-5) 0 0;
    padding: 0;
    font-size: var(--font-size-xs);
    color: var(--fg-secondary);
    /* Ошибка проверки обновлений несёт URL без пробелов: без переноса он шире 390 px */
    overflow-wrap: anywhere;
  }

  .update-hint.update-hint-error {
    color: var(--danger);
  }

  .kernel-restart-banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-3);
    padding: var(--spacing-2-5) var(--card-pad);
    background: var(--accent-soft);
    border-top: 1px solid var(--border);
    font-size: var(--font-size-sm);
  }

  .banner-content {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    color: var(--accent-text);
    font-weight: 500;
  }

  .kernel-updates-list {
    display: flex;
    flex-direction: column;
    border-top: 1px solid var(--border);
  }

  .update-item {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: var(--spacing-2-5) var(--spacing-3);
    padding: var(--spacing-3-5) var(--card-pad);
  }

  .update-item + .update-item {
    border-top: 1px solid var(--border);
  }

  .update-name {
    font-size: var(--font-size-base);
    font-weight: 600;
    color: var(--fg-primary);
  }

  .update-version {
    font-size: var(--font-size-xs);
    color: var(--fg-secondary);
    margin-top: var(--spacing-0-5);
    display: flex;
    align-items: center;
    gap: var(--spacing-1-5);
  }

  .update-version > span:first-child {
    font-family: var(--font-family-mono);
  }

  .update-actions {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: var(--spacing-1-5);
  }

  /* Restart Log & Entware Section */
  .empty-state {
    padding: var(--spacing-8) var(--spacing-4);
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    color: var(--fg-dim);
    gap: var(--spacing-2);
    font-size: var(--font-size-sm);
  }

  .restart-log {
    display: flex;
    flex-direction: column;
  }

  /* Записи журнала — строки списка; исход виден по бейджу и цветной
     полосе слева, без собственной подложки. */
  .log-entry {
    padding: var(--spacing-3) var(--card-pad);
    border-bottom: 1px solid var(--border);
  }

  .log-entry:last-child {
    border-bottom: 0;
  }

  .log-entry.log-fail {
    box-shadow: inset 3px 0 0 var(--danger);
  }

  .log-meta {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
  }

  .log-action {
    font-weight: 600;
    font-size: var(--font-size-sm);
    color: var(--fg-primary);
  }

  .log-ts {
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    margin-left: auto;
  }

  .log-output {
    margin: var(--spacing-1-5) 0 0;
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    max-height: 120px;
    overflow-y: auto;
    background: var(--surface-tint);
    padding: var(--spacing-1-5) var(--spacing-2);
    border-radius: var(--radius-sm);
  }

  .entware-list {
    display: flex;
    flex-direction: column;
  }

  .entware-item {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-3);
    padding: var(--spacing-3-5) var(--card-pad);
  }

  .entware-item + .entware-item {
    border-top: 1px solid var(--border);
  }

  .entware-info {
    min-width: 0;
  }

  .entware-name {
    overflow-wrap: anywhere;
    font-size: var(--font-size-sm);
    font-weight: 600;
    color: var(--fg-primary);
  }

  .entware-desc {
    font-size: var(--font-size-xs);
    color: var(--fg-secondary);
    margin-top: var(--spacing-0-5);
  }

  .services-stack {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: var(--spacing-8);
    margin-bottom: var(--spacing-8);
  }

  .watchdog-stale-text {
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
  }

  .watchdog-skeleton {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    padding: var(--spacing-2) 0;
  }

  .watchdog-content {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    padding: var(--spacing-2) 0;
  }

  .watchdog-row {
    font-size: var(--font-size-sm);
    color: var(--fg-primary);
  }

  .watchdog-interception-alert {
    color: var(--danger);
    font-weight: 600;
  }

  .watchdog-error-row {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    color: var(--danger);
    word-break: break-word;
    white-space: pre-wrap;
  }

  .watchdog-footer {
    display: flex;
    justify-content: flex-start;
    margin-top: var(--spacing-3);
  }

  @media (max-width: 1024px) {
    .services-top-grid,
    .services-bottom-grid {
      grid-template-columns: 1fr;
    }
  }

  @media (max-width: 768px) {
    .channel-row {
      flex-direction: column;
      align-items: flex-start;
    }
  }

  @media (max-width: 480px) {
    .kernel-card-row {
      flex-wrap: wrap;
    }

    .kernel-card-actions {
      padding: 0 var(--card-pad) var(--spacing-3);
      margin-left: auto;
    }
  }

  /* Версия ядра рядом с названием в выборе активного ядра */
  .k-ver {
    font-size: var(--font-size-xs);
    font-weight: normal;
  }
</style>
