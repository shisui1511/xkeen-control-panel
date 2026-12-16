<script module lang="ts">
  export type IconName =
    | 'add'
    | 'arrow-down'
    | 'arrow-right'
    | 'check'
    | 'chevron-down'
    | 'chevron-right'
    | 'chevron-up'
    | 'close'
    | 'config'
    | 'connections'
    | 'console'
    | 'copy'
    | 'cross'
    | 'dashboard'
    | 'dat'
    | 'delete'
    | 'download'
    | 'edit'
    | 'editor'
    | 'eye'
    | 'eye-off'
    | 'folder'
    | 'gauge'
    | 'grip'
    | 'info'
    | 'logout'
    | 'logs'
    | 'moon'
    | 'network'
    | 'pause'
    | 'play'
    | 'proxies'
    | 'pwa'
    | 'refresh'
    | 'restart'
    | 'rules'
    | 'services'
    | 'settings'
    | 'stop'
    | 'subscriptions'
    | 'sun'
    | 'system-chip'
    | 'traffic'
    | 'trash'
    | 'upload'
    | 'warning';
</script>

<script lang="ts">
  import Dashboard from './icons/Dashboard.svelte';
  import Services from './icons/Services.svelte';
  import Editor from './icons/Editor.svelte';
  import Settings from './icons/Settings.svelte';
  import Logs from './icons/Logs.svelte';
  import Connections from './icons/Connections.svelte';
  import Dat from './icons/Dat.svelte';
  import Console from './icons/Console.svelte';
  import SystemChip from './icons/SystemChip.svelte';
  import Proxies from './icons/Proxies.svelte';
  import Rules from './icons/Rules.svelte';
  import Subscriptions from './icons/Subscriptions.svelte';
  import Traffic from './icons/Traffic.svelte';
  import Network from './icons/Network.svelte';
  import Pwa from './icons/Pwa.svelte';
  import Sun from './icons/Sun.svelte';
  import Moon from './icons/Moon.svelte';
  import Logout from './icons/Logout.svelte';
  import Check from './icons/Check.svelte';
  import Cross from './icons/Cross.svelte';
  import Info from './icons/Info.svelte';
  import Warning from './icons/Warning.svelte';
  import Play from './icons/Play.svelte';
  import Stop from './icons/Stop.svelte';
  import Refresh from './icons/Refresh.svelte';
  import Add from './icons/Add.svelte';
  import Delete from './icons/Delete.svelte';
  import Edit from './icons/Edit.svelte';
  import ChevronDown from './icons/ChevronDown.svelte';
  import ChevronRight from './icons/ChevronRight.svelte';
  import Pause from './icons/Pause.svelte';
  import Download from './icons/Download.svelte';
  import ArrowDown from './icons/ArrowDown.svelte';
  import Upload from './icons/Upload.svelte';
  import Eye from './icons/Eye.svelte';
  import EyeOff from './icons/EyeOff.svelte';
  import Copy from './icons/Copy.svelte';
  import ConfigIcon from './icons/Config.svelte';
  import ChevronUp from './icons/ChevronUp.svelte';
  import Grip from './icons/Grip.svelte';
  import ArrowRight from './icons/ArrowRight.svelte';
  import Folder from './icons/Folder.svelte';
  import Gauge from './icons/Gauge.svelte';

  let {
    name,
    size = 16,
    color = 'currentColor',
    class: className = ''
  }: {
    name: IconName | (string & {});
    size?: number;
    color?: string;
    class?: string;
  } = $props();
</script>

{#if name === 'dashboard'}
  <Dashboard {size} {color} class={className} />
{:else if name === 'config'}
  <ConfigIcon {size} {color} class={className} />
{:else if name === 'services'}
  <Services {size} {color} class={className} />
{:else if name === 'editor'}
  <Editor {size} {color} class={className} />
{:else if name === 'settings'}
  <Settings {size} {color} class={className} />
{:else if name === 'logs'}
  <Logs {size} {color} class={className} />
{:else if name === 'connections'}
  <Connections {size} {color} class={className} />
{:else if name === 'dat'}
  <Dat {size} {color} class={className} />
{:else if name === 'console'}
  <Console {size} {color} class={className} />
{:else if name === 'system-chip'}
  <SystemChip {size} {color} class={className} />
{:else if name === 'proxies'}
  <Proxies {size} {color} class={className} />
{:else if name === 'rules'}
  <Rules {size} {color} class={className} />
{:else if name === 'subscriptions'}
  <Subscriptions {size} {color} class={className} />
{:else if name === 'traffic'}
  <Traffic {size} {color} class={className} />
{:else if name === 'network'}
  <Network {size} {color} class={className} />
{:else if name === 'pwa'}
  <Pwa {size} {color} class={className} />
{:else if name === 'sun'}
  <Sun {size} {color} class={className} />
{:else if name === 'moon'}
  <Moon {size} {color} class={className} />
{:else if name === 'logout'}
  <Logout {size} {color} class={className} />
{:else if name === 'check'}
  <Check {size} {color} class={className} />
{:else if name === 'cross' || name === 'close'}
  <Cross {size} {color} class={className} />
{:else if name === 'info'}
  <Info {size} {color} class={className} />
{:else if name === 'warning'}
  <Warning {size} {color} class={className} />
{:else if name === 'play'}
  <Play {size} {color} class={className} />
{:else if name === 'stop'}
  <Stop {size} {color} class={className} />
{:else if name === 'refresh' || name === 'restart'}
  <Refresh {size} {color} class={className} />
{:else if name === 'add'}
  <Add {size} {color} class={className} />
{:else if name === 'delete' || name === 'trash'}
  <Delete {size} {color} class={className} />
{:else if name === 'edit'}
  <Edit {size} {color} class={className} />
{:else if name === 'chevron-down'}
  <ChevronDown {size} {color} class={className} />
{:else if name === 'chevron-right'}
  <ChevronRight {size} {color} class={className} />
{:else if name === 'pause'}
  <Pause {size} {color} class={className} />
{:else if name === 'download'}
  <Download {size} {color} class={className} />
{:else if name === 'arrow-down'}
  <ArrowDown {size} {color} class={className} />
{:else if name === 'upload'}
  <Upload {size} {color} class={className} />
{:else if name === 'eye'}
  <Eye {size} {color} class={className} />
{:else if name === 'eye-off'}
  <EyeOff {size} {color} class={className} />
{:else if name === 'copy'}
  <Copy {size} {color} class={className} />
{:else if name === 'chevron-up'}
  <ChevronUp {size} {color} class={className} />
{:else if name === 'grip'}
  <Grip {size} {color} class={className} />
{:else if name === 'arrow-right'}
  <ArrowRight {size} {color} class={className} />
{:else if name === 'folder'}
  <Folder {size} {color} class={className} />
{:else if name === 'gauge'}
  <Gauge {size} {color} class={className} />
{/if}
