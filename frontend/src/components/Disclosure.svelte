<script lang="ts">
  import type { Snippet } from 'svelte';
  import type { ClassValue } from 'svelte/elements';
  import Icon from '../lib/components/Icon.svelte';

  // Доступный блок прогрессивного раскрытия на базе нативных <details>/<summary>.
  // Все стили (.disclosure, .disclosure-summary, .disclosure-body, details[open] > summary .chevron-turn)
  // определены в styles/primitives.css (0 строк дублирующего локального CSS).
  interface Props {
    open?: boolean;
    label?: string;
    class?: ClassValue;
    summaryClass?: ClassValue;
    bodyClass?: ClassValue;
    testid?: string;
    ontoggle?: (open: boolean) => void;
    summary?: Snippet;
    children?: Snippet;
  }

  let {
    open = $bindable(false),
    label = '',
    class: className = '',
    summaryClass = '',
    bodyClass = '',
    testid,
    ontoggle,
    summary,
    children
  }: Props = $props();
</script>

<details
  class={['disclosure', className]}
  bind:open
  data-testid={testid}
  ontoggle={(e) => ontoggle?.(e.currentTarget.open)}
>
  <summary class={['disclosure-summary', summaryClass]}>
    <Icon name="chevron-right" size={14} class="chevron-turn" />
    {#if summary}
      {@render summary()}
    {:else}
      <span>{label}</span>
    {/if}
  </summary>
  <div class={['disclosure-body', bodyClass]}>
    {@render children?.()}
  </div>
</details>
