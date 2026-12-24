<script lang="ts">
  import Toggle from '../Toggle.svelte';
  import { onMount, onDestroy } from 'svelte';
  import { SvelteMap, SvelteSet } from 'svelte/reactivity';
  import { t, tp, currentLang } from '../../i18n';
  import { apiFetch, apiFetchJSON } from '../../lib/api';
  import { showToast, showConfirm, lockNav } from '../../stores';
  import { formatBytes } from '../../lib/format';
  import {
    parseRelease,
    splitInlineCode,
    releaseKind,
    type NoteItem,
    type NoteKind,
    type ReleaseKind
  } from '../../lib/releaseNotes';
  import Icon from '../../lib/components/Icon.svelte';
  import Badge, { type BadgeTone } from '../Badge.svelte';
  import Button from '../Button.svelte';
  import Card from '../Card.svelte';
  import SegmentedControl, { type SegmentItem } from '../SegmentedControl.svelte';
  import Section from '../Section.svelte';
  import Select from '../Select.svelte';
  import Spinner from '../Spinner.svelte';
  import { humanizeError } from '../../lib/errorText';
  import { updateState, refreshUpdateState, type UpdateCheckState } from '../../lib/updateNotify';
  import {
    stepLabel,
    failureView,
    apiErrorView,
    type UpdateStatusPayload
  } from '../../lib/updateStatusView';
  import { autoInstallView, autoStateOf, otherAutoVersion } from '../../lib/autoInstallView';

  interface ReleaseNote {
    version: string;
    prerelease: boolean;
    published_at?: string;
    url?: string;
    body: string;
  }

  interface UpdateInfo {
    current_version: string;
    latest_version: string;
    has_update: boolean;
    channel_switch?: boolean;
    ahead_of_channel?: boolean;
    no_prerelease_yet?: boolean;
    channel: string;
    download_size?: number;
    prerelease?: boolean;
    published_at?: string;
    changelog?: string;
    releases?: ReleaseNote[];
  }

  interface Backup {
    name: string;
    version?: string;
    created_at: number;
    size: number;
  }

  type Channel = 'stable' | 'beta';

  let { version }: { version: string } = $props();

  let channel = $state<Channel>('stable');
  let info = $state<UpdateInfo | null>(null);
  let checkError = $state('');
  let checkErrorDetail = $state('');
  let checkedAt = $state<Date | null>(null);
  let checking = $state(false);
  let status = $state<UpdateStatusPayload | null>(null);
  const stepRef = $derived(status ? stepLabel(status) : null);
  const failure = $derived(status ? failureView(status) : null);
  let installing = $state(false);
  let backups = $state<Backup[]>([]);

  let sseSource: EventSource | null = null;
  let reconnecting = $state(false);
  let reconnectAttempt = 0;
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  let expectedTargetVersion = '';
  let preUpdateVersion = '';
  let sawServerDown = false;
  const RECONNECT_INTERVAL_MS = 1500;
  const RECONNECT_MAX_ATTEMPTS = 40; // 40 × 1.5 с = 60 с
  const ACTIVE_UPDATE_STATUSES = [
    'checking',
    'downloading',
    'installing',
    'restarting',
    'restoring'
  ];

  function normalizePanelVersion(v: string | undefined): string {
    if (!v) return '';
    return v.trim().replace(/^v/, '').split('+')[0];
  }

  function isCurrentBackup(b: Backup): boolean {
    const bv = normalizePanelVersion(b.version);
    const cur = normalizePanelVersion(info?.current_version || version);
    return Boolean(bv && cur && bv === cur);
  }

  const channelItems: SegmentItem[] = $derived([
    { value: 'stable', label: $t('settings.channel_stable') },
    { value: 'beta', label: $t('settings.channel_beta') }
  ]);

  const currentKind = $derived(releaseKind(info?.current_version || version || ''));

  const notes = $derived(
    (info?.releases?.length
      ? info.releases
      : (info?.has_update || info?.channel_switch) && info.changelog
        ? [
            {
              version: info.latest_version,
              prerelease: !!info.prerelease,
              published_at: info.published_at,
              body: info.changelog
            }
          ]
        : []
    ).map((r) => ({ ...r, ...parseRelease(r.body) }))
  );

  // «Что нового» — одна сводка изменений, которые придут с обновлением, а не лента
  // выпусков: так показывают обновления Home Assistant, DSM и магазины приложений.
  // Все выпуски между установленной и новой версией сливаются: главное из «Что вошло»
  // каждого, затем пункты по типам без повторов (новые выпуски первыми).
  const KIND_ORDER: NoteKind[] = ['feat', 'fix', 'other'];
  const KIND_TITLE: Record<NoteKind, string> = {
    feat: 'settings.update_group_feat',
    fix: 'settings.update_group_fix',
    other: 'settings.update_group_other'
  };
  // Сколько пунктов группы видно до «Показать все»
  const GROUP_PREVIEW = 6;
  const HIGHLIGHTS_PREVIEW = 4;

  const digest = $derived.by(() => {
    const highlights: string[] = [];
    const seenHighlight = new SvelteSet<string>();
    const groups = new SvelteMap<NoteKind, { items: NoteItem[]; more: number }>();
    const seenItem = new SvelteSet<string>();
    for (const note of notes) {
      for (const line of note.summary) {
        const text = capitalize(line);
        const key = text.toLocaleLowerCase();
        if (seenHighlight.has(key)) continue;
        seenHighlight.add(key);
        highlights.push(text);
      }
      for (const section of note.sections) {
        const group = groups.get(section.kind) ?? { items: [], more: 0 };
        groups.set(section.kind, group);
        group.more += section.more;
        for (const item of section.items) {
          const key = item.text.toLocaleLowerCase();
          if (seenItem.has(key)) continue;
          seenItem.add(key);
          group.items.push({ ...item, text: capitalize(item.text) });
        }
      }
    }
    // Пункт, повторяющий главное слово в слово, в главном и остаётся
    const onlyItems = [...groups.values()].flatMap((g) => g.items);
    const shownHighlights =
      onlyItems.length === highlights.length &&
      onlyItems.every((it) => seenHighlight.has(capitalize(it.text).toLocaleLowerCase()))
        ? []
        : highlights;
    return {
      highlights: shownHighlights,
      groups: KIND_ORDER.filter((k) => groups.has(k)).map((k) => ({ kind: k, ...groups.get(k)! }))
    };
  });

  let showAllHighlights = $state(false);
  const expandedGroups = new SvelteMap<NoteKind, boolean>();

  // Полный список — сравнение версий на GitHub; ссылка строится от страницы новейшего выпуска
  const compareUrl = $derived.by(() => {
    const latest = notes[0];
    const from = info?.current_version || version;
    const rawUrl = latest?.url?.trim();
    if (!rawUrl || !/^https?:\/\//i.test(rawUrl)) return '';
    const m = rawUrl.match(/^(https:\/\/github\.com\/[^/]+\/[^/]+)\/releases\/tag\/(.+)$/);
    if (!m || !from || from === '...' || notes.length < 2) return rawUrl;
    return `${m[1]}/compare/v${from.replace(/^v/, '')}...${m[2]}`;
  });

  function capitalize(text: string): string {
    return text.charAt(0).toLocaleUpperCase() + text.slice(1);
  }

  // Окна автоустановки: ночные часы, когда сетью почти не пользуются
  const WINDOW_PRESETS = [
    '00:00-02:00',
    '01:00-03:00',
    '02:00-04:00',
    '03:00-05:00',
    '04:00-06:00',
    '05:00-07:00'
  ];
  const windowOptions = $derived(
    (!$updateState?.install_window || WINDOW_PRESETS.includes($updateState.install_window)
      ? WINDOW_PRESETS
      : [...WINDOW_PRESETS, $updateState.install_window]
    ).map((w) => ({ value: w, label: w.replace('-', ' – ') }))
  );
  let savingAuto = $state(false);

  // Состояние автоустановки из последней проверки планировщика; текст и дата — из общего помощника
  const autoView = $derived(autoInstallView($updateState, $currentLang, 'card'));
  const autoCode = $derived(autoStateOf($updateState));
  // Состояние относится к версии и каналу последней проверки планировщика: у другой версии
  // (смена канала, ручная проверка опередила планировщик) чужие срок и «Срочное» не рисуются
  const availableMatches = $derived(
    !!info?.has_update &&
      $updateState?.latest_version === info.latest_version &&
      $updateState?.channel === channel
  );
  const availableView = $derived(
    availableMatches && autoCode && autoCode !== 'dev_build' ? autoView : null
  );
  // «Срочное» — только когда срочный кандидат и есть показанная версия
  const availableUrgent = $derived(
    availableMatches && autoCode === 'urgent' && !otherAutoVersion($updateState)
  );

  async function saveAuto(
    patch: Partial<Pick<UpdateCheckState, 'auto_check' | 'auto_install' | 'install_window'>>
  ) {
    savingAuto = true;
    try {
      const st = await apiFetchJSON<UpdateCheckState>('/api/update/settings', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(patch)
      });
      updateState.set(st);
      showToast('success', $t('settings.update_auto_saved'));
    } catch (e: any) {
      await refreshUpdateState();
      if (e?.status === 401) return;
      const view = apiErrorView(e);
      showToast('error', view ? $t(view.key) : e instanceof Error ? e.message : String(e));
    } finally {
      savingAuto = false;
    }
  }

  const busy = $derived(
    installing || (!!status && !['idle', 'done', 'failed'].includes(status.status))
  );
  const navLocked = $derived(busy || reconnecting);

  // Замораживаем обновление бокового меню на время установки/отката и ожидания
  // перезапуска; cleanup attachment гарантирует снятие замка и при размонтировании.
  function syncNavLock() {
    if (!navLocked) return;
    return lockNav();
  }

  function kindTone(kind: ReleaseKind): BadgeTone {
    return kind === 'stable' ? 'success' : kind === 'beta' ? 'info' : 'warning';
  }

  function formatDate(value: string | number | undefined): string {
    if (!value) return '';
    const d = typeof value === 'number' ? new Date(value * 1000) : new Date(value);
    if (Number.isNaN(d.getTime())) return '';
    return d.toLocaleString($currentLang === 'ru' ? 'ru-RU' : 'en-US', {
      day: 'numeric',
      month: 'short',
      hour: '2-digit',
      minute: '2-digit'
    });
  }

  function formatTime(d: Date): string {
    return d.toLocaleTimeString($currentLang === 'ru' ? 'ru-RU' : 'en-US', {
      hour: '2-digit',
      minute: '2-digit'
    });
  }

  function stageLabel(s: string): string {
    const key = `settings.update_stage_${s}`;
    const label = $t(key);
    return label === key ? s : label;
  }

  async function fetchChannel() {
    try {
      const data = await apiFetchJSON<{ channel?: Channel }>('/api/update/channel');
      channel = data.channel === 'beta' ? 'beta' : 'stable';
    } catch (_: any) {}
  }

  async function saveChannel(value: string) {
    const next: Channel = value === 'beta' ? 'beta' : 'stable';
    const prev = channel;
    channel = next;
    try {
      await apiFetchJSON('/api/update/channel', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ channel: next })
      });
      showToast('success', $t('settings.channel_saved'));
      checkUpdate(false);
    } catch (e: any) {
      channel = prev;
      if (e?.status === 401) return;
      const view = apiErrorView(e);
      showToast('error', view ? $t(view.key) : e instanceof Error ? e.message : String(e));
    }
  }

  async function checkUpdate(force = false) {
    checking = true;
    checkError = '';
    checkErrorDetail = '';
    try {
      const url = `/api/update/check?channel=${channel}${force ? '&force=1' : ''}`;
      info = await apiFetchJSON<UpdateInfo>(url);
      checkedAt = new Date();
      // Ручная проверка обновляет и уведомления (точка в меню, баннер)
      refreshUpdateState();
    } catch (e: any) {
      if (e?.status === 401) return;
      const view = apiErrorView(e);
      checkError = view ? $t(view.key) : humanizeError(e instanceof Error ? e.message : String(e));
      checkErrorDetail = view?.detail ?? '';
    } finally {
      checking = false;
    }
  }

  async function fetchBackups() {
    try {
      backups = (await apiFetchJSON<Backup[]>('/api/update/backups')) ?? [];
    } catch (_: any) {
      backups = [];
    }
  }

  async function fetchStatus() {
    try {
      status = await apiFetchJSON<UpdateStatusPayload>('/api/update/status');
    } catch (_: any) {}
  }

  function stopReconnectPolling() {
    if (reconnectTimer !== null) {
      clearTimeout(reconnectTimer);
      reconnectTimer = null;
    }
    reconnecting = false;
    reconnectAttempt = 0;
  }

  function startReconnectPolling() {
    if (reconnecting) return;
    reconnecting = true;
    reconnectAttempt = 0;
    pollVersion();
  }

  function pollVersion() {
    reconnectTimer = setTimeout(async () => {
      if (!reconnecting) return;
      reconnectAttempt++;
      try {
        const res = await apiFetch('/api/version', { cache: 'no-store', timeoutMs: 4000 });
        if (!reconnecting) return;
        if (!res.ok) {
          sawServerDown = true;
        } else {
          const body = await res.json();
          if (!reconnecting) return;
          const data = (body?.data ?? body) as { panel_version?: string } | null;
          const liveVersion = normalizePanelVersion(data?.panel_version);
          const st = await apiFetchJSON<UpdateStatusPayload>('/api/update/status', {
            cache: 'no-store',
            timeoutMs: 4000
          });
          if (!reconnecting) return;
          if (st.status === 'failed') {
            stopReconnectPolling();
            installing = false;
            expectedTargetVersion = '';
            status = st;
            fetchBackups();
            return;
          }
          if (st.status === 'done' && st.message_code === 'up_to_date') {
            stopReconnectPolling();
            installing = false;
            expectedTargetVersion = '';
            status = st;
            checkUpdate(false);
            return;
          }
          if (!ACTIVE_UPDATE_STATUSES.includes(st.status)) {
            const targetReached =
              expectedTargetVersion !== ''
                ? liveVersion === expectedTargetVersion
                : sawServerDown || (liveVersion !== '' && liveVersion !== preUpdateVersion);
            if (targetReached) {
              stopReconnectPolling();
              window.location.reload();
              return;
            }
          }
        }
      } catch (e: any) {
        if (!reconnecting) return;
        if (e?.status === 401) {
          stopReconnectPolling();
          installing = false;
          expectedTargetVersion = '';
          return;
        }
        // сервер ещё не поднялся или оборвал соединение во время перезапуска
        sawServerDown = true;
      }
      if (!reconnecting) return;
      if (reconnectAttempt < RECONNECT_MAX_ATTEMPTS) {
        pollVersion();
      } else {
        stopReconnectPolling();
        installing = false;
        expectedTargetVersion = '';
        status = {
          status: 'failed',
          message: $t('settings.update_reconnect_timeout'),
          progress: 0
        };
      }
    }, RECONNECT_INTERVAL_MS);
  }

  function closeSSE() {
    sseSource?.close();
    sseSource = null;
  }

  function startStatusSSE() {
    closeSSE();
    installing = true;
    sseSource = new EventSource('/api/update/events');
    sseSource.onmessage = (event) => {
      try {
        const state = JSON.parse(event.data) as UpdateStatusPayload;
        status = state;
        if (state.status === 'restarting') {
          closeSSE();
          startReconnectPolling();
        } else if (state.status === 'done') {
          installing = false;
          closeSSE();
          if (state.message_code === 'up_to_date') {
            expectedTargetVersion = '';
            checkUpdate(false);
          } else {
            window.location.reload();
          }
        } else if (state.status === 'failed') {
          installing = false;
          expectedTargetVersion = '';
          closeSSE();
          fetchBackups();
        }
      } catch (_) {
        // битое сообщение — ждём следующее
      }
    };
    sseSource.onerror = () => {
      closeSSE();
      if (installing && !reconnecting) {
        startReconnectPolling();
      } else {
        installing = false;
      }
    };
  }

  async function confirmAndInstall() {
    if (!info) return;
    const targetVer = normalizePanelVersion(info.latest_version) || info.latest_version;
    const ok = await showConfirm({
      title: $t('settings.update_confirm_title'),
      objectName: `v${targetVer}`,
      message: $t('settings.update_confirm_text', {
        version: targetVer,
        size: info.download_size ? formatBytes(info.download_size) : '—'
      }),
      confirmLabel: $t('settings.update_install_btn'),
      cancelLabel: $t('app.cancel'),
      variant: 'primary'
    });
    if (ok) {
      await installUpdate({ version: info.latest_version, switchChannel: false });
    }
  }

  async function confirmAndSwitchChannel() {
    if (!info) return;
    const ok = await showConfirm({
      title: $t('settings.update_switch_confirm_title'),
      objectName: `v${info.latest_version}`,
      message: $t('settings.update_switch_confirm_text', {
        current: info.current_version || version,
        version: info.latest_version,
        size: info.download_size ? formatBytes(info.download_size) : '—'
      }),
      consequence: $t('settings.update_switch_confirm_consequence'),
      confirmLabel: $t('settings.update_switch_btn', { version: info.latest_version }),
      cancelLabel: $t('app.cancel'),
      variant: 'warning'
    });
    if (ok) {
      await installUpdate({ version: info.latest_version, switchChannel: true });
    }
  }

  async function installUpdate(opts: { version: string; switchChannel: boolean }) {
    expectedTargetVersion = normalizePanelVersion(opts.version);
    preUpdateVersion = normalizePanelVersion(info?.current_version || version);
    sawServerDown = false;
    installing = true;
    try {
      await apiFetchJSON(`/api/update/install?channel=${channel}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          channel,
          version: opts.version,
          switch_channel: opts.switchChannel
        }),
        timeoutMs: 120_000
      });
      startStatusSSE();
    } catch (e: any) {
      installing = false;
      expectedTargetVersion = '';
      if (e?.status === 401) return;
      const view = apiErrorView(e);
      showToast('error', view ? $t(view.key) : e instanceof Error ? e.message : String(e));
    }
  }

  async function rollback(backup: Backup) {
    const cleanVer = normalizePanelVersion(backup.version);
    const targetVer = cleanVer || $t('settings.backup_unknown_version');
    const targetObj = cleanVer ? `v${cleanVer}` : targetVer;
    const ok = await showConfirm({
      title: $t('settings.rollback_confirm_title'),
      objectName: targetObj,
      message: $t('settings.rollback_confirm_text', { version: targetVer }),
      confirmLabel: $t('settings.rollback_confirm_btn'),
      cancelLabel: $t('app.cancel'),
      variant: 'warning'
    });
    if (!ok) return;
    expectedTargetVersion = normalizePanelVersion(backup.version);
    preUpdateVersion = normalizePanelVersion(info?.current_version || version);
    sawServerDown = false;
    installing = true;
    try {
      await apiFetchJSON('/api/update/rollback', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ backup: backup.name }),
        timeoutMs: 120_000
      });
      startStatusSSE();
    } catch (e: any) {
      installing = false;
      expectedTargetVersion = '';
      if (e?.status === 401) return;
      const view = apiErrorView(e);
      showToast('error', view ? $t(view.key) : e instanceof Error ? e.message : String(e));
    }
  }

  async function deleteBackup(backup: Backup) {
    const target = backup.version ? `v${backup.version}` : backup.name;
    const ok = await showConfirm({
      title: $t('settings.panel_backup_delete_title'),
      objectName: target,
      message: $t('settings.panel_backup_delete_confirm', { version: target }),
      confirmLabel: $t('app.delete'),
      cancelLabel: $t('app.cancel'),
      variant: 'danger'
    });
    if (!ok) return;
    try {
      await apiFetchJSON('/api/update/backups', {
        method: 'DELETE',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name: backup.name })
      });
      await fetchBackups();
      showToast('success', $t('settings.panel_backup_deleted'));
    } catch (e: any) {
      if (e?.status === 401) return;
      const view = apiErrorView(e);
      showToast('error', view ? $t(view.key) : e instanceof Error ? e.message : String(e));
    }
  }

  onMount(async () => {
    await Promise.all([fetchChannel(), fetchStatus()]);
    fetchBackups();
    refreshUpdateState();
    if (status && !['idle', 'done', 'failed'].includes(status.status)) {
      preUpdateVersion = normalizePanelVersion(version);
      expectedTargetVersion = '';
      sawServerDown = false;
      startStatusSSE();
    } else {
      checkUpdate(false);
    }
  });

  onDestroy(() => {
    closeSSE();
    stopReconnectPolling();
  });
</script>

<div class="page-sections" {@attach syncNavLock}>
  <Section title={$t('settings.update')}>
    <Card variant="rows">
      <div class="field-group">
        <div class="field-row">
          <span class="field-row-name">{$t('settings.current_version')}</span>
          <span class="field-row-val version-val">
            <span class="mono">{version}</span>
            {#if version && version !== '...'}
              <Badge variant="tag" tone={kindTone(currentKind)} testid="update-kind-current">
                {$t(`settings.update_kind_${currentKind}`)}
              </Badge>
            {/if}
          </span>
        </div>
        <div class="field-row channel-row" data-testid="update-channel-row">
          <div>
            <span class="field-row-name">{$t('settings.update_channel')}</span>
            <div class="field-row-desc">{$t(`settings.channel_${channel}_desc`)}</div>
          </div>
          <div class="field-row-val">
            <SegmentedControl
              items={channelItems}
              value={channel}
              ariaLabel={$t('settings.update_channel')}
              disabled={busy}
              onchange={saveChannel}
            />
          </div>
        </div>
      </div>

      {#if status && status.status !== 'idle' && (busy || status.status === 'failed')}
        <div class={['update-progress', { failed: status.status === 'failed' }]} aria-live="polite">
          <div class="progress-head">
            <span class="progress-stage">{stageLabel(status.status)}</span>
            {#if status.status === 'downloading' && status.total}
              <span class="progress-bytes mono">
                {$t('settings.update_downloaded', {
                  done: formatBytes(status.downloaded || 0),
                  total: formatBytes(status.total)
                })}
              </span>
            {/if}
          </div>
          {#if status.status !== 'failed'}
            <div
              class="progress-bar"
              role="progressbar"
              aria-valuemin={0}
              aria-valuemax={100}
              aria-valuenow={reconnecting ? undefined : Math.round(status.progress)}
              aria-label={stageLabel(status.status)}
            >
              <div
                class={['progress-fill', { 'progress-pulse': reconnecting }]}
                style:width="{reconnecting ? 100 : status.progress}%"
              ></div>
            </div>
          {/if}
          {#if failure}
            <span class="progress-text">{$t(failure.reason.key, failure.reason.params)}</span>
            {#if failure.detail}
              <span class="progress-detail">{failure.detail}</span>
            {/if}
          {:else if stepRef}
            <span class="progress-text">{$t(stepRef.key, stepRef.params)}</span>
          {:else if status.message}
            <span class="progress-text">{status.message}</span>
          {/if}
        </div>
      {/if}

      {#if reconnecting}
        <div class="reconnect-overlay" role="status" aria-live="polite">
          <Spinner size={28} />
          <div class="reconnect-text">
            <span>{$t('settings.update_reconnecting')}</span>
            <span class="reconnect-dots" aria-hidden="true">
              <span class="reconnect-dot">.</span>
              <span class="reconnect-dot">.</span>
              <span class="reconnect-dot">.</span>
            </span>
          </div>
          <div class="reconnect-sub">{$t('settings.update_reconnecting_sub')}</div>
        </div>
      {:else if !busy}
        {#if checkError}
          <div class="update-state state-error" role="alert">
            {checkError}
            {#if checkErrorDetail}
              <span class="progress-detail">{checkErrorDetail}</span>
            {/if}
          </div>
        {:else if info?.has_update}
          {@const kind = releaseKind(info.latest_version)}
          <div class="update-available">
            <div class="available-head">
              <span class="available-title">
                {$t('settings.update_available_title', { version: info.latest_version })}
              </span>
              <Badge variant="tag" tone={kindTone(kind)}>
                {$t(`settings.update_kind_${kind}`)}
              </Badge>
              {#if availableUrgent}
                <Badge variant="tag" tone="warning" testid="update-urgent-badge">
                  {$t('settings.update_urgent_badge')}
                </Badge>
              {/if}
            </div>
            <div class="available-meta">
              {#if info.published_at}<span>{formatDate(info.published_at)}</span>{/if}
              {#if info.download_size}<span>
                  {$t('settings.update_download_size', {
                    size: formatBytes(info.download_size)
                  })}
                </span>{/if}
              {#if info.releases && info.releases.length > 1}<span>
                  {$t('settings.update_versions_behind', { count: info.releases.length })}
                </span>{/if}
            </div>
            {#if availableView}
              <div class="available-auto" data-testid="update-available-auto" data-state={autoCode}>
                {$t(availableView.key, availableView.params)}
              </div>
            {/if}
            <Button variant="primary" onclick={confirmAndInstall}>
              {$t('settings.install_update')}
            </Button>
          </div>
        {:else if info?.channel_switch}
          {@const kind = releaseKind(info.latest_version)}
          <div class="update-available update-channel-switch" data-testid="update-channel-switch">
            <div class="available-head">
              <span class="available-title">
                {$t('settings.update_switch_title', { version: info.latest_version })}
              </span>
              <Badge variant="tag" tone={kindTone(kind)}>
                {$t(`settings.update_kind_${kind}`)}
              </Badge>
            </div>
            <div class="switch-desc">
              {$t('settings.update_switch_desc', {
                current: info.current_version || version,
                version: info.latest_version
              })}
            </div>
            <div class="available-meta">
              {#if info.published_at}<span>{formatDate(info.published_at)}</span>{/if}
              {#if info.download_size}<span>
                  {$t('settings.update_download_size', {
                    size: formatBytes(info.download_size)
                  })}
                </span>{/if}
            </div>
            <Button
              variant="warning-soft"
              class="switch-action"
              onclick={confirmAndSwitchChannel}
              testid="update-switch-btn"
            >
              {$t('settings.update_switch_btn', { version: info.latest_version })}
            </Button>
          </div>
        {:else if info?.no_prerelease_yet}
          <div class="update-state state-info" role="status" data-testid="update-no-prerelease">
            {$t('settings.update_no_prerelease_yet', { version: info.latest_version })}
          </div>
        {:else if info}
          <div class="update-state state-ok" role="status">
            {$t('settings.update_up_to_date')}
          </div>
        {/if}
      {/if}

      {#snippet footer()}
        <Button
          variant="secondary"
          loading={checking}
          onclick={() => checkUpdate(true)}
          disabled={checking || busy}
        >
          {checking ? $t('settings.checking') : $t('settings.check_update')}
        </Button>
        {#if checkedAt && !checking}
          <span class="checked-at">
            {$t('settings.update_checked_at', { time: formatTime(checkedAt) })}
          </span>
        {/if}
      {/snippet}
    </Card>
  </Section>

  {#if $updateState}
    {@const auto = $updateState}
    <Section title={$t('settings.update_auto_title')}>
      <Card variant="rows">
        <div class="field-group">
          <div class="field-row">
            <div>
              <span class="field-row-name">{$t('settings.update_auto_check')}</span>
              <div class="field-row-desc">{$t('settings.update_auto_check_desc')}</div>
            </div>
            <Toggle
              aria-label={$t('settings.update_auto_check')}
              checked={auto.auto_check}
              disabled={savingAuto}
              onchange={(e) => saveAuto({ auto_check: e.currentTarget.checked })}
            />
          </div>
          <div class="field-row">
            <div>
              <span class="field-row-name">{$t('settings.update_auto_install')}</span>
              <div class="field-row-desc">{$t('settings.update_auto_install_desc')}</div>
            </div>
            <Toggle
              aria-label={$t('settings.update_auto_install')}
              checked={auto.auto_install}
              disabled={savingAuto}
              onchange={(e) => saveAuto({ auto_install: e.currentTarget.checked })}
            />
          </div>
          {#if auto.auto_install}
            <div class="field-row window-row">
              <div>
                <label class="field-row-name" for="update-install-window">
                  {$t('settings.update_window')}
                </label>
                <div class="field-row-desc">{$t('settings.update_window_desc')}</div>
              </div>
              <Select
                id="update-install-window"
                name="update_install_window"
                value={auto.install_window}
                options={windowOptions}
                ariaLabel={$t('settings.update_window')}
                disabled={savingAuto}
                onchange={(e) => saveAuto({ install_window: e.currentTarget.value })}
              />
            </div>
          {/if}
        </div>

        {#if autoView}
          <div
            class="update-state state-info auto-status"
            role="status"
            data-testid="update-auto-status"
            data-state={autoCode}
          >
            {$t(autoView.key, autoView.params)}
          </div>
        {/if}

        {#if auto.last_auto_install}
          {@const last = auto.last_auto_install}
          <div class={['update-state', last.ok ? 'state-ok' : 'state-error']} role="status">
            {last.ok
              ? $t('settings.update_auto_last_ok', {
                  from: last.from,
                  version: last.version,
                  date: formatDate(last.done_at || last.started_at)
                })
              : $t('settings.update_auto_last_failed', { version: last.version, from: last.from })}
          </div>
        {/if}
        {#if auto.checked_at}
          <div class="checked-at auto-checked">
            {$t('settings.update_auto_checked', { date: formatDate(auto.checked_at) })}
            {#if auto.error}·
              <span class="auto-error">{$t('settings.update_err_update_check_failed')}</span>
              <span class="progress-detail">{auto.error}</span>{/if}
          </div>
        {/if}
      </Card>
    </Section>
  {/if}

  {#if notes.length > 0 && !busy}
    {@const rawFrom = info?.current_version || version}
    {@const from = normalizePanelVersion(rawFrom)}
    {@const latestVer = normalizePanelVersion(notes[0].version) || notes[0].version}
    <Section
      title={$t('settings.update_whats_new')}
      description={notes.length > 1 && from && rawFrom !== '...'
        ? $tp('settings.update_whats_new_range', notes.length, {
            from: `v${from}`,
            to: `v${latestVer}`
          })
        : $t('settings.update_whats_new_single', { version: `v${latestVer}` })}
      testid="update-whats-new"
    >
      <Card variant="rows" class="whats-new">
        {#if digest.highlights.length > 0}
          {@const visible = showAllHighlights
            ? digest.highlights
            : digest.highlights.slice(0, HIGHLIGHTS_PREVIEW)}
          <div class="digest-block digest-highlights">
            <h3 class="digest-title">{$t('settings.update_highlights')}</h3>
            <ul class="highlight-list">
              {#each visible as line, i (i)}
                <li>
                  {#each splitInlineCode(line) as seg, k (k)}
                    {#if seg.code}<code>{seg.text}</code>{:else}{seg.text}{/if}
                  {/each}
                </li>
              {/each}
            </ul>
            {#if digest.highlights.length > HIGHLIGHTS_PREVIEW}
              <button
                type="button"
                class="digest-more tap-zone-44"
                aria-expanded={showAllHighlights}
                onclick={() => (showAllHighlights = !showAllHighlights)}
              >
                {showAllHighlights
                  ? $t('settings.update_show_less')
                  : $t('settings.update_show_all', { count: digest.highlights.length })}
              </button>
            {/if}
          </div>
        {/if}

        {#if digest.groups.length === 0}
          <p class="digest-block release-empty">{$t('settings.update_no_notes')}</p>
        {:else}
          {#each digest.groups as group (group.kind)}
            {@const total = group.items.length + group.more}
            {@const expanded = expandedGroups.get(group.kind) === true}
            <details
              class="digest-block digest-group kind-{group.kind}"
              open={group.kind !== 'other'}
            >
              <summary class="group-head">
                <span class="group-title">{$t(KIND_TITLE[group.kind])}</span>
                <span class="group-count">{total}</span>
                <span class="group-chevron" aria-hidden="true">
                  <Icon name="chevron-down" size={14} />
                </span>
              </summary>
              <ul class="change-list">
                {#each expanded ? group.items : group.items.slice(0, GROUP_PREVIEW) as item, j (j)}
                  <li>
                    <span class="item-text">
                      {#each splitInlineCode(item.text) as seg, k (k)}
                        {#if seg.code}<code>{seg.text}</code>{:else}{seg.text}{/if}
                      {/each}
                    </span>
                    {#if item.commit}
                      <a
                        class="commit-link tap-zone-44"
                        href={item.commit.url}
                        target="_blank"
                        rel="noopener noreferrer"
                        aria-label={$t('settings.update_commit', { sha: item.commit.sha })}
                      >
                        {item.commit.sha}
                      </a>
                    {/if}
                  </li>
                {/each}
              </ul>
              {#if group.items.length > GROUP_PREVIEW}
                <button
                  type="button"
                  class="digest-more tap-zone-44"
                  aria-expanded={expanded}
                  onclick={() => expandedGroups.set(group.kind, !expanded)}
                >
                  {expanded
                    ? $t('settings.update_show_less')
                    : $t('settings.update_show_all', { count: group.items.length })}
                </button>
              {/if}
              {#if group.more > 0 && (expanded || group.items.length <= GROUP_PREVIEW)}
                <p class="group-more">{$tp('settings.update_more_items', group.more)}</p>
              {/if}
            </details>
          {/each}
        {/if}

        {#if compareUrl}
          <div class="digest-footer">
            <a
              class="release-link tap-zone-44"
              href={compareUrl}
              target="_blank"
              rel="noopener noreferrer"
            >
              {notes.length > 1
                ? $t('settings.update_compare_link')
                : $t('settings.update_release_page')}
            </a>
          </div>
        {/if}
      </Card>
    </Section>
  {/if}

  <Section
    title={$t('settings.update_backups_title')}
    description={$t('settings.update_backups_hint')}
  >
    <Card variant="rows">
      {#if backups.length === 0}
        <div class="card-empty">{$t('settings.update_backups_empty')}</div>
      {:else}
        <div class="field-group">
          {#each backups as backup (backup.name)}
            {@const current = isCurrentBackup(backup)}
            {@const bKind = backup.version ? releaseKind(backup.version) : null}
            <div class="field-row backup-row" data-testid="panel-backup-row">
              <div>
                <div class="backup-head">
                  <span class="field-row-name mono">
                    {backup.version ? `v${backup.version}` : $t('settings.backup_unknown_version')}
                  </span>
                  {#if bKind}
                    <Badge variant="tag" tone={kindTone(bKind)}>
                      {$t(`settings.update_kind_${bKind}`)}
                    </Badge>
                  {/if}
                  {#if current}
                    <Badge variant="soft" tone="neutral" testid="backup-current-badge">
                      {$t('settings.backup_current_badge')}
                    </Badge>
                  {/if}
                </div>
                <div class="field-row-desc">
                  {formatDate(backup.created_at)} · {formatBytes(backup.size)}
                </div>
              </div>
              <div class="backup-actions">
                <Button
                  variant="secondary"
                  size="sm"
                  class="backup-rollback-action"
                  onclick={() => rollback(backup)}
                  disabled={busy || current}
                  title={current ? $t('settings.backup_current_disabled_hint') : undefined}
                >
                  {$t('settings.rollback')}
                </Button>
                <Button
                  variant="danger-soft"
                  size="sm"
                  iconOnly
                  ariaLabel={$t('settings.panel_backup_delete_aria', {
                    version: backup.version ? `v${backup.version}` : backup.name
                  })}
                  title={$t('settings.panel_backup_delete_title')}
                  onclick={() => deleteBackup(backup)}
                  disabled={busy}
                  testid={`backup-delete-${backup.name}`}
                >
                  <Icon name="trash" size={15} />
                </Button>
              </div>
            </div>
          {/each}
        </div>
      {/if}
    </Card>
  </Section>
</div>

<style>
  .field-group {
    display: flex;
    flex-direction: column;
  }

  .field-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-4);
  }

  .field-row > :first-child {
    min-width: 0;
    overflow-wrap: anywhere;
  }

  /* Сообщения и прогресс внутри карточки-списка — полосы на всю ширину
     между строками, без собственной рамки (не карточка в карточке). */
  :global(.card-rows) .update-state,
  :global(.card-rows) .update-available,
  :global(.card-rows) .update-progress,
  :global(.card-rows) .reconnect-overlay,
  :global(.card-rows) .auto-checked {
    margin: 0;
    border: 0;
    border-top: 1px solid var(--border);
    border-radius: 0;
    padding: var(--spacing-3-5) var(--card-pad);
  }

  .field-row-name {
    font-size: var(--font-size-base);
    font-weight: 600;
    line-height: var(--leading-tight);
    color: var(--fg-primary);
  }

  .field-row-val {
    font-size: var(--font-size-sm);
    color: var(--fg-secondary);
    text-align: right;
  }

  .field-row-desc {
    font-size: var(--font-size-xs);
    line-height: var(--leading-normal);
    color: var(--fg-dim);
    margin-top: var(--spacing-0-5);
    font-variant-numeric: tabular-nums;
  }

  .version-val {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-2);
  }

  .checked-at {
    font-size: var(--font-size-xs);
    line-height: var(--leading-normal);
    color: var(--fg-dim);
    font-variant-numeric: tabular-nums;
  }

  .update-state {
    margin-top: var(--spacing-3-5);
    padding: var(--spacing-2-5) var(--spacing-3);
    border-radius: var(--radius-md);
    font-size: var(--font-size-sm);
    line-height: var(--leading-normal);
  }

  .state-ok {
    color: var(--success);
    background: color-mix(in srgb, var(--success) 8%, transparent);
    border: 1px solid color-mix(in srgb, var(--success) 25%, transparent);
  }

  .state-error {
    color: var(--danger);
    background: color-mix(in srgb, var(--danger) 8%, transparent);
    border: 1px solid color-mix(in srgb, var(--danger) 25%, transparent);
    overflow-wrap: anywhere;
  }

  .state-info {
    color: var(--fg-secondary);
    background: var(--surface-tint);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
  }

  .auto-status {
    margin-top: var(--spacing-4);
    padding: var(--spacing-2) var(--spacing-4);
    font-size: var(--font-size-sm);
    line-height: var(--leading-normal);
    overflow-wrap: anywhere;
  }

  .update-available {
    margin-top: var(--spacing-3-5);
    padding: var(--spacing-3-5);
    border-radius: var(--radius-md);
    background: var(--bg-elevated);
    border: 1px solid var(--border-strong);
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--spacing-2);
  }

  .update-channel-switch {
    background: color-mix(in srgb, var(--warning) 6%, var(--bg-elevated));
  }

  .switch-desc {
    font-size: var(--font-size-sm);
    line-height: var(--leading-normal);
    color: var(--fg-secondary);
    overflow-wrap: anywhere;
  }

  .backup-head {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    flex-wrap: wrap;
  }

  .backup-actions {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    flex-shrink: 0;
  }

  .available-head {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    flex-wrap: wrap;
  }

  .available-title {
    font-size: var(--font-size-lg);
    font-weight: 600;
    line-height: var(--leading-tight);
    color: var(--fg-primary);
  }

  .available-meta {
    display: flex;
    flex-wrap: wrap;
    gap: var(--spacing-1) var(--spacing-3-5);
    font-size: var(--font-size-xs);
    line-height: var(--leading-normal);
    color: var(--fg-secondary);
    font-variant-numeric: tabular-nums;
  }

  .available-auto {
    margin-top: var(--spacing-1);
    display: flex;
    gap: var(--spacing-2);
    font-size: var(--font-size-xs);
    line-height: var(--leading-normal);
    color: var(--fg-secondary);
    overflow-wrap: anywhere;
  }

  .update-progress {
    margin-top: var(--spacing-3-5);
  }

  .progress-head {
    display: flex;
    justify-content: space-between;
    align-items: baseline;
    gap: var(--spacing-3);
    margin-bottom: var(--spacing-1-5);
  }

  .progress-stage {
    font-size: var(--font-size-sm);
    font-weight: 600;
    line-height: var(--leading-tight);
    color: var(--fg-primary);
  }

  .update-progress.failed .progress-stage {
    color: var(--danger);
  }

  .progress-bytes {
    color: var(--fg-secondary);
    font-variant-numeric: tabular-nums;
  }

  .progress-bar {
    height: 6px;
    background: var(--border);
    border-radius: var(--radius-sm);
    overflow: hidden;
    margin-bottom: var(--spacing-1-5);
  }

  .progress-fill {
    position: relative;
    overflow: hidden;
    height: 100%;
    background: var(--accent);
    border-radius: var(--radius-sm);
    transition: width var(--duration-slow) var(--ease-out);
  }

  .progress-fill.progress-pulse::after {
    content: '';
    position: absolute;
    inset: 0;
    background: linear-gradient(
      90deg,
      transparent 0%,
      color-mix(in srgb, var(--bg-card) 40%, transparent) 50%,
      transparent 100%
    );
    transform: translateX(-100%);
    animation: progress-shimmer var(--duration-pulse) var(--ease-standard) infinite;
  }

  @keyframes progress-shimmer {
    0% {
      transform: translateX(-100%);
    }
    100% {
      transform: translateX(100%);
    }
  }

  .progress-text {
    font-size: var(--font-size-xs);
    line-height: var(--leading-normal);
    color: var(--fg-secondary);
    overflow-wrap: anywhere;
  }

  /* Технический текст ошибки Go под переведённой причиной сбоя */
  .progress-detail {
    display: block;
    font-family: var(--font-family-mono);
    font-size: var(--font-size-2xs);
    line-height: var(--leading-mono);
    font-variant-ligatures: none;
    hyphens: none;
    color: var(--fg-secondary);
    overflow-wrap: anywhere;
  }

  .reconnect-overlay {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--spacing-2-5);
    padding: var(--spacing-5) var(--spacing-4);
    margin-top: var(--spacing-3-5);
    background: var(--bg-elevated);
    border: 1px solid var(--border-strong);
    border-radius: var(--radius-md);
  }

  .reconnect-text {
    display: flex;
    align-items: center;
    gap: var(--spacing-1);
    font-size: var(--font-size-base);
    font-weight: 600;
    line-height: var(--leading-tight);
    color: var(--fg-primary);
  }

  .reconnect-dots {
    display: inline-flex;
    align-items: center;
  }

  .reconnect-dot {
    opacity: 0.25;
    animation: dots var(--duration-pulse) var(--ease-standard) infinite;
  }

  .reconnect-dot:nth-child(2) {
    animation-delay: 200ms;
  }

  .reconnect-dot:nth-child(3) {
    animation-delay: 400ms;
  }

  @keyframes dots {
    0%,
    80%,
    100% {
      opacity: 0.25;
      transform: translateY(0);
    }
    40% {
      opacity: 1;
      transform: translateY(-2px);
    }
  }

  .reconnect-sub {
    font-size: var(--font-size-xs);
    line-height: var(--leading-normal);
    color: var(--fg-secondary);
    text-align: center;
  }

  /* «Что нового»: сводка обновления. Главное — крупным текстом, ниже группы по типу
     изменений; цвет типа — только точка у заголовка и линия вдоль списка. */
  .digest-block {
    padding: var(--spacing-5) var(--card-pad);
  }

  .digest-block + .digest-block,
  .digest-footer {
    border-top: 1px solid var(--border);
  }

  .digest-title {
    margin: 0 0 var(--spacing-3);
    font-size: var(--font-size-sm);
    font-weight: 600;
    color: var(--fg-secondary);
  }

  .highlight-list {
    margin: 0;
    padding: 0;
    list-style: none;
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2-5);
  }

  .highlight-list li {
    position: relative;
    max-width: 68ch;
    padding-left: var(--spacing-5);
    font-size: var(--font-size-lg);
    line-height: var(--leading-normal);
    color: var(--fg-primary);
    overflow-wrap: anywhere;
  }

  .highlight-list li::before {
    content: '';
    position: absolute;
    left: 0;
    top: 0.62em;
    width: 7px;
    height: 7px;
    border-radius: var(--radius-full);
    background: var(--fg-secondary);
    box-shadow: 0 0 0 3px var(--surface-tint-strong);
  }

  .digest-group {
    --kind: var(--fg-dim);
  }

  .digest-group.kind-feat {
    --kind: var(--fg-primary);
  }

  .digest-group.kind-fix {
    --kind: var(--success);
  }

  .group-head {
    display: flex;
    align-items: center;
    gap: var(--spacing-2-5);
    margin: calc(-1 * var(--spacing-1-5)) calc(-1 * var(--spacing-2-5));
    padding: var(--spacing-1-5) var(--spacing-2-5);
    border-radius: var(--radius-md);
    cursor: pointer;
    list-style: none;
    transition: background-color var(--duration-enter) var(--ease-out);
  }

  .group-head::-webkit-details-marker {
    display: none;
  }

  @media (hover: hover) {
    .group-head:hover {
      background: var(--hover);
    }
  }

  .group-head:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -2px;
  }

  .group-head::before {
    content: '';
    flex: none;
    width: 7px;
    height: 7px;
    border-radius: var(--radius-full);
    background: var(--kind);
  }

  .group-title {
    font-size: var(--font-size-base);
    font-weight: 600;
    line-height: var(--leading-tight);
    color: var(--fg-primary);
  }

  .group-count {
    font-size: var(--font-size-xs);
    line-height: var(--leading-tight);
    color: var(--fg-dim);
    font-variant-numeric: tabular-nums;
  }

  .group-chevron {
    display: inline-flex;
    margin-left: auto;
    color: var(--fg-dim);
    transition: transform var(--duration-move) var(--ease-out);
  }

  .digest-group[open] .group-chevron {
    transform: rotate(180deg);
  }

  .change-list {
    margin: var(--spacing-3-5) 0 0 var(--spacing-1);
    padding: 0 0 0 var(--spacing-4);
    list-style: none;
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    border-left: 1px solid color-mix(in srgb, var(--kind) 35%, transparent);
  }

  .change-list li {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--spacing-4);
    max-width: 80ch;
    font-size: var(--font-size-sm);
    line-height: var(--leading-normal);
    color: var(--fg-primary);
  }

  .item-text {
    min-width: 0;
    overflow-wrap: anywhere;
  }

  :global(.whats-new) code {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    line-height: var(--leading-mono);
    font-variant-ligatures: none;
    hyphens: none;
    padding: 1px var(--spacing-1-5);
    border-radius: var(--radius-xs);
    background: var(--surface-tint);
  }

  .commit-link {
    flex: none;
    font-family: var(--font-family-mono);
    font-size: var(--font-size-2xs);
    line-height: var(--leading-mono);
    font-variant-ligatures: none;
    hyphens: none;
    color: var(--fg-dim);
    text-decoration: none;
    font-variant-numeric: tabular-nums;
    padding: 0 var(--spacing-0-5);
    border-radius: var(--radius-xs);
  }

  .commit-link:focus-visible,
  .release-link:focus-visible {
    color: var(--accent-text);
    text-decoration: underline;
    text-underline-offset: 3px;
  }

  @media (hover: hover) {
    .commit-link:hover,
    .release-link:hover {
      color: var(--accent-text);
      text-decoration: underline;
      text-underline-offset: 3px;
    }
  }

  .digest-more {
    margin: var(--spacing-3) 0 0 var(--spacing-5);
    padding: var(--spacing-1) 0;
    border: 0;
    background: none;
    font: inherit;
    font-size: var(--font-size-sm);
    font-weight: 500;
    color: var(--accent-text);
    cursor: pointer;
  }

  .digest-highlights .digest-more {
    margin-left: var(--spacing-5);
  }

  .digest-more:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
    border-radius: var(--radius-xs);
  }

  @media (max-width: 768px), (pointer: coarse) {
    .group-head {
      min-height: 44px;
      touch-action: manipulation;
    }

    .digest-more {
      min-height: 44px;
      display: inline-flex;
      align-items: center;
      touch-action: manipulation;
    }
  }

  .group-more {
    margin: var(--spacing-2-5) 0 0 var(--spacing-5);
    font-size: var(--font-size-xs);
    line-height: var(--leading-normal);
    color: var(--fg-dim);
  }

  .digest-footer {
    padding: var(--spacing-3-5) var(--card-pad);
  }

  .release-link {
    font-size: var(--font-size-sm);
    font-weight: 500;
    line-height: var(--leading-normal);
    color: var(--accent-text);
    text-decoration: none;
  }

  .release-empty {
    margin: 0;
    font-size: var(--font-size-sm);
    line-height: var(--leading-normal);
    color: var(--fg-dim);
  }

  @media (prefers-reduced-motion: reduce) {
    .progress-fill.progress-pulse::after,
    .reconnect-dot {
      animation: none;
    }

    .reconnect-dot {
      opacity: 1;
    }
  }

  :global(:root[data-motion='reduced']) .progress-fill.progress-pulse::after,
  :global(:root[data-motion='reduced']) .reconnect-dot {
    animation: none;
  }

  :global(:root[data-motion='reduced']) .reconnect-dot {
    opacity: 1;
  }

  .auto-checked {
    display: block;
    margin-top: var(--spacing-3);
  }

  .auto-error {
    color: var(--danger);
    overflow-wrap: anywhere;
  }

  @media (max-width: 768px) {
    .channel-row,
    .window-row {
      flex-direction: column;
      align-items: flex-start;
    }

    .channel-row .field-row-val {
      text-align: left;
    }
  }

  @media (max-width: 480px) {
    /* Хэши коммитов на телефоне — шум; полный список с ними — по ссылке на GitHub */
    .commit-link {
      display: none;
    }

    .highlight-list li {
      font-size: var(--font-size-base);
    }

    .backup-row {
      flex-direction: column;
      align-items: stretch;
      gap: var(--spacing-2-5);
    }

    .backup-actions {
      justify-content: flex-end;
    }

    :global(.backup-rollback-action) {
      flex: 1 1 auto;
    }

    :global(.switch-action) {
      width: 100%;
    }
  }
</style>
