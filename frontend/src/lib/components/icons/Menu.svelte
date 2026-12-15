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
  viewBox="0 0 22 22"
  fill="none"
  class={className}
>
  <rect y="3" width="22" height="2.5" rx="1.25" fill={color} />
  <rect y="9.75" width="22" height="2.5" rx="1.25" fill={color} />
  <rect y="16.5" width="22" height="2.5" rx="1.25" fill={color} />
</svg>
