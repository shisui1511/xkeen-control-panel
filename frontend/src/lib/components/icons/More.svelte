<script lang="ts">
  let {
    size = 16,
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
  viewBox="0 0 20 20"
  fill={color}
  class={className}
>
  <circle cx="4" cy="10" r="1.8" />
  <circle cx="10" cy="10" r="1.8" />
  <circle cx="16" cy="10" r="1.8" />
</svg>
