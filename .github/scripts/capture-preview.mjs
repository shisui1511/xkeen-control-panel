#!/usr/bin/env node
/**
 * Автоматическая съёмка обезличенных @2x скриншотов (dark/light), студийных
 * витринных карточек (oil-showcase) и 60fps lossless (VP8L) превью
 * (.github/assets/preview.webp) с реального роутера стенда.
 *
 * Перед запуском скрипт проверяет scripts/router/progress.mjs: если на стенде идёт
 * прогон или удерживается чужая блокировка, съёмка не запускается.
 *
 * Использование:
 *   node .github/scripts/capture-preview.mjs --check          # проверка готовности без подключения
 *   node .github/scripts/capture-preview.mjs [--target arm64] # съёмка скриншотов, витрин и анимации
 *   node .github/scripts/capture-preview.mjs --allow-hold     # разрешить съёмку под своим RT_HOLD_MINUTES
 */
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const ROOT = path.resolve(__dirname, "../..");
const ASSETS_DIR = path.join(ROOT, ".github/assets");
const SHOTS_DIR = path.join(ASSETS_DIR, "screenshots");
const LOSSLESS_PREVIEW_SCRIPT = path.join(__dirname, "render-preview-webp.py");
const PLAYWRIGHT_ENTRY = path.join(
  ROOT,
  "frontend/node_modules/@playwright/test",
);

const DEMO_NODES = [
  "Node-DE-01",
  "Node-NL-02",
  "Node-FI-03",
  "Node-SE-04",
  "Node-SG-05",
  "Node-JP-06",
];
const SCREENS = [
  { name: "dashboard", route: "dashboard", label: "Обзор роутера" },
  { name: "config", route: "config", label: "Конфигурация" },
  { name: "proxies", route: "proxies", label: "Прокси и расписания" },
  { name: "services", route: "services", label: "Сервисы и ядра" },
];
const VIEWPORT = { width: 1280, height: 800 };

function resolvePluginPaths() {
  const pluginsDir = path.join(os.homedir(), ".gemini", "config", "plugins");
  return {
    oilScript: path.join(
      pluginsDir,
      "oil-showcase",
      "skills",
      "oil-showcase",
      "scripts",
      "render_cards.py",
    ),
    pillowPython: path.join(pluginsDir, "demo-video", ".venv", "bin", "python"),
  };
}

function applyFlag(opts, argv, idx) {
  const arg = argv[idx];
  if (arg === "--check") {
    opts.check = true;
    return idx;
  }
  if (arg === "--allow-hold") {
    opts.allowHold = true;
    return idx;
  }
  if (arg === "-h" || arg === "--help") {
    opts.help = true;
    return idx;
  }
  if (arg === "--target" && idx + 1 < argv.length) {
    opts.target = argv[idx + 1].trim();
    return idx + 1;
  }
  throw new Error(`Неизвестный аргумент: ${arg}`);
}

function parseArgs(argv) {
  const opts = { check: false, allowHold: false, help: false, target: "" };
  for (let i = 0; i < argv.length; i++) {
    i = applyFlag(opts, argv, i);
  }
  if (opts.target && !/^[a-z0-9]+$/.test(opts.target)) {
    throw new Error(
      "Идентификатор цели (--target) должен содержать только [a-z0-9]",
    );
  }
  return opts;
}

function readStandProgress() {
  const mainRoot = (process.env.XCP_MAIN_ROOT || "").trim() || ROOT;
  const progressScript = path.join(mainRoot, "scripts/router/progress.mjs");
  if (!fs.existsSync(progressScript)) return null;
  const raw = execFileSync("node", [progressScript, "--json"], {
    cwd: mainRoot,
    encoding: "utf8",
  });
  return JSON.parse(raw);
}

function resolveTargetsFile() {
  const envFile = (process.env.XCP_TARGETS_FILE || "").trim();
  return envFile
    ? path.resolve(ROOT, envFile)
    : path.join(ROOT, "scripts/router/targets.local.env");
}

function stripQuotes(val) {
  const isDouble = val.startsWith('"') && val.endsWith('"');
  const isSingle = val.startsWith("'") && val.endsWith("'");
  return isDouble || isSingle ? val.slice(1, -1) : val;
}

function parseEnvFile(filePath) {
  const map = new Map();
  const lines = fs.readFileSync(filePath, "utf8").split(/\r?\n/);
  for (const line of lines) {
    const trimmed = line.trim();
    const eq = trimmed.indexOf("=");
    if (!trimmed || trimmed.startsWith("#") || eq <= 0) continue;
    map.set(
      trimmed.slice(0, eq).trim(),
      stripQuotes(trimmed.slice(eq + 1).trim()),
    );
  }
  return map;
}

function loadTargetCredentials(requestedTarget) {
  const filePath = resolveTargetsFile();
  if (!fs.existsSync(filePath)) {
    throw new Error(
      "Не найден локальный файл целей scripts/router/targets.local.env",
    );
  }
  const env = parseEnvFile(filePath);
  const targets = (env.get("XCP_TARGETS") || "").split(/\s+/).filter(Boolean);
  const targetId = requestedTarget || targets[0] || "";
  if (!/^[a-z0-9]+$/.test(targetId)) {
    throw new Error(
      "Не удалось определить корректную цель в targets.local.env",
    );
  }
  const url = env.get(`XCP_T_${targetId}_URL`) || "";
  const password = env.get(`XCP_T_${targetId}_PASSWORD`) || "";
  if (!url || !password) {
    throw new Error(`Для цели "${targetId}" не заданы URL или пароль`);
  }
  return { targetId, url, password };
}

function hasBinary(cmd, args) {
  try {
    execFileSync(cmd, args, { stdio: "ignore" });
    return true;
  } catch {
    return false;
  }
}

function loadPlaywright() {
  if (!fs.existsSync(PLAYWRIGHT_ENTRY)) {
    throw new Error(
      "Не найден @playwright/test в frontend/node_modules (выполните cd frontend && npm ci)",
    );
  }
  const req = createRequire(import.meta.url);
  return req(PLAYWRIGHT_ENTRY);
}

/**
 * Обезличивает чувствительные элементы в DOM перед снятием кадра:
 * внешний IP, локальный адрес стенда, MAC/HWID, URL подписок и имена узлов.
 */
async function sanitizePage(page) {
  await page.evaluate((demoNodes) => {
    const ipv4Re =
      /\b(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)\b/g;
    const macRe = /\b[0-9a-fA-F]{2}(?::[0-9a-fA-F]{2}){5}\b/g;
    const urlRe = /https?:\/\/[^\s"'<>]+/g;
    const safeIps = new Set(["198.51.100.24", "127.0.0.1", "0.0.0.0"]);

    const maskIpAddress = (ip) => {
      if (safeIps.has(ip)) return ip;
      const isPrivate =
        ip.startsWith("192.168.") ||
        ip.startsWith("10.") ||
        ip.startsWith("172.");
      return isPrivate ? "192.168.1.1" : "198.51.100.24";
    };

    const cleanTextValue = (text) =>
      text
        .replace(urlRe, "https://sub.example.net/profile")
        .replace(macRe, "00:53:00:10:20:30")
        .replace(ipv4Re, maskIpAddress)
        .replace(/\+g[0-9a-f]+(?:-dirty)?\b/g, "");

    const hideTestOverlays = () => {
      document
        .querySelectorAll(
          '[data-testid="setup-checklist-card"], .toast-container',
        )
        .forEach((el) => {
          if (el instanceof HTMLElement) el.style.display = "none";
        });
      document.querySelectorAll(".group-card").forEach((card) => {
        const name = card.querySelector(".pc-name")?.textContent?.trim() || "";
        if (/^RT\b/.test(name) && card instanceof HTMLElement) {
          card.style.display = "none";
        }
      });
    };

    const maskHostRows = () => {
      document
        .querySelectorAll(".system-info-widget .info-row")
        .forEach((row) => {
          const lbl = row.querySelector(".lbl")?.textContent || "";
          const val = row.querySelector(".val");
          if (val && /хост|host/i.test(lbl))
            val.textContent = "Keenetic-Router";
        });
    };

    const replaceLeafText = (el, nextText) => {
      const txt = Array.from(el.childNodes).find(
        (n) => n.nodeType === Node.TEXT_NODE && (n.nodeValue || "").trim(),
      );
      if (txt) txt.nodeValue = ` ${nextText}`;
    };

    const maskProxyNodes = () => {
      const keepNames = new Set([
        "Авто",
        "Прокси",
        "Auto",
        "Proxy",
        "DIRECT",
        "REJECT",
        "GLOBAL",
        "Fallback",
        "Fastest",
      ]);
      const nodeSel =
        '.pc-now-node, .p-name, [data-testid^="proxy-node-"] .node-name, [data-testid^="node-row-"] .node-name, .proxy-item-name';
      document.querySelectorAll(nodeSel).forEach((el, idx) => {
        const current = (el.textContent || "").trim();
        if (keepNames.has(current)) return;
        el.textContent = demoNodes[idx % demoNodes.length];
      });
      document.querySelectorAll(".gc-provider-badge").forEach((el) => {
        const current = (el.textContent || "").trim();
        if (current && current !== "default") replaceLeafText(el, "Provider");
      });
      document
        .querySelectorAll(".gc-now-pill:not(.gc-now-pill-link)")
        .forEach((el, idx) => {
          const current = (el.textContent || "").trim();
          if (!current || keepNames.has(current)) return;
          replaceLeafText(el, demoNodes[idx % demoNodes.length]);
        });
    };

    hideTestOverlays();
    maskHostRows();

    document
      .querySelectorAll('.exit-ip-badge, [data-testid*="exit-ip"]')
      .forEach((el) => {
        el.textContent = "198.51.100.24";
      });

    maskProxyNodes();

    const walker = document.createTreeWalker(
      document.body,
      NodeFilter.SHOW_TEXT,
    );
    let node;
    while ((node = walker.nextNode())) {
      const tag = node.parentElement?.tagName;
      if (tag === "SCRIPT" || tag === "STYLE") continue;
      const raw = node.nodeValue || "";
      const next = raw.trim() ? cleanTextValue(raw) : raw;
      if (next !== raw) node.nodeValue = next;
    }
  }, DEMO_NODES);
}

async function switchTheme(page, scheme) {
  const expectedId = scheme === "dark" ? "charcoal" : "light";
  await page.emulateMedia({ colorScheme: scheme });
  await page.evaluate(
    ({ targetScheme, targetId }) => {
      const root = document.documentElement;
      const labels = [
        "Светлая тема",
        "Тёмная тема",
        "Light theme",
        "Dark theme",
      ];
      const clickToggle = () => {
        const btn = Array.from(
          document.querySelectorAll(".sidebar-footer button.nav-item"),
        ).find((b) => labels.includes(b.dataset.label || ""));
        if (btn)
          btn.dispatchEvent(
            new MouseEvent("click", { bubbles: true, cancelable: true }),
          );
      };
      if (root.getAttribute("data-theme") !== targetId) {
        if (root.getAttribute("data-scheme") === targetScheme) {
          localStorage.setItem(
            "theme_prev",
            targetScheme === "dark" ? "light" : "charcoal",
          );
          clickToggle();
        }
        localStorage.setItem("theme_prev", targetId);
        clickToggle();
      }
      localStorage.removeItem("theme");
      localStorage.removeItem("theme_prev");
    },
    { targetScheme: scheme, targetId: expectedId },
  );
  await page.waitForTimeout(350);
  const applied = await page.evaluate(() =>
    document.documentElement.getAttribute("data-theme"),
  );
  if (applied !== expectedId) {
    throw new Error(
      `Ожидалась тема режима «Авто» "${expectedId}", получена "${applied}"`,
    );
  }
}

async function readKernelStatus(page) {
  return page.evaluate(async () => {
    const res = await fetch("/api/capabilities");
    if (!res.ok) return { active: "", apiOk: false };
    const payload = await res.json().catch(() => null);
    const data = payload?.data || payload;
    return {
      active: typeof data?.active_kernel === "string" ? data.active_kernel : "",
      apiOk: Boolean(data?.mihomo?.api_reachable),
    };
  });
}

async function postKernelSwitch(page, kernel) {
  return page.evaluate(async (targetKernel) => {
    const res = await fetch(
      `/api/service/control?action=switch_kernel&kernel=${encodeURIComponent(targetKernel)}`,
      {
        method: "POST",
        headers: { "X-CSRF-Token": localStorage.getItem("csrf_token") || "" },
      },
    );
    const payload = await res.json().catch(() => null);
    const data = payload?.data || payload;
    return { ok: res.ok, status: res.status, data };
  }, kernel);
}

async function waitForMihomoReady(page) {
  for (let i = 0; i < 25; i++) {
    const st = await readKernelStatus(page);
    if (st.active === "mihomo" && st.apiOk) return;
    await page.waitForTimeout(1000);
  }
  throw new Error("Ядро Mihomo не перешло в рабочее состояние за 25 с");
}

async function ensureMihomoActive(page) {
  const initial = await readKernelStatus(page);
  if (initial.active === "mihomo" && initial.apiOk) return initial.active;

  const res = await postKernelSwitch(page, "mihomo");
  const outcome = res.data?.outcome || "";
  if (!res.ok || outcome !== "switched") {
    const detail = res.data?.check || res.data?.output || `HTTP ${res.status}`;
    throw new Error(
      `Не удалось переключить ядро на mihomo (outcome="${outcome}"): ${detail}`,
    );
  }
  await waitForMihomoReady(page);
  await page.reload({ waitUntil: "domcontentloaded", timeout: 30_000 });
  await page
    .locator(".main-content")
    .first()
    .waitFor({ state: "visible", timeout: 30_000 });
  await page.waitForTimeout(1000);
  return initial.active;
}

async function restoreKernel(page, prevKernel) {
  if (prevKernel !== "xray") return;
  try {
    await postKernelSwitch(page, "xray");
  } catch {
    // Игнорируем ошибку при возврате исходного ядра на стенде.
  }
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
  await page.goto("/", { waitUntil: "domcontentloaded", timeout: 30_000 });
  const ok = await page.evaluate(async (pwd) => {
    const res = await fetch("/api/auth/login", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ password: pwd }),
    });
    if (!res.ok) return false;
    const payload = await res.json().catch(() => null);
    const token = payload?.data?.csrf_token || payload?.csrf_token || "";
    if (token) localStorage.setItem("csrf_token", token);
    return true;
  }, password);
  if (!ok) {
    throw new Error("Не удалось авторизоваться в панели на роутере");
  }
  await page.reload({ waitUntil: "domcontentloaded", timeout: 30_000 });
  await page
    .locator(".main-content")
    .first()
    .waitFor({ state: "visible", timeout: 30_000 });
  await page.waitForTimeout(800);
}

async function logoutPanel(page) {
  try {
    await page.evaluate(async () => {
      await fetch("/api/auth/logout", {
        method: "POST",
        headers: { "X-CSRF-Token": localStorage.getItem("csrf_token") || "" },
      });
    });
  } catch {
    // Игнорируем ошибку при закрытии сессии.
  }
}

function encodeWebpStill(srcPath, webpPath) {
  execFileSync(
    "ffmpeg",
    [
      "-y",
      "-i",
      srcPath,
      "-c:v",
      "libwebp",
      "-quality",
      "88",
      "-compression_level",
      "6",
      webpPath,
    ],
    { stdio: "ignore" },
  );
}

function resolvePillowPython(preferredPython) {
  if (preferredPython && fs.existsSync(preferredPython)) return preferredPython;
  return "python3";
}

function renderLosslessPreviewWebp(shotsSourceDir, preferredPython) {
  const py = resolvePillowPython(preferredPython);
  const webpOut = path.join(ASSETS_DIR, "preview.webp");
  fs.mkdirSync(ASSETS_DIR, { recursive: true });
  execFileSync(py, [LOSSLESS_PREVIEW_SCRIPT, shotsSourceDir, webpOut], {
    stdio: "inherit",
  });
}

function collectStandState(allowHold) {
  const progress = readStandProgress();
  const plugins = resolvePluginPaths();
  const py = resolvePillowPython(plugins.pillowPython);
  return {
    ffmpegReady: hasBinary("ffmpeg", ["-version"]),
    playwrightReady: fs.existsSync(PLAYWRIGHT_ENTRY),
    targetsReady: fs.existsSync(resolveTargetsFile()),
    oilShowcaseReady: fs.existsSync(plugins.oilScript),
    pillowWebpReady:
      fs.existsSync(LOSSLESS_PREVIEW_SCRIPT) &&
      hasBinary(py, ["-c", "import PIL"]),
    progress,
    busyRunning: Boolean(progress && progress.state === "running"),
    busyHold: Boolean(
      progress && Number(progress.holdLeftSec) > 0 && !allowHold,
    ),
  };
}

function printCheckSummary(state) {
  console.log(`ffmpeg: ${state.ffmpegReady ? "ok" : "missing"}`);
  console.log(`playwright: ${state.playwrightReady ? "ok" : "missing"}`);
  console.log(`targets.local.env: ${state.targetsReady ? "ok" : "missing"}`);
  console.log(`oil-showcase: ${state.oilShowcaseReady ? "ok" : "fallback"}`);
  console.log(
    `lossless-webp-60fps: ${state.pillowWebpReady ? "ok" : "missing"}`,
  );
  if (state.busyRunning) {
    console.log(`stand: busy (${state.progress.line || state.progress.suite})`);
    return;
  }
  if (state.busyHold) {
    console.log(
      `stand: hold (${state.progress.holdLeftSec}s left; передайте --allow-hold для своей блокировки)`,
    );
    return;
  }
  console.log("stand: free");
}

function ensureCaptureAllowed(state) {
  if (state.busyRunning) {
    const info = state.progress.line || state.progress.suite;
    console.error(
      `Стенд занят прогоном (${info}) — дождитесь завершения перед съёмкой превью.`,
    );
    process.exit(2);
  }
  if (state.busyHold) {
    console.error(
      "На стенде активна блокировка RT_HOLD_MINUTES — передайте --allow-hold, если она принадлежит вам.",
    );
    process.exit(2);
  }
  if (!state.ffmpegReady) {
    throw new Error("Не найден ffmpeg в PATH");
  }
}

async function captureScreenshotsForTheme(page, tmpDir, theme) {
  const out = {};
  await switchTheme(page, theme);
  for (const screen of SCREENS) {
    await navigateByHash(page, screen.route);
    const pngPath = path.join(tmpDir, `${screen.name}-${theme}.png`);
    const webpPath = path.join(SHOTS_DIR, `${screen.name}-${theme}.webp`);
    await page.screenshot({ path: pngPath, fullPage: false });
    encodeWebpStill(pngPath, webpPath);
    out[screen.name] = pngPath;
  }
  return out;
}

function renderOilShowcaseCards(shots, tmpDir, oilScript) {
  if (!fs.existsSync(oilScript)) return;
  const specPath = path.join(tmpDir, "cards.spec.json");
  const outDir = path.join(tmpDir, "oil-out");
  const spec = {
    theme: "dark-studio",
    displayStyle: "sans",
    brand: { name: "XKeen Control Panel", tag: "Keenetic · Netcraze" },
    cards: [
      {
        id: "showcase-split",
        layout: "split-compare",
        ratio: "16:9",
        accent: "#29c2f0",
        title: "Тёмная и светлая темы панели",
        splitPercent: 50,
        before: {
          image: shots.dark.dashboard,
          label: "DARK",
          fit: "cover",
          position: "top left",
        },
        after: {
          image: shots.light.dashboard,
          label: "LIGHT",
          fit: "cover",
          position: "top left",
        },
      },
      {
        id: "showcase-bento",
        layout: "module-bento",
        ratio: "16:9",
        accent: "#29c2f0",
        title: "Основные разделы управления роутером",
        columns: 2,
        items: SCREENS.map((s, idx) => ({
          index: `0${idx + 1}`,
          label: s.label,
          image: shots.dark[s.name],
          fit: "cover",
          position: "top left",
        })),
      },
    ],
  };
  fs.writeFileSync(specPath, JSON.stringify(spec, null, 2));
  execFileSync(
    "python3",
    [oilScript, "render", specPath, "--out-dir", outDir, "--scale", "2"],
    {
      stdio: "inherit",
    },
  );
  for (const id of ["showcase-split", "showcase-bento"]) {
    const rendered = path.join(outDir, "png", `${id}.png`);
    if (fs.existsSync(rendered)) {
      encodeWebpStill(rendered, path.join(SHOTS_DIR, `${id}.webp`));
    }
  }
}

async function runCaptureSession(browser, creds, tmpDir) {
  const plugins = resolvePluginPaths();
  const ctx = await browser.newContext({
    baseURL: creds.url,
    locale: "ru-RU",
    ignoreHTTPSErrors: true,
    viewport: VIEWPORT,
    deviceScaleFactor: 2,
  });
  const page = await ctx.newPage();
  const shots = {};
  let prevKernel = "";

  try {
    await loginPanel(page, creds.password);
    prevKernel = await ensureMihomoActive(page);
    shots.dark = await captureScreenshotsForTheme(page, tmpDir, "dark");
    shots.light = await captureScreenshotsForTheme(page, tmpDir, "light");
  } finally {
    await restoreKernel(page, prevKernel);
    await logoutPanel(page);
    await ctx.close();
  }

  renderOilShowcaseCards(shots, tmpDir, plugins.oilScript);
  renderLosslessPreviewWebp(tmpDir, plugins.pillowPython);
  console.log(
    "capture-preview: готовы скриншоты и витрины (.github/assets/screenshots/) и 60fps lossless preview.webp",
  );
}

async function main() {
  const opts = parseArgs(process.argv.slice(2));
  if (opts.help) {
    console.log(
      "Использование: node .github/scripts/capture-preview.mjs [--check] [--target <id>] [--allow-hold]",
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

  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "xcp-preview-"));
  fs.mkdirSync(SHOTS_DIR, { recursive: true });
  const launchOpts = process.env.CHROMIUM_PATH
    ? { executablePath: process.env.CHROMIUM_PATH }
    : {};
  const browser = await chromium.launch(launchOpts);

  try {
    await runCaptureSession(browser, creds, tmpDir);
  } finally {
    await browser.close();
    fs.rmSync(tmpDir, { recursive: true, force: true });
  }

  execFileSync("sh", [path.join(ROOT, "scripts/router/check-leaks.sh")], {
    cwd: ROOT,
    stdio: "inherit",
  });
}

main().catch((err) => {
  console.error(`capture-preview: ${err.message}`);
  process.exit(1);
});
