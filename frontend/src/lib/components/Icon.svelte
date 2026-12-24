<script module lang="ts">
  export type IconName =
    | 'activity'
    | 'add'
    | 'arrow-down'
    | 'arrow-right'
    | 'check'
    | 'chevron-down'
    | 'chevron-left'
    | 'chevron-right'
    | 'chevron-up'
    | 'chevrons-down'
    | 'chevrons-up'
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
    | 'maximize'
    | 'menu'
    | 'minimize'
    | 'moon'
    | 'more'
    | 'network'
    | 'pause'
    | 'play'
    | 'proxies'
    | 'pwa'
    | 'refresh'
    | 'restart'
    | 'rules'
    | 'save'
    | 'save-apply'
    | 'search'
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
  import ChevronLeft from './icons/ChevronLeft.svelte';
  import ChevronRight from './icons/ChevronRight.svelte';
  import ChevronsDown from './icons/ChevronsDown.svelte';
  import ChevronsUp from './icons/ChevronsUp.svelte';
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
  import Save from './icons/Save.svelte';
  import SaveApply from './icons/SaveApply.svelte';
  import Search from './icons/Search.svelte';
  import Menu from './icons/Menu.svelte';
  import Maximize from './icons/Maximize.svelte';
  import Minimize from './icons/Minimize.svelte';
  import Activity from './icons/Activity.svelte';
  import More from './icons/More.svelte';

  let {
    name,
    size = 16,
    color = 'currentColor',
    class: className = '',
    firstLine = false
  }: {
    name: IconName;
    size?: number;
    color?: string;
    class?: string;
    firstLine?: boolean;
  } = $props();

  const tokens = $derived(className.trim() ? className.trim().split(/\s+/) : []);
  const isFirstLine = $derived(firstLine || tokens.includes('icon-first-line'));
  const restClass = $derived(tokens.filter((token) => token !== 'icon-first-line').join(' '));
</script>

{#snippet glyph(svgClass: string)}
  {#if name === 'dashboard'}
    <Dashboard {size} {color} class={svgClass} />
  {:else if name === 'config'}
    <ConfigIcon {size} {color} class={svgClass} />
  {:else if name === 'services'}
    <Services {size} {color} class={svgClass} />
  {:else if name === 'editor'}
    <Editor {size} {color} class={svgClass} />
  {:else if name === 'settings'}
    <Settings {size} {color} class={svgClass} />
  {:else if name === 'logs'}
    <Logs {size} {color} class={svgClass} />
  {:else if name === 'connections'}
    <Connections {size} {color} class={svgClass} />
  {:else if name === 'dat'}
    <Dat {size} {color} class={svgClass} />
  {:else if name === 'console'}
    <Console {size} {color} class={svgClass} />
  {:else if name === 'system-chip'}
    <SystemChip {size} {color} class={svgClass} />
  {:else if name === 'proxies'}
    <Proxies {size} {color} class={svgClass} />
  {:else if name === 'rules'}
    <Rules {size} {color} class={svgClass} />
  {:else if name === 'subscriptions'}
    <Subscriptions {size} {color} class={svgClass} />
  {:else if name === 'traffic'}
    <Traffic {size} {color} class={svgClass} />
  {:else if name === 'network'}
    <Network {size} {color} class={svgClass} />
  {:else if name === 'pwa'}
    <Pwa {size} {color} class={svgClass} />
  {:else if name === 'sun'}
    <Sun {size} {color} class={svgClass} />
  {:else if name === 'moon'}
    <Moon {size} {color} class={svgClass} />
  {:else if name === 'logout'}
    <Logout {size} {color} class={svgClass} />
  {:else if name === 'check'}
    <Check {size} {color} class={svgClass} />
  {:else if name === 'cross' || name === 'close'}
    <Cross {size} {color} class={svgClass} />
  {:else if name === 'info'}
    <Info {size} {color} class={svgClass} />
  {:else if name === 'warning'}
    <Warning {size} {color} class={svgClass} />
  {:else if name === 'play'}
    <Play {size} {color} class={svgClass} />
  {:else if name === 'stop'}
    <Stop {size} {color} class={svgClass} />
  {:else if name === 'refresh' || name === 'restart'}
    <Refresh {size} {color} class={svgClass} />
  {:else if name === 'add'}
    <Add {size} {color} class={svgClass} />
  {:else if name === 'delete' || name === 'trash'}
    <Delete {size} {color} class={svgClass} />
  {:else if name === 'edit'}
    <Edit {size} {color} class={svgClass} />
  {:else if name === 'chevron-down'}
    <ChevronDown {size} {color} class={svgClass} />
  {:else if name === 'chevron-left'}
    <ChevronLeft {size} {color} class={svgClass} />
  {:else if name === 'chevron-right'}
    <ChevronRight {size} {color} class={svgClass} />
  {:else if name === 'chevrons-down'}
    <ChevronsDown {size} {color} class={svgClass} />
  {:else if name === 'chevrons-up'}
    <ChevronsUp {size} {color} class={svgClass} />
  {:else if name === 'pause'}
    <Pause {size} {color} class={svgClass} />
  {:else if name === 'download'}
    <Download {size} {color} class={svgClass} />
  {:else if name === 'arrow-down'}
    <ArrowDown {size} {color} class={svgClass} />
  {:else if name === 'upload'}
    <Upload {size} {color} class={svgClass} />
  {:else if name === 'eye'}
    <Eye {size} {color} class={svgClass} />
  {:else if name === 'eye-off'}
    <EyeOff {size} {color} class={svgClass} />
  {:else if name === 'copy'}
    <Copy {size} {color} class={svgClass} />
  {:else if name === 'chevron-up'}
    <ChevronUp {size} {color} class={svgClass} />
  {:else if name === 'grip'}
    <Grip {size} {color} class={svgClass} />
  {:else if name === 'arrow-right'}
    <ArrowRight {size} {color} class={svgClass} />
  {:else if name === 'folder'}
    <Folder {size} {color} class={svgClass} />
  {:else if name === 'gauge'}
    <Gauge {size} {color} class={svgClass} />
  {:else if name === 'save'}
    <Save {size} {color} class={svgClass} />
  {:else if name === 'save-apply'}
    <SaveApply {size} {color} class={svgClass} />
  {:else if name === 'search'}
    <Search {size} {color} class={svgClass} />
  {:else if name === 'menu'}
    <Menu {size} {color} class={svgClass} />
  {:else if name === 'maximize'}
    <Maximize {size} {color} class={svgClass} />
  {:else if name === 'minimize'}
    <Minimize {size} {color} class={svgClass} />
  {:else if name === 'activity'}
    <Activity {size} {color} class={svgClass} />
  {:else if name === 'more'}
    <More {size} {color} class={svgClass} />
  {/if}
{/snippet}

{#if isFirstLine}
  <span class={['icon-first-line', restClass].filter(Boolean).join(' ')} aria-hidden="true">
    {@render glyph('')}
  </span>
{:else}
  {@render glyph(className)}
{/if}
