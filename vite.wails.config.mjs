
import { dirname, resolve } from 'path'
import { fileURLToPath } from 'url'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

const rootDir = dirname(fileURLToPath(import.meta.url))

export default defineConfig({
  root: resolve(rootDir, 'src/renderer'),
  envDir: rootDir,
  publicDir: resolve(rootDir, 'public'),
  resolve: {
      alias: {
            '@renderer': resolve(rootDir, 'src/renderer/src')
          }
    },
  plugins: [react()],
  server: {
      host: '127.0.0.1',
      port: Number(process.env.WAILS_VITE_PORT) || 9245,
      strictPort: true
    },
  build: {
      outDir: resolve(rootDir, 'dist-wails'),
      emptyOutDir: true,
      rollupOptions: {
        input: {
          editor: resolve(rootDir, 'src/renderer/index.html'),
          replay: resolve(rootDir, 'src/renderer/replay.html')
        }
      }
    }
})

