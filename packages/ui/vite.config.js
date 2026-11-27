import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { fileURLToPath, URL } from 'node:url'

// 构建产物直接写入 Go 的 embed 目录，实现单二进制部署。
export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  build: {
    // 产物直接写入 Go 服务的 embed 目录，实现单二进制部署。
    // 路径相对于本包目录（packages/ui），因此要跨越到 apps/web。
    outDir: '../../apps/web/internal/webui/dist',
    emptyOutDir: true,
  },
  server: {
    port: 5173,
    // 开发时把 API 请求代理到本地 Go 服务，避免跨域
    proxy: {
      '/api': {
        target: 'http://127.0.0.1:8787',
        changeOrigin: false,
      },
    },
  },
})
