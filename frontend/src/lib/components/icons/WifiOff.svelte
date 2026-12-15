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
  viewBox="0 0 24 24"
  fill="none"
  stroke={color}
  stroke-width="2.2"
  stroke-linecap="round"
  stroke-linejoin="round"
  class={className}
>
  <path d="M2 8.5a16 16 0 0 1 20 0" />
  <path d="M5 12a11 11 0 0 1 14 0" />
  <path d="M8.5 15.5a6 6 0 0 1 7 0" />
  <circle cx="12" cy="19" r="1" fill={color} />
  <path d="M3 3l18 18" stroke-width="2.6" />
</svg>
