// ESLint 配置（flat config，ESLint 9+ 的默认格式）。
//
// 目标不是追求零警告，而是拦住真正会出问题的那几类：
//   - 未定义变量（典型的拼写错误、漏 import）
//   - React Hooks 依赖漏写（会导致状态不更新、闭包读到旧值）
//   - 未使用变量（累积死代码）
//
// 刻意不开启纯风格类规则：那些交给 Prettier，避免两者冲突。
import js from '@eslint/js'
import react from 'eslint-plugin-react'
import reactHooks from 'eslint-plugin-react-hooks'

export default [
  // 不检查构建产物与依赖
  {
    ignores: [
      '**/node_modules/**',
      '**/dist/**',
      'apps/web/internal/webui/dist/**',
      '**/*.min.js',
    ],
  },

  js.configs.recommended,

  // 前端源码：浏览器环境 + React
  {
    files: ['packages/ui/src/**/*.{js,jsx}'],
    plugins: {
      react,
      'react-hooks': reactHooks,
    },
    languageOptions: {
      ecmaVersion: 'latest',
      sourceType: 'module',
      parserOptions: {
        ecmaFeatures: { jsx: true },
      },
      globals: {
        // 浏览器全局
        window: 'readonly',
        document: 'readonly',
        navigator: 'readonly',
        localStorage: 'readonly',
        sessionStorage: 'readonly',
        fetch: 'readonly',
        console: 'readonly',
        setTimeout: 'readonly',
        clearTimeout: 'readonly',
        setInterval: 'readonly',
        clearInterval: 'readonly',
        requestAnimationFrame: 'readonly',
        URL: 'readonly',
        URLSearchParams: 'readonly',
        Response: 'readonly',
        Request: 'readonly',
        Headers: 'readonly',
        AbortController: 'readonly',
        matchMedia: 'readonly',
        location: 'readonly',
        history: 'readonly',
        // 以下三个是实际用到但容易漏掉的浏览器全局
        AbortSignal: 'readonly',
        MutationObserver: 'readonly',
        MutationRecord: 'readonly',
        Element: 'readonly',
        HTMLElement: 'readonly',
        Node: 'readonly',
        // Vite 注入
        process: 'readonly',
      },
    },
    settings: {
      react: { version: 'detect' },
    },
    rules: {
      // React 17+ 的 JSX 转换不需要显式 import React
      'react/react-in-jsx-scope': 'off',
      // 未转义的引号在中文文案里很常见，不值得为此报错
      'react/no-unescaped-entities': 'off',

      // Hooks 规则：这两条能拦住最隐蔽的 bug
      'react-hooks/rules-of-hooks': 'error',
      'react-hooks/exhaustive-deps': 'warn',

      // 未使用变量：允许以 _ 开头显式忽略
      'no-unused-vars': [
        'warn',
        {
          argsIgnorePattern: '^_',
          varsIgnorePattern: '^_',
          caughtErrors: 'none',
        },
      ],
    },
  },

  // MCP 服务的 Node 源码
  {
    files: ['apps/mcp/src/**/*.js', 'apps/mcp/scripts/**/*.mjs'],
    languageOptions: {
      ecmaVersion: 'latest',
      sourceType: 'module',
      globals: {
        process: 'readonly',
        console: 'readonly',
        Buffer: 'readonly',
        URL: 'readonly',
        setTimeout: 'readonly',
        clearTimeout: 'readonly',
        setInterval: 'readonly',
        clearInterval: 'readonly',
        fetch: 'readonly',
        __dirname: 'readonly',
        // Node 18+ 的 AbortSignal.timeout，用于给请求加超时
        AbortSignal: 'readonly',
        // 由 scripts/build.mjs 在打包时用 define 注入；
        // 源码模式下由 typeof 守卫，声明为 readonly 避免 no-undef 误报
        __VERSION__: 'readonly',
      },
    },
    rules: {
      'no-unused-vars': [
        'warn',
        { argsIgnorePattern: '^_', varsIgnorePattern: '^_', caughtErrors: 'none' },
      ],
    },
  },
]
