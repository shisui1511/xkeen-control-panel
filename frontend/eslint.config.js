import js from '@eslint/js';
import ts from 'typescript-eslint';
import svelte from 'eslint-plugin-svelte';
import globals from 'globals';
import { defineConfig } from 'eslint/config';

const fetchRestriction = {
  selector: "CallExpression[callee.name='fetch']",
  message: 'Use apiFetch/apiFetchJSON from lib/api.ts instead of bare fetch().'
};

const innerHtmlRestriction = {
  selector:
    "AssignmentExpression[left.type='MemberExpression'][left.property.name=/^(innerHTML|outerHTML)$/]",
  message: 'Direct innerHTML/outerHTML assignment is forbidden (XSS risk). Use DOM APIs or Svelte.'
};

const dataAttrRestriction = {
  selector:
    "CallExpression[callee.property.name='setAttribute'][arguments.0.value=/^data-(theme|scheme|accent|density|motion)$/]",
  message:
    'Direct mutation of data-theme/scheme/accent/density/motion is forbidden outside lib/theme.ts, stores.ts, and lib/motion.svelte.ts.'
};

const windowOpenRestrictions = [
  {
    selector:
      "CallExpression[callee.object.name='window'][callee.property.name='open'][arguments.length<3]",
    message: "window.open() must pass a 3rd argument containing 'noopener'."
  },
  {
    selector:
      "CallExpression[callee.object.name='window'][callee.property.name='open'][arguments.length>=3]:not([arguments.2.value=/noopener/])",
    message: "window.open() 3rd argument must include 'noopener'."
  }
];

const cyrillicRestrictions = [
  {
    selector: 'Literal[value=/[\\u0400-\\u04FF]/]',
    message:
      'Hardcoded Cyrillic strings are forbidden in Svelte components. Extract to i18n locales.'
  },
  {
    selector: 'SvelteElement SvelteText[value=/[\\u0400-\\u04FF]/]',
    message: 'Hardcoded Cyrillic text is forbidden in Svelte components. Use $t(...) instead.'
  }
];

const baseSrcRestrictions = [
  fetchRestriction,
  innerHtmlRestriction,
  dataAttrRestriction,
  ...windowOpenRestrictions
];

const unusedVarsRule = [
  'error',
  {
    argsIgnorePattern: '^_',
    varsIgnorePattern: '^_',
    caughtErrorsIgnorePattern: '^_'
  }
];

export default defineConfig(
  { ignores: ['dist/', 'playwright-report/', 'test-results/', 'coverage/'] },
  js.configs.recommended,
  ...ts.configs.recommended,
  ...svelte.configs['flat/recommended'],
  {
    languageOptions: {
      globals: {
        ...globals.browser,
        ...globals.node
      }
    }
  },
  {
    files: ['**/*.svelte', '**/*.svelte.ts'],
    languageOptions: {
      parserOptions: {
        parser: ts.parser
      }
    }
  },
  {
    rules: {
      '@typescript-eslint/no-explicit-any': 'off',
      '@typescript-eslint/no-unused-vars': 'off',
      '@typescript-eslint/no-empty-object-type': 'off',
      'no-empty': 'off',
      'no-alert': 'error',
      'no-debugger': 'error',
      'no-console': ['error', { allow: ['warn', 'error'] }],
      'svelte/no-unused-svelte-ignore': 'error',
      'svelte/valid-compile': 'error',
      'svelte/no-at-html-tags': 'error',
      'svelte/require-each-key': 'off',
      'svelte/prefer-svelte-reactivity': 'off',
      'svelte/no-immutable-reactive-statements': 'off',
      'no-useless-assignment': 'off'
    }
  },
  {
    files: ['src/Logs.svelte'],
    rules: {
      'svelte/no-at-html-tags': 'off'
    }
  },
  {
    files: ['src/**/*.ts', 'src/**/*.svelte.ts'],
    ignores: [
      'src/**/*.d.ts',
      'src/locales/**',
      'src/lib/api.ts',
      'src/lib/theme.ts',
      'src/stores.ts',
      'src/lib/motion.svelte.ts',
      'src/components/editor/schemaTooltip.ts'
    ],
    rules: {
      '@typescript-eslint/no-unused-vars': unusedVarsRule,
      'no-restricted-syntax': ['error', ...baseSrcRestrictions]
    }
  },
  {
    files: ['src/lib/api.ts'],
    rules: {
      '@typescript-eslint/no-unused-vars': unusedVarsRule,
      'no-restricted-syntax': [
        'error',
        innerHtmlRestriction,
        dataAttrRestriction,
        ...windowOpenRestrictions
      ]
    }
  },
  {
    files: ['src/lib/theme.ts', 'src/stores.ts', 'src/lib/motion.svelte.ts'],
    rules: {
      '@typescript-eslint/no-unused-vars': unusedVarsRule,
      'no-restricted-syntax': [
        'error',
        fetchRestriction,
        innerHtmlRestriction,
        ...windowOpenRestrictions
      ]
    }
  },
  {
    files: ['src/components/editor/schemaTooltip.ts'],
    rules: {
      '@typescript-eslint/no-unused-vars': unusedVarsRule,
      'no-restricted-syntax': [
        'error',
        fetchRestriction,
        dataAttrRestriction,
        ...windowOpenRestrictions
      ]
    }
  },
  {
    files: ['src/**/*.svelte'],
    rules: {
      '@typescript-eslint/no-unused-vars': unusedVarsRule,
      'no-restricted-syntax': ['error', ...baseSrcRestrictions, ...cyrillicRestrictions]
    }
  },
  {
    files: ['scripts/**/*.cjs'],
    languageOptions: {
      sourceType: 'commonjs',
      globals: {
        ...globals.node
      }
    },
    rules: {
      '@typescript-eslint/no-require-imports': 'off',
      '@typescript-eslint/no-unused-vars': unusedVarsRule,
      'no-console': 'off',
      'svelte/no-inner-declarations': 'off'
    }
  },
  {
    files: ['public/theme-init.js'],
    languageOptions: {
      ecmaVersion: 5,
      sourceType: 'script',
      globals: {
        ...globals.browser
      }
    },
    rules: {
      complexity: ['error', 6],
      'no-var': 'off',
      '@typescript-eslint/no-unused-vars': 'off',
      'no-unused-vars': ['error', { argsIgnorePattern: '^_', caughtErrors: 'none' }],
      'svelte/no-inner-declarations': 'off'
    }
  },
  {
    files: ['tests/**/*.ts'],
    rules: {
      'no-console': 'off'
    }
  },
  {
    ignores: ['build/', 'dist/', '.svelte-kit/', 'node_modules/']
  }
);
