<script lang="ts">
  let {
    size = 20,
    color = 'currentColor',
    class: className = ''
  }: {
    size?: number;
    color?: string;
    class?: string;
  } = $props();
</script>

<svg
  aria-hidden="true"
  xmlns="http://www.w3.org/2000/svg"
  width={size}
  height={size}
  viewBox="0 0 24 24"
  fill={color}
  class={className}
>
  <circle cx="5" cy="12" r="2.1" />
  <circle cx="12" cy="12" r="2.1" />
  <circle cx="19" cy="12" r="2.1" />
</svg>
