import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { docsMeta } from './docs-meta-plugin'

// In development, API calls are proxied to an EasyIMS instance:
//   EASYIMS_API=https://<host>:8443 npm run dev
const target = process.env.EASYIMS_API ?? 'https://127.0.0.1:8443'

export default defineConfig({
  // Relative asset URLs: the server rewrites them to the proxy's base path (EasyManager's console).
  base: './',
  plugins: [react(), tailwindcss(), docsMeta()],
  resolve: {
    alias: [
      { find: '@', replacement: '/src' },
      { find: /^monaco-editor$/, replacement: fileURLToPath(new URL('./src/components/monaco/monaco-slim.js', import.meta.url)) },
    ],
  },
  server: {
    proxy: {
      '/api': { target, changeOrigin: true, secure: false, ws: true },
      // Grafana checks Origin against Host: keep the browser's Host.
      '/grafana': { target, changeOrigin: false, secure: false, ws: true },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    chunkSizeWarningLimit: 6000,
    rollupOptions: {
      output: {
        manualChunks: (id) => (id.includes('monaco-editor') || id.includes('monaco-yaml') ? 'monaco' : undefined),
      },
    },
  },
  worker: { format: 'es' },
})
