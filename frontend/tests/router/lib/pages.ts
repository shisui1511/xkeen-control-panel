import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { expect, type Page } from '@playwright/test';
import { T } from './env';
import { settleMotion } from './motion';

// Маршруты страниц панели для обхода (RT-05). Список берётся из
// frontend/src/components/shell/AppShell.svelte во время прогона: ветви `currentTab === '<маршрут>'`
// (тот же разбор, что parsePages в scripts/router/import-graph.mjs), поэтому новая
// страница попадает в обход без правки спека.

const APP_SHELL = fileURLToPath(
  new URL('../../../src/components/shell/AppShell.svelte', import.meta.url)
);

/** Страниц в панели сейчас 10; меньше 10 — значит, разбор файла сломан. */
const MIN_ROUTES = 10;

/** Маршруты страниц: отсортированные, без дублей. */
export function routes(): string[] {
  const text = readFileSync(APP_SHELL, 'utf8');
  const found = new Set<string>();
  for (const m of text.matchAll(/currentTab === '([a-z][\w-]*)'\}/g)) {
    found.add(m[1]);
  }
  const list = [...found].sort();
  if (list.length < MIN_ROUTES) {
    throw new Error(
      `разбор AppShell.svelte сломан: найдено маршрутов ${list.length} (${list.join(', ')}), ожидалось не меньше ${MIN_ROUTES}`
    );
  }
  return list;
}

/**
 * Переключает базовую тему панели на месте штатной кнопкой в .sidebar-footer.
 * Не закрывает открытую модалку и проходит через inert боковой панели на 390 px.
 */
export async function switchThemeInPlace(page: Page, theme: 'dark' | 'light'): Promise<void> {
  await page.evaluate((target) => {
    const root = document.documentElement;
    const labels = ['Светлая тема', 'Тёмная тема', 'Light theme', 'Dark theme'];
    const findBtn = () =>
      Array.from(
        document.querySelectorAll<HTMLButtonElement>('.sidebar-footer button.nav-item')
      ).find((b) => labels.includes(b.dataset.label ?? ''));
    const clickToggle = () => {
      const btn = findBtn();
      if (!btn) {
        throw new Error(
          'switchThemeInPlace: не найдена кнопка переключения темы в .sidebar-footer — проверить загрузку боковой панели и разметку Sidebar.svelte'
        );
      }
      btn.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
    };
    if (root.getAttribute('data-theme') === target && root.getAttribute('data-scheme') === target) {
      return;
    }
    if (root.getAttribute('data-scheme') === target) {
      localStorage.setItem('theme_prev', target === 'dark' ? 'light' : 'dark');
      clickToggle();
    }
    localStorage.setItem('theme_prev', target);
    clickToggle();
  }, theme);

  await expect
    .poll(
      () =>
        page.evaluate(() => ({
          theme: document.documentElement.getAttribute('data-theme'),
          scheme: document.documentElement.getAttribute('data-scheme'),
          switching: document.documentElement.hasAttribute('data-theme-switching')
        })),
      { message: `переключение темы на ${theme}`, timeout: T.action, intervals: [50, 100, 200] }
    )
    .toEqual({ theme, scheme: theme, switching: false });

  await settleMotion(page);
}

/** Переключает акцентную палитру на месте и ждёт стабилизации кадра. */
export async function switchAccentInPlace(
  page: Page,
  accent: '' | 'indigo' | 'steel' | 'graphite'
): Promise<void> {
  await page.evaluate((value) => {
    if (value) {
      localStorage.setItem('accent', value);
      document.documentElement.setAttribute('data-accent', value);
    } else {
      localStorage.removeItem('accent');
      document.documentElement.removeAttribute('data-accent');
    }
    return new Promise<void>((done) =>
      requestAnimationFrame(() => requestAnimationFrame(() => done()))
    );
  }, accent);

  await settleMotion(page);
}

/** Открывает вкладку раздела конфигурации на заданной ширине и ждёт снятия скелетонов. */
export async function openConfigTab(page: Page, tab: string, width = 1440): Promise<void> {
  await page.setViewportSize({ width, height: width > 600 ? 900 : 844 });
  await page.goto(`/#/config/${tab}`, { timeout: T.page, waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId('config-page')).toBeVisible({ timeout: T.save });
  await expect(page.getByTestId(`${tab}-tab`)).toBeVisible({ timeout: T.save });
  await expect(page.locator('.skeleton')).toHaveCount(0, { timeout: T.save });
}
