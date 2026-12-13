/* eslint-disable */
// Генерирует GitHub Social Preview (Open Graph 1280x640) в 3 вариантах дизайна.
// Запуск:
//   node .github/scripts/gen-social-preview.cjs [--variant 1|2|3]
//   node .github/scripts/gen-social-preview.cjs --all --out-dir <каталог>
// Использует Chromium из frontend/node_modules/@playwright/test.
'use strict';

const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require(path.join(__dirname, '../../frontend/node_modules/@playwright/test'));

const ASSETS_DIR = path.join(__dirname, '../assets');
const LOGO_SVG = fs.readFileSync(path.join(ASSETS_DIR, 'logo.svg'), 'utf8');

function parseArgs(argv) {
  const opts = { variant: '1', all: false, outDir: ASSETS_DIR };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--all') opts.all = true;
    else if (arg === '--variant' && i + 1 < argv.length) opts.variant = argv[++i];
    else if (arg === '--out-dir' && i + 1 < argv.length) opts.outDir = path.resolve(argv[++i]);
  }
  return opts;
}

function buildVariant1(logoSvg) {
  return `<!doctype html>
<html lang="ru">
<head>
<meta charset="utf-8" />
<style>
  * { box-sizing: border-box; margin: 0; padding: 0; }
  body {
    width: 1280px; height: 640px; overflow: hidden; position: relative;
    font-family: system-ui, -apple-system, 'Segoe UI', Roboto, Ubuntu, sans-serif;
    background: #07182a; color: #eef6fb;
  }
  .bg-grid {
    position: absolute; inset: 0;
    background-image:
      radial-gradient(circle at 18% 20%, rgba(41, 194, 240, 0.24), transparent 46%),
      radial-gradient(circle at 86% 84%, rgba(26, 166, 212, 0.18), transparent 48%),
      linear-gradient(rgba(41, 194, 240, 0.045) 1px, transparent 1px),
      linear-gradient(90deg, rgba(41, 194, 240, 0.045) 1px, transparent 1px);
    background-size: 100% 100%, 100% 100%, 40px 40px, 40px 40px;
  }
  .frame {
    position: relative; z-index: 1; width: 100%; height: 100%;
    padding: 58px 64px; display: grid; grid-template-columns: 1.08fr 0.92fr;
    gap: 44px; align-items: center;
  }
  .brand-row { display: flex; align-items: center; gap: 18px; margin-bottom: 24px; }
  .brand-row svg { width: 68px; height: 68px; flex-shrink: 0; filter: drop-shadow(0 10px 24px rgba(41, 194, 240, 0.3)); }
  .kicker { font-size: 14px; font-weight: 700; letter-spacing: 0.1em; text-transform: uppercase; color: #29c2f0; margin-bottom: 4px; }
  h1 { font-size: 46px; line-height: 1.08; font-weight: 800; letter-spacing: -0.02em; color: #f4faff; }
  .subtitle { font-size: 21px; line-height: 1.48; color: #b4cadc; margin-bottom: 32px; max-width: 560px; }
  .pills { display: flex; flex-wrap: wrap; gap: 12px; margin-bottom: 34px; }
  .pill {
    display: inline-flex; align-items: center; gap: 8px; padding: 9px 15px; border-radius: 999px;
    background: rgba(15, 40, 66, 0.88); border: 1px solid rgba(41, 194, 240, 0.32);
    font-size: 14px; font-weight: 600; color: #d9f3fc;
  }
  .pill.mono { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; }
  .dot { width: 8px; height: 8px; border-radius: 50%; background: #29c2f0; }
  .dot.ok { background: #34d399; }
  .footer-meta { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 14px; color: #7da1bd; }
  .mockup {
    background: linear-gradient(180deg, #0d233a 0%, #091a2c 100%);
    border: 1px solid rgba(41, 194, 240, 0.34); border-radius: 18px;
    box-shadow: 0 28px 60px rgba(2, 10, 20, 0.65); overflow: hidden;
  }
  .mockup-top {
    height: 44px; padding: 0 18px; background: #061423; border-bottom: 1px solid #163350;
    display: flex; align-items: center; justify-content: space-between;
  }
  .win-dots { display: flex; gap: 8px; }
  .win-dots span { width: 10px; height: 10px; border-radius: 50%; background: #1d3c5c; }
  .win-dots span:first-child { background: #29c2f0; }
  .addr {
    font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 12px;
    color: #8bb0cc; background: #0b2036; border: 1px solid #193856; padding: 4px 12px; border-radius: 6px;
  }
  .status-badge {
    display: inline-flex; align-items: center; gap: 6px; font-size: 12px; font-weight: 600;
    color: #6ee7b7; background: rgba(52, 211, 153, 0.14); border: 1px solid rgba(52, 211, 153, 0.35);
    padding: 3px 10px; border-radius: 999px;
  }
  .mockup-body { display: grid; grid-template-columns: 132px 1fr; min-height: 432px; }
  .sidebar { background: #071626; border-right: 1px solid #163350; padding: 16px 12px; display: flex; flex-direction: column; gap: 6px; }
  .nav-item { padding: 8px 10px; border-radius: 8px; font-size: 12.5px; color: #8ca8bf; font-weight: 500; }
  .nav-item.active { background: rgba(41, 194, 240, 0.16); color: #dff7ff; border: 1px solid rgba(41, 194, 240, 0.35); font-weight: 600; }
  .main { padding: 18px; display: flex; flex-direction: column; gap: 14px; }
  .row-2 { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
  .card { background: #0e2640; border: 1px solid #1b3d5e; border-radius: 12px; padding: 14px; }
  .card-label { font-size: 11px; text-transform: uppercase; letter-spacing: 0.06em; color: #7ea3c0; margin-bottom: 6px; }
  .card-val { font-size: 20px; font-weight: 700; color: #f0f8ff; margin-bottom: 4px; }
  .card-sub { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 11.5px; color: #93b4cc; }
  .pulse-bars { display: flex; align-items: flex-end; gap: 5px; height: 64px; margin-top: 10px; }
  .pulse-bars span { flex: 1; border-radius: 4px 4px 2px 2px; background: linear-gradient(180deg, #29c2f0, #127494); opacity: 0.9; }
  .node-list { display: flex; flex-direction: column; gap: 8px; margin-top: 8px; }
  .node-row {
    display: flex; justify-content: space-between; align-items: center; padding: 8px 10px;
    border-radius: 8px; background: #091a2c; border: 1px solid #163350; font-size: 12.5px;
  }
  .node-row.sel { border-color: rgba(41, 194, 240, 0.55); background: rgba(41, 194, 240, 0.1); }
  .ms { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 11.5px; color: #6ee7b7; }
</style>
</head>
<body>
  <div class="bg-grid"></div>
  <div class="frame">
    <div>
      <div class="brand-row">
        ${logoSvg}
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
}

function buildVariant2(logoSvg) {
  return `<!doctype html>
<html lang="ru">
<head>
<meta charset="utf-8" />
<style>
  * { box-sizing: border-box; margin: 0; padding: 0; }
  body {
    width: 1280px; height: 640px; overflow: hidden; position: relative;
    font-family: system-ui, -apple-system, 'Segoe UI', Roboto, Ubuntu, sans-serif;
    background: #061525; color: #f0f8ff;
  }
  .bg {
    position: absolute; inset: 0;
    background-image:
      radial-gradient(ellipse 68% 58% at 50% 24%, rgba(41, 194, 240, 0.24), transparent 70%),
      linear-gradient(rgba(41, 194, 240, 0.055) 1px, transparent 1px),
      linear-gradient(90deg, rgba(41, 194, 240, 0.055) 1px, transparent 1px);
    background-size: 100% 100%, 48px 48px, 48px 48px;
  }
  .topo { position: absolute; inset: 0; width: 1280px; height: 640px; opacity: 0.28; }
  .wrap {
    position: relative; z-index: 1; height: 100%; padding: 54px 72px 48px;
    display: flex; flex-direction: column; align-items: center; justify-content: space-between;
    text-align: center;
  }
  .top-tag {
    display: inline-flex; align-items: center; gap: 10px;
    padding: 7px 18px; border-radius: 999px;
    background: rgba(12, 34, 58, 0.9); border: 1px solid rgba(41, 194, 240, 0.35);
    font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
    font-size: 13.5px; letter-spacing: 0.06em; text-transform: uppercase; color: #7ce2ff;
  }
  .center-hero { display: flex; flex-direction: column; align-items: center; gap: 16px; }
  .logo-halo {
    padding: 12px; border-radius: 26px;
    background: radial-gradient(circle, rgba(41, 194, 240, 0.24), transparent 72%);
  }
  .logo-halo svg { width: 88px; height: 88px; display: block; filter: drop-shadow(0 12px 28px rgba(41, 194, 240, 0.42)); }
  h1 { font-size: 62px; line-height: 1.04; font-weight: 800; letter-spacing: -0.03em; color: #ffffff; }
  .lead { font-size: 23px; line-height: 1.42; color: #b5cce0; max-width: 820px; }
  .metrics { width: 100%; display: grid; grid-template-columns: repeat(4, 1fr); gap: 18px; }
  .metric {
    background: linear-gradient(180deg, rgba(16, 42, 70, 0.92), rgba(9, 25, 43, 0.95));
    border: 1px solid rgba(41, 194, 240, 0.28); border-radius: 14px; padding: 20px 22px;
    text-align: left;
  }
  .m-val {
    font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
    font-size: 26px; font-weight: 800; color: #47d1fa; margin-bottom: 6px;
  }
  .m-title { font-size: 15px; font-weight: 700; color: #eef7ff; margin-bottom: 3px; }
  .m-sub { font-size: 13px; color: #8da9c2; }
</style>
</head>
<body>
  <div class="bg"></div>
  <svg class="topo" viewBox="0 0 1280 640" fill="none" xmlns="http://www.w3.org/2000/svg">
    <path d="M-20 150 H210 L290 230 H450" stroke="#29c2f0" stroke-width="1.5"/>
    <path d="M1300 150 H1070 L990 230 H830" stroke="#29c2f0" stroke-width="1.5"/>
    <path d="M-20 350 H160 L230 280 H430" stroke="#1aa6d4" stroke-width="1.2" stroke-dasharray="6 6"/>
    <path d="M1300 350 H1120 L1050 280 H850" stroke="#1aa6d4" stroke-width="1.2" stroke-dasharray="6 6"/>
    <circle cx="210" cy="150" r="5" fill="#29c2f0"/><circle cx="1070" cy="150" r="5" fill="#29c2f0"/>
    <circle cx="290" cy="230" r="4" fill="#6ee7b7"/><circle cx="990" cy="230" r="4" fill="#6ee7b7"/>
  </svg>
  <div class="wrap">
    <div class="top-tag">Keenetic · Netcraze · Entware · Xray &amp; Mihomo</div>
    <div class="center-hero">
      <div class="logo-halo">${logoSvg}</div>
      <h1>XKeen Control Panel</h1>
      <p class="lead">Лёгкая веб-панель управления маршрутизацией, ядрами, прокси и квотами на роутере — в одном статическом бинарнике</p>
    </div>
    <div class="metrics">
      <div class="metric">
        <div class="m-val">1 бинарник</div>
        <div class="m-title">Go + Svelte 5</div>
        <div class="m-sub">Без внешних зависимостей</div>
      </div>
      <div class="metric">
        <div class="m-val">~30–50 МБ</div>
        <div class="m-title">Потребление RAM</div>
        <div class="m-sub">Контроль через GOMEMLIMIT</div>
      </div>
      <div class="metric">
        <div class="m-val">~63 КБ JS</div>
        <div class="m-title">Первый экран</div>
        <div class="m-sub">Ленивая загрузка · HTTPS · PWA</div>
      </div>
      <div class="metric">
        <div class="m-val">3 цели</div>
        <div class="m-title">ARM64 · MIPSLE · MIPS</div>
        <div class="m-sub">Автоопределение в setup.sh</div>
      </div>
    </div>
  </div>
</body>
</html>`;
}

function buildVariant3(logoSvg) {
  return `<!doctype html>
<html lang="ru">
<head>
<meta charset="utf-8" />
<style>
  * { box-sizing: border-box; margin: 0; padding: 0; }
  body {
    width: 1280px; height: 640px; overflow: hidden; position: relative;
    font-family: system-ui, -apple-system, 'Segoe UI', Roboto, Ubuntu, sans-serif;
    background: linear-gradient(135deg, #061424 0%, #0a2038 58%, #0d2b48 100%);
    color: #f0f8ff;
  }
  .glow {
    position: absolute; inset: 0;
    background:
      radial-gradient(circle at 74% 34%, rgba(41, 194, 240, 0.28), transparent 44%),
      radial-gradient(circle at 12% 88%, rgba(52, 211, 153, 0.14), transparent 40%);
  }
  .layout {
    position: relative; z-index: 1; height: 100%; padding: 56px 60px;
    display: grid; grid-template-columns: 0.98fr 1.02fr; gap: 38px; align-items: center;
  }
  .left { display: flex; flex-direction: column; gap: 22px; }
  .head { display: flex; align-items: center; gap: 16px; }
  .head svg { width: 64px; height: 64px; flex-shrink: 0; }
  .eyebrow { font-size: 13px; font-weight: 700; letter-spacing: 0.09em; text-transform: uppercase; color: #38ccf5; margin-bottom: 4px; }
  h1 { font-size: 44px; line-height: 1.08; font-weight: 800; letter-spacing: -0.02em; }
  .desc { font-size: 19.5px; line-height: 1.5; color: #b7cde0; }
  .terminal {
    background: #040f1c; border: 1px solid rgba(41, 194, 240, 0.34); border-radius: 12px;
    padding: 14px 18px; box-shadow: 0 14px 32px rgba(2, 8, 16, 0.55);
  }
  .term-head { display: flex; justify-content: space-between; font-size: 11.5px; color: #6f94b2; margin-bottom: 8px; font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; }
  .term-cmd {
    font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
    font-size: 13.5px; color: #d8f4ff; white-space: nowrap; overflow: hidden; text-overflow: ellipsis;
  }
  .term-cmd .prompt { color: #34d399; font-weight: 700; }
  .tags { display: flex; flex-wrap: wrap; gap: 10px; }
  .tag {
    font-size: 13px; font-weight: 600; color: #cdeeff;
    background: rgba(15, 42, 70, 0.85); border: 1px solid #1e466d;
    padding: 7px 13px; border-radius: 8px;
  }
  .stage { position: relative; height: 468px; }
  .card-light {
    position: absolute; top: 8px; right: 0; width: 470px;
    background: #f5f8fc; color: #0f2236; border-radius: 16px;
    border: 1px solid #d2e0ed; box-shadow: 0 24px 48px rgba(2, 10, 20, 0.45);
    padding: 18px 20px;
  }
  .cl-head { display: flex; justify-content: space-between; align-items: center; margin-bottom: 12px; }
  .cl-title { font-size: 15px; font-weight: 800; color: #0b1f35; }
  .cl-pill { font-size: 11px; font-weight: 700; color: #0c6f91; background: #dff4fc; padding: 4px 10px; border-radius: 999px; }
  .cl-tabs { display: flex; gap: 8px; margin-bottom: 12px; }
  .cl-tab { font-size: 12px; font-weight: 600; color: #546e87; padding: 5px 10px; border-radius: 7px; background: #e8f0f7; }
  .cl-tab.on { background: #1492bc; color: #ffffff; }
  .cl-row {
    display: flex; justify-content: space-between; align-items: center;
    padding: 8px 11px; border-radius: 8px; background: #ffffff; border: 1px solid #dce7f1;
    margin-bottom: 7px; font-size: 12.5px; font-weight: 600; color: #19324b;
  }
  .cl-target { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 11.5px; color: #0f766e; }
  .cl-draft {
    margin-top: 10px; padding: 9px 12px; border-radius: 10px; background: #0d2238; color: #eef7ff;
    display: flex; justify-content: space-between; align-items: center; font-size: 12px;
  }
  .cl-btn { background: #29c2f0; color: #04182a; font-weight: 800; padding: 5px 12px; border-radius: 7px; font-size: 11.5px; }
  .card-dark {
    position: absolute; bottom: 8px; left: 0; width: 476px;
    background: linear-gradient(180deg, #0e2640 0%, #091a2d 100%);
    border: 1px solid rgba(41, 194, 240, 0.45); border-radius: 16px;
    box-shadow: 0 28px 56px rgba(2, 10, 20, 0.72); padding: 18px 20px;
  }
  .cd-head { display: flex; justify-content: space-between; align-items: center; gap: 12px; margin-bottom: 12px; }
  .cd-title { font-size: 15px; font-weight: 800; color: #f2f9ff; white-space: nowrap; }
  .cd-sub { font-size: 11.5px; color: #7ccff0; font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; white-space: nowrap; }
  .grid-schedule { display: grid; grid-template-columns: repeat(12, 1fr); gap: 5px; margin-bottom: 14px; }
  .cell { height: 18px; border-radius: 4px; background: #122e4b; border: 1px solid #1b3f63; }
  .cell.a { background: #29c2f0; border-color: #5cd4f7; }
  .cell.b { background: #34d399; border-color: #6ee7b7; }
  .quota-row { display: flex; justify-content: space-between; font-size: 12px; color: #a9c5db; margin-bottom: 6px; }
  .quota-bar { height: 9px; border-radius: 999px; background: #071525; border: 1px solid #1b3d5e; overflow: hidden; }
  .quota-fill { width: 64%; height: 100%; background: linear-gradient(90deg, #29c2f0, #34d399); border-radius: 999px; }
</style>
</head>
<body>
  <div class="glow"></div>
  <div class="layout">
    <div class="left">
      <div class="head">
        ${logoSvg}
        <div>
          <div class="eyebrow">Светлая и тёмная темы · PWA</div>
          <h1>XKeen Control Panel</h1>
        </div>
      </div>
      <p class="desc">
        Конфигурация узлов, групп, правил и DNS с предпросмотром, Smart Proxy по расписанию и квоты трафика прямо на роутере.
      </p>
      <div class="terminal">
        <div class="term-head"><span>Быстрая установка на Keenetic / Netcraze</span><span>Entware · HTTPS</span></div>
        <div class="term-cmd"><span class="prompt">$</span> curl -Ls .../xkeen-control-panel/main/scripts/setup.sh | sh</div>
      </div>
      <div class="tags">
        <span class="tag">Xray &amp; Mihomo</span>
        <span class="tag">CodeMirror 6</span>
        <span class="tag">ARM64 · MIPSLE · MIPS</span>
        <span class="tag">~30–50 МБ RAM</span>
      </div>
    </div>
    <div class="stage">
      <div class="card-light">
        <div class="cl-head">
          <span class="cl-title">Конфигурация · Светлая тема</span>
          <span class="cl-pill">Панель владеет</span>
        </div>
        <div class="cl-tabs">
          <span class="cl-tab">Узлы</span>
          <span class="cl-tab">Группы</span>
          <span class="cl-tab on">Правила</span>
          <span class="cl-tab">GeoIP/GeoSite</span>
        </div>
        <div class="cl-row"><span>geosite:category-dev</span><span class="cl-target">→ Auto-Fast</span></div>
        <div class="cl-row"><span>geoip:private, lan</span><span class="cl-target">→ DIRECT</span></div>
        <div class="cl-draft"><span>Черновик: 2 правки готовы к проверке</span><span class="cl-btn">Применить</span></div>
      </div>
      <div class="card-dark">
        <div class="cd-head">
          <span class="cd-title">Smart Proxy и Квоты</span>
          <span class="cd-sub">Тёмная тема · дни × часы</span>
        </div>
        <div class="grid-schedule">
          <span class="cell"></span><span class="cell"></span><span class="cell a"></span><span class="cell a"></span>
          <span class="cell a"></span><span class="cell a"></span><span class="cell b"></span><span class="cell b"></span>
          <span class="cell b"></span><span class="cell a"></span><span class="cell a"></span><span class="cell"></span>
          <span class="cell"></span><span class="cell a"></span><span class="cell a"></span><span class="cell a"></span>
          <span class="cell b"></span><span class="cell b"></span><span class="cell b"></span><span class="cell b"></span>
          <span class="cell a"></span><span class="cell a"></span><span class="cell"></span><span class="cell"></span>
          <span class="cell a"></span><span class="cell a"></span><span class="cell b"></span><span class="cell b"></span>
          <span class="cell b"></span><span class="cell a"></span><span class="cell a"></span><span class="cell a"></span>
          <span class="cell a"></span><span class="cell"></span><span class="cell"></span><span class="cell"></span>
        </div>
        <div class="quota-row"><span>Месячная квота · Node-DE-01</span><span>64.2 / 100 ГБ → DIRECT</span></div>
        <div class="quota-bar"><div class="quota-fill"></div></div>
      </div>
    </div>
  </div>
</body>
</html>`;
}

const BUILDERS = {
  '1': buildVariant1,
  '2': buildVariant2,
  '3': buildVariant3
};

async function renderBanner(page, html, outPath) {
  await page.setContent(html, { waitUntil: 'load' });
  await page.screenshot({ path: outPath, type: 'png' });
  const sizeKb = Math.round(fs.statSync(outPath).size / 1024);
  console.log(`social-preview written: ${outPath} (${sizeKb} KB)`);
}

async function main() {
  const opts = parseArgs(process.argv.slice(2));
  fs.mkdirSync(opts.outDir, { recursive: true });
  const launchOpts = process.env.CHROMIUM_PATH ? { executablePath: process.env.CHROMIUM_PATH } : {};
  const browser = await chromium.launch(launchOpts);

  try {
    const page = await browser.newPage({
      viewport: { width: 1280, height: 640 },
      deviceScaleFactor: 1
    });
    if (opts.all) {
      for (const id of ['1', '2', '3']) {
        await renderBanner(page, BUILDERS[id](LOGO_SVG), path.join(opts.outDir, `social-preview-v${id}.png`));
      }
    } else {
      const builder = BUILDERS[opts.variant] || BUILDERS['1'];
      await renderBanner(page, builder(LOGO_SVG), path.join(opts.outDir, 'social-preview.png'));
    }
  } finally {
    await browser.close();
  }
}

main().catch((err) => {
  console.error(`gen-social-preview: ${err.message}`);
  process.exit(1);
});
