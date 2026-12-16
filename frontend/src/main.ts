import { mount } from 'svelte';
import './styles/fonts.css';
import './styles/global.css';
import App from './App.svelte';
import { initDensity } from './stores';
import { initTheme, initAccent } from './lib/theme';
import { initMotion } from './lib/motion.svelte';

// Service worker больше не регистрируется: на самоподписанном сертификате браузер
// отклоняет его скрипт и пишет SSL-ошибку в консоль, а выигрыша от него нет.
// Снимаем регистрацию и кэши, оставшиеся от прежних версий панели.
function removeLegacyServiceWorker() {
  try {
    navigator.serviceWorker
      ?.getRegistrations()
      .then((regs) => regs.forEach((reg) => reg.unregister()))
      .catch(() => {});
    if (typeof caches !== 'undefined') {
      caches
        .keys()
        .then((keys) => keys.filter((k) => k.startsWith('xcp-v')).forEach((k) => caches.delete(k)))
        .catch(() => {});
    }
  } catch (e) {
    // Service worker и Cache Storage могут быть недоступны (приватный режим, небезопасный контекст)
  }
}

initTheme();
initAccent();
initDensity();
initMotion();
removeLegacyServiceWorker();

const app = mount(App, {
  target: document.getElementById('app')!
});

export default app;
