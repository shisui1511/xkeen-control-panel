import { defineConfig } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';

export default defineConfig({
  plugins: [svelte()],
  base: './',
  optimizeDeps: {
    // Пакеты подгружаются через динамический import() (passwordStrength.ts,
    // редактор, терминал, Markdown-подсказки схем) и не видны статическому
    // сканеру Vite; явный список заранее включает их в pre-bundling и не
    // влияет на состав production-сборки.
    include: [
      '@zxcvbn-ts/core',
      '@zxcvbn-ts/language-common',
      '@zxcvbn-ts/language-en',
      '@zxcvbn-ts/language-ru',
      '@xterm/xterm',
      '@xterm/addon-fit',
      '@codemirror/state',
      '@codemirror/view',
      '@codemirror/autocomplete',
      '@codemirror/commands',
      '@codemirror/lang-json',
      '@codemirror/lang-yaml',
      '@codemirror/language',
      '@codemirror/lint',
      '@codemirror/search',
      '@lezer/highlight',
      'codemirror-json-schema',
      'codemirror-json-schema/yaml',
      'markdown-it'
    ]
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    manifest: true,
    rollupOptions: {
      output: {
        manualChunks: undefined
      }
    }
  },
  server: {
    port: 5173,
    proxy: {
      // Панель отвечает только по HTTPS; dev-сервер на ПК не запускается
      // (AGENTS.md — службы только на роутере), секция сохранена лишь для
      // согласованности конфига с HTTPS-only панелью.
      '/api': {
        target: 'https://localhost:8090',
        changeOrigin: true,
        secure: false
      }
    }
  }
});
