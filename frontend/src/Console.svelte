<script lang="ts">
  import { onMount } from 'svelte';
  import Terminal from './components/Terminal.svelte';
  import Button from './components/Button.svelte';
  import EmptyState from './components/EmptyState.svelte';
  import Spinner from './components/Spinner.svelte';
  import Tabs, { type TabItem } from './components/Tabs.svelte';
  import Icon, { type IconName } from './lib/components/Icon.svelte';
  import { t } from './i18n';
  import PageHeader from './PageHeader.svelte';
  import { showConfirm, showToast } from './stores';
  import { apiFetch } from './lib/api';
  import { humanizeError } from './lib/errorText';
  import { kernelGateMessage, readKernelGateMeta } from './lib/kernelGateError';

  interface CommandDef {
    name: string;
    description: string;
    command: string;
    dangerous: boolean;
  }

  interface CommandCategory {
    name: string;
    commands: CommandDef[];
  }

  interface CommandResult {
    success: boolean;
    output: string;
    error: string;
  }

  let activeTab = $state<'terminal' | 'commands'>('terminal');
  const consoleTabItems = $derived<TabItem[]>([
    {
      value: 'terminal',
      label: $t('console.tab_terminal'),
      id: 'console-tab-terminal',
      controls: 'console-panel-terminal'
    },
    {
      value: 'commands',
      label: $t('console.tab_commands'),
      id: 'console-tab-commands',
      controls: 'console-panel-commands'
    }
  ]);
  let categories = $state<CommandCategory[]>([]);
  let loading = $state(true);
  let loadFailed = $state(false);
  let error = $state('');
  let executing = $state('');
  let displayedCommand = $state('');
  let output = $state('');
  let history = $state<{ command: string; output: string; success: boolean }[]>([]);

  const DIAG_CMD_MAP: Record<string, string> = {
    '__diag:ping': 'ping -c 4 cloudflare.com',
    '__diag:curl': 'curl -s --max-time 5 ifconfig.me',
    '__diag:tracert': 'traceroute -m 15 cloudflare.com',
    '__diag:nslookup': 'nslookup openai.com'
  };

  const DIAG_NAME_KEYS: Record<string, string> = {
    '__diag:ping': 'console.cmd_name.diag_ping',
    '__diag:curl': 'console.cmd_name.diag_curl',
    '__diag:tracert': 'console.cmd_name.diag_tracert',
    '__diag:nslookup': 'console.cmd_name.diag_nslookup'
  };

  const CMD_DESC_KEYS: Record<string, string> = {
    '-start': 'console.cmd_desc.start',
    '-stop': 'console.cmd_desc.stop',
    '-restart': 'console.cmd_desc.restart',
    '-status': 'console.cmd_desc.status',
    '-auto': 'console.cmd_desc.auto',
    '-diag': 'console.cmd_desc.diag',
    '-xtest': 'console.cmd_desc.xtest',
    '-mtest': 'console.cmd_desc.mtest',
    '-sb status': 'console.cmd_desc.sb_status',
    '-xray': 'console.cmd_desc.xray',
    '-mihomo': 'console.cmd_desc.mihomo',
    '-uk auto': 'console.cmd_desc.uk_auto',
    '-ug': 'console.cmd_desc.ug',
    '-ux auto': 'console.cmd_desc.ux_auto',
    '-um auto': 'console.cmd_desc.um_auto',
    '-channel': 'console.cmd_desc.channel',
    '-kb': 'console.cmd_desc.kb',
    '-kbr': 'console.cmd_desc.kbr',
    '-xb': 'console.cmd_desc.xb',
    '-xbr': 'console.cmd_desc.xbr',
    '-mb': 'console.cmd_desc.mb',
    '-mbr': 'console.cmd_desc.mbr',
    '-tp': 'console.cmd_desc.tp',
    '-ipv6': 'console.cmd_desc.ipv6',
    '-dns': 'console.cmd_desc.dns',
    '-cp': 'console.cmd_desc.cp',
    '-cpe': 'console.cmd_desc.cpe',
    '-pbr status': 'console.cmd_desc.pbr_status',
    '-pbr codes': 'console.cmd_desc.pbr_codes',
    '-killswitch status': 'console.cmd_desc.killswitch_status',
    '-v': 'console.cmd_desc.v',
    '-h': 'console.cmd_desc.h',
    '-about': 'console.cmd_desc.about',
    '-health': 'console.cmd_desc.health',
    '-cfd': 'console.cmd_desc.cfd'
  };

  function translateOrFallback(key: string | undefined, fallback: string): string {
    if (!key) return fallback;
    const translated = $t(key);
    return translated === key ? fallback : translated;
  }

  function categoryLabel(name: string): string {
    return translateOrFallback(`console.cat_${name}`, name);
  }

  function commandTitle(cmd: CommandDef): string {
    if (cmd.command.startsWith('__diag:')) {
      return translateOrFallback(DIAG_NAME_KEYS[cmd.command], cmd.name);
    }
    return `xkeen ${cmd.command}`;
  }

  function commandDescription(cmd: CommandDef): string {
    if (cmd.command.startsWith('__diag:')) {
      return formatCommandLine(cmd.command) || cmd.description;
    }
    return translateOrFallback(CMD_DESC_KEYS[cmd.command], cmd.description);
  }

  function getCmdIcon(command: string): IconName | null {
    switch (command) {
      case '-start':
        return 'play';
      case '-stop':
        return 'stop';
      case '-restart':
        return 'restart';
      case '-status':
        return 'activity';
      default:
        return null;
    }
  }

  function formatCommandLine(cmd: string): string {
    if (!cmd) return '';
    if (cmd.startsWith('__diag:') && DIAG_CMD_MAP[cmd]) {
      return DIAG_CMD_MAP[cmd];
    }
    return `xkeen ${cmd}`;
  }

  function getCmdClass(cmd: CommandDef): string {
    const c = cmd.command;
    if (cmd.dangerous || c === '-stop' || c === '-xray' || c === '-mihomo' || c.endsWith('br')) {
      return 'cmd-tile--danger';
    }
    if (
      c === '-start' ||
      c === '-status' ||
      c === '-auto' ||
      c === '-pbr status' ||
      c === '-killswitch status' ||
      c === '-sb status'
    ) {
      return 'cmd-tile--success';
    }
    if (c === '-restart' || c.startsWith('-u')) return 'cmd-tile--warning';
    if (
      c === '-diag' ||
      c === '-tp' ||
      c === '-xtest' ||
      c === '-mtest' ||
      c === '-health' ||
      c === '-cfd' ||
      c === '-pbr codes' ||
      c.startsWith('__diag:') ||
      c.endsWith('b')
    ) {
      return 'cmd-tile--accent';
    }
    return '';
  }

  async function fetchCommands() {
    loading = true;
    loadFailed = false;
    error = '';
    try {
      const res = await apiFetch('/api/console/commands');
      if (!res.ok) throw new Error($t('console.load_error'));
      categories = await res.json();
    } catch (e: any) {
      if (e?.status === 401) return;
      const msg = humanizeError(e instanceof Error ? e.message : String(e));
      showToast('error', msg);
      error = msg;
      loadFailed = true;
    } finally {
      loading = false;
    }
  }

  async function executeCommand(command: string) {
    executing = command;
    displayedCommand = command;
    output = '';
    error = '';
    try {
      const res = await apiFetch('/api/console/execute', {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json'
        },
        body: JSON.stringify({ command }),
        timeoutMs: 200_000
      });

      const gateMeta = await readKernelGateMeta(res);
      if (gateMeta) {
        const msg = kernelGateMessage(gateMeta, $t) ?? $t('app.error');
        showToast('info', msg);
        error = msg;
        output = msg;
        return;
      }

      if (!res.ok) {
        const errBody = await res.json().catch(() => null);
        const rawErr =
          typeof errBody?.error === 'string' && errBody.error.trim()
            ? errBody.error
            : $t('app.error');
        const msg = humanizeError(rawErr);
        showToast('error', msg);
        error = msg;
        output = msg;
        return;
      }

      const result: CommandResult = await res.json();
      output = result.output || result.error;
      history = [{ command, output, success: result.success }, ...history];
      if (history.length > 20) history = history.slice(0, 20);
      if (!result.success) {
        error = humanizeError(result.error || $t('app.error'));
      }
    } catch (e: any) {
      if (e?.status === 401) return;
      const msg = humanizeError(e instanceof Error ? e.message : String(e));
      showToast('error', msg);
      error = msg;
      output = msg;
    } finally {
      executing = '';
    }
  }

  async function handleCommandClick(cmd: CommandDef) {
    if (cmd.dangerous) {
      const formatted = formatCommandLine(cmd.command);
      const desc = commandDescription(cmd);
      const ok = await showConfirm({
        title: $t('console.confirm_title'),
        objectName: formatted,
        message: $t('console.confirm_desc', { name: desc || formatted }),
        confirmLabel: $t('console.confirm_run'),
        cancelLabel: $t('app.cancel'),
        variant: 'danger'
      });
      if (!ok) return;
    }
    await executeCommand(cmd.command);
  }

  function clearOutput() {
    output = '';
    displayedCommand = '';
  }

  function fallbackCopyText(text: string): boolean {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    ta.style.pointerEvents = 'none';
    document.body.appendChild(ta);
    ta.select();
    let ok = false;
    try {
      ok = document.execCommand('copy');
    } catch {
      ok = false;
    }
    document.body.removeChild(ta);
    return ok;
  }

  async function copyOutput() {
    if (!output) return;
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(output);
        showToast('success', $t('app.copied'));
        return;
      }
    } catch {
      // Переходим на резервный путь для LAN HTTP / отказа доступа
    }
    if (fallbackCopyText(output)) {
      showToast('success', $t('app.copied'));
    } else {
      showToast('error', $t('rules.clipboard_error'));
    }
  }

  onMount(fetchCommands);
</script>

<div class="container">
  <PageHeader title={$t('console.title')} subtitle={$t('console.subtitle')} />

  <!-- Tab Navigation -->
  <Tabs bind:value={activeTab} items={consoleTabItems} ariaLabel={$t('console.title')} />

  {#if activeTab === 'terminal'}
    <div id="console-panel-terminal" role="tabpanel" aria-labelledby="console-tab-terminal">
      <Terminal />
    </div>
  {:else}
    <div id="console-panel-commands" role="tabpanel" aria-labelledby="console-tab-commands">
      {#if error}
        <div class="alert alert-error console-alert mb-2" role="alert">
          <span class="console-alert-text">{error}</span>
          {#if loadFailed}
            <Button variant="secondary" size="sm" onclick={fetchCommands}>
              {$t('app.retry')}
            </Button>
          {/if}
        </div>
      {/if}

      <div class="console-grid">
        <div class="console-col">
          {#if loading}
            <div class="console-loading" role="status">
              <Spinner size={16} />
              <span>{$t('app.loading')}</span>
            </div>
          {:else if categories.length === 0}
            <EmptyState
              title={$t('console.empty')}
              description={$t('console.subtitle')}
              ctaText={$t('app.retry')}
              ctaVariant="secondary"
              oncta={fetchCommands}
            />
          {:else}
            {#each categories as category (category.name)}
              <section class="cmd-list">
                <h2 class="cmd-cat-head">
                  {categoryLabel(category.name)}
                </h2>
                <div class="cmd-tile-grid">
                  {#each category.commands as cmd (cmd.command)}
                    {@const iconName = getCmdIcon(cmd.command)}
                    {@const desc = commandDescription(cmd)}
                    {@const isRunning = executing === cmd.command}
                    <button
                      type="button"
                      class={['cmd-tile', getCmdClass(cmd), { 'is-running': isRunning }]}
                      onclick={() => handleCommandClick(cmd)}
                      disabled={executing !== ''}
                      aria-busy={isRunning || undefined}
                      title={desc}
                    >
                      <div
                        class={[
                          'tile-name',
                          {
                            'tile-name--label': cmd.command.startsWith('__diag:'),
                            'dangerous-text': cmd.dangerous
                          }
                        ]}
                      >
                        {#if isRunning}
                          <Spinner size={13} tone="current" />
                        {:else if iconName}
                          <Icon name={iconName} size={13} class="cmd-icon" />
                        {/if}
                        <span>{commandTitle(cmd)}</span>
                      </div>
                      <div class="tile-desc">{desc}</div>
                    </button>
                  {/each}
                </div>
              </section>
            {/each}
          {/if}
        </div>

        <div class="console-col">
          <div class="toolbar mb-2">
            <div class="toolbar-left">
              <span class="toolbar-prompt">root@xkeen ~ #</span>
            </div>
            <div class="toolbar-right">
              <Button
                variant="secondary"
                size="sm"
                onclick={clearOutput}
                disabled={!output && !executing}
              >
                {$t('console.clear')}
              </Button>
              <Button variant="secondary" size="sm" onclick={copyOutput} disabled={!output}>
                {$t('console.copy')}
              </Button>
            </div>
          </div>

          <div
            class="term-output"
            role="region"
            aria-label={$t('console.output_label')}
            aria-live="polite"
            aria-busy={executing !== '' || undefined}
          >
            {#if executing}
              <span class="prompt">root@xkeen:~# {formatCommandLine(executing)}</span><br />
              <span class="term-running">{$t('app.loading')}</span>
            {:else if output}
              <span class="prompt">
                root@xkeen:~# {formatCommandLine(displayedCommand || history[0]?.command || '')}
              </span><br />
              {output}
            {:else}
              <span class="prompt">root@xkeen:~# _</span>
            {/if}
          </div>

          {#if history.length > 0}
            <h2 class="history-title">
              {$t('console.history')}
            </h2>
            <div class="history-list">
              {#each history as entry, i (i)}
                {@const formattedEntry = formatCommandLine(entry.command)}
                <button
                  type="button"
                  class={['history-item', { error: !entry.success }]}
                  onclick={() => {
                    displayedCommand = entry.command;
                    output = entry.output;
                  }}
                  title={formattedEntry}
                >
                  <span class="history-cmd">{formattedEntry}</span>
                  <span class={['history-status', { 'is-error': !entry.success }]}>
                    {#if entry.success}
                      {$t('app.success')}
                    {:else}
                      {$t('app.error')}
                    {/if}
                  </span>
                </button>
              {/each}
            </div>
          {/if}
        </div>
      </div>
    </div>
  {/if}
</div>

<style>
  .console-alert {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-3);
    flex-wrap: wrap;
  }

  .console-alert-text {
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .console-grid {
    display: grid;
    grid-template-columns: 2fr 3fr;
    gap: var(--spacing-3-5);
    align-items: start;
  }

  .console-col {
    min-width: 0;
  }

  .console-loading {
    display: flex;
    align-items: center;
    gap: var(--spacing-2-5);
    padding: var(--spacing-6) var(--spacing-4);
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    font-size: var(--font-size-sm);
    line-height: var(--leading-normal);
    color: var(--fg-secondary);
  }

  .cmd-list {
    margin-bottom: var(--spacing-5);
  }

  .cmd-list:last-child {
    margin-bottom: 0;
  }

  .cmd-cat-head {
    margin: 0 0 var(--spacing-2);
    padding: var(--spacing-2-5) var(--spacing-3-5);
    background: var(--surface-tint);
    border-radius: var(--radius-sm) var(--radius-sm) 0 0;
    font-size: var(--font-size-xs);
    line-height: var(--leading-tight);
    letter-spacing: 0.04em;
    color: var(--fg-dim);
    font-weight: 600;
    border-bottom: 1px solid var(--border);
  }

  .cmd-tile-grid {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: var(--spacing-2);
  }

  .cmd-tile {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
    padding: var(--spacing-2) var(--spacing-3);
    border-radius: var(--radius-md);
    background: var(--bg-card);
    border: 1px solid var(--border);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background var(--transition-fast),
      border-color var(--transition-fast);
    text-align: left;
    font-family: inherit;
    min-height: 44px;
    width: 100%;
    min-width: 0;
  }

  @media (hover: hover) {
    .cmd-tile:hover:not(:disabled) {
      background: var(--hover);
      border-color: var(--accent-line);
    }
  }

  .cmd-tile.is-running {
    border-color: var(--accent);
    background: var(--accent-soft);
  }

  .cmd-tile--success {
    border-left: 3px solid var(--success);
  }

  .cmd-tile--danger {
    border-left: 3px solid var(--danger);
  }

  .cmd-tile--warning {
    border-left: 3px solid var(--warning);
  }

  .cmd-tile--accent {
    border-left: 3px solid var(--accent);
  }

  .cmd-tile:disabled:not(.is-running) {
    opacity: 0.6;
    cursor: not-allowed;
  }

  .cmd-tile:disabled.is-running {
    cursor: progress;
  }

  .cmd-tile .tile-name {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    font-weight: 600;
    font-variant-ligatures: none;
    line-height: var(--leading-tight);
    color: var(--fg-primary);
    display: flex;
    align-items: center;
    gap: var(--spacing-1-5);
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .cmd-tile .tile-name--label {
    font-family: var(--font-family-sans);
  }

  .cmd-tile .tile-name.dangerous-text {
    color: var(--danger);
  }

  .cmd-tile .tile-desc {
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    line-height: var(--leading-tight);
    overflow-wrap: anywhere;
  }

  .cmd-tile :global(.cmd-icon) {
    flex-shrink: 0;
  }

  .toolbar-prompt {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-sm);
    font-variant-ligatures: none;
    line-height: var(--leading-tight);
    color: var(--accent-text);
  }

  .term-output {
    color-scheme: dark;
    contain: content;
    overscroll-behavior: contain;
    background: var(--bg-terminal);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    padding: var(--spacing-3-5) var(--spacing-5);
    font-family: var(--font-family-mono);
    font-size: var(--font-size-sm);
    font-variant-ligatures: none;
    hyphens: none;
    line-height: var(--leading-mono);
    color: var(--fg-terminal);
    min-height: 440px;
    overflow: auto;
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    scrollbar-width: thin;
    scrollbar-color: var(--scrollbar-terminal-thumb) var(--scrollbar-terminal-track);
  }

  .term-output ::selection {
    background: var(--fg-terminal-selection);
    color: var(--fg-terminal);
  }

  .term-output::-webkit-scrollbar {
    width: 8px;
    height: 8px;
  }

  .term-output::-webkit-scrollbar-thumb {
    background: var(--scrollbar-terminal-thumb);
    border-radius: var(--radius-full);
  }

  .term-output::-webkit-scrollbar-thumb:hover {
    background: var(--scrollbar-terminal-thumb-hover);
  }

  .term-output::-webkit-scrollbar-track {
    background: var(--scrollbar-terminal-track);
  }

  .term-output .prompt {
    color: var(--fg-terminal-info);
  }

  .term-running {
    color: var(--fg-terminal-dim);
  }

  .history-title {
    margin: var(--spacing-3) 0 0;
    padding: 0 var(--spacing-1);
    font-size: var(--font-size-xs);
    line-height: var(--leading-tight);
    font-weight: 600;
    color: var(--fg-dim);
    letter-spacing: 0.04em;
  }

  .history-list {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1-5);
    max-height: 200px;
    overflow-y: auto;
    overscroll-behavior: contain;
    margin-top: var(--spacing-2);
    scrollbar-width: thin;
    scrollbar-color: var(--scrollbar-thumb) transparent;
  }

  .history-list::-webkit-scrollbar {
    width: 8px;
  }

  .history-list::-webkit-scrollbar-thumb {
    background: var(--scrollbar-thumb);
    border-radius: var(--radius-full);
  }

  .history-list::-webkit-scrollbar-thumb:hover {
    background: var(--scrollbar-thumb-hover);
  }

  .history-item {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: var(--spacing-2);
    padding: var(--spacing-2) var(--spacing-3);
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    cursor: pointer;
    touch-action: manipulation;
    font-size: var(--font-size-xs);
    line-height: var(--leading-tight);
    font-family: var(--font-family-mono);
    font-variant-ligatures: none;
    color: var(--fg-secondary);
    width: 100%;
    min-width: 0;
    text-align: left;
    transition:
      background var(--transition-fast),
      color var(--transition-fast);
  }

  @media (hover: hover) {
    .history-item:hover {
      background: var(--hover);
      color: var(--fg-primary);
    }
  }

  .history-item.error {
    border-color: color-mix(in srgb, var(--danger) 40%, transparent);
    background: color-mix(in srgb, var(--danger) 4%, transparent);
  }

  .history-cmd {
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .history-status {
    flex-shrink: 0;
    font-family: var(--font-family-sans);
    font-weight: 600;
    color: var(--success);
    font-size: var(--font-size-xs);
    line-height: var(--leading-tight);
  }

  .history-status.is-error {
    color: var(--danger);
  }

  @media (max-width: 768px), (pointer: coarse) {
    .history-item {
      min-height: 44px;
    }
  }

  @media (max-width: 768px) {
    .console-grid {
      grid-template-columns: 1fr;
    }
    .cmd-tile-grid {
      grid-template-columns: 1fr;
    }
    .term-output {
      min-height: 240px;
      padding: var(--spacing-3) var(--spacing-3-5);
    }
  }
</style>
