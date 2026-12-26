/// <reference types="vitest/config" />
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

export default defineConfig({
  plugins: [react()],
  build: {
    // The Go binary embeds this folder. What is in it is committed, so that
    // `go install` works without Node. The names are fixed to keep the diffs small.
    outDir: '../server/internal/web/static',
    emptyOutDir: true,
    rollupOptions: {
      output: { entryFileNames: 'assets/app.js', assetFileNames: 'assets/app[extname]' },
    },
  },
  server: {
    // `npm run dev` serves the console with hot reload in front of a running
    // `tmula serve`. VITE_API_TARGET points it at another one. As an object, not a
    // string: that would rewrite the Host header, and the engine would take the
    // console for another web site.
    proxy: Object.fromEntries(
      ['/api', '/healthz'].map((path) => [path, { target: process.env.VITE_API_TARGET || 'http://127.0.0.1:8080' }]),
    ),
  },
  test: {
    environment: 'node',
    include: ['src/**/*.test.{ts,tsx}'],
  },
})
