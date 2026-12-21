import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import { readFileSync } from 'node:fs'

const pkgVersion = name => JSON.parse(readFileSync(`./node_modules/${name}/package.json`, 'utf8')).version

const apiProxyTarget = process.env.VITE_API_PROXY_TARGET || 'http://localhost:8086'

export default defineConfig({
  plugins: [react()],
  // Shown in Settings → About.
  define: {
    __XEDONIUM_VERSION__: JSON.stringify(pkgVersion('xedonium')),
    __REACT_VERSION__: JSON.stringify(pkgVersion('react')),
  },
  server: {
    port: 5173,
    proxy: {
      // Proxy all /api requests to the FastAPI backend during development
      '/api': {
        target: apiProxyTarget,
        changeOrigin: true,
        ws: true,
      },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    rollupOptions: {
      output: {
        // React rarely changes between releases: its own chunk stays in the
        // browser cache when only DockRadar's code changes.
        manualChunks(id) {
          if (/[\\/]node_modules[\\/](react|react-dom|scheduler)[\\/]/.test(id)) return 'react'
        },
      },
    },
  },
})
