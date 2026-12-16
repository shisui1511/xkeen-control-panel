<script lang="ts">
  let {
    type = 'text-line',
    width,
    height,
    style = ''
  }: {
    type?: 'text-line' | 'card' | 'circle' | 'rect';
    width?: string;
    height?: string;
    style?: string;
  } = $props();

  let styleString = $derived.by(() => {
    let s: string[] = [];
    if (width) s.push(`width: ${width}`);
    if (height) s.push(`height: ${height}`);
    if (style) s.push(style);
    return s.join('; ');
  });
</script>

<div class="skeleton skeleton-{type}" style={styleString} aria-hidden="true"></div>

<style>
  .skeleton {
    position: relative;
    overflow: hidden;
    background: var(--bg-elevated);
    border-radius: var(--radius-sm);
    border: 1px solid var(--border-light);
  }
  .skeleton::after {
    content: '';
    position: absolute;
    inset: 0;
    pointer-events: none;
    background: linear-gradient(
      90deg,
      transparent 0%,
      color-mix(in srgb, var(--accent) 8%, transparent) 50%,
      transparent 100%
    );
    transform: translateX(-100%);
    animation: shimmer var(--duration-pulse) infinite linear;
  }
  .skeleton-text-line {
    height: 14px;
    width: 100%;
    margin-bottom: var(--spacing-2);
  }
  .skeleton-card {
    height: 100px;
    width: 100%;
    border-radius: var(--radius-md);
  }
  .skeleton-circle {
    width: 40px;
    height: 40px;
    border-radius: 50%;
  }
  .skeleton-rect {
    width: 100%;
    height: 50px;
  }

  @keyframes shimmer {
    0% {
      transform: translateX(-100%);
    }
    100% {
      transform: translateX(100%);
    }
  }
  @media (prefers-reduced-motion: reduce) {
    .skeleton::after {
      animation: none;
      display: none;
    }
    .skeleton {
      opacity: 0.7;
    }
  }
  :global(:root[data-motion='reduced']) .skeleton::after {
    animation: none;
    display: none;
  }
  :global(:root[data-motion='reduced']) .skeleton {
    opacity: 0.7;
  }
</style>
