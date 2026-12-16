<script lang="ts">
  import { onMount } from 'svelte';
  import Modal from './components/Modal.svelte';
  import Terminal from './components/Terminal.svelte';
  import { t } from './i18n';
  import PageHeader from './PageHeader.svelte';
  import Tabs, { type TabItem } from './components/Tabs.svelte';
  import { showToast } from './stores';
  import { apiFetch } from './lib/api';

  interface Props {
    onSwitchTab?: (tab: string) => void;
  }

  let { onSwitchTab = () => {} }: Props = $props();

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
    { value: 'terminal', label: $t('console.tab_terminal') },
    { value: 'commands', label: $t('console.tab_commands') }
  ]);
  let categories = $state<CommandCategory[]>([]);
  let loading = $state(true);
  let error = $state('');
  let executing = $state('');
  let displayedCommand = $state('');
  let output = $state('');
  let history = $state<{ command: string; output: string; success: boolean }[]>([]);

  // Confirmation modal state
  let confirmPending = $state<CommandDef | null>(null);

  const DIAG_CMD_MAP: Record<string, string> = {
    '__diag:ping': 'ping -c 4 cloudflare.com',
    '__diag:curl': 'curl -s --max-time 5 ifconfig.me',
    '__diag:tracert': 'traceroute -m 15 cloudflare.com',
    '__diag:nslookup': 'nslookup openai.com'
  };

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
    if (c === '-start' || c === '-status' || c === '-auto') return 'cmd-tile--success';
    if (c === '-restart' || c.startsWith('-u')) return 'cmd-tile--warning';
    if (c === '-diag' || c === '-tp' || c.startsWith('__diag:') || c.endsWith('b')) {
      return 'cmd-tile--accent';
    }
    return '';
  }

  async function fetchCommands() {
    loading = true;
    try {
      const res = await apiFetch('/api/console/commands');
      if (!res.ok) throw new Error($t('console.load_error'));
      categories = await res.json();
    } catch (e: any) {
      if (e?.status === 401) return;
      showToast('error', e instanceof Error ? e.message : String(e));
      error = e.message;
    } finally {
      loading = false;
    }
  }

  async function executeCommand(command: string) {
    executing = command;
    displayedCommand = command;
    output = '';
    error = '';
    confirmPending = null;
    try {
      const res = await apiFetch('/api/console/execute', {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json'
        },
        body: JSON.stringify({ command })
      });
      const result: CommandResult = await res.json();
      output = result.output || result.error;
      history = [{ command, output, success: result.success }, ...history];
      if (history.length > 20) history = history.slice(0, 20);
      if (!result.success) {
        error = result.error || $t('app.error');
      }
    } catch (e: any) {
      if (e?.status === 401) return;
      showToast('error', e instanceof Error ? e.message : String(e));
      error = e.message;
      output = e.message;
    } finally {
      executing = '';
    }
  }

  function handleCommandClick(cmd: CommandDef) {
    if (cmd.dangerous) {
      confirmPending = cmd;
    } else {
      executeCommand(cmd.command);
    }
  }

  function cancelConfirm() {
    confirmPending = null;
  }

  function confirmExecute() {
    if (confirmPending) {
      executeCommand(confirmPending.command);
    }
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
    <Terminal />
  {:else}
    {#if error}
      <div class="alert alert-error mb-2">{error}</div>
    {/if}

    <div class="console-grid">
      <div>
        {#if loading}
          <div class="loading">{$t('app.loading')}</div>
        {:else}
          {#each categories as category, ci (ci)}
            <div class="cmd-list mb-3">
              <div class="cmd-cat-head">
                {$t(`console.cat_${category.name}`) || category.name}
              </div>
              <div class="cmd-tile-grid">
                {#each category.commands as cmd, mi (mi)}
                  <button
                    class="cmd-tile {getCmdClass(cmd)}"
                    onclick={() => handleCommandClick(cmd)}
                    disabled={executing !== ''}
                    title={cmd.description}
                  >
                    <div class={['tile-name', { 'dangerous-text': cmd.dangerous }]}>
                      {#if cmd.command === '-start'}
                        <svg
                          class="cmd-icon"
                          width="13"
                          height="13"
                          viewBox="0 0 24 24"
                          fill="currentColor"
                          aria-hidden="true"
                        >
                          <polygon points="5 3 19 12 5 21 5 3" />
                        </svg>
                      {:else if cmd.command === '-stop'}
                        <svg
                          class="cmd-icon"
                          width="13"
                          height="13"
                          viewBox="0 0 24 24"
                          fill="currentColor"
                          aria-hidden="true"
                        >
                          <rect x="6" y="5" width="4" height="14" /><rect
                            x="14"
                            y="5"
                            width="4"
                            height="14"
                          />
                        </svg>
                      {:else if cmd.command === '-restart'}
                        <svg
                          class="cmd-icon"
                          width="13"
                          height="13"
                          viewBox="0 0 24 24"
                          fill="none"
                          stroke="currentColor"
                          stroke-width="2"
                          stroke-linecap="round"
                          stroke-linejoin="round"
                          aria-hidden="true"
                        >
                          <path d="M21 12a9 9 0 1 1-3-6.7L21 8M21 3v5h-5" />
                        </svg>
                      {:else if cmd.command === '-status'}
                        <svg
                          class="cmd-icon"
                          width="13"
                          height="13"
                          viewBox="0 0 24 24"
                          fill="none"
                          stroke="currentColor"
                          stroke-width="2"
                          stroke-linecap="round"
                          stroke-linejoin="round"
                          aria-hidden="true"
                        >
                          <path d="M3 12h18" />
                        </svg>
                      {/if}
                      {#if cmd.command.startsWith('__diag:')}
                        {cmd.name}
                      {:else}
                        xkeen {cmd.command}
                      {/if}
                    </div>
                    <div class="tile-desc">{cmd.description}</div>
                  </button>
                {/each}
              </div>
            </div>
          {/each}
        {/if}
      </div>

      <div>
        <div class="toolbar mb-2">
          <div class="toolbar-left">
            <span class="toolbar-prompt"> root@xkeen ~ # </span>
          </div>
          <div class="toolbar-right">
            <button
              class="btn btn-secondary btn-sm"
              onclick={clearOutput}
              disabled={!output && !executing}
            >
              {$t('console.clear')}
            </button>
            <button class="btn btn-secondary btn-sm" onclick={copyOutput} disabled={!output}>
              {$t('console.copy')}
            </button>
          </div>
        </div>

        <div class="term-output">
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
          <h4 class="history-title">
            {$t('console.history')}
          </h4>
          <div class="history-list">
            {#each history as entry, i (i)}
              <button
                type="button"
                class={['history-item', { error: !entry.success }]}
                onclick={() => {
                  displayedCommand = entry.command;
                  output = entry.output;
                }}
                title={entry.command}
              >
                <span class="history-cmd">{formatCommandLine(entry.command)}</span>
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
  {/if}
</div>

<Modal open={!!confirmPending} title={$t('console.confirm_title')} onclose={cancelConfirm}>
  {#if confirmPending}
    <p class="confirm-desc">
      {$t('console.confirm_desc', { name: formatCommandLine(confirmPending.command) })}
    </p>
    <div class="confirm-actions">
      <button class="btn btn-secondary" onclick={cancelConfirm} title={$t('app.cancel')}>
        {$t('app.cancel')}
      </button>
      <button class="btn btn-danger" onclick={confirmExecute}>
        {$t('console.confirm_run')}
      </button>
    </div>
  {/if}
</Modal>

<style>
  .console-grid {
    display: grid;
    grid-template-columns: 2fr 3fr;
    gap: var(--spacing-3-5);
    align-items: start;
  }

  .cmd-list {
    margin-bottom: var(--spacing-5);
  }

  .cmd-cat-head {
    padding: var(--spacing-2-5) var(--spacing-3-5);
    background: var(--surface-tint);
    font-size: var(--font-size-xs);
    letter-spacing: 0.04em;
    color: var(--fg-dim);
    font-weight: 600;
    border-bottom: 1px solid var(--border);
    margin-bottom: var(--spacing-2);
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
    transition:
      background var(--transition-fast),
      border-color var(--transition-fast);
    text-align: left;
    font-family: inherit;
    min-height: 44px;
    width: 100%;
  }

  .cmd-tile:hover:not(:disabled) {
    background: var(--hover);
    border-color: var(--accent-line);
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

  .cmd-tile:disabled {
    opacity: 0.6;
    cursor: not-allowed;
  }

  .cmd-tile .tile-name {
    font-size: var(--font-size-xs);
    font-weight: 600;
    color: var(--fg-primary);
    display: flex;
    align-items: center;
    gap: var(--spacing-1);
  }

  .cmd-tile .tile-name.dangerous-text {
    color: var(--danger);
  }

  .cmd-tile .tile-desc {
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    line-height: 1.3;
  }

  .cmd-icon {
    margin-right: var(--spacing-2);
    flex-shrink: 0;
  }

  .toolbar-prompt {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-sm);
    color: var(--accent-text);
  }

  .term-output {
    color-scheme: dark;
    background: var(--bg-terminal);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    padding: var(--spacing-3-5) var(--spacing-5);
    font-family: var(--font-family-mono);
    font-size: var(--font-size-sm);
    font-variant-ligatures: none;
    hyphens: none;
    line-height: 1.6;
    color: var(--fg-terminal);
    min-height: 440px;
    overflow: auto;
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    scrollbar-width: thin;
    scrollbar-color: var(--scrollbar-terminal-thumb) var(--scrollbar-terminal-track);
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
    margin-top: var(--spacing-2);
    scrollbar-width: thin;
    scrollbar-color: var(--border) transparent;
  }

  .history-item {
    display: flex;
    justify-content: space-between;
    align-items: center;
    padding: var(--spacing-2) var(--spacing-3);
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    cursor: pointer;
    font-size: var(--font-size-xs);
    font-family: var(--font-family-mono);
    color: var(--fg-secondary);
    width: 100%;
    text-align: left;
    transition: background var(--transition-fast);
  }

  .history-item:hover {
    background: var(--hover);
    color: var(--fg-primary);
  }

  .history-item.error {
    border-color: color-mix(in srgb, var(--danger) 40%, transparent);
    background: color-mix(in srgb, var(--danger) 4%, transparent);
  }

  .history-status {
    font-weight: 600;
    color: var(--success);
    font-size: var(--font-size-xs);
  }

  .history-status.is-error {
    color: var(--danger);
  }

  .confirm-desc {
    margin: 0;
    line-height: 1.5;
    color: var(--fg-secondary);
  }

  .confirm-actions {
    display: flex;
    justify-content: flex-end;
    gap: var(--spacing-3);
    margin-top: var(--spacing-4);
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
  }
</style>
