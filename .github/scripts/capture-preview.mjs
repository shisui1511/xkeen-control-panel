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

function parseArgs(argv) {
  const opts = { check: false, allowHold: false, help: false, target: '' };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--check') opts.check = true;
    else if (arg === '--allow-hold') opts.allowHold = true;
    else if (arg === '-h' || arg === '--help') opts.help = true;
    else if (arg === '--target' && i + 1 < argv.length) {
      opts.target = argv[++i].trim();
    } else {
      throw new Error(`Неизвестный аргумент: ${arg}`);
    }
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
  if (envFile) return path.resolve(ROOT, envFile);
  return path.join(ROOT, 'scripts/router/targets.local.env');
}

function parseEnvFile(filePath) {
  const map = new Map();
  const lines = fs.readFileSync(filePath, 'utf8').split(/\r?\n/);
  for (const line of lines) {
    const trimmed = line.trim();
    if (!trimmed || trimmed.startsWith('#')) continue;
    const eq = trimmed.indexOf('=');
    if (eq <= 0) continue;
    const key = trimmed.slice(0, eq).trim();
    let val = trimmed.slice(eq + 1).trim();
    if (
      (val.startsWith('"') && val.endsWith('"')) ||
      (val.startsWith("'") && val.endsWith("'"))
    ) {
      val = val.slice(1, -1);
    }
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
  const targets = (env.get('XCP_TARGETS') || '')
    .split(/\s+/)
    .map((s) => s.trim())
    .filter(Boolean);
  const targetId = requestedTarget || targets[0] || '';
  if (!targetId || !/^[a-z0-9]+$/.test(targetId)) {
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

    document.querySelectorAll('.exit-ip-badge, [data-testid*="exit-ip"]').forEach((el) => {
      el.textContent = '198.51.100.24';
    });

    let nodeIdx = 0;
    document
      .querySelectorAll(
        '[data-testid^="proxy-node-"] .node-name, [data-testid^="node-row-"] .node-name, .proxy-item-name'
      )
      .forEach((el) => {
        el.textContent = demoNodes[nodeIdx % demoNodes.length];
        nodeIdx++;
      });

    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    let current;
    while ((current = walker.nextNode())) {
      const parentTag = current.parentElement?.tagName;
      if (parentTag === 'SCRIPT' || parentTag === 'STYLE') continue;
      let text = current.nodeValue || '';
      if (!text.trim()) continue;
      let changed = false;

      if (urlRe.test(text)) {
        text = text.replace(urlRe, 'https://sub.example.net/profile');
        changed = true;
      }
      if (macRe.test(text)) {
        text = text.replace(macRe, '00:53:00:10:20:30');
        changed = true;
      }
      if (ipv4Re.test(text)) {
        text = text.replace(ipv4Re, (ip) => {
          if (ip === '198.51.100.24' || ip === '127.0.0.1' || ip === '0.0.0.0') return ip;
          if (ip.startsWith('192.168.') || ip.startsWith('10.') || ip.startsWith('172.')) {
            return '192.168.1.1';
          }
          return '198.51.100.24';
        });
        changed = true;
      }
      if (changed) current.nodeValue = text;
    }
  }, DEMO_NODES);
}

async function switchTheme(page, theme) {
  await page.evaluate((target) => {
    const root = document.documentElement;
    const labels = ['Светлая тема', 'Тёмная тема', 'Light theme', 'Dark theme'];
    const clickToggle = () => {
      const btn = Array.from(
        document.querySelectorAll('.sidebar-footer button.nav-item')
      ).find((b) => labels.includes(b.dataset.label || ''));
      if (!btn) return;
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
  await page.waitForTimeout(350);
}

async function navigateByHash(page, hashRoute) {
  await page.evaluate((route) => {
    const link = document.querySelector(`a[href="#/${route}"]`);
    if (link instanceof HTMLElement) {
      link.click();
    } else {
      window.location.hash = `#/${route}`;
    }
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
      '-y',
      '-i',
      videoPath,
      '-vf',
      'fps=12,scale=1200:-1:flags=lanczos',
      '-c:v',
      'libwebp_anim',
      '-loop',
      '0',
      '-quality',
      '78',
      '-compression_level',
      '5',
      webpOut
    ],
    { stdio: 'ignore' }
  );

  execFileSync(
    'ffmpeg',
    [
      '-y',
      '-i',
      videoPath,
      '-vf',
      'fps=12,scale=1200:-1:flags=lanczos,palettegen=stats_mode=diff',
      palettePath
    ],
    { stdio: 'ignore' }
  );

  execFileSync(
    'ffmpeg',
    [
      '-y',
      '-i',
      videoPath,
      '-i',
      palettePath,
      '-lavfi',
      'fps=12,scale=1200:-1:flags=lanczos[x];[x][1:v]paletteuse=dither=sierra2_4a',
      gifOut
    ],
    { stdio: 'ignore' }
  );

  execFileSync(
    'ffmpeg',
    [
      '-y',
      '-i',
      videoPath,
      '-vf',
      'scale=1280:-2:flags=lanczos',
      '-c:v',
      'libx264',
      '-preset',
      'slow',
      '-crf',
      '23',
      '-pix_fmt',
      'yuv420p',
      '-movflags',
      '+faststart',
      '-an',
      mp4Out
    ],
    { stdio: 'ignore' }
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

  const ffmpegReady = hasFfmpeg();
  const playwrightReady = fs.existsSync(PLAYWRIGHT_ENTRY);
  const progress = readStandProgress();
  const busyRunning = progress && progress.state === 'running';
  const busyHold = progress && Number(progress.holdLeftSec) > 0 && !opts.allowHold;

  if (opts.check) {
    console.log(`ffmpeg: ${ffmpegReady ? 'ok' : 'missing'}`);
    console.log(`playwright: ${playwrightReady ? 'ok' : 'missing'}`);
    console.log(`targets.local.env: ${fs.existsSync(resolveTargetsFile()) ? 'ok' : 'missing'}`);
    if (busyRunning) {
      console.log(`stand: busy (${progress.line || progress.suite})`);
    } else if (busyHold) {
      console.log(`stand: hold (${progress.holdLeftSec}s left; передайте --allow-hold для своей блокировки)`);
    } else {
      console.log('stand: free');
    }
    return;
  }

  if (busyRunning) {
    console.error(`Стенд занят прогоном (${progress.line || progress.suite}) — дождитесь завершения перед съёмкой превью.`);
    process.exit(2);
  }
  if (busyHold) {
    console.error('На стенде активна блокировка RT_HOLD_MINUTES — передайте --allow-hold, если она принадлежит вам.');
    process.exit(2);
  }
  if (!ffmpegReady) {
    throw new Error('Не найден ffmpeg в PATH');
  }

  const { chromium } = loadPlaywright();
  const { targetId, url, password } = loadTargetCredentials(opts.target);
  console.log(`capture-preview: старт съёмки (цель: ${targetId})`);

  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'xcp-preview-'));
  fs.mkdirSync(SHOTS_DIR, { recursive: true });

  const browser = await chromium.launch(
    process.env.CHROMIUM_PATH ? { executablePath: process.env.CHROMIUM_PATH } : {}
  );

  try {
    // 1. Парные скриншоты высокого разрешения (dark / light)
    const shotCtx = await browser.newContext({
      baseURL: url,
      ignoreHTTPSErrors: true,
      viewport: { width: 1280, height: 800 },
      deviceScaleFactor: 2
    });
    const shotPage = await shotCtx.newPage();
    try {
      await loginPanel(shotPage, password);
      const screens = [
        { name: 'dashboard', route: 'dashboard' },
        { name: 'config', route: 'config' },
        { name: 'proxies', route: 'proxies' },
        { name: 'editor', route: 'editor' }
      ];
      for (const theme of ['dark', 'light']) {
        await switchTheme(shotPage, theme);
        for (const s of screens) {
          await navigateByHash(shotPage, s.route);
          const pngPath = path.join(tmpDir, `${s.name}-${theme}.png`);
          const webpPath = path.join(SHOTS_DIR, `${s.name}-${theme}.webp`);
          await shotPage.screenshot({ path: pngPath, fullPage: false });
          encodeWebpStill(pngPath, webpPath);
        }
      }
      await switchTheme(shotPage, 'dark');
    } finally {
      await logoutPanel(shotPage);
      await shotCtx.close();
    }

    // 2. Обзорный 15-секундный ролик (WebP / GIF / MP4)
    const videoDir = path.join(tmpDir, 'video');
    fs.mkdirSync(videoDir, { recursive: true });
    const recCtx = await browser.newContext({
      baseURL: url,
      ignoreHTTPSErrors: true,
      viewport: { width: 1280, height: 800 },
      recordVideo: { dir: videoDir, size: { width: 1280, height: 800 } }
    });
    const recPage = await recCtx.newPage();
    let recordedPath = '';
    try {
      await loginPanel(recPage, password);
      await switchTheme(recPage, 'dark');
      await navigateByHash(recPage, 'dashboard');
      await recPage.waitForTimeout(2600);
      await navigateByHash(recPage, 'config');
      await recPage.waitForTimeout(2800);
      await navigateByHash(recPage, 'proxies');
      await recPage.waitForTimeout(2800);
      await navigateByHash(recPage, 'editor');
      await recPage.waitForTimeout(2200);
      await navigateByHash(recPage, 'dashboard');
      await switchTheme(recPage, 'light');
      await sanitizePage(recPage);
      await recPage.waitForTimeout(2200);
      await switchTheme(recPage, 'dark');
      await sanitizePage(recPage);
      await recPage.waitForTimeout(1200);
    } finally {
      await logoutPanel(recPage);
      const vid = recPage.video();
      await recCtx.close();
      if (vid) recordedPath = await vid.path();
    }

    if (!recordedPath || !fs.existsSync(recordedPath)) {
      throw new Error('Playwright не сохранил видеозапись обзорного прохода');
    }
    encodePreviewFormats(recordedPath, tmpDir);
    console.log('capture-preview: готовы скриншоты (.github/assets/screenshots/), preview.webp, preview.gif и build/preview.mp4');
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
