/**
 * Защитный загрузчик ленивых модулей (динамических импортов Svelte-страниц).
 * В некоторых окружениях (прерванная сеть, устаревший чанк, сбой предзагрузки)
 * динамический импорт может разрешиться в undefined/null/объект без default-экспорта,
 * из-за чего {#await} зависал бы на пустом компоненте. loadChunk превращает любой
 * неполный модуль в явный Error для состояния chunk-error-state.
 */
export async function loadChunk<T>(
  loader: () => Promise<{ default?: T } | null | undefined>
): Promise<{ default: T }> {
  const mod = await loader();
  if (!mod || typeof mod !== 'object' || mod.default === undefined || mod.default === null) {
    throw new Error('Lazy chunk module resolved without default export');
  }
  return mod as { default: T };
}
