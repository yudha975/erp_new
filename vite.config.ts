import { defineConfig } from 'vite'
import tailwindcss from '@tailwindcss/vite'
import { resolve } from 'node:path'

// Frontend root is web/; built assets land in web/dist and are served by the
// Go binary under /static/. Fixed output filenames keep template references
// stable (cache-busting hashes come later with the manifest helper).
export default defineConfig({
  root: 'web',
  plugins: [tailwindcss()],
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    rollupOptions: {
      input: resolve(__dirname, 'web/static/src/app.js'),
      output: {
        entryFileNames: 'assets/app.js',
        chunkFileNames: 'assets/[name].js',
        assetFileNames: 'assets/app.[ext]',
      },
    },
  },
  server: {
    port: 5173,
    origin: 'http://localhost:5173',
  },
})
