import path from 'node:path'
import { defineConfig } from 'vite'

/**
 * AnnualReport 采用零外部运行时依赖的自包含标准 mount(container, ctx) 架构：
 * 同一套 ui/dist/index.mjs + ui/dist/style.css 同时原生支持：
 * 1. official / verified 级 Shadow DOM 直挂（mount(container, ctx)）；
 * 2. community / 本地热推沙箱 iframe 隔离运行（ui/dist/panel.html + /plugin-bridge.js）。
 */
export default defineConfig({
  root: __dirname,
  publicDir: path.resolve(__dirname, 'public'),
  esbuild: {
    target: 'es2020',
  },
  build: {
    outDir: path.resolve(__dirname, 'dist'),
    emptyOutDir: true,
    minify: 'esbuild',
    sourcemap: false,
    cssCodeSplit: false,
    lib: {
      entry: path.resolve(__dirname, 'src/index.ts'),
      formats: ['es'],
      fileName: () => 'index.mjs',
    },
    rollupOptions: {
      output: {
        assetFileNames: assetInfo => {
          if (assetInfo.names?.some(n => n.endsWith('.css')) || assetInfo.name?.endsWith('.css')) {
            return 'style.css'
          }
          return 'assets/[name]-[hash][extname]'
        },
      },
    },
  },
})
