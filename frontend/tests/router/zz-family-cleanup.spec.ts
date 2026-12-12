// router-area: dns
// e2e-kind: state
import { test } from '@playwright/test';
import { T } from './lib/env';
import { exitAllFamilies } from './lib/families';

// Хвостовой спек-уборщик общей подготовки семейств Playwright (D-10, D-31).
// Запускается scripts/router/pw-suite.sh отдельным этапом pw-cleanup с пустыми
// фильтрами при наличии маркеров активного семейства.

test('zz-family-cleanup: снятие общей подготовки семейств', async ({ browser }) => {
  test.setTimeout(T.save * 10);
  await exitAllFamilies(browser);
});
