<script lang="ts">
  import { onMount, onDestroy, untrack } from 'svelte';
  import { t, currentLang, pluralize } from './i18n';
  import {
    showToast,
    showConfirm,
    capabilities,
    fetchCapabilities,
    isXray,
    isMihomo,
    mihomoApiReady,
    kernelKnown
  } from './stores';
  import { apiFetch, apiFetchJSON } from './lib/api';
  import { notifyApplyOutcome, type ApplyResult } from './lib/serviceApply';
  import PageHeader from './PageHeader.svelte';
  import Badge from './components/Badge.svelte';
  import SegmentedControl from './components/SegmentedControl.svelte';
  import Tabs, { type TabItem } from './components/Tabs.svelte';
  import Section from './components/Section.svelte';
  import EmptyState from './components/EmptyState.svelte';
  import Icon from './lib/components/Icon.svelte';
  import TrafficLimitsTab from './components/traffic/TrafficLimitsTab.svelte';

  interface TrafficPoint {
    up: number;
    down: number;
    time: number;
  }

  interface ClientTraffic {
    ip: string;
    upload: number;
    download: number;
    total_bytes: number;
    active_connections: number;
  }

  interface Peaks {
    peak_hour_up: number;
    peak_hour_down: number;
    peak_day_up: number;
    peak_day_down: number;
    peak_week_up: number;
    peak_week_down: number;
    peak_hour_up_time?: number;
    peak_hour_down_time?: number;
    peak_day_up_time?: number;
    peak_day_down_time?: number;
    peak_week_up_time?: number;
    peak_week_down_time?: number;
    hour_start: number;
    day_start: number;
    week_start: number;
  }

  // Вкладки страницы (D-17): «Статистика» — прежнее содержимое, «Лимиты» — лимиты трафика.
  // Адрес #/traffic?tab=limits открывает «Лимиты»; любое другое значение tab — «Статистику».
  type PageTab = 'stats' | 'limits';

  function hashQuery(): URLSearchParams {
    return new URLSearchParams(window.location.hash.split('?')[1] ?? '');
  }

  /** Вкладка из адреса; null — параметра tab нет. */
  function hashTab(): PageTab | null {
    const tab = hashQuery().get('tab');
    if (tab === null) return null;
    return tab === 'limits' ? 'limits' : 'stats';
  }

  let activeTab = $state<PageTab>(hashTab() ?? 'stats');
  // Вкладку выбрали руками или адресом: адрес без tab (переход из меню) её не сбрасывает.
  let tabChosen = $state(hashTab() !== null);
  // Параметры перехода из карточки группы: new=1&group=<id> — форма нового лимита с
  // предвыбранной группой, quota=<id> — карточка лимита. Обновляются тем же hashchange.
  let linkQuery = $state(hashQuery().toString());
  let linkParams = $derived(new URLSearchParams(linkQuery));
  let linkNew = $derived(linkParams.get('new') === '1');
  let linkGroup = $derived(linkParams.get('group') ?? '');
  let linkQuota = $derived(linkParams.get('quota') ?? '');
  // Ссылка, форма которой закрыта: вкладка «Лимиты» размонтируется при переключении,
  // поэтому признак живёт здесь и форма по той же ссылке не открывается повторно.
  let dismissedLink = $state('');

  let pageTabs = $derived<TabItem[]>([
    { value: 'stats', label: $t('traffic.tab_stats'), testId: 'traffic-tab-stats' },
    { value: 'limits', label: $t('traffic.tab_limits'), testId: 'traffic-tab-limits' }
  ]);

  function onHashChange() {
    const nextQuery = hashQuery().toString();
    if (nextQuery !== linkQuery) dismissedLink = '';
    linkQuery = nextQuery;
    const next = hashTab();
    if (next !== null) {
      tabChosen = true;
      activeTab = next;
    } else if (!tabChosen) {
      activeTab = 'stats';
    }
  }

  type Timeframe = '1m' | '5m' | '15m' | '1h';
  let activeTimeframe: Timeframe = $state('1m');

  const timeframePoints: Record<Timeframe, number> = {
    '1m': 60,
    '5m': 300,
    '15m': 900,
    '1h': 3600
  };

  let allTrafficData: TrafficPoint[] = $state([]);
  let frozenPoints: TrafficPoint[] | null = $state(null);
  let isPaused = $state(false);
  let showDownload = $state(true);
  let showUpload = $state(true);

  let ws: WebSocket | null = null;
  let connected = $state(false);
  // Mihomo feeds the chart; while its API is down no samples will ever arrive.
  let coreOffline = $derived($kernelKnown && !$isXray && !$capabilities?.mihomo?.reachable);
  let totalUp = $state(0);
  let totalDown = $state(0);
  let sessionUp = $state(0);
  let sessionDown = $state(0);
  let lastTickTime = 0;

  // Active connections
  let activeConnectionsCount = $state(0);
  let tcpConnectionsCount = $state(0);
  let udpConnectionsCount = $state(0);

  // Top clients
  let topClients: ClientTraffic[] = $state([]);
  // Sum of total_bytes across ALL LAN clients (server-side, before truncation to top 5)
  let totalClientsBytes = $state(0);

  // Connection history for stats
  const CONN_HISTORY_MAX = 3600; // 1 hour at 1 sample/sec
  let connHistory: { ts: number; count: number }[] = $state([]);

  let peaks: Peaks = $state({
    peak_hour_up: 0,
    peak_hour_down: 0,
    peak_day_up: 0,
    peak_day_down: 0,
    peak_week_up: 0,
    peak_week_down: 0,
    peak_hour_up_time: 0,
    peak_hour_down_time: 0,
    peak_day_up_time: 0,
    peak_day_down_time: 0,
    peak_week_up_time: 0,
    peak_week_down_time: 0,
    hour_start: 0,
    day_start: 0,
    week_start: 0
  });

  // Crosshair & tooltip state
  let hoveredPoint: TrafficPoint | null = $state(null);
  let crosshairSvgX = $state(0);
  let tooltipX = $state(0);
  let tooltipY = $state(0);

  let connDeltaPerMin = $derived.by(() => {
    if (connHistory.length < 2) return null;
    const now = connHistory[connHistory.length - 1];
    if (now.ts - connHistory[0].ts < 60000) return null;
    let minuteAgo = connHistory[0];
    for (let i = connHistory.length - 1; i >= 0; i--) {
      if (now.ts - connHistory[i].ts >= 60000) {
        minuteAgo = connHistory[i];
        break;
      }
    }
    return now.count - minuteAgo.count;
  });

  let connPeakHour = $derived(connHistory.reduce((max, h) => (h.count > max ? h.count : max), 0));

  let visibleTrafficData = $derived.by(() => {
    const maxPts = timeframePoints[activeTimeframe];
    return allTrafficData.slice(-maxPts);
  });

  let totalClientsTraffic = $derived.by(() => {
    // Prefer the server-computed total across ALL clients so the per-client
    // share reflects the real network, not just the visible top-5 subset.
    if (totalClientsBytes > 0) return totalClientsBytes;
    return topClients.reduce((sum, c) => sum + c.total_bytes, 0) || 1;
  });

  function formatSpeed(bytesPerSecond: number): string {
    if (!bytesPerSecond || bytesPerSecond <= 0) return '0 B/s';
    const k = 1024;
    const sizes = ['B/s', 'KB/s', 'MB/s', 'GB/s', 'TB/s'];
    const i = Math.max(
      0,
      Math.min(sizes.length - 1, Math.floor(Math.log(bytesPerSecond) / Math.log(k)))
    );
    return parseFloat((bytesPerSecond / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i];
  }

  function formatBytes(bytes: number): string {
    if (!bytes || bytes <= 0) return '0 B';
    const k = 1024;
    const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
    const i = Math.max(0, Math.min(sizes.length - 1, Math.floor(Math.log(bytes) / Math.log(k))));
    return parseFloat((bytes / Math.pow(k, i)).toFixed(2)) + ' ' + sizes[i];
  }

  function formatTime(ts?: number): string {
    if (!ts || ts === 0) return '—';
    const d = new Date(ts * 1000);
    const hours = String(d.getHours()).padStart(2, '0');
    const mins = String(d.getMinutes()).padStart(2, '0');
    return `${hours}:${mins}`;
  }

  function formatTooltipTime(ts: number): string {
    const d = new Date(ts);
    const hours = String(d.getHours()).padStart(2, '0');
    const mins = String(d.getMinutes()).padStart(2, '0');
    const secs = String(d.getSeconds()).padStart(2, '0');
    return `${hours}:${mins}:${secs}`;
  }

  function togglePause() {
    isPaused = !isPaused;
    if (isPaused) {
      frozenPoints = [...visibleTrafficData];
    } else {
      frozenPoints = null;
      hoveredPoint = null;
    }
  }

  let reconnectTimeout: ReturnType<typeof setTimeout> | null = null;
  let reconnectDelay = 1000;
  const MAX_RECONNECT_DELAY = 16000;

  // Сокет трафика живой у Mihomo: при другом активном ядре, в конфликте или пока API не
  // отвечает сервер ответил бы 409 ещё до апгрейда, и страница бесконечно штурмовала бы
  // маршрут с переподключениями. Условие берётся из единого состояния ядра (сторы), а не
  // из сырых данных capabilities.
  const trafficWsAllowed = $derived($isMihomo && $mihomoApiReady);

  function connect() {
    if (!trafficWsAllowed) return;

    // Guard against overlapping connects: a visibilitychange firing while a
    // fresh reconnect attempt is still CONNECTING must not open a second
    // socket — the first one's handlers would stay attached and double up
    // every WS-driven update once it finishes connecting.
    if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) {
      return;
    }

    if (reconnectTimeout) {
      clearTimeout(reconnectTimeout);
      reconnectTimeout = null;
    }

    const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const url = `${protocol}//${window.location.host}/api/traffic/ws`;

    ws = new WebSocket(url);

    ws.onopen = () => {
      connected = true;
      lastTickTime = 0;
      reconnectDelay = 1000;
    };

    const applyLiveTrafficFrame = (
      data: {
        connections?: number;
        tcp_connections?: number;
        udp_connections?: number;
        peaks?: typeof peaks;
        top_clients?: typeof topClients;
        total_clients_bytes?: number;
      },
      upSpeed: number,
      downSpeed: number,
      elapsedSec: number,
      now: number
    ) => {
      totalUp = upSpeed;
      totalDown = downSpeed;
      if (elapsedSec > 0) {
        sessionUp += upSpeed * elapsedSec;
        sessionDown += downSpeed * elapsedSec;
      }
      activeConnectionsCount = data.connections || 0;
      tcpConnectionsCount = data.tcp_connections || 0;
      udpConnectionsCount = data.udp_connections || 0;

      connHistory.push({ ts: now, count: activeConnectionsCount });
      if (connHistory.length > CONN_HISTORY_MAX) connHistory.shift();

      if (data.peaks) peaks = data.peaks;
      if (data.top_clients) topClients = data.top_clients;
      if (typeof data.total_clients_bytes === 'number') {
        totalClientsBytes = data.total_clients_bytes;
      }
    };

    ws.onmessage = (event) => {
      if (typeof document !== 'undefined' && document.hidden) return;
      try {
        const data = JSON.parse(event.data);
        const upSpeed = data.up || 0;
        const downSpeed = data.down || 0;
        const now = Date.now();

        // Keep buffering into allTrafficData and bookkeeping lastTickTime even
        // while paused — the main chart resumes from this buffer via
        // frozenPoints, and lastTickTime must stay current so a resumed
        // session doesn't multiply the instantaneous speed by the entire
        // paused interval on the next tick.
        allTrafficData.push({
          up: upSpeed,
          down: downSpeed,
          time: now
        });

        // Retain max 3600 points (1 hour buffer)
        if (allTrafficData.length > 3600) {
          allTrafficData = allTrafficData.slice(-3600);
        }

        const elapsedSec = lastTickTime > 0 ? (now - lastTickTime) / 1000 : 0;
        lastTickTime = now;

        // "Paused" implies the whole live view is frozen for inspection —
        // skip every other state update so KPI cards, sparklines, top
        // clients and peaks stop changing while the badge reads "Paused".
        if (!isPaused) {
          applyLiveTrafficFrame(data, upSpeed, downSpeed, elapsedSec, now);
        }
      } catch (e) {
        console.error('traffic ws frame parse failed', e);
      }
    };

    ws.onclose = () => {
      connected = false;
      scheduleReconnect();
    };

    ws.onerror = () => {
      connected = false;
    };
  }

  function scheduleReconnect() {
    // закрытый гейт: сервер ответит 409, таймер переподключения не нужен
    if (!trafficWsAllowed) return;
    if (ws && ws.readyState !== WebSocket.CLOSED) return;
    if (reconnectTimeout) return;

    reconnectTimeout = setTimeout(() => {
      reconnectTimeout = null;
      reconnectDelay = Math.min(reconnectDelay * 2, MAX_RECONNECT_DELAY);
      connect();
    }, reconnectDelay);
  }

  function disconnect() {
    if (reconnectTimeout) {
      clearTimeout(reconnectTimeout);
      reconnectTimeout = null;
    }
    if (ws) {
      ws.onclose = null;
      ws.onerror = null;
      ws.close();
      ws = null;
    }
    connected = false;
    // накопленная задержка не должна задерживать первую попытку при повторном открытии гейта
    reconnectDelay = 1000;
  }

  async function resetStatistics() {
    if (
      !(await showConfirm({
        title: $t('traffic.reset_title'),
        consequence: $t('traffic.reset_confirm'),
        variant: 'danger',
        confirmLabel: $t('app.reset')
      }))
    )
      return;
    try {
      await apiFetchJSON('/api/traffic/reset', { method: 'POST' });
      sessionUp = 0;
      sessionDown = 0;
      allTrafficData = [];
      frozenPoints = null;
      hoveredPoint = null;
      peaks = {
        peak_hour_up: 0,
        peak_hour_down: 0,
        peak_day_up: 0,
        peak_day_down: 0,
        peak_week_up: 0,
        peak_week_down: 0,
        peak_hour_up_time: 0,
        peak_hour_down_time: 0,
        peak_day_up_time: 0,
        peak_day_down_time: 0,
        peak_week_up_time: 0,
        peak_week_down_time: 0,
        hour_start: 0,
        day_start: 0,
        week_start: 0
      };
      showToast('success', $t('app.success'));
    } catch (e: any) {
      if (e?.status === 401) return;
      showToast('error', e instanceof Error ? e.message : String(e));
    }
  }

  // Xray live statistics (D-05, D-06)
  interface XrayTrafficItem {
    tag: string;
    uplink: number;
    downlink: number;
    total: number;
  }

  type XrayStatsTab = 'outbounds' | 'inbounds' | 'users';
  let activeXrayTab = $state<XrayStatsTab>('outbounds');

  let xrayOutbounds = $state<XrayTrafficItem[]>([]);
  let xrayInbounds = $state<XrayTrafficItem[]>([]);
  let xrayUsers = $state<XrayTrafficItem[]>([]);

  let currentXrayList = $derived.by(() => {
    switch (activeXrayTab) {
      case 'inbounds':
        return xrayInbounds;
      case 'users':
        return xrayUsers;
      case 'outbounds':
      default:
        return xrayOutbounds;
    }
  });

  let xrayMonitoringToggling = $state(false);
  let xrayStatsError = $state<string | null>(null);
  let xrayStatsInterval: any = null;

  function parseTrafficMap(
    mapObj: Record<string, { uplink?: number; downlink?: number }>
  ): XrayTrafficItem[] {
    const list: XrayTrafficItem[] = [];
    if (!mapObj || typeof mapObj !== 'object') return list;
    for (const [tag, pair] of Object.entries(mapObj)) {
      if (!pair || typeof pair !== 'object') continue;
      const up = Number((pair as any).uplink || 0);
      const down = Number((pair as any).downlink || 0);
      list.push({
        tag,
        uplink: up,
        downlink: down,
        total: up + down
      });
    }
    return list.sort((a, b) => b.total - a.total || a.tag.localeCompare(b.tag));
  }

  function applyXrayStatsPayload(raw: Record<string, any>) {
    if ('outbounds' in raw || 'inbounds' in raw || 'users' in raw) {
      xrayOutbounds = parseTrafficMap(raw.outbounds || {});
      xrayInbounds = parseTrafficMap(raw.inbounds || {});
      xrayUsers = parseTrafficMap(raw.users || {});
      return;
    }
    xrayOutbounds = parseTrafficMap(raw);
    xrayInbounds = [];
    xrayUsers = [];
  }

  async function fetchXrayStats() {
    if (typeof document !== 'undefined' && document.hidden) return;
    if (!$isXray || !$capabilities?.xray?.grpc_ready) return;

    try {
      const res = await apiFetchJSON<any>('/api/xray/stats');
      xrayStatsError = null;
      const raw = res?.data || res;
      if (raw && typeof raw === 'object') {
        applyXrayStatsPayload(raw);
      }
    } catch (e: any) {
      if (e?.status === 401) return;
      xrayStatsError = e?.message || $t('traffic.connection_lost');
    }
  }

  function startXrayStatsPolling() {
    stopXrayStatsPolling();
    if ($isXray && $capabilities?.xray?.grpc_ready) {
      fetchXrayStats();
      xrayStatsInterval = setInterval(fetchXrayStats, 2000);
    }
  }

  function stopXrayStatsPolling() {
    if (xrayStatsInterval) {
      clearInterval(xrayStatsInterval);
      xrayStatsInterval = null;
    }
    xrayStatsError = null;
  }

  async function toggleXrayMonitoring() {
    if (xrayMonitoringToggling) return;
    const targetState = !$capabilities?.xray?.grpc_ready;
    xrayMonitoringToggling = true;
    try {
      const res = await apiFetch('/api/xray/grpc/monitoring', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ enabled: targetState })
      });
      const data = await res.json();
      if (res.status === 401) return;
      if (res.status === 409) {
        showToast('error', data?.error || $t('xray.grpc.port_conflict'));
        return;
      }
      if (!res.ok) {
        showToast('error', data?.error || $t('xray.grpc.unavailable'));
        return;
      }
      const doneMessage = targetState ? $t('xray.grpc.enabled') : $t('xray.grpc.disabled');
      const apply: Partial<ApplyResult> | undefined = data?.data?.apply;
      if (apply && typeof apply.outcome === 'string') {
        // Исход применения показывает, перезапущен ли Xray, остановлен ли он
        // или рестарт не удался; текст «включено/выключено» — для restarted.
        notifyApplyOutcome(apply as ApplyResult, { restartedMessage: doneMessage });
      } else {
        showToast('success', doneMessage);
      }
      await fetchCapabilities();
    } catch (e: any) {
      if (e?.status === 401) return;
      showToast('error', e?.message || $t('xray.grpc.unavailable'));
    } finally {
      xrayMonitoringToggling = false;
    }
  }

  // Примитив, а не весь объект capabilities: опрос раз в 10 с кладёт в стор новый объект
  // с теми же значениями, и эффект, читающий стор целиком, перезапускался бы на каждом
  // опросе — cleanup обнулял бы xrayStatsError и прятал предупреждение WR-06.
  const isXrayStatsActive = $derived($isXray && $capabilities?.xray?.grpc_ready === true);

  function clearXrayStats() {
    xrayOutbounds = [];
    xrayInbounds = [];
    xrayUsers = [];
  }

  function syncXrayPolling(active: boolean) {
    if (active) {
      startXrayStatsPolling();
    } else {
      stopXrayStatsPolling();
      clearXrayStats();
    }
  }

  $effect(() => {
    const active = isXrayStatsActive;
    // start/stop сами читают $isXray и $capabilities (проверка в fetchXrayStats): вне untrack эти
    // чтения стали бы зависимостями эффекта и вернули перезапуск на каждом опросе
    untrack(() => syncXrayPolling(active));
    return () => {
      stopXrayStatsPolling();
    };
  });

  function handleVisibilityChange() {
    if (!document.hidden) {
      lastTickTime = 0; // avoid huge elapsedSec spike from messages dropped while hidden
      if (trafficWsAllowed && (!ws || ws.readyState !== WebSocket.OPEN)) {
        connect();
      }
      startXrayStatsPolling();
    } else {
      stopXrayStatsPolling();
    }
  }

  function handlePointerMove(e: PointerEvent) {
    const currentPoints = frozenPoints || visibleTrafficData;
    if (currentPoints.length < 1) return;
    const svg = e.currentTarget as SVGSVGElement;
    const rect = svg.getBoundingClientRect();
    if (rect.width <= 0) return;
    const relX = Math.max(0, Math.min(rect.width, e.clientX - rect.left));
    const fraction = relX / rect.width;
    const idx =
      currentPoints.length === 1
        ? 0
        : Math.min(
            currentPoints.length - 1,
            Math.max(0, Math.round(fraction * (currentPoints.length - 1)))
          );
    if (idx >= 0 && idx < currentPoints.length) {
      const nextSvgX =
        currentPoints.length === 1 ? fraction * 1000 : (idx / (currentPoints.length - 1)) * 1000;
      const isRightHalf = nextSvgX > 500;
      const pad = 8;
      const measuredW =
        svg.parentElement?.querySelector<HTMLElement>('.chart-tooltip')?.offsetWidth || 180;
      const tipW = Math.min(measuredW, Math.max(0, rect.width - pad * 2));
      const minX = isRightHalf ? pad + 1.1 * tipW : pad - 0.1 * tipW;
      const maxX = Math.max(
        minX,
        isRightHalf ? rect.width - pad + 0.1 * tipW : rect.width - pad - 1.1 * tipW
      );
      hoveredPoint = currentPoints[idx];
      crosshairSvgX = nextSvgX;
      tooltipX = Math.min(maxX, Math.max(minX, relX));
      tooltipY = Math.max(20, Math.min(rect.height - 70, e.clientY - rect.top));
    }
  }

  function handlePointerLeave() {
    hoveredPoint = null;
  }

  // Подключение и разрыв сокета ведёт гейт: он же закрывает сокет при смене Mihomo на другое
  // ядро. Чтения внутри connect/disconnect уходят в untrack и не становятся зависимостями.
  $effect(() => {
    const allowed = trafficWsAllowed;
    untrack(() => {
      if (allowed) {
        connect();
      } else {
        disconnect();
      }
    });
  });

  onMount(() => {
    window.addEventListener('visibilitychange', handleVisibilityChange);
    window.addEventListener('hashchange', onHashChange);
  });

  onDestroy(() => {
    disconnect();
    stopXrayStatsPolling();
    window.removeEventListener('visibilitychange', handleVisibilityChange);
    window.removeEventListener('hashchange', onHashChange);
  });

  // SVG Chart path generator
  let chartData = $derived.by(() => {
    const points = frozenPoints || visibleTrafficData;
    const width = 1000;
    const height = 240;
    const count = points.length;
    if (count < 1) {
      return {
        dLine: `M 0 ${height} L ${width} ${height}`,
        dArea: '',
        uLine: `M 0 ${height - 1.5} L ${width} ${height - 1.5}`,
        uArea: '',
        maxSpeed: formatSpeed(1024),
        maxVal: 1024,
        pointsCount: 0
      };
    }

    const maxVal = Math.max(...points.map((p) => Math.max(p.up, p.down))) || 1024;

    const getDownloadY = (val: number) => height - (val / maxVal) * (height - 24);
    const getUploadY = (valUp: number, valDown: number) => {
      const y = height - (valUp / maxVal) * (height - 24);
      return valUp === valDown ? y - 1.5 : y;
    };

    if (count === 1) {
      // Одиночная точка первого кадра WS: горизонтальный отрезок без деления на (count - 1)
      const dy = getDownloadY(points[0].down);
      const uy = getUploadY(points[0].up, points[0].down);
      const dLinePath = `M 0 ${dy} L ${width} ${dy}`;
      const dAreaPath = `${dLinePath} L ${width} ${height} L 0 ${height} Z`;
      const uLinePath = `M 0 ${uy} L ${width} ${uy}`;
      const uAreaPath = `${uLinePath} L ${width} ${height} L 0 ${height} Z`;
      return {
        dLine: dLinePath,
        dArea: dAreaPath,
        uLine: uLinePath,
        uArea: uAreaPath,
        maxSpeed: formatSpeed(maxVal),
        maxVal,
        pointsCount: 1
      };
    }

    const step = width / (count - 1);

    // Download path
    let dLinePath = `M 0 ${getDownloadY(points[0].down)}`;
    for (let i = 1; i < count; i++) {
      dLinePath += ` L ${i * step} ${getDownloadY(points[i].down)}`;
    }
    const dAreaPath = `${dLinePath} L ${width} ${height} L 0 ${height} Z`;

    // Upload path
    let uLinePath = `M 0 ${getUploadY(points[0].up, points[0].down)}`;
    for (let i = 1; i < count; i++) {
      uLinePath += ` L ${i * step} ${getUploadY(points[i].up, points[i].down)}`;
    }
    const uAreaPath = `${uLinePath} L ${width} ${height} L 0 ${height} Z`;

    return {
      dLine: dLinePath,
      dArea: dAreaPath,
      uLine: uLinePath,
      uArea: uAreaPath,
      maxSpeed: formatSpeed(maxVal),
      maxVal,
      pointsCount: count
    };
  });

  // Card Sparkline generator (last 20 points)
  let sparklines = $derived.by(() => {
    // Mirror the main chart's frozenPoints behavior so the sparkline cards
    // actually stop moving while paused instead of continuing to animate
    // from the live allTrafficData buffer.
    const points = (frozenPoints || allTrafficData).slice(-20);
    if (points.length < 2) {
      return { uLine: '', uArea: '', dLine: '', dArea: '' };
    }

    const maxUp = Math.max(...points.map((p) => p.up)) || 1;
    const maxDown = Math.max(...points.map((p) => p.down)) || 1;
    const width = 200;
    const height = 42;
    const step = width / (points.length - 1);
    const startX = 0;

    // Up
    let uLine = `M ${startX} ${height - (points[0].up / maxUp) * (height - 8)}`;
    for (let i = 1; i < points.length; i++) {
      uLine += ` L ${startX + i * step} ${height - (points[i].up / maxUp) * (height - 8)}`;
    }
    const uArea = `${uLine} L 200 42 L ${startX} 42 Z`;

    // Down
    let dLine = `M ${startX} ${height - (points[0].down / maxDown) * (height - 8)}`;
    for (let i = 1; i < points.length; i++) {
      dLine += ` L ${startX + i * step} ${height - (points[i].down / maxDown) * (height - 8)}`;
    }
    const dArea = `${dLine} L 200 42 L ${startX} 42 Z`;

    return { uLine, uArea, dLine, dArea };
  });

  let timeLabels = $derived.by(() => {
    const s = $t('traffic.sec');
    const m = $t('traffic.per_min');
    // Пять делений через равные четверти окна. Неразрывный пробел держит «-60 сек» в одну
    // строку на телефоне; промежуточные деления 5 и 15 минут — минуты:секунды без единицы
    const nb = '\u00a0';
    switch (activeTimeframe) {
      case '1m':
        return [`-60${nb}${s}`, `-45${nb}${s}`, `-30${nb}${s}`, `-15${nb}${s}`, $t('traffic.now')];
      case '5m':
        return [`-5${nb}${m}`, '-3:45', '-2:30', '-1:15', $t('traffic.now')];
      case '15m':
        return [`-15${nb}${m}`, '-11:15', '-7:30', '-3:45', $t('traffic.now')];
      case '1h':
        return [`-60${nb}${m}`, `-45${nb}${m}`, `-30${nb}${m}`, `-15${nb}${m}`, $t('traffic.now')];
    }
  });
</script>

<div class="container traffic-page">
  <PageHeader title={$t('traffic.title')} subtitle={$t('traffic.realtime')}>
    {#if activeTab === 'stats' && !$isXray}
      <Badge
        variant="status"
        tone={!connected || coreOffline ? 'neutral' : isPaused ? 'warning' : 'success'}
        pulse={connected && !coreOffline && !isPaused}
      >
        {#if !connected || coreOffline}
          {$t('traffic.offline_badge')}
        {:else if isPaused}
          {$t('traffic.paused_badge')}
        {:else}
          {$t('traffic.live_badge')}
        {/if}
      </Badge>

      <button
        type="button"
        class="btn btn-secondary btn-sm"
        class:btn-active={isPaused}
        onclick={togglePause}
        aria-label={isPaused ? $t('traffic.resume_action') : $t('traffic.pause_action')}
      >
        {#if isPaused}
          <svg viewBox="0 0 24 24" width="14" height="14" fill="currentColor">
            <polygon points="5 3 19 12 5 21 5 3" />
          </svg>
          {$t('traffic.resume_action')}
        {:else}
          <svg viewBox="0 0 24 24" width="14" height="14" fill="currentColor">
            <rect x="6" y="4" width="4" height="16" />
            <rect x="14" y="4" width="4" height="16" />
          </svg>
          {$t('traffic.pause_action')}
        {/if}
      </button>

      <button type="button" class="btn btn-secondary btn-sm btn-reset" onclick={resetStatistics}>
        {$t('traffic.reset_stats')}
      </button>
    {/if}
  </PageHeader>

  <div class="traffic-tabs">
    <Tabs
      variant="line"
      items={pageTabs}
      value={activeTab}
      onchange={(val) => {
        tabChosen = true;
        activeTab = val as PageTab;
      }}
      ariaLabel={$t('traffic.title')}
    />
  </div>

  {#if activeTab === 'stats'}
    <div class="tab-content" role="tabpanel" data-testid="traffic-panel-stats">
      {#if $isXray}
        <!-- Под Xray живого потока Mihomo нет: график, пики, топ клиентов и соединения скрыты -->
        <div class="alert alert-info" data-testid="traffic-xray-mihomo-only">
          <Icon name="info" size={16} class="icon-first-line" />
          <span>{$t('traffic.xray_mihomo_only')}</span>
        </div>
      {:else}
        <!-- Standard Order KPI Grid: 1. Download (Left), 2. Upload (Center), 3. Connections (Right) -->
        <div class="card card-flush traffic-stats-grid">
          <!-- Download Card (TRAF-01: First from left) -->
          <div class="stat-cell stat-card-spark">
            <div class="stat-card-content">
              <div class="stat-label">
                <span class="sw download-bg"></span>
                {$t('traffic.download')}
              </div>
              <div class="stat-value download-color">{formatSpeed(totalDown)}</div>
              <div class="stat-session">
                {$t('traffic.session_stat', { bytes: formatBytes(sessionDown) })}
              </div>
            </div>
            {#if allTrafficData.length >= 2}
              <svg
                class="sparkline"
                viewBox="0 0 200 42"
                preserveAspectRatio="none"
                role="img"
                aria-label={$t('traffic.download_sparkline')}
              >
                <defs>
                  <linearGradient id="sg-download" x1="0" y1="0" x2="0" y2="1">
                    <stop offset="0%" stop-color="var(--accent)" stop-opacity="0.4" />
                    <stop offset="100%" stop-color="var(--accent)" stop-opacity="0" />
                  </linearGradient>
                </defs>
                <path d={sparklines.dArea} fill="url(#sg-download)" />
                <path
                  d={sparklines.dLine}
                  fill="none"
                  stroke="var(--accent)"
                  stroke-width="1.5"
                  vector-effect="non-scaling-stroke"
                />
              </svg>
            {/if}
          </div>

          <!-- Upload Card (TRAF-01: Second) -->
          <div class="stat-cell stat-card-spark">
            <div class="stat-card-content">
              <div class="stat-label">
                <span class="sw upload-bg"></span>
                {$t('traffic.upload')}
              </div>
              <div class="stat-value upload-color">{formatSpeed(totalUp)}</div>
              <div class="stat-session">
                {$t('traffic.session_stat', { bytes: formatBytes(sessionUp) })}
              </div>
            </div>
            {#if allTrafficData.length >= 2}
              <svg
                class="sparkline"
                viewBox="0 0 200 42"
                preserveAspectRatio="none"
                role="img"
                aria-label={$t('traffic.upload_sparkline')}
              >
                <defs>
                  <linearGradient id="sg-upload" x1="0" y1="0" x2="0" y2="1">
                    <stop offset="0%" stop-color="var(--success)" stop-opacity="0.4" />
                    <stop offset="100%" stop-color="var(--success)" stop-opacity="0" />
                  </linearGradient>
                </defs>
                <path d={sparklines.uArea} fill="url(#sg-upload)" />
                <path
                  d={sparklines.uLine}
                  fill="none"
                  stroke="var(--success)"
                  stroke-width="1.5"
                  vector-effect="non-scaling-stroke"
                />
              </svg>
            {/if}
          </div>

          <!-- Active Connections Card (TRAF-01: Third) -->
          <div class="stat-cell stat-card-normal">
            <div class="stat-card-content">
              <div class="stat-label">{$t('traffic.active_connections')}</div>
              <div class="stat-value active-connections-color">{activeConnectionsCount}</div>
              <div class="stat-session conns-protocols">
                {tcpConnectionsCount} TCP · {udpConnectionsCount} UDP
              </div>
              <div class="stat-session conns-dynamics">
                {$t('traffic.dynamics')}
                {#if connDeltaPerMin === null}
                  — / {$t('traffic.per_min')}
                {:else}
                  <span class:delta-up={connDeltaPerMin > 0} class:delta-down={connDeltaPerMin < 0}>
                    {connDeltaPerMin >= 0 ? '+' : ''}{connDeltaPerMin} / {$t('traffic.per_min')}
                  </span>
                {/if}
                · {$t('traffic.hour_peak')}{connPeakHour}
              </div>
            </div>
          </div>
        </div>

        <!-- Main Chart Card with Toolbar (TRAF-02, TRAF-03, TRAF-04) -->
        <div class="card chart-card">
          <div class="chart-header-toolbar">
            <!-- Interactive Legend with filter toggle -->
            <div class="chart-legend">
              <button
                type="button"
                class="key-btn"
                class:key-inactive={!showDownload}
                aria-pressed={showDownload}
                onclick={() => (showDownload = !showDownload)}
                title={$t('traffic.download')}
              >
                <span class="sw download-bg"></span>
                {$t('traffic.download')}
              </button>
              <button
                type="button"
                class="key-btn"
                class:key-inactive={!showUpload}
                aria-pressed={showUpload}
                onclick={() => (showUpload = !showUpload)}
                title={$t('traffic.upload')}
              >
                <span class="sw upload-bg"></span>
                {$t('traffic.upload')}
              </button>
            </div>

            <!-- Timeframe Switcher (TRAF-02) -->
            <div class="timeframe-picker">
              <SegmentedControl
                bind:value={activeTimeframe}
                items={[
                  { value: '1m', label: $t('traffic.timeframe_1m'), class: 'tf-pill' },
                  { value: '5m', label: $t('traffic.timeframe_5m'), class: 'tf-pill' },
                  { value: '15m', label: $t('traffic.timeframe_15m'), class: 'tf-pill' },
                  { value: '1h', label: $t('traffic.timeframe_1h'), class: 'tf-pill' }
                ]}
              />
            </div>
          </div>

          <div class="chart-area-wrapper">
            {#if chartData.pointsCount < 1 && coreOffline}
              <div class="chart-empty">
                <span class="chart-empty-title">{$t('traffic.core_offline_title')}</span>
                <p class="chart-empty-sub">{$t('traffic.core_offline_body')}</p>
              </div>
            {:else if chartData.pointsCount < 1 && !connected}
              <div class="chart-empty">
                <span class="spinner"></span>
                <span class="chart-empty-title">{$t('traffic.waiting')}</span>
                <p class="chart-empty-sub">{$t('traffic.empty_state_body')}</p>
              </div>
            {:else}
              <div class="chart-y-axis">
                <span class="y-label">{chartData.maxSpeed}</span>
                <span class="y-label">{formatSpeed(Math.round(chartData.maxVal * 0.66))}</span>
                <span class="y-label">{formatSpeed(Math.round(chartData.maxVal * 0.33))}</span>
                <span class="y-label">0 B/s</span>
              </div>
              <div class="chart-svg-container">
                <svg
                  viewBox="0 0 1000 240"
                  preserveAspectRatio="none"
                  class="main-traffic-svg"
                  onpointermove={handlePointerMove}
                  onpointerleave={handlePointerLeave}
                  role="img"
                  aria-label={$t('traffic.main_chart')}
                >
                  <defs>
                    <linearGradient id="cg-download-main" x1="0" y1="0" x2="0" y2="1">
                      <stop offset="0%" stop-color="var(--accent)" stop-opacity="0.3" />
                      <stop offset="100%" stop-color="var(--accent)" stop-opacity="0.0" />
                    </linearGradient>
                    <linearGradient id="cg-upload-main" x1="0" y1="0" x2="0" y2="1">
                      <stop offset="0%" stop-color="var(--success)" stop-opacity="0.25" />
                      <stop offset="100%" stop-color="var(--success)" stop-opacity="0.0" />
                    </linearGradient>
                  </defs>

                  <!-- Grid Lines -->
                  <line
                    x1="0"
                    y1="60"
                    x2="1000"
                    y2="60"
                    stroke="var(--border)"
                    opacity="0.4"
                    stroke-dasharray="4"
                    vector-effect="non-scaling-stroke"
                  />
                  <line
                    x1="0"
                    y1="120"
                    x2="1000"
                    y2="120"
                    stroke="var(--border)"
                    opacity="0.4"
                    stroke-dasharray="4"
                    vector-effect="non-scaling-stroke"
                  />
                  <line
                    x1="0"
                    y1="180"
                    x2="1000"
                    y2="180"
                    stroke="var(--border)"
                    opacity="0.4"
                    stroke-dasharray="4"
                    vector-effect="non-scaling-stroke"
                  />

                  <!-- Download Path (TRAF-01 & TRAF-03) -->
                  {#if showDownload}
                    {#if chartData.dArea}
                      <path d={chartData.dArea} fill="url(#cg-download-main)" />
                    {/if}
                    <path
                      d={chartData.dLine}
                      fill="none"
                      stroke="var(--accent)"
                      stroke-width="2"
                      vector-effect="non-scaling-stroke"
                    />
                  {/if}

                  <!-- Upload Path (TRAF-01 & TRAF-03) -->
                  {#if showUpload}
                    {#if chartData.uArea}
                      <path d={chartData.uArea} fill="url(#cg-upload-main)" />
                    {/if}
                    <path
                      d={chartData.uLine}
                      fill="none"
                      stroke="var(--success)"
                      stroke-width="2"
                      vector-effect="non-scaling-stroke"
                    />
                  {/if}

                  <!-- Crosshair Interactive Line (TRAF-03) -->
                  {#if hoveredPoint !== null}
                    <line
                      x1={crosshairSvgX}
                      y1="0"
                      x2={crosshairSvgX}
                      y2="240"
                      stroke="var(--fg-primary)"
                      stroke-width="1.5"
                      stroke-dasharray="3 3"
                      opacity="0.75"
                      vector-effect="non-scaling-stroke"
                    />
                    {#if showDownload}
                      <circle
                        cx={crosshairSvgX}
                        cy={240 - (hoveredPoint.down / chartData.maxVal) * 216}
                        r="4"
                        fill="var(--accent)"
                        stroke="var(--bg-card)"
                        stroke-width="1.5"
                      />
                    {/if}
                    {#if showUpload}
                      <circle
                        cx={crosshairSvgX}
                        cy={240 - (hoveredPoint.up / chartData.maxVal) * 216}
                        r="4"
                        fill="var(--success)"
                        stroke="var(--bg-card)"
                        stroke-width="1.5"
                      />
                    {/if}
                  {/if}
                </svg>

                <!-- Floating Interactive Tooltip (TRAF-03) -->
                {#if hoveredPoint !== null}
                  <div
                    class="chart-tooltip"
                    style="left: {tooltipX}px; top: {tooltipY}px; transform: translate({crosshairSvgX >
                    500
                      ? '-110%'
                      : '10%'}, -50%);"
                  >
                    <div class="tt-time">{formatTooltipTime(hoveredPoint.time)}</div>
                    <div class="tt-row tt-down">
                      <span class="tt-label">↓ {$t('traffic.download')}:</span>
                      <span class="tt-val">{formatSpeed(hoveredPoint.down)}</span>
                    </div>
                    <div class="tt-row tt-up">
                      <span class="tt-label">↑ {$t('traffic.upload')}:</span>
                      <span class="tt-val">{formatSpeed(hoveredPoint.up)}</span>
                    </div>
                  </div>
                {/if}
              </div>
            {/if}
          </div>

          <div class="chart-x">
            {#each timeLabels as label, i (i)}
              <span>{label}</span>
            {/each}
          </div>
        </div>
      {/if}

      <!-- Bottom Analytics Grid (TRAF-05 Peak Load & TRAF-06 Top Clients) -->
      <div class="traffic-analytics-grid" class:xray-only={$isXray}>
        {#if !$isXray}
          <!-- Peak Load Cards (TRAF-05: timestamps & separated rows) -->
          <Section title={$t('traffic.peak_load')} description={$t('traffic.peak_load_desc')}>
            <div class="card card-flush analytics-section-card">
              <div class="peak-cards-grid">
                <!-- Hour Peak -->
                <div class="peak-period-card">
                  <div class="peak-period-title">{$t('traffic.peak_hour_title')}</div>
                  <div class="peak-metric-row">
                    <span class="peak-flow download-color">
                      <span class="peak-arrow">↓</span>
                      {$t('traffic.download')}:
                    </span>
                    <span class="peak-val">{formatSpeed(peaks.peak_hour_down)}</span>
                    <span class="peak-ts">{formatTime(peaks.peak_hour_down_time)}</span>
                  </div>
                  <div class="peak-metric-row">
                    <span class="peak-flow upload-color">
                      <span class="peak-arrow">↑</span>
                      {$t('traffic.upload')}:
                    </span>
                    <span class="peak-val">{formatSpeed(peaks.peak_hour_up)}</span>
                    <span class="peak-ts">{formatTime(peaks.peak_hour_up_time)}</span>
                  </div>
                </div>

                <!-- Day Peak -->
                <div class="peak-period-card">
                  <div class="peak-period-title">{$t('traffic.peak_day_title')}</div>
                  <div class="peak-metric-row">
                    <span class="peak-flow download-color">
                      <span class="peak-arrow">↓</span>
                      {$t('traffic.download')}:
                    </span>
                    <span class="peak-val">{formatSpeed(peaks.peak_day_down)}</span>
                    <span class="peak-ts">{formatTime(peaks.peak_day_down_time)}</span>
                  </div>
                  <div class="peak-metric-row">
                    <span class="peak-flow upload-color">
                      <span class="peak-arrow">↑</span>
                      {$t('traffic.upload')}:
                    </span>
                    <span class="peak-val">{formatSpeed(peaks.peak_day_up)}</span>
                    <span class="peak-ts">{formatTime(peaks.peak_day_up_time)}</span>
                  </div>
                </div>

                <!-- Week Peak -->
                <div class="peak-period-card">
                  <div class="peak-period-title">{$t('traffic.peak_week_title')}</div>
                  <div class="peak-metric-row">
                    <span class="peak-flow download-color">
                      <span class="peak-arrow">↓</span>
                      {$t('traffic.download')}:
                    </span>
                    <span class="peak-val">{formatSpeed(peaks.peak_week_down)}</span>
                    <span class="peak-ts">{formatTime(peaks.peak_week_down_time)}</span>
                  </div>
                  <div class="peak-metric-row">
                    <span class="peak-flow upload-color">
                      <span class="peak-arrow">↑</span>
                      {$t('traffic.upload')}:
                    </span>
                    <span class="peak-val">{formatSpeed(peaks.peak_week_up)}</span>
                    <span class="peak-ts">{formatTime(peaks.peak_week_up_time)}</span>
                  </div>
                </div>
              </div>
            </div>
          </Section>

          <!-- Top LAN Devices (TRAF-06) -->
          <Section title={$t('traffic.top_clients')} description={$t('traffic.top_clients_desc')}>
            <div class="card card-flush analytics-section-card clients-card">
              {#if topClients.length === 0}
                <EmptyState
                  title={$t('traffic.top_clients_empty_title')}
                  description={$t('traffic.top_clients_empty_desc')}
                />
              {:else}
                <div class="clients-list">
                  {#each topClients as client, i (i)}
                    {@const sharePercent = Math.min(
                      100,
                      Math.max(2, Math.round((client.total_bytes / totalClientsTraffic) * 100))
                    )}
                    <div class="client-row">
                      <div class="client-info">
                        <div class="client-ip-box">
                          <span class="client-icon">
                            <svg
                              viewBox="0 0 24 24"
                              width="14"
                              height="14"
                              fill="none"
                              stroke="currentColor"
                              stroke-width="2"
                            >
                              <rect x="2" y="3" width="20" height="14" rx="2" />
                              <line x1="8" y1="21" x2="16" y2="21" />
                              <line x1="12" y1="17" x2="12" y2="21" />
                            </svg>
                          </span>
                          <span class="client-ip mono">{client.ip}</span>
                          <span class="badge-sessions">
                            {pluralize(
                              client.active_connections,
                              $t('conn.sessions_count_one', {
                                count: String(client.active_connections)
                              }),
                              $t('conn.sessions_count_few', {
                                count: String(client.active_connections)
                              }),
                              $t('conn.sessions_count_many', {
                                count: String(client.active_connections)
                              }),
                              $currentLang
                            )}
                          </span>
                        </div>
                        <div class="client-bytes">{formatBytes(client.total_bytes)}</div>
                      </div>
                      <div class="client-progress-track">
                        <div class="client-progress-bar" style="width: {sharePercent}%;"></div>
                      </div>
                      <div class="client-meta-sub">
                        <span class="download-color">↓ {formatBytes(client.download)}</span>
                        <span class="sep">·</span>
                        <span class="upload-color">↑ {formatBytes(client.upload)}</span>
                        <span class="share-label">{sharePercent}% {$t('traffic.session')}</span>
                      </div>
                    </div>
                  {/each}
                </div>
              {/if}
            </div>
          </Section>
        {/if}

        {#if $isXray}
          <!-- Xray Live Statistics Section (D-05, D-06) -->
          <div class="xray-stats-section">
            <Section title={$t('traffic.xray.section_title')} description={$t('traffic.xray.hint')}>
              {#snippet meta()}
                <button
                  type="button"
                  class="btn btn-sm"
                  class:btn-primary={$capabilities?.xray?.grpc_ready}
                  class:btn-secondary={!$capabilities?.xray?.grpc_ready}
                  data-testid="xray-grpc-toggle-btn"
                  onclick={toggleXrayMonitoring}
                  disabled={xrayMonitoringToggling}
                  title={$t('xray.grpc.hint')}
                >
                  {$capabilities?.xray?.grpc_ready
                    ? $t('xray.grpc.disable')
                    : $t('xray.grpc.enable')}
                </button>
              {/snippet}
              <div
                class="card analytics-section-card xray-stats-card"
                data-testid="xray-stats-section"
              >
                {#if xrayStatsError && $capabilities?.xray?.grpc_ready}
                  <div
                    class="alert alert-warning xray-stats-error-alert"
                    data-testid="xray-stats-error-alert"
                  >
                    <Icon name="warning" size={16} class="icon-first-line" />
                    <span>{$t('traffic.xray.connection_lost')} ({xrayStatsError})</span>
                  </div>
                {/if}

                {#if $capabilities?.xray?.grpc_ready && !xrayStatsError}
                  <div class="xray-stats-tabs">
                    <Tabs
                      bind:value={activeXrayTab}
                      items={[
                        {
                          value: 'outbounds',
                          label: `${$t('traffic.xray.tab_outbounds')} (${xrayOutbounds.length})`,
                          testId: 'xray-tab-outbounds'
                        },
                        {
                          value: 'inbounds',
                          label: `${$t('traffic.xray.tab_inbounds')} (${xrayInbounds.length})`,
                          testId: 'xray-tab-inbounds'
                        },
                        {
                          value: 'users',
                          label: `${$t('traffic.xray.tab_users')} (${xrayUsers.length})`,
                          testId: 'xray-tab-users'
                        }
                      ]}
                    />
                  </div>
                {/if}

                {#if !$capabilities?.xray?.grpc_ready}
                  <div class="alert alert-info" data-testid="xray-stats-disabled-hint">
                    <Icon name="info" size={16} class="icon-first-line" />
                    <span>{$t('traffic.xray.unavailable')}</span>
                  </div>
                {:else if currentXrayList.length === 0}
                  <div class="text-muted xray-stats-empty" data-testid="xray-stats-empty">
                    {$t('traffic.xray.no_data')}
                  </div>
                {:else}
                  <div class="table-responsive" data-testid="xray-stats-table">
                    <table class="data-table">
                      <thead>
                        <tr>
                          <th>
                            {activeXrayTab === 'outbounds'
                              ? $t('traffic.xray.outbound')
                              : activeXrayTab === 'inbounds'
                                ? $t('traffic.xray.inbound')
                                : $t('traffic.xray.user')}
                          </th>
                          <th>{$t('traffic.xray.downlink')}</th>
                          <th>{$t('traffic.xray.uplink')}</th>
                          <th>{$t('traffic.total')}</th>
                        </tr>
                      </thead>
                      <tbody>
                        {#each currentXrayList as item (item.tag)}
                          <tr data-testid="xray-stats-row">
                            <td>
                              <span
                                class="badge badge--tag"
                                class:badge-info={activeXrayTab === 'outbounds'}
                                class:badge-success={activeXrayTab === 'inbounds'}
                                class:badge-neutral={activeXrayTab === 'users'}
                                data-testid="xray-stats-tag"
                              >
                                {item.tag}
                              </span>
                            </td>
                            <td class="num download-color">
                              ↓ {formatBytes(item.downlink)}
                            </td>
                            <td class="num upload-color">
                              ↑ {formatBytes(item.uplink)}
                            </td>
                            <td class="num text-muted">
                              {formatBytes(item.total)}
                            </td>
                          </tr>
                        {/each}
                      </tbody>
                    </table>
                  </div>
                {/if}
              </div>
            </Section>
          </div>
        {/if}
      </div>
    </div>
  {:else}
    <div class="tab-content" role="tabpanel" data-testid="traffic-panel-limits">
      <TrafficLimitsTab newLimit={linkNew} group={linkGroup} quota={linkQuota} bind:dismissedLink />
    </div>
  {/if}
</div>

<style>
  .traffic-page :global(.page-header-content),
  .traffic-page :global(.page-header-actions) {
    align-items: center;
  }

  /* Xray live-stats slices (Phase 111) */
  .xray-stats-tabs {
    margin-bottom: var(--spacing-3);
  }

  .xray-stats-empty {
    padding: var(--spacing-4) 0;
    text-align: center;
  }

  .table-responsive {
    overflow-x: auto;
  }

  .xray-stats-error-alert {
    margin-bottom: var(--spacing-3);
    align-items: center;
  }

  .text-muted {
    color: var(--fg-secondary);
  }

  .btn-reset {
    color: var(--danger);
  }

  .btn-reset:hover {
    background: color-mix(in srgb, var(--danger) 12%, transparent);
    border-color: var(--danger);
  }

  /* KPI — одна полоса метрик с тонкими разделителями (как на дашборде),
     а не три отдельные карточки. */
  .traffic-stats-grid {
    display: grid;
    grid-template-columns: repeat(3, 1fr);
    margin-bottom: var(--spacing-6);
  }

  .stat-cell + .stat-cell {
    border-left: 1px solid var(--border);
  }

  @media (max-width: 1024px) {
    .traffic-stats-grid {
      grid-template-columns: 1fr;
    }

    .stat-cell + .stat-cell {
      border-left: 0;
      border-top: 1px solid var(--border);
    }
  }

  .stat-card-spark,
  .stat-card-normal {
    padding: var(--spacing-4) var(--card-pad);
    position: relative;
    min-height: 130px;
    display: flex;
    flex-direction: column;
    justify-content: space-between;
    overflow: hidden;
    box-sizing: border-box;
  }

  .stat-card-content {
    padding: 0;
    z-index: var(--z-sticky);
  }

  .stat-label {
    display: flex;
    align-items: center;
    gap: var(--spacing-1-5);
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    font-weight: 600;
  }

  .stat-value {
    font-size: var(--font-size-3xl);
    font-weight: 600;
    font-family: var(--font-family-sans);
    font-variant-numeric: tabular-nums;
    letter-spacing: -0.01em;
    line-height: 1.2;
    margin-top: var(--spacing-1);
  }

  .stat-session {
    font-size: var(--font-size-xs);
    font-family: var(--font-family-sans);
    font-variant-numeric: tabular-nums;
    color: var(--fg-dim);
    margin-top: var(--spacing-1);
  }

  .conns-protocols {
    color: var(--fg-primary);
    font-weight: 600;
  }

  .conns-dynamics {
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    margin-top: var(--spacing-0-5);
  }

  .delta-up {
    color: var(--accent);
  }

  .delta-down {
    color: var(--fg-dim);
  }

  .upload-color {
    color: var(--success);
  }

  .download-color {
    color: var(--accent);
  }

  .active-connections-color {
    color: var(--fg-primary);
  }

  .sparkline {
    position: absolute;
    right: 0;
    bottom: 0;
    width: 60%;
    height: 48px;
    pointer-events: none;
    z-index: 1;
  }

  /* Chart Card */
  .chart-card {
    padding: var(--spacing-5) var(--spacing-6);
  }

  .chart-header-toolbar {
    display: flex;
    justify-content: space-between;
    align-items: center;
    margin-bottom: var(--spacing-4);
    flex-wrap: wrap;
    gap: var(--spacing-3);
  }

  .chart-legend {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: var(--spacing-2);
  }

  .key-btn {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
    min-height: var(--btn-h);
    height: var(--btn-h);
    font-size: var(--font-size-xs);
    font-weight: 600;
    color: var(--fg-primary);
    background: transparent;
    border: none;
    cursor: pointer;
    padding: 0 var(--spacing-2);
    border-radius: var(--radius-sm);
    transition:
      opacity var(--transition-normal),
      background var(--transition-normal);
  }

  .key-btn:hover {
    background: var(--bg-elevated);
  }

  .key-btn.key-inactive {
    color: var(--fg-dim);
    text-decoration: line-through;
  }

  .key-btn.key-inactive .sw {
    opacity: 0.35;
  }

  .sw {
    display: inline-block;
    width: 10px;
    height: 10px;
    border-radius: var(--radius-xs);
  }

  .download-bg {
    background: var(--accent);
  }

  .upload-bg {
    background: var(--success);
  }

  .timeframe-picker {
    display: inline-flex;
    align-items: center;
    max-width: 100%;
  }

  .chart-area-wrapper {
    display: flex;
    height: 240px;
    position: relative;
  }

  .chart-empty {
    width: 100%;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: var(--spacing-2);
  }

  .chart-empty-title {
    font-weight: 600;
    color: var(--fg-primary);
  }

  .chart-empty-sub {
    font-size: var(--font-size-sm);
    color: var(--fg-dim);
    margin: 0;
  }

  .chart-y-axis {
    display: flex;
    flex-direction: column;
    justify-content: space-between;
    padding-right: var(--spacing-3);
    font-size: var(--font-size-xs);
    font-family: var(--font-family-sans);
    font-variant-numeric: tabular-nums;
    color: var(--fg-dim);
    text-align: right;
    min-width: 65px;
    user-select: none;
  }

  .chart-svg-container {
    flex: 1;
    position: relative;
    overflow: hidden;
  }

  .main-traffic-svg {
    width: 100%;
    height: 100%;
    cursor: crosshair;
  }

  .chart-tooltip {
    position: absolute;
    pointer-events: none;
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    padding: var(--spacing-2) var(--spacing-3);
    box-shadow: var(--shadow-md);
    z-index: var(--z-sticky);
    min-width: 150px;
    max-width: calc(100% - 2 * var(--spacing-2));
  }

  .tt-time {
    font-size: var(--font-size-xs);
    font-weight: 600;
    color: var(--fg-dim);
    margin-bottom: var(--spacing-1);
    font-family: var(--font-family-mono);
    border-bottom: 1px solid var(--border);
    padding-bottom: var(--spacing-1);
  }

  .tt-row {
    display: flex;
    justify-content: space-between;
    align-items: center;
    font-size: var(--font-size-xs);
    gap: var(--spacing-2);
    margin-top: var(--spacing-1);
  }

  .tt-down {
    color: var(--accent);
  }

  .tt-up {
    color: var(--success);
  }

  .tt-val {
    font-family: var(--font-family-mono);
    font-weight: 600;
  }

  .chart-x {
    display: flex;
    justify-content: space-between;
    padding: var(--spacing-2) 0 0 calc(var(--spacing-16) + var(--spacing-3));
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    font-family: var(--font-family-mono);
  }

  /* Телефон: пять подписей в ~280 px слипались. Деления равномерные, поэтому остаются
     крайние и среднее — они по-прежнему стоят на своих местах (0, ½, 1) */
  @media (max-width: 768px) {
    .chart-x span:nth-child(2),
    .chart-x span:nth-child(4) {
      display: none;
    }
  }

  /* Analytics Grid (2 Columns) */
  .traffic-analytics-grid {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: var(--spacing-8) var(--spacing-6);
    margin-top: var(--spacing-8);
    align-items: stretch;
  }

  .traffic-analytics-grid > :global(.page-section > .card) {
    flex: 1;
  }

  .xray-stats-section {
    grid-column: 1 / -1;
    min-width: 0;
    max-width: 100%;
  }

  .xray-stats-tabs {
    min-width: 0;
    max-width: 100%;
  }

  .traffic-tabs {
    margin-bottom: var(--spacing-4);
  }

  /* Под Xray над счётчиками стоит только плашка: большой отступ сетки не нужен */
  .traffic-analytics-grid.xray-only {
    margin-top: var(--spacing-4);
  }

  @media (max-width: 1024px) {
    .traffic-analytics-grid {
      grid-template-columns: minmax(0, 1fr);
    }
  }

  .xray-stats-card {
    padding: var(--card-pad);
    min-width: 0;
    max-width: 100%;
  }

  /* Peak Cards */
  .peak-cards-grid {
    display: grid;
    grid-template-columns: repeat(3, 1fr);
    height: 100%;
  }

  @media (max-width: 768px) {
    .peak-cards-grid {
      grid-template-columns: 1fr;
    }
  }

  /* Периоды — ячейки одной полосы, а не плитки внутри карточки. */
  .peak-period-card {
    padding: var(--spacing-4) var(--card-pad);
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2-5);
  }

  .peak-period-card + .peak-period-card {
    border-left: 1px solid var(--border);
  }

  .peak-period-title {
    font-size: var(--font-size-xs);
    font-weight: 600;
    color: var(--fg-dim);
  }

  .peak-metric-row {
    display: flex;
    flex-direction: column;
    font-size: var(--font-size-xs);
  }

  /* Телефон: периоды друг под другом, разделитель сверху (а не слева, как у колонок);
     загрузка и отдача внутри периода — рядом, иначе каждый период занимал шесть строк */
  @media (max-width: 768px) {
    .peak-period-card {
      display: grid;
      grid-template-columns: 1fr 1fr;
      gap: var(--spacing-2) var(--spacing-4);
    }

    .peak-period-title {
      grid-column: 1 / -1;
    }

    .peak-period-card + .peak-period-card {
      border-left: 0;
      border-top: 1px solid var(--border);
    }
  }

  .peak-flow {
    font-weight: 600;
    font-size: var(--font-size-xs);
    display: flex;
    align-items: center;
    gap: var(--spacing-0-5);
  }

  .peak-val {
    font-size: var(--font-size-base);
    font-weight: 600;
    color: var(--fg-primary);
    margin-top: 1px;
    font-family: var(--font-family-sans);
    font-variant-numeric: tabular-nums;
  }

  .peak-ts {
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    font-family: var(--font-family-mono);
  }

  /* Top Clients List */
  .clients-list {
    display: flex;
    flex-direction: column;
  }

  .client-row {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1-5);
    padding: var(--spacing-3) var(--card-pad);
  }

  .client-row + .client-row {
    border-top: 1px solid var(--border);
  }

  .client-info {
    display: flex;
    justify-content: space-between;
    align-items: center;
  }

  .client-ip-box {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
  }

  .client-icon {
    color: var(--fg-dim);
    display: flex;
    align-items: center;
  }

  .client-ip {
    font-weight: 600;
    font-size: var(--font-size-sm);
    color: var(--fg-primary);
  }

  .badge-sessions {
    font-size: var(--font-size-xs);
    background: color-mix(in srgb, var(--accent) 12%, transparent);
    color: var(--accent);
    padding: var(--spacing-0-5) var(--spacing-1-5);
    border-radius: var(--radius-sm);
    font-weight: 600;
  }

  .client-bytes {
    font-size: var(--font-size-xs);
    font-weight: 600;
    color: var(--fg-primary);
    font-family: var(--font-family-sans);
    font-variant-numeric: tabular-nums;
  }

  .client-progress-track {
    width: 100%;
    height: 4px;
    background: var(--surface-tint);
    border-radius: var(--radius-xs);
    overflow: hidden;
  }

  .client-progress-bar {
    height: 100%;
    background: linear-gradient(90deg, var(--accent), var(--success));
    border-radius: var(--radius-xs);
    transition: width var(--duration-slow) var(--ease-out);
  }

  .client-meta-sub {
    display: flex;
    align-items: center;
    gap: var(--spacing-1-5);
    font-size: var(--font-size-xs);
    font-family: var(--font-family-mono);
  }

  .client-meta-sub .sep {
    color: var(--fg-dim);
  }

  .share-label {
    color: var(--fg-dim);
    margin-left: auto;
  }

  .mono {
    font-family: var(--font-family-mono);
  }

  .num {
    font-family: var(--font-family-sans);
    font-variant-numeric: tabular-nums;
  }
</style>
