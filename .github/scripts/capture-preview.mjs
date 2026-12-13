#!/usr/bin/env node
/**
 * Автоматическая съёмка обезличенных скриншотов (dark/light) и 15-секундного
 * превью панели (WebP, GIF, MP4) с реального роутера стенда через Playwright + ffmpeg.
 *
 * Перед запуском скрипт проверяет scripts/router/progress.mjs: если на стенде идёт
 * прогон или удерживается чужая блокировка, съёмка не запускается.
 *
 * Использование:
 *   node .github/scripts/capture-preview.mjs --check          # проверка готовности без подключения
 *   node .github/scripts/capture-preview.mjs [--target arm64] # съёмка скриншотов и анимации
 *   node .github/scripts/capture-preview.mjs --allow-hold     # разрешить съёмку под своим RT_HOLD_MINUTES
 */
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createRequire } from 'node:module';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const ROOT = path.resolve(__dirname, '../..');
const ASSETS_DIR = path.join(ROOT, '.github/assets');
const SHOTS_DIR = path.join(ASSETS_DIR, 'screenshots');
const BUILD_DIR = path.join(ROOT, 'build');
const PLAYWRIGHT_ENTRY = path.join(ROOT, 'frontend/node_modules/@playwright/test');

const DEMO_NODES = ['Node-DE-01', 'Node-NL-02', 'Node-FI-03', 'Node-SE-04', 'Node-SG-05', 'Node-JP-06'];
const SCREENS = [
  { name: 'dashboard', route: 'dashboard' },
  { name: 'config', route: 'config' },
  { name: 'proxies', route: 'proxies' },
  { name: 'editor', route: 'editor' }
];

function applyFlag(opts, argv, idx) {
  const arg = argv[idx];
  if (arg === '--check') {
    opts.check = true;
    return idx;
  }
  if (arg === '--allow-hold') {
    opts.allowHold = true;
    return idx;
  }
  if (arg === '-h' || arg === '--help') {
    opts.help = true;
    return idx;
  }
  if (arg === '--target' && idx + 1 < argv.length) {
    opts.target = argv[idx + 1].trim();
    return idx + 1;
  }
  throw new Error(`Неизвестный аргумент: ${arg}`);
}

function parseArgs(argv) {
  const opts = { check: false, allowHold: false, help: false, target: '' };
  for (let i = 0; i < argv.length; i++) {
    i = applyFlag(opts, argv, i);
  }
  if (opts.target && !/^[a-z0-9]+$/.test(opts.target)) {
    throw new Error('Идентификатор цели (--target) должен содержать только [a-z0-9]');
  }
  return opts;
}

function readStandProgress() {
  const progressScript = path.join(ROOT, 'scripts/router/progress.mjs');
  if (!fs.existsSync(progressScript)) return null;
  const raw = execFileSync('node', [progressScript, '--json'], {
    cwd: ROOT,
    encoding: 'utf8'
  });
  return JSON.parse(raw);
}

function resolveTargetsFile() {
  const envFile = (process.env.XCP_TARGETS_FILE || '').trim();
  return envFile ? path.resolve(ROOT, envFile) : path.join(ROOT, 'scripts/router/targets.local.env');
}

function stripQuotes(val) {
  const quotedDouble = val.startsWith('"') && val.endsWith('"');
  const quotedSingle = val.startsWith("'") && val.endsWith("'");
  return quotedDouble || quotedSingle ? val.slice(1, -1) : val;
}

function parseEnvFile(filePath) {
  const map = new Map();
  const lines = fs.readFileSync(filePath, 'utf8').split(/\r?\n/);
  for (const line of lines) {
    const trimmed = line.trim();
    const eq = trimmed.indexOf('=');
    if (!trimmed || trimmed.startsWith('#') || eq <= 0) continue;
    const key = trimmed.slice(0, eq).trim();
    const val = stripQuotes(trimmed.slice(eq + 1).trim());
    map.set(key, val);
  }
  return map;
}

function loadTargetCredentials(requestedTarget) {
  const filePath = resolveTargetsFile();
  if (!fs.existsSync(filePath)) {
    throw new Error('Не найден локальный файл целей scripts/router/targets.local.env');
  }
  const env = parseEnvFile(filePath);
  const targets = (env.get('XCP_TARGETS') || '').split(/\s+/).filter(Boolean);
  const targetId = requestedTarget || targets[0] || '';
  if (!/^[a-z0-9]+$/.test(targetId)) {
    throw new Error('Не удалось определить корректную цель в targets.local.env');
  }
  const url = env.get(`XCP_T_${targetId}_URL`) || '';
  const password = env.get(`XCP_T_${targetId}_PASSWORD`) || '';
  if (!url || !password) {
    throw new Error(`Для цели "${targetId}" не заданы URL или пароль`);
  }
  return { targetId, url, password };
}

function hasFfmpeg() {
  try {
    execFileSync('ffmpeg', ['-version'], { stdio: 'ignore' });
    return true;
  } catch {
    return false;
  }
}

function loadPlaywright() {
  if (!fs.existsSync(PLAYWRIGHT_ENTRY)) {
    throw new Error('Не найден @playwright/test в frontend/node_modules (выполните cd frontend && npm ci)');
  }
  const req = createRequire(import.meta.url);
  return req(PLAYWRIGHT_ENTRY);
}

/**
 * Обезличивает чувствительные элементы в DOM перед снятием скриншота или кадра видео:
 * внешний IP, локальный адрес стенда, MAC/HWID, URL подписок и имена узлов.
 */
async function sanitizePage(page) {
  await page.evaluate((demoNodes) => {
    const ipv4Re = /\b(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)\b/g;
    const macRe = /\b[0-9a-fA-F]{2}(?::[0-9a-fA-F]{2}){5}\b/g;
    const urlRe = /https?:\/\/[^\s"'<>]+/g;
    const safeIps = new Set(['198.51.100.24', '127.0.0.1', '0.0.0.0']);

    const maskIpAddress = (ip) => {
      if (safeIps.has(ip)) return ip;
      const isPrivate = ip.startsWith('192.168.') || ip.startsWith('10.') || ip.startsWith('172.');
      return isPrivate ? '192.168.1.1' : '198.51.100.24';
    };

    const cleanTextValue = (text) =>
      text
        .replace(urlRe, 'https://sub.example.net/profile')
        .replace(macRe, '00:53:00:10:20:30')
        .replace(ipv4Re, maskIpAddress);

    document.querySelectorAll('.exit-ip-badge, [data-testid*="exit-ip"]').forEach((el) => {
      el.textContent = '198.51.100.24';
    });

    const nodeSelector =
      '[data-testid^="proxy-node-"] .node-name, [data-testid^="node-row-"] .node-name, .proxy-item-name';
    document.querySelectorAll(nodeSelector).forEach((el, idx) => {
      el.textContent = demoNodes[idx % demoNodes.length];
    });

    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    let node;
    while ((node = walker.nextNode())) {
      const tag = node.parentElement?.tagName;
      if (tag === 'SCRIPT' || tag === 'STYLE') continue;
      const raw = node.nodeValue || '';
      const next = raw.trim() ? cleanTextValue(raw) : raw;
      if (next !== raw) node.nodeValue = next;
    }
  }, DEMO_NODES);
}

async function switchTheme(page, theme) {
  await page.evaluate((target) => {
    const root = document.documentElement;
    const labels = ['Светлая тема', 'Тёмная тема', 'Light theme', 'Dark theme'];
    const clickToggle = () => {
      const btn = Array.from(document.querySelectorAll('.sidebar-footer button.nav-item')).find(
        (b) => labels.includes(b.dataset.label || '')
      );
      if (btn) btn.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
    };
    const isTarget =
      root.getAttribute('data-theme') === target && root.getAttribute('data-scheme') === target;
    if (isTarget) return;
    if (root.getAttribute('data-scheme') === target) {
      localStorage.setItem('theme_prev', target === 'dark' ? 'light' : 'dark');
      clickToggle();
    }
    localStorage.setItem('theme_prev', target);
    clickToggle();
  }, theme);
  await page.waitForTimeout(350);
}

async function navigateByHash(page, hashRoute) {
  await page.evaluate((route) => {
    const link = document.querySelector(`a[href="#/${route}"]`);
    if (link instanceof HTMLElement) link.click();
    else window.location.hash = `#/${route}`;
  }, hashRoute);
  await page.waitForTimeout(900);
  await sanitizePage(page);
}

async function loginPanel(page, password) {
  await page.goto('/', { waitUntil: 'domcontentloaded', timeout: 30_000 });
  const ok = await page.evaluate(async (pwd) => {
    const res = await fetch('/api/auth/login', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ password: pwd })
    });
    if (!res.ok) return false;
    const payload = await res.json().catch(() => null);
    const token = payload?.data?.csrf_token || payload?.csrf_token || '';
    if (token) localStorage.setItem('csrf_token', token);
    return true;
  }, password);
  if (!ok) {
    throw new Error('Не удалось авторизоваться в панели на роутере');
  }
  await page.reload({ waitUntil: 'domcontentloaded', timeout: 30_000 });
  await page.locator('.main-content').first().waitFor({ state: 'visible', timeout: 30_000 });
  await page.waitForTimeout(800);
}

async function logoutPanel(page) {
  try {
    await page.evaluate(async () => {
      await fetch('/api/auth/logout', {
        method: 'POST',
        headers: { 'X-CSRF-Token': localStorage.getItem('csrf_token') || '' }
      });
    });
  } catch {
    // Игнорируем ошибку при закрытии сессии.
  }
}

function encodeWebpStill(pngPath, webpPath) {
  execFileSync(
    'ffmpeg',
    ['-y', '-i', pngPath, '-c:v', 'libwebp', '-quality', '88', '-compression_level', '6', webpPath],
    { stdio: 'ignore' }
  );
}

function encodePreviewFormats(videoPath, tmpDir) {
  const webpOut = path.join(ASSETS_DIR, 'preview.webp');
  const gifOut = path.join(ASSETS_DIR, 'preview.gif');
  const mp4Out = path.join(BUILD_DIR, 'preview.mp4');
  const palettePath = path.join(tmpDir, 'palette.png');

  fs.mkdirSync(ASSETS_DIR, { recursive: true });
  fs.mkdirSync(BUILD_DIR, { recursive: true });

  execFileSync(
    'ffmpeg',
    [
      '-y', '-i', videoPath,
      '-vf', 'fps=12,scale=1200:-1:flags=lanczos',
      '-c:v', 'libwebp_anim', '-loop', '0', '-quality', '78', '-compression_level', '5',
      webpOut
    ],
    { stdio: 'ignore' }
  );

  execFileSync(
    'ffmpeg',
    [
      '-y', '-i', videoPath,
      '-vf', 'fps=12,scale=1200:-1:flags=lanczos,palettegen=stats_mode=diff',
      palettePath
    ],
    { stdio: 'ignore' }
  );

  execFileSync(
    'ffmpeg',
    [
      '-y', '-i', videoPath, '-i', palettePath,
      '-lavfi', 'fps=12,scale=1200:-1:flags=lanczos[x];[x][1:v]paletteuse=dither=sierra2_4a',
      gifOut
    ],
    { stdio: 'ignore' }
  );

  execFileSync(
    'ffmpeg',
    [
      '-y', '-i', videoPath,
      '-vf', 'scale=1280:-2:flags=lanczos',
      '-c:v', 'libx264', '-preset', 'slow', '-crf', '23',
      '-pix_fmt', 'yuv420p', '-movflags', '+faststart', '-an',
      mp4Out
    ],
    { stdio: 'ignore' }
  );
}

function collectStandState(allowHold) {
  const progress = readStandProgress();
  return {
    ffmpegReady: hasFfmpeg(),
    playwrightReady: fs.existsSync(PLAYWRIGHT_ENTRY),
    targetsReady: fs.existsSync(resolveTargetsFile()),
    progress,
    busyRunning: Boolean(progress && progress.state === 'running'),
    busyHold: Boolean(progress && Number(progress.holdLeftSec) > 0 && !allowHold)
  };
}

function printCheckSummary(state) {
  console.log(`ffmpeg: ${state.ffmpegReady ? 'ok' : 'missing'}`);
  console.log(`playwright: ${state.playwrightReady ? 'ok' : 'missing'}`);
  console.log(`targets.local.env: ${state.targetsReady ? 'ok' : 'missing'}`);
  if (state.busyRunning) {
    console.log(`stand: busy (${state.progress.line || state.progress.suite})`);
    return;
  }
  if (state.busyHold) {
    console.log(
      `stand: hold (${state.progress.holdLeftSec}s left; передайте --allow-hold для своей блокировки)`
    );
    return;
  }
  console.log('stand: free');
}

function ensureCaptureAllowed(state) {
  if (state.busyRunning) {
    const info = state.progress.line || state.progress.suite;
    console.error(`Стенд занят прогоном (${info}) — дождитесь завершения перед съёмкой превью.`);
    process.exit(2);
  }
  if (state.busyHold) {
    console.error('На стенде активна блокировка RT_HOLD_MINUTES — передайте --allow-hold, если она принадлежит вам.');
    process.exit(2);
  }
  if (!state.ffmpegReady) {
    throw new Error('Не найден ffmpeg в PATH');
  }
}

async function captureScreenshotsForTheme(page, tmpDir, theme) {
  await switchTheme(page, theme);
  for (const screen of SCREENS) {
    await navigateByHash(page, screen.route);
    const pngPath = path.join(tmpDir, `${screen.name}-${theme}.png`);
    const webpPath = path.join(SHOTS_DIR, `${screen.name}-${theme}.webp`);
    await page.screenshot({ path: pngPath, fullPage: false });
    encodeWebpStill(pngPath, webpPath);
  }
}

async function captureAllScreenshots(browser, creds, tmpDir) {
  const ctx = await browser.newContext({
    baseURL: creds.url,
    ignoreHTTPSErrors: true,
    viewport: { width: 1280, height: 800 },
    deviceScaleFactor: 2
  });
  const page = await ctx.newPage();
  try {
    await loginPanel(page, creds.password);
    for (const theme of ['dark', 'light']) {
      await captureScreenshotsForTheme(page, tmpDir, theme);
    }
    await switchTheme(page, 'dark');
  } finally {
    await logoutPanel(page);
    await ctx.close();
  }
}

async function recordPreviewTour(browser, creds, tmpDir) {
  const videoDir = path.join(tmpDir, 'video');
  fs.mkdirSync(videoDir, { recursive: true });
  const ctx = await browser.newContext({
    baseURL: creds.url,
    ignoreHTTPSErrors: true,
    viewport: { width: 1280, height: 800 },
    recordVideo: { dir: videoDir, size: { width: 1280, height: 800 } }
  });
  const page = await ctx.newPage();
  let recordedPath = '';
  try {
    await loginPanel(page, creds.password);
    await switchTheme(page, 'dark');
    await navigateByHash(page, 'dashboard');
    await page.waitForTimeout(2600);
    await navigateByHash(page, 'config');
    await page.waitForTimeout(2800);
    await navigateByHash(page, 'proxies');
    await page.waitForTimeout(2800);
    await navigateByHash(page, 'editor');
    await page.waitForTimeout(2200);
    await navigateByHash(page, 'dashboard');
    await switchTheme(page, 'light');
    await sanitizePage(page);
    await page.waitForTimeout(2200);
    await switchTheme(page, 'dark');
    await sanitizePage(page);
    await page.waitForTimeout(1200);
  } finally {
    await logoutPanel(page);
    const vid = page.video();
    await ctx.close();
    if (vid) recordedPath = await vid.path();
  }
  return recordedPath;
}

async function runCaptureSession(browser, creds, tmpDir) {
  await captureAllScreenshots(browser, creds, tmpDir);
  const recordedPath = await recordPreviewTour(browser, creds, tmpDir);
  if (!recordedPath || !fs.existsSync(recordedPath)) {
    throw new Error('Playwright не сохранил видеозапись обзорного прохода');
  }
  encodePreviewFormats(recordedPath, tmpDir);
  console.log(
    'capture-preview: готовы скриншоты (.github/assets/screenshots/), preview.webp, preview.gif и build/preview.mp4'
  );
}

async function main() {
  const opts = parseArgs(process.argv.slice(2));
  if (opts.help) {
    console.log(
      'Использование: node .github/scripts/capture-preview.mjs [--check] [--target <id>] [--allow-hold]'
    );
    return;
  }

  const state = collectStandState(opts.allowHold);
  if (opts.check) {
    printCheckSummary(state);
    return;
  }
  ensureCaptureAllowed(state);

  const { chromium } = loadPlaywright();
  const creds = loadTargetCredentials(opts.target);
  console.log(`capture-preview: старт съёмки (цель: ${creds.targetId})`);

  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'xcp-preview-'));
  fs.mkdirSync(SHOTS_DIR, { recursive: true });
  const launchOpts = process.env.CHROMIUM_PATH ? { executablePath: process.env.CHROMIUM_PATH } : {};
  const browser = await chromium.launch(launchOpts);

  try {
    await runCaptureSession(browser, creds, tmpDir);
  } finally {
    await browser.close();
    fs.rmSync(tmpDir, { recursive: true, force: true });
  }

  execFileSync('sh', [path.join(ROOT, 'scripts/router/check-leaks.sh')], {
    cwd: ROOT,
    stdio: 'inherit'
  });
}

main().catch((err) => {
  console.error(`capture-preview: ${err.message}`);
  process.exit(1);
});
