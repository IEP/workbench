import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { tanstackRouter } from '@tanstack/router-plugin/vite'
import { writeFileSync } from 'node:fs'
import path from 'node:path'

// `bun run dev` serves the UI here and forwards API calls (Connect RPC under /workbench.v1.*, uploads under
// /api) to `workbench serve`.
// Vite empties dist/ on every build, but git tracks dist/.gitkeep: web/embed.go's `//go:embed all:dist` fails to
// compile on an empty directory. Writing it back after each build keeps `bun run build` from deleting it.
const keepPlaceholder = {
  name: 'keep-dist-placeholder',
  apply: 'build' as const,
  closeBundle() {
    writeFileSync(path.resolve(import.meta.dirname, 'dist/.gitkeep'), '')
  },
}

export default defineConfig({
  plugins: [
    tanstackRouter({ target: 'react', autoCodeSplitting: true }),
    react(),
    tailwindcss(),
    keepPlaceholder,
  ],
  resolve: {
    alias: { '@': path.resolve(import.meta.dirname, './src') },
  },
  server: {
    port: 5173,
    strictPort: true,
    // Host stays as the browser sent it: the server refuses writes whose Origin doesn't match their Host.
    proxy: {
      '/api': { target: 'http://127.0.0.1:8080', changeOrigin: false },
      '/workbench.v1.': { target: 'http://127.0.0.1:8080', changeOrigin: false },
    },
  },
  build: {
    outDir: 'dist',
    chunkSizeWarningLimit: 1500,
  },
})
