<script lang="ts">
  import type { Attachment } from 'svelte/attachments';
  import { Terminal } from '@xterm/xterm';
  import { FitAddon } from '@xterm/addon-fit';
  import '@xterm/xterm/css/xterm.css';
  import { t } from '../i18n';
  import { showToast } from '../stores';
  import Icon from '../lib/components/Icon.svelte';
  import StatusBadge from './StatusBadge.svelte';

  interface Props {
    /** shell — интерактивная оболочка; xkeen-install — официальный установщик XKeen */
    mode?: 'shell' | 'xkeen-install';
    /** Канал установщика XKeen (только для mode="xkeen-install") */
    channel?: 'stable' | 'beta';
    /** Процесс в терминале завершился с кодом code */
    onexit?: (code: number) => void;
  }

  let { mode = 'shell', channel = 'stable', onexit }: Props = $props();
  const isInstaller = $derived(mode === 'xkeen-install');

  let status = $state<'connected' | 'connecting' | 'disconnected'>('connecting');
  let isFullscreen = $state(false);
  let sessionLimitHit = $state(false);
  let currentCols = $state(80);
  let currentRows = $state(24);

  let term: Terminal | null = null;
  let fitAddon: FitAddon | null = null;
  let ws: WebSocket | null = null;

  function sendStdin(data: string) {
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ type: 'stdin', data }));
    }
  }

  // Клавиши, которых нет на экранной клавиатуре телефона. Нажатие не забирает
  // фокус у терминала (pointerdown без фокуса), клавиатура не прячется.
  const TOUCH_KEYS: { label: string; data: string; aria?: string }[] = [
    { label: 'Esc', data: '\x1b' },
    { label: 'Tab', data: '\t' },
    { label: 'Ctrl+C', data: '\x03' },
    { label: 'Ctrl+D', data: '\x04' },
    { label: 'Ctrl+L', data: '\x0c' },
    { label: '↑', data: '\x1b[A', aria: 'console.key_up' },
    { label: '↓', data: '\x1b[B', aria: 'console.key_down' },
    { label: '←', data: '\x1b[D', aria: 'console.key_left' },
    { label: '→', data: '\x1b[C', aria: 'console.key_right' }
  ];

  function pressTouchKey(data: string) {
    sendStdin(data);
    term?.focus();
  }
  let resizeObserver: ResizeObserver | null = null;
  let themeObserver: MutationObserver | null = null;
  let debounceTimer: ReturnType<typeof setTimeout> | null = null;
  let reconnectTimeout: ReturnType<typeof setTimeout> | null = null;
  let lastCols = 0;
  let lastRows = 0;

  function readCssToken(name: string, fallback = ''): string {
    if (typeof window === 'undefined') return fallback;
    return getComputedStyle(document.documentElement).getPropertyValue(name).trim() || fallback;
  }

  function getTerminalTheme() {
    if (typeof window === 'undefined') return {};
    const styles = getComputedStyle(document.documentElement);
    const val = (name: string) => styles.getPropertyValue(name).trim();

    const bg = val('--bg-terminal');
    const fg = val('--fg-terminal');
    const info = val('--fg-terminal-info');
    const success = val('--fg-terminal-success');
    const warning = val('--fg-terminal-warning');
    const danger = val('--fg-terminal-danger');
    const dim = val('--fg-terminal-dim');
    const magenta = val('--fg-terminal-magenta');
    const black = val('--fg-terminal-black');
    const selection = val('--fg-terminal-selection');

    return {
      background: bg,
      foreground: fg,
      cursor: info,
      cursorAccent: bg,
      selectionBackground: selection,
      black,
      red: danger,
      green: success,
      yellow: warning,
      blue: info,
      magenta,
      cyan: info,
      white: fg,
      brightBlack: dim,
      brightRed: danger,
      brightGreen: success,
      brightYellow: warning,
      brightBlue: info,
      brightMagenta: magenta,
      brightCyan: info,
      brightWhite: fg
    };
  }

  function updateTheme() {
    if (term) {
      term.options.theme = getTerminalTheme();
      term.options.fontFamily = readCssToken('--font-family-mono', 'monospace');
    }
  }

  function connect() {
    if (ws) {
      try {
        ws.close();
      } catch (_) {}
      ws = null;
    }

    if (reconnectTimeout) {
      clearTimeout(reconnectTimeout);
      reconnectTimeout = null;
    }

    sessionLimitHit = false;
    status = 'connecting';

    const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const cols = term?.cols || 80;
    const rows = term?.rows || 24;
    const params = new URLSearchParams({ cols: String(cols), rows: String(rows) });
    if (isInstaller) {
      params.set('mode', 'xkeen-install');
      params.set('channel', channel);
    }
    const wsUrl = `${protocol}//${window.location.host}/api/terminal/ws?${params}`;

    try {
      ws = new WebSocket(wsUrl);
      ws.binaryType = 'arraybuffer';

      ws.onopen = () => {
        status = 'connected';
        handleResize();
        term?.focus();
      };

      ws.onmessage = (event) => {
        if (typeof event.data === 'string') {
          try {
            const msg = JSON.parse(event.data);
            if (msg.type === 'error') {
              if (msg.message && msg.message.includes('Maximum active terminal sessions')) {
                sessionLimitHit = true;
                showToast('error', $t('console.terminal_session_limit'));
              }
              term?.writeln(`\r\n\x1b[31m[ERROR] ${msg.message}\x1b[0m`);
              return;
            } else if (msg.type === 'exit') {
              const code = typeof msg.code === 'number' ? msg.code : -1;
              term?.writeln(`\r\n\x1b[33m[${$t('console.terminal_process_terminated')}]\x1b[0m`);
              status = 'disconnected';
              onexit?.(code);
              return;
            }
          } catch (_) {
            // Raw text
          }
          term?.write(event.data);
        } else if (event.data instanceof ArrayBuffer) {
          const uint8 = new Uint8Array(event.data);
          term?.write(uint8);
        }
      };

      ws.onerror = () => {
        status = 'disconnected';
      };

      ws.onclose = (event) => {
        status = 'disconnected';
        if (event.code === 1008 || event.reason.includes('max sessions')) {
          sessionLimitHit = true;
        }
      };
    } catch (err) {
      status = 'disconnected';
      console.error('Failed to create WebSocket:', err);
    }
  }

  function handleResize() {
    if (!term || !fitAddon) return;
    try {
      fitAddon.fit();
      const cols = term.cols;
      const rows = term.rows;

      if (cols > 0 && rows > 0) {
        currentCols = cols;
        currentRows = rows;
        if (cols !== lastCols || rows !== lastRows) {
          lastCols = cols;
          lastRows = rows;
          if (ws && ws.readyState === WebSocket.OPEN) {
            ws.send(JSON.stringify({ type: 'resize', cols, rows }));
          }
        }
      }
    } catch {
      // Ignored
    }
  }

  function onDebouncedResize() {
    if (debounceTimer) clearTimeout(debounceTimer);
    debounceTimer = setTimeout(() => {
      handleResize();
    }, 100);
  }

  function runXKeen() {
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ type: 'stdin', data: 'xkeen\n' }));
      term?.focus();
    } else {
      showToast('warning', $t('console.status_disconnected'));
    }
  }

  function clearTerminal() {
    term?.clear();
    term?.focus();
  }

  function toggleFullscreen() {
    isFullscreen = !isFullscreen;
    setTimeout(() => {
      handleResize();
      term?.focus();
    }, 60);
  }

  function handleKeydown(e: KeyboardEvent) {
    if (e.key === 'Escape' && isFullscreen) {
      toggleFullscreen();
    }
  }

  // Монтирование xterm в контейнер: один раз на жизнь компонента, разбор — в возвращаемой функции.
  const mountTerminal: Attachment<HTMLDivElement> = (container) => {
    term = new Terminal({
      cursorBlink: true,
      cursorStyle: 'block',
      fontFamily: readCssToken('--font-family-mono', 'monospace'),
      fontSize: 13,
      lineHeight: 1.25,
      minimumContrastRatio: 4.5,
      scrollback: 2000,
      theme: getTerminalTheme(),
      allowProposedApi: true
    });

    fitAddon = new FitAddon();
    term.loadAddon(fitAddon);
    term.open(container);

    term.onData((data) => sendStdin(data));

    term.onBinary((data) => {
      if (ws && ws.readyState === WebSocket.OPEN) {
        const buffer = new Uint8Array(data.length);
        for (let i = 0; i < data.length; i++) {
          buffer[i] = data.charCodeAt(i) & 255;
        }
        ws.send(buffer);
      }
    });

    resizeObserver = new ResizeObserver(() => {
      onDebouncedResize();
    });
    resizeObserver.observe(container);

    themeObserver = new MutationObserver(() => {
      updateTheme();
    });
    themeObserver.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['data-theme', 'data-scheme', 'data-accent', 'class']
    });

    window.addEventListener('keydown', handleKeydown);

    setTimeout(() => {
      handleResize();
      connect();
    }, 60);

    return () => {
      if (debounceTimer) clearTimeout(debounceTimer);
      if (reconnectTimeout) clearTimeout(reconnectTimeout);
      if (typeof window !== 'undefined') {
        window.removeEventListener('keydown', handleKeydown);
      }
      if (resizeObserver) {
        resizeObserver.disconnect();
        resizeObserver = null;
      }
      if (themeObserver) {
        themeObserver.disconnect();
        themeObserver = null;
      }
      if (ws) {
        try {
          ws.close();
        } catch (_) {}
        ws = null;
      }
      if (fitAddon) {
        fitAddon.dispose();
        fitAddon = null;
      }
      if (term) {
        term.dispose();
        term = null;
      }
    };
  };
</script>

<div
  class={['terminal-card', isFullscreen && 'fullscreen', isInstaller && 'compact']}
  data-cols={currentCols}
  data-rows={currentRows}
>
  <!-- Top Toolbar Header -->
  <div class="terminal-header">
    <div class="header-left">
      <div class="terminal-title">
        <Icon name="console" size={16} />
        {#if isInstaller}
          <span class="title-text">{$t('xkinst.terminal_title')}</span>
          <span class="shell-badge">{channel}</span>
        {:else}
          <span class="title-text">root@xkeen</span>
          <span class="shell-badge">sh</span>
        {/if}
      </div>

      <StatusBadge
        variant={status === 'connected'
          ? 'running'
          : status === 'connecting'
            ? 'warning'
            : 'stopped'}
        pulse={status === 'connecting'}
        label={status === 'connected'
          ? $t('console.status_connected')
          : status === 'connecting'
            ? $t('console.status_connecting')
            : $t('console.status_disconnected')}
      />

      {#if sessionLimitHit}
        <span class="badge badge--tag badge-danger">
          {$t('console.terminal_session_limit')}
        </span>
      {/if}
    </div>

    <div class="header-right">
      {#if !isInstaller}
        <button
          type="button"
          class="btn btn-sm btn-primary"
          onclick={runXKeen}
          title={$t('console.terminal_run_xkeen')}
          aria-label={$t('console.terminal_run_xkeen')}
          disabled={status !== 'connected'}
        >
          <Icon name="play" size={12} />
          <span>{$t('console.terminal_run_xkeen')}</span>
        </button>
      {/if}

      <button
        type="button"
        class="btn btn-sm btn-secondary"
        onclick={clearTerminal}
        title={$t('console.terminal_clear')}
        aria-label={$t('console.terminal_clear')}
      >
        <Icon name="trash" size={12} />
        <span>{$t('console.terminal_clear')}</span>
      </button>

      <!-- Переподключение в режиме установщика запустило бы установку заново -->
      {#if !isInstaller}
        <button
          type="button"
          class="btn btn-sm btn-secondary"
          onclick={connect}
          title={$t('console.terminal_reconnect')}
          aria-label={$t('console.terminal_reconnect')}
        >
          <Icon name="refresh" size={12} />
          <span>{$t('console.terminal_reconnect')}</span>
        </button>
      {/if}

      <button
        type="button"
        class="btn btn-sm btn-secondary"
        onclick={toggleFullscreen}
        title={isFullscreen
          ? $t('console.terminal_exit_fullscreen')
          : $t('console.terminal_fullscreen')}
        aria-label={isFullscreen
          ? $t('console.terminal_exit_fullscreen')
          : $t('console.terminal_fullscreen')}
      >
        {#if isFullscreen}
          <svg
            width="13"
            height="13"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="2"
            aria-hidden="true"
          >
            <path
              d="M8 3v3a2 2 0 0 1-2 2H3m18 0h-3a2 2 0 0 1-2-2V3m0 18v-3a2 2 0 0 1 2-2h3M3 16h3a2 2 0 0 1 2 2v3"
            />
          </svg>
          <span>{$t('console.terminal_exit_fullscreen')}</span>
        {:else}
          <svg
            width="13"
            height="13"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="2"
            aria-hidden="true"
          >
            <path
              d="M8 3H5a2 2 0 0 0-2 2v3m18 0V5a2 2 0 0 0-2-2h-3m0 18h3a2 2 0 0 0 2-2v-3M3 16v3a2 2 0 0 0 2 2h3"
            />
          </svg>
          <span>{$t('console.terminal_fullscreen')}</span>
        {/if}
      </button>
    </div>
  </div>

  <!-- Terminal Canvas Viewport -->
  <div class="terminal-screen">
    <div class="xterm-mount" {@attach mountTerminal}></div>
  </div>

  <!-- Сенсорный экран: полоса недостающих клавиш вместо подсказок горячих клавиш -->
  <div class="touch-keys" role="toolbar" aria-label={$t('console.touch_keys')}>
    {#each TOUCH_KEYS as key (key.label)}
      <button
        type="button"
        class="touch-key"
        aria-label={key.aria ? $t(key.aria) : key.label}
        onpointerdown={(e) => e.preventDefault()}
        onclick={() => pressTouchKey(key.data)}
      >
        {key.label}
      </button>
    {/each}
  </div>

  <!-- Подсказки горячих клавиш и бейдж размера нужны только обычной консоли:
       установщику высота важнее, размер виден в data-cols/data-rows -->
  {#if !isInstaller}
    <!-- Status Bar Footer -->
    <div class="terminal-footer">
      <div class="footer-hints">
        <span class="hint">
          <kbd class="kbd">Ctrl+C</kbd>
          <span class="hint-text">{$t('console.terminal_hint_ctrl_c')}</span>
        </span>
        <span class="hint">
          <kbd class="kbd">Ctrl+L</kbd>
          <span class="hint-text">{$t('console.terminal_hint_ctrl_l')}</span>
        </span>
        <span class="hint">
          <kbd class="kbd">Tab</kbd>
          <span class="hint-text">{$t('console.terminal_hint_tab')}</span>
        </span>
      </div>

      <div class="footer-meta">
        {#if isFullscreen}
          <span class="hint">
            <kbd class="kbd">Esc</kbd>
            <span class="hint-text">{$t('console.terminal_exit_fullscreen')}</span>
          </span>
        {/if}
        <span class="geo-badge">{currentCols} × {currentRows}</span>
      </div>
    </div>
  {/if}
</div>

<style>
  .terminal-card {
    display: flex;
    flex-direction: column;
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    overflow: hidden;
    height: min(680px, calc(100vh - 220px));
    min-height: 480px;
    box-shadow: var(--shadow-md);
    transition:
      box-shadow var(--transition-fast),
      border-color var(--transition-fast);
  }

  .terminal-card.fullscreen {
    position: fixed;
    inset: 0;
    width: 100%;
    height: 100vh;
    height: 100dvh;
    min-height: 100vh;
    min-height: 100dvh;
    padding: var(--safe-top) var(--safe-right) var(--safe-bottom) var(--safe-left);
    overscroll-behavior: contain;
    z-index: var(--z-fullscreen);
    border-radius: 0;
    border: none;
    box-shadow: none;
  }

  .terminal-card.compact .terminal-header {
    padding: var(--spacing-1) var(--spacing-3);
    gap: var(--spacing-2);
  }

  .terminal-card.compact .terminal-screen {
    padding: var(--spacing-1) var(--spacing-2);
  }

  .terminal-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: var(--spacing-2-5) var(--spacing-4);
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border);
    gap: var(--spacing-3);
    flex-wrap: wrap;
  }

  .header-left {
    display: flex;
    align-items: center;
    gap: var(--spacing-3);
  }

  .terminal-title {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    font-size: var(--font-size-sm);
    font-weight: 600;
    color: var(--fg-primary);
    font-family: var(--font-family-mono);
  }

  .shell-badge {
    display: inline-block;
    padding: 1px var(--spacing-1-5);
    font-size: var(--font-size-xs);
    font-family: var(--font-family-mono);
    color: var(--accent-text);
    background: var(--accent-soft);
    border: 1px solid var(--accent-line);
    border-radius: var(--radius-sm);
  }

  .header-right {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
  }

  .header-right :global(.btn) {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
    font-size: var(--font-size-xs);
  }

  .terminal-screen {
    flex: 1;
    position: relative;
    color-scheme: dark;
    background: var(--bg-terminal);
    color: var(--fg-terminal);
    padding: var(--spacing-2-5) var(--spacing-3-5);
    overflow: hidden;
    overscroll-behavior: contain;
    min-height: 0;
  }

  .xterm-mount {
    width: 100%;
    height: 100%;
  }

  /* Deep xterm customization */
  :global(.xterm) {
    height: 100%;
    padding: 0;
  }

  :global(.xterm-screen) {
    padding: 0;
  }

  :global(.xterm-viewport) {
    overflow-x: hidden;
    scrollbar-width: thin;
    scrollbar-color: var(--scrollbar-terminal-thumb) var(--scrollbar-terminal-track);
    overscroll-behavior: contain;
  }

  :global(.xterm-viewport::-webkit-scrollbar) {
    width: 6px;
  }

  :global(.xterm-viewport::-webkit-scrollbar-track) {
    background: var(--scrollbar-terminal-track);
  }

  :global(.xterm-viewport::-webkit-scrollbar-thumb) {
    background: var(--scrollbar-terminal-thumb);
    border-radius: var(--radius-sm);
  }

  :global(.xterm-viewport::-webkit-scrollbar-thumb:hover) {
    background: var(--scrollbar-terminal-thumb-hover);
  }

  .terminal-footer {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: var(--spacing-1-5) var(--spacing-4);
    background: var(--bg-elevated);
    border-top: 1px solid var(--border);
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    gap: var(--spacing-3);
  }

  .footer-hints,
  .footer-meta {
    display: flex;
    align-items: center;
    gap: var(--spacing-3-5);
  }

  .hint {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
  }

  .kbd {
    display: inline-block;
    padding: 1px var(--spacing-1-5);
    background: var(--bg-card);
    border: 1px solid var(--border-strong);
    border-radius: var(--radius-sm);
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    color: var(--fg-primary);
    box-shadow: var(--shadow-sm);
  }

  .hint-text {
    font-size: var(--font-size-xs);
  }

  .geo-badge {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    background: var(--bg-card);
    padding: var(--spacing-0-5) var(--spacing-2);
    border-radius: var(--radius-sm);
    border: 1px solid var(--border);
  }

  .touch-keys {
    display: none;
  }

  @media (max-width: 768px), (hover: none) and (pointer: coarse) {
    .touch-keys {
      display: flex;
      gap: var(--spacing-1-5);
      padding: var(--spacing-1-5) var(--spacing-2);
      overflow-x: auto;
      overscroll-behavior-x: contain;
      scrollbar-width: none;
      background: var(--bg-elevated);
      border-top: 1px solid var(--border);
    }

    .touch-keys::-webkit-scrollbar {
      display: none;
    }

    .touch-key {
      flex-shrink: 0;
      min-width: 44px;
      min-height: 44px;
      padding: 0 var(--spacing-2-5);
      background: var(--bg-card);
      border: 1px solid var(--border-strong);
      border-radius: var(--radius-sm);
      font-family: var(--font-family-mono);
      font-size: var(--font-size-sm);
      color: var(--fg-primary);
      cursor: pointer;
      touch-action: manipulation;
      -webkit-tap-highlight-color: transparent;
    }

    .touch-key:active {
      background: var(--accent-soft);
      border-color: var(--accent);
    }

    .footer-hints {
      display: none;
    }
  }

  @media (max-width: 768px) {
    .terminal-card {
      height: calc(100vh - var(--mhdr-total) - var(--dock-space) - 150px);
      height: calc(100dvh - var(--mhdr-total) - var(--dock-space) - 150px);
      min-height: 260px;
    }
    .header-right > button {
      min-width: var(--btn-h);
      justify-content: center;
    }
    .header-right :global(.btn span) {
      position: absolute;
      width: 1px;
      height: 1px;
      overflow: hidden;
      clip: rect(0 0 0 0);
      white-space: nowrap;
    }
    .footer-hints {
      gap: var(--spacing-2);
    }
  }
</style>
