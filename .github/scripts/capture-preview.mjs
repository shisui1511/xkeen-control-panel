#!/usr/bin/env node
/**
 * Автоматическая съёмка обезличенных @2x скриншотов (dark/light), студийных
 * витринных карточек (oil-showcase) и 60fps ScreenStudio-style демо-видео
 * (demo-video compositor.py) с реального роутера стенда.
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
const BUILD_DIR = path.join(ROOT, "build");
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
    demoPython: path.join(pluginsDir, "demo-video", ".venv", "bin", "python"),
    demoCompositor: path.join(
      pluginsDir,
      "demo-video",
      "skills",
      "demo-video",
      "compositor.py",
    ),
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

async function locateNavCenter(page, selector, fallback) {
  return page.evaluate(
    ({ sel, fb }) => {
      const el = document.querySelector(sel);
      if (!(el instanceof HTMLElement)) return fb;
      const r = el.getBoundingClientRect();
      return {
        x: Math.round(r.left + r.width / 2),
        y: Math.round(r.top + r.height / 2),
      };
    },
    { sel: selector, fb: fallback },
  );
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

function encodeFromMasterMp4(mp4Path) {
  const webpOut = path.join(ASSETS_DIR, "preview.webp");

  fs.mkdirSync(ASSETS_DIR, { recursive: true });
  execFileSync(
    "ffmpeg",
    [
      "-y",
      "-i",
      mp4Path,
      "-vf",
      "fps=15,scale=1200:-1:flags=lanczos",
      "-c:v",
      "libwebp_anim",
      "-loop",
      "0",
      "-quality",
      "78",
      "-compression_level",
      "5",
      webpOut,
    ],
    { stdio: "ignore" },
  );
}

function collectStandState(allowHold) {
  const progress = readStandProgress();
  const plugins = resolvePluginPaths();
  return {
    ffmpegReady: hasBinary("ffmpeg", ["-version"]),
    playwrightReady: fs.existsSync(PLAYWRIGHT_ENTRY),
    targetsReady: fs.existsSync(resolveTargetsFile()),
    oilShowcaseReady: fs.existsSync(plugins.oilScript),
    demoVideoReady:
      fs.existsSync(plugins.demoPython) &&
      fs.existsSync(plugins.demoCompositor),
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
  console.log(`demo-video: ${state.demoVideoReady ? "ok" : "fallback"}`);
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

function createFrameRecorder(page, framesDir) {
  const frames = [];
  const clicks = [];
  let cursor = { x: 640, y: 400 };
  let cam = { cx: 640, cy: 400, z: 1.0 };

  const writeShot = async (repeat) => {
    const file = path.join(
      framesDir,
      `f${String(frames.length).padStart(5, "0")}.jpg`,
    );
    await page.screenshot({ path: file, type: "jpeg", quality: 92 });
    frames.push({
      cx: cam.cx,
      cy: cam.cy,
      z: cam.z,
      mx: cursor.x,
      my: cursor.y,
      repeat,
    });
  };

  const moveCursor = async (target, steps) => {
    const start = { ...cursor };
    for (let s = 1; s <= steps; s++) {
      const t = s / steps;
      const ease = t < 0.5 ? 2 * t * t : 1 - Math.pow(-2 * t + 2, 2) / 2;
      cursor = {
        x: Math.round(start.x + (target.x - start.x) * ease),
        y: Math.round(start.y + (target.y - start.y) * ease),
      };
      await writeShot(1);
    }
  };

  const recordClick = (pt) => {
    const totalOut = frames.reduce((acc, f) => acc + (f.repeat || 1), 0);
    clicks.push({ i: totalOut, x: pt.x, y: pt.y });
  };

  return {
    setCam: (cx, cy, z) => {
      cam = { cx, cy, z };
    },
    still: (n) => writeShot(n),
    moveCursor,
    recordClick,
    exportMeta: () => ({
      dsf: 2,
      fps: 30,
      clip: { x: 0, y: 0, ...VIEWPORT },
      frames,
      clicks,
    }),
  };
}

async function captureDeterministicTour(page, demoDir) {
  const framesDir = path.join(demoDir, "frames");
  fs.mkdirSync(framesDir, { recursive: true });
  const rec = createFrameRecorder(page, framesDir);

  await switchTheme(page, "dark");
  await navigateByHash(page, "dashboard");
  rec.setCam(640, 400, 1.0);
  await rec.still(36);

  const beats = [
    {
      route: "config",
      sel: 'a[href="#/config"]',
      fb: { x: 110, y: 180 },
      cam: [640, 340, 1.38],
    },
    {
      route: "proxies",
      sel: 'a[href="#/proxies"]',
      fb: { x: 110, y: 230 },
      cam: [680, 380, 1.42],
    },
    {
      route: "services",
      sel: 'a[href="#/services"]',
      fb: { x: 110, y: 490 },
      cam: [640, 360, 1.32],
    },
    {
      route: "dashboard",
      sel: 'a[href="#/dashboard"]',
      fb: { x: 110, y: 130 },
      cam: [640, 400, 1.0],
    },
  ];

  for (const beat of beats) {
    const pt = await locateNavCenter(page, beat.sel, beat.fb);
    await rec.moveCursor(pt, 12);
    rec.recordClick(pt);
    await navigateByHash(page, beat.route);
    rec.setCam(beat.cam[0], beat.cam[1], beat.cam[2]);
    await rec.still(44);
  }

  await switchTheme(page, "light");
  await sanitizePage(page);
  await rec.still(36);
  await switchTheme(page, "dark");
  await sanitizePage(page);
  rec.setCam(640, 400, 1.0);
  await rec.still(24);

  fs.writeFileSync(
    path.join(demoDir, "meta.json"),
    JSON.stringify(rec.exportMeta(), null, 2),
  );
}

function buildMasterMp4(demoDir, tmpDir, plugins) {
  const mp4Target = path.join(BUILD_DIR, "preview.mp4");
  fs.mkdirSync(BUILD_DIR, { recursive: true });

  if (
    fs.existsSync(plugins.demoPython) &&
    fs.existsSync(plugins.demoCompositor)
  ) {
    execFileSync(plugins.demoPython, [plugins.demoCompositor, demoDir], {
      stdio: "inherit",
    });
    fs.copyFileSync(path.join(demoDir, "demo.mp4"), mp4Target);
    return mp4Target;
  }

  // Fallback без плагина demo-video: склейка кадров через ffmpeg.
  const concatList = path.join(tmpDir, "frames.txt");
  const meta = JSON.parse(
    fs.readFileSync(path.join(demoDir, "meta.json"), "utf8"),
  );
  const lines = meta.frames.map((f, idx) => {
    const file = path.join(
      demoDir,
      "frames",
      `f${String(idx).padStart(5, "0")}.jpg`,
    );
    const dur = ((f.repeat || 1) / meta.fps).toFixed(4);
    return `file '${file}'\nduration ${dur}`;
  });
  fs.writeFileSync(concatList, `${lines.join("\n")}\n`);
  execFileSync(
    "ffmpeg",
    [
      "-y",
      "-f",
      "concat",
      "-safe",
      "0",
      "-i",
      concatList,
      "-vf",
      "scale=1280:-2:flags=lanczos",
      "-c:v",
      "libx264",
      "-crf",
      "22",
      "-pix_fmt",
      "yuv420p",
      "-movflags",
      "+faststart",
      "-an",
      mp4Target,
    ],
    { stdio: "ignore" },
  );
  return mp4Target;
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
  const demoDir = path.join(tmpDir, "demo");
  const shots = {};
  let prevKernel = "";

  try {
    await loginPanel(page, creds.password);
    prevKernel = await ensureMihomoActive(page);
    shots.dark = await captureScreenshotsForTheme(page, tmpDir, "dark");
    shots.light = await captureScreenshotsForTheme(page, tmpDir, "light");
    await captureDeterministicTour(page, demoDir);
  } finally {
    await restoreKernel(page, prevKernel);
    await logoutPanel(page);
    await ctx.close();
  }

  renderOilShowcaseCards(shots, tmpDir, plugins.oilScript);
  const masterMp4 = buildMasterMp4(demoDir, tmpDir, plugins);
  encodeFromMasterMp4(masterMp4);
  console.log(
    "capture-preview: готовы скриншоты и витрины (.github/assets/screenshots/), preview.webp и build/preview.mp4",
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
