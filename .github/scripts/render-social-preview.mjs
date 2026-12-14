#!/usr/bin/env node
/**
 * Сборка GitHub Social Preview (.github/assets/social-preview.png, 1280x640, < 1 МБ)
 * на базе актуального @2x скриншота угольного Дашборда и логотипа проекта.
 *
 * Использование:
 *   node .github/scripts/render-social-preview.mjs [--assets-dir <dir>] [--dash-shot <file>] [--out <file>]
 */
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { createRequire } from "node:module";
import { fileURLToPath, pathToFileURL } from "node:url";

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const ROOT = path.resolve(__dirname, "../..");
const RESIZE_PY = path.join(__dirname, "render-preview-webp.py");

const FONT_LINK =
  '<link rel="preconnect" href="https://fonts.googleapis.com">' +
  '<link rel="preconnect" href="https://fonts.gstatic.com" crossorigin>' +
  '<link href="https://fonts.googleapis.com/css2?family=Inter:wght@400;600;800&display=swap" rel="stylesheet">';

export function resolveMainRoot(repoRoot = ROOT) {
  const envRoot = (process.env.XCP_MAIN_ROOT || "").trim();
  if (envRoot) return path.resolve(envRoot);
  try {
    const commonDir = execFileSync(
      "git",
      ["rev-parse", "--path-format=absolute", "--git-common-dir"],
      { cwd: repoRoot, encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] },
    ).trim();
    if (commonDir) return path.dirname(commonDir);
  } catch {
    // Fallback на текущий корень репозитория, если git недоступен.
  }
  return repoRoot;
}

function hasBinary(cmd, args) {
  try {
    execFileSync(cmd, args, { stdio: "ignore" });
    return true;
  } catch {
    return false;
  }
}

function resolveDefaultPillowPython() {
  const venvPy = path.join(
    os.homedir(),
    ".gemini",
    "config",
    "plugins",
    "demo-video",
    ".venv",
    "bin",
    "python",
  );
  return fs.existsSync(venvPy) ? venvPy : "python3";
}

function toDataUri(filePath, mime) {
  const buf = fs.readFileSync(filePath);
  return `data:${mime};base64,${buf.toString("base64")}`;
}

function mimeForImage(filePath) {
  const ext = path.extname(filePath).toLowerCase();
  if (ext === ".webp") return "image/webp";
  if (ext === ".jpg" || ext === ".jpeg") return "image/jpeg";
  return "image/png";
}

function buildCanvasBackgroundCss(bgUri) {
  if (bgUri) {
    return `background: url("${bgUri}") center / 100% 100% no-repeat #07090c;`;
  }
  return `background:
      radial-gradient(620px 420px at 14% 12%, rgba(41, 194, 240, 0.12), transparent 68%),
      radial-gradient(760px 520px at 78% 58%, rgba(41, 194, 240, 0.13), transparent 70%),
      radial-gradient(500px 360px at 42% 96%, rgba(255, 255, 255, 0.03), transparent 70%),
      #07090c;`;
}

function buildCoverHtml(logoUri, dashUri, bgUri) {
  const canvasBg = buildCanvasBackgroundCss(bgUri);
  return `<!doctype html>
<html lang="ru">
<head>
<meta charset="utf-8" />
${FONT_LINK}
<style>
  * { box-sizing: border-box; margin: 0; padding: 0; }
  html, body {
    width: 1280px;
    height: 640px;
    overflow: hidden;
    background: #07090c;
    font-family: 'Inter', -apple-system, BlinkMacSystemFont, sans-serif;
    -webkit-font-smoothing: antialiased;
    text-rendering: geometricPrecision;
  }
  .canvas {
    position: relative;
    width: 1280px;
    height: 640px;
    overflow: hidden;
    ${canvasBg}
  }
  .left {
    position: absolute;
    left: 72px;
    top: 88px;
    width: 416px;
    z-index: 2;
  }
  .brand {
    display: flex;
    align-items: center;
    gap: 13px;
  }
  .brand img {
    width: 36px;
    height: 36px;
    display: block;
    filter: drop-shadow(0 4px 14px rgba(14, 165, 233, 0.35));
  }
  .brand-name {
    font-size: 22px;
    font-weight: 600;
    letter-spacing: -0.02em;
    color: #f8fafc;
  }
  h1 {
    margin-top: 76px;
    font-size: 52px;
    font-weight: 800;
    line-height: 1.06;
    letter-spacing: -0.038em;
    color: #ffffff;
  }
  h1 .dot {
    color: #38bdf8;
  }
  .subtitle {
    margin-top: 24px;
    font-size: 20px;
    font-weight: 400;
    line-height: 1.5;
    letter-spacing: -0.01em;
    color: #94a3b8;
    max-width: 408px;
  }
  .window-wrap {
    position: absolute;
    left: 530px;
    top: 78px;
    width: 970px;
    height: 572px;
    border-radius: 16px 0 0 0;
    background: #121416;
    box-shadow:
      0 32px 90px rgba(0, 0, 0, 0.85),
      0 0 0 1px rgba(41, 194, 240, 0.14),
      -12px -12px 60px rgba(41, 194, 240, 0.10);
    overflow: hidden;
    z-index: 2;
  }
  .window-wrap::after {
    content: '';
    position: absolute;
    inset: 0;
    border-radius: 16px 0 0 0;
    padding: 1.5px 0 0 1.5px;
    background: linear-gradient(
      145deg,
      rgba(56, 189, 248, 0.65) 0%,
      rgba(226, 232, 240, 0.28) 18%,
      rgba(148, 163, 184, 0.12) 48%,
      rgba(148, 163, 184, 0.04) 100%
    );
    -webkit-mask:
      linear-gradient(#fff 0 0) content-box,
      linear-gradient(#fff 0 0);
    -webkit-mask-composite: xor;
    mask-composite: exclude;
    pointer-events: none;
  }
  .window-wrap img {
    display: block;
    width: 970px;
    height: auto;
  }
</style>
</head>
<body>
  <div class="canvas">
    <div class="left">
      <div class="brand">
        <img src="${logoUri}" alt="" />
        <span class="brand-name">XKeen Control Panel</span>
      </div>
      <h1>Веб-панель<br />для роутера<span class="dot">.</span></h1>
      <p class="subtitle">Управление XKeen, Xray и Mihomo на роутерах Keenetic и Netcraze с Entware.</p>
    </div>
    <div class="window-wrap">
      <img src="${dashUri}" alt="" />
    </div>
  </div>
</body>
</html>`;
}

function loadPlaywright(mainRoot) {
  const entry = path.join(mainRoot, "frontend/node_modules/@playwright/test");
  if (!fs.existsSync(entry)) {
    throw new Error(
      "Не найден @playwright/test в frontend/node_modules (выполните cd frontend && npm ci)",
    );
  }
  const req = createRequire(import.meta.url);
  return req(entry);
}

function resolveLogoPath(assetsDir, mainRoot) {
  const localLogo = path.join(assetsDir, "logo.svg");
  if (fs.existsSync(localLogo)) return localLogo;
  const fallbackLogo = path.join(mainRoot, ".github/assets/logo.svg");
  if (fs.existsSync(fallbackLogo)) return fallbackLogo;
  throw new Error(`Не найден логотип logo.svg в ${assetsDir}`);
}

function downscaleCoverPng(rawPngPath, outPath, pillowPython) {
  fs.mkdirSync(path.dirname(path.resolve(outPath)), { recursive: true });
  const py = pillowPython || resolveDefaultPillowPython();
  if (fs.existsSync(RESIZE_PY) && hasBinary(py, ["-c", "import PIL"])) {
    execFileSync(
      py,
      [RESIZE_PY, "--resize-png", rawPngPath, outPath, "1280", "640"],
      { stdio: "inherit" },
    );
    return;
  }
  execFileSync(
    "ffmpeg",
    [
      "-y",
      "-i",
      rawPngPath,
      "-vf",
      "scale=1280:640:flags=lanczos",
      "-compression_level",
      "9",
      outPath,
    ],
    { stdio: "ignore" },
  );
}

async function setCoverContent(page, html) {
  try {
    await page.setContent(html, { waitUntil: "networkidle", timeout: 15_000 });
  } catch {
    console.warn(
      "render-social-preview: не удалось дождаться Google Fonts, используется системный шрифт",
    );
    await page.setContent(html, { waitUntil: "load", timeout: 10_000 });
  }
  await page.evaluate(async () => {
    await document.fonts.ready;
  });
}

async function captureCoverRawPng(browser, html, rawPngPath) {
  const ctx = await browser.newContext({
    viewport: { width: 1280, height: 640 },
    deviceScaleFactor: 2,
  });
  try {
    const page = await ctx.newPage();
    await setCoverContent(page, html);
    await page.screenshot({ path: rawPngPath, type: "png" });
  } finally {
    await ctx.close();
  }
}

function renderDitheredCoverBg(tmpDir, pillowPython) {
  const py = pillowPython || resolveDefaultPillowPython();
  if (!fs.existsSync(RESIZE_PY) || !hasBinary(py, ["-c", "import PIL"])) {
    return "";
  }
  const bgPath = path.join(tmpDir, "cover-bg-2x.png");
  execFileSync(py, [RESIZE_PY, "--render-dark-bg", bgPath, "2560", "1280"], {
    stdio: "ignore",
  });
  return toDataUri(bgPath, "image/png");
}

export async function renderSocialPreview(options = {}) {
  const mainRoot = options.mainRoot || resolveMainRoot(ROOT);
  const assetsDir = options.assetsDir || path.join(ROOT, ".github/assets");
  const dashShotPath =
    options.dashShotPath ||
    path.join(assetsDir, "screenshots/dashboard-dark.webp");
  const outPath = options.outPath || path.join(assetsDir, "social-preview.png");
  if (!fs.existsSync(dashShotPath)) {
    throw new Error(`Не найден скриншот дашборда: ${dashShotPath}`);
  }
  const logoUri = toDataUri(
    resolveLogoPath(assetsDir, mainRoot),
    "image/svg+xml",
  );
  const dashUri = toDataUri(dashShotPath, mimeForImage(dashShotPath));
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "xcp-social-"));
  const bgUri = renderDitheredCoverBg(tmpDir, options.pillowPython);
  const html = buildCoverHtml(logoUri, dashUri, bgUri);
  const rawPngPath = path.join(tmpDir, "social-raw-2x.png");
  const ownsBrowser = !options.browser;
  const browser = options.browser || (await launchCoverBrowser(mainRoot));

  try {
    await captureCoverRawPng(browser, html, rawPngPath);
    downscaleCoverPng(rawPngPath, outPath, options.pillowPython);
    return outPath;
  } finally {
    if (ownsBrowser) await browser.close();
    fs.rmSync(tmpDir, { recursive: true, force: true });
  }
}

async function launchCoverBrowser(mainRoot) {
  const { chromium } = loadPlaywright(mainRoot);
  const launchOpts = process.env.CHROMIUM_PATH
    ? { executablePath: process.env.CHROMIUM_PATH }
    : {};
  return chromium.launch(launchOpts);
}

function parseCliFlag(opts, argv, idx) {
  const arg = argv[idx];
  if (arg === "-h" || arg === "--help") {
    opts.help = true;
    return idx;
  }
  const nextVal = argv[idx + 1];
  if (arg === "--assets-dir" && nextVal) {
    opts.assetsDir = path.resolve(nextVal);
    return idx + 1;
  }
  if (arg === "--dash-shot" && nextVal) {
    opts.dashShotPath = path.resolve(nextVal);
    return idx + 1;
  }
  if (arg === "--out" && nextVal) {
    opts.outPath = path.resolve(nextVal);
    return idx + 1;
  }
  throw new Error(`Неизвестный аргумент: ${arg}`);
}

function parseCliArgs(argv) {
  const opts = { help: false, assetsDir: "", dashShotPath: "", outPath: "" };
  for (let i = 0; i < argv.length; i++) {
    i = parseCliFlag(opts, argv, i);
  }
  return opts;
}

const isMain =
  process.argv[1] &&
  pathToFileURL(path.resolve(process.argv[1])).href === import.meta.url;

if (isMain) {
  const opts = parseCliArgs(process.argv.slice(2));
  if (opts.help) {
    console.log(
      "Использование: node .github/scripts/render-social-preview.mjs [--assets-dir <dir>] [--dash-shot <file>] [--out <file>]",
    );
  } else {
    renderSocialPreview(opts).catch((err) => {
      console.error(`render-social-preview: ${err.message}`);
      process.exit(1);
    });
  }
}
