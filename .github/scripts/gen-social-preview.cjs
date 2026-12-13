/* eslint-disable */
// Генерирует GitHub Social Preview (Open Graph 1280x640) в .github/assets/social-preview.png.
// Запуск: node .github/scripts/gen-social-preview.cjs
// Использует Chromium из frontend/node_modules/@playwright/test.
'use strict';

const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require(path.join(__dirname, '../../frontend/node_modules/@playwright/test'));

const ASSETS_DIR = path.join(__dirname, '../assets');
const OUT_FILE = path.join(ASSETS_DIR, 'social-preview.png');
const LOGO_SVG = fs.readFileSync(path.join(ASSETS_DIR, 'logo.svg'), 'utf8');

const HTML = `<!doctype html>
<html lang="ru">
<head>
<meta charset="utf-8" />
<style>
  * { box-sizing: border-box; margin: 0; padding: 0; }
  body {
    width: 1280px;
    height: 640px;
    overflow: hidden;
    font-family: system-ui, -apple-system, 'Segoe UI', Roboto, Ubuntu, sans-serif;
    background: #07182a;
    color: #eef6fb;
    position: relative;
  }
  .bg-grid {
    position: absolute;
    inset: 0;
    background-image:
      radial-gradient(circle at 18% 20%, rgba(41, 194, 240, 0.22), transparent 46%),
      radial-gradient(circle at 86% 84%, rgba(26, 166, 212, 0.18), transparent 48%),
      linear-gradient(rgba(41, 194, 240, 0.045) 1px, transparent 1px),
      linear-gradient(90deg, rgba(41, 194, 240, 0.045) 1px, transparent 1px);
    background-size: 100% 100%, 100% 100%, 40px 40px, 40px 40px;
  }
  .frame {
    position: relative;
    z-index: 1;
    width: 100%;
    height: 100%;
    padding: 58px 64px;
    display: grid;
    grid-template-columns: 1.08fr 0.92fr;
    gap: 44px;
    align-items: center;
  }
  .brand-row {
    display: flex;
    align-items: center;
    gap: 18px;
    margin-bottom: 24px;
  }
  .brand-row svg {
    width: 68px;
    height: 68px;
    flex-shrink: 0;
    filter: drop-shadow(0 10px 24px rgba(41, 194, 240, 0.28));
  }
  .kicker {
    font-size: 14px;
    font-weight: 700;
    letter-spacing: 0.1em;
    text-transform: uppercase;
    color: #29c2f0;
    margin-bottom: 4px;
  }
  h1 {
    font-size: 46px;
    line-height: 1.08;
    font-weight: 800;
    letter-spacing: -0.02em;
    color: #f4faff;
  }
  .subtitle {
    font-size: 21px;
    line-height: 1.48;
    color: #b4cadc;
    margin-bottom: 32px;
    max-width: 560px;
  }
  .pills {
    display: flex;
    flex-wrap: wrap;
    gap: 12px;
    margin-bottom: 34px;
  }
  .pill {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    padding: 9px 15px;
    border-radius: 999px;
    background: rgba(15, 40, 66, 0.88);
    border: 1px solid rgba(41, 194, 240, 0.32);
    font-size: 14px;
    font-weight: 600;
    color: #d9f3fc;
  }
  .pill.mono {
    font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  }
  .dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: #29c2f0;
  }
  .dot.ok { background: #34d399; }
  .footer-meta {
    font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
    font-size: 14px;
    color: #7da1bd;
  }
  .mockup {
    background: linear-gradient(180deg, #0d233a 0%, #091a2c 100%);
    border: 1px solid rgba(41, 194, 240, 0.34);
    border-radius: 18px;
    box-shadow: 0 28px 60px rgba(2, 10, 20, 0.65);
    overflow: hidden;
  }
  .mockup-top {
    height: 44px;
    padding: 0 18px;
    background: #061423;
    border-bottom: 1px solid #163350;
    display: flex;
    align-items: center;
    justify-content: space-between;
  }
  .win-dots { display: flex; gap: 8px; }
  .win-dots span {
    width: 10px;
    height: 10px;
    border-radius: 50%;
    background: #1d3c5c;
  }
  .win-dots span:first-child { background: #29c2f0; }
  .addr {
    font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
    font-size: 12px;
    color: #8bb0cc;
    background: #0b2036;
    border: 1px solid #193856;
    padding: 4px 12px;
    border-radius: 6px;
  }
  .status-badge {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-size: 12px;
    font-weight: 600;
    color: #6ee7b7;
    background: rgba(52, 211, 153, 0.14);
    border: 1px solid rgba(52, 211, 153, 0.35);
    padding: 3px 10px;
    border-radius: 999px;
  }
  .mockup-body {
    display: grid;
    grid-template-columns: 132px 1fr;
    min-height: 432px;
  }
  .sidebar {
    background: #071626;
    border-right: 1px solid #163350;
    padding: 16px 12px;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .nav-item {
    padding: 8px 10px;
    border-radius: 8px;
    font-size: 12.5px;
    color: #8ca8bf;
    font-weight: 500;
  }
  .nav-item.active {
    background: rgba(41, 194, 240, 0.16);
    color: #dff7ff;
    border: 1px solid rgba(41, 194, 240, 0.35);
    font-weight: 600;
  }
  .main {
    padding: 18px;
    display: flex;
    flex-direction: column;
    gap: 14px;
  }
  .row-2 {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 12px;
  }
  .card {
    background: #0e2640;
    border: 1px solid #1b3d5e;
    border-radius: 12px;
    padding: 14px;
  }
  .card-label {
    font-size: 11px;
    text-transform: uppercase;
    letter-spacing: 0.06em;
    color: #7ea3c0;
    margin-bottom: 6px;
  }
  .card-val {
    font-size: 20px;
    font-weight: 700;
    color: #f0f8ff;
    margin-bottom: 4px;
  }
  .card-sub {
    font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
    font-size: 11.5px;
    color: #93b4cc;
  }
  .pulse-bars {
    display: flex;
    align-items: flex-end;
    gap: 5px;
    height: 64px;
    margin-top: 10px;
  }
  .pulse-bars span {
    flex: 1;
    border-radius: 4px 4px 2px 2px;
    background: linear-gradient(180deg, #29c2f0, #127494);
    opacity: 0.88;
  }
  .node-list {
    display: flex;
    flex-direction: column;
    gap: 8px;
    margin-top: 8px;
  }
  .node-row {
    display: flex;
    justify-content: space-between;
    align-items: center;
    padding: 8px 10px;
    border-radius: 8px;
    background: #091a2c;
    border: 1px solid #163350;
    font-size: 12.5px;
  }
  .node-row.sel {
    border-color: rgba(41, 194, 240, 0.55);
    background: rgba(41, 194, 240, 0.1);
  }
  .ms {
    font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
    font-size: 11.5px;
    color: #6ee7b7;
  }
</style>
</head>
<body>
  <div class="bg-grid"></div>
  <div class="frame">
    <div>
      <div class="brand-row">
        ${LOGO_SVG}
        <div>
          <div class="kicker">Keenetic · Netcraze · Entware</div>
          <h1>XKeen Control Panel</h1>
        </div>
      </div>
      <p class="subtitle">
        Единая веб-панель управления XKeen, Xray и Mihomo на роутере — статический бинарник без внешних зависимостей.
      </p>
      <div class="pills">
        <span class="pill"><span class="dot"></span>Go + Svelte 5</span>
        <span class="pill mono">ARM64 · MIPSLE · MIPS</span>
        <span class="pill"><span class="dot ok"></span>HTTPS · ~30–50 МБ RAM</span>
        <span class="pill">Smart Proxy · Квоты · Конфигурация</span>
      </div>
      <div class="footer-meta">github.com/shisui1511/xkeen-control-panel</div>
    </div>

    <div class="mockup">
      <div class="mockup-top">
        <div class="win-dots"><span></span><span></span><span></span></div>
        <div class="addr">https://192.168.1.1:8090</div>
        <div class="status-badge"><span class="dot ok"></span>Mihomo</div>
      </div>
      <div class="mockup-body">
        <div class="sidebar">
          <div class="nav-item active">Обзор</div>
          <div class="nav-item">Конфигурация</div>
          <div class="nav-item">Прокси</div>
          <div class="nav-item">Правила</div>
          <div class="nav-item">Подключения</div>
          <div class="nav-item">Трафик</div>
          <div class="nav-item">Редактор</div>
          <div class="nav-item">Консоль</div>
        </div>
        <div class="main">
          <div class="row-2">
            <div class="card">
              <div class="card-label">Служба XKeen</div>
              <div class="card-val">Активна</div>
              <div class="card-sub">RAM 38 MB · TProxy</div>
            </div>
            <div class="card">
              <div class="card-label">Маршрутизация</div>
              <div class="card-val">Под панелью</div>
              <div class="card-sub">GeoIP · GeoSite · DNS</div>
            </div>
          </div>
          <div class="card">
            <div class="card-label">Телеметрия трафика</div>
            <div class="pulse-bars">
              <span style="height:28%"></span><span style="height:44%"></span>
              <span style="height:36%"></span><span style="height:68%"></span>
              <span style="height:82%"></span><span style="height:58%"></span>
              <span style="height:74%"></span><span style="height:92%"></span>
              <span style="height:64%"></span><span style="height:78%"></span>
              <span style="height:54%"></span><span style="height:86%"></span>
              <span style="height:70%"></span><span style="height:95%"></span>
            </div>
          </div>
          <div class="card">
            <div class="card-label">Прокси-группы</div>
            <div class="node-list">
              <div class="node-row sel"><span>Node-DE-01 · Авто</span><span class="ms">28 ms</span></div>
              <div class="node-row"><span>Node-NL-02 · Резерв</span><span class="ms">34 ms</span></div>
              <div class="node-row"><span>Node-FI-03 · Smart Proxy</span><span class="ms">41 ms</span></div>
            </div>
          </div>
        </div>
      </div>
    </div>
  </div>
</body>
</html>`;

(async () => {
  fs.mkdirSync(ASSETS_DIR, { recursive: true });
  const browser = await chromium.launch(
    process.env.CHROMIUM_PATH ? { executablePath: process.env.CHROMIUM_PATH } : {}
  );
  try {
    const page = await browser.newPage({
      viewport: { width: 1280, height: 640 },
      deviceScaleFactor: 1
    });
    await page.setContent(HTML, { waitUntil: 'load' });
    await page.screenshot({ path: OUT_FILE, type: 'png' });
  } finally {
    await browser.close();
  }
  const sizeKb = Math.round(fs.statSync(OUT_FILE).size / 1024);
  console.log(`social-preview written: ${OUT_FILE} (${sizeKb} KB)`);
})();
