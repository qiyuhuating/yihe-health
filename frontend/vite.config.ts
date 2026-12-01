import { defineConfig, type Plugin } from 'vite'
import { readdir, readFile, writeFile } from 'node:fs/promises'
import { extname, join } from 'node:path'
import { brotliCompress, constants } from 'node:zlib'
import { promisify } from 'node:util'
import vue from '@vitejs/plugin-vue'
import { fileURLToPath, URL } from 'node:url'

const compress = promisify(brotliCompress)
const compressible = new Set(['.html', '.js', '.mjs', '.css', '.json', '.svg', '.txt', '.xml', '.webmanifest', '.map'])

function precompress(): Plugin {
  return {
    name: 'yihe-precompress',
    apply: 'build',
    async writeBundle(options) {
      if (!options.dir) return
      const entries = await readdir(options.dir, { recursive: true, withFileTypes: true })
      const targets = entries
        .filter(file => file.isFile() && compressible.has(extname(file.name).toLowerCase()))
        .map(file => join(file.parentPath, file.name))

      const concurrency = 8
      let cursor = 0
      async function worker() {
        while (cursor < targets.length) {
          const path = targets[cursor++]
          const raw = await readFile(path)
          if (raw.length < 1024) continue
          const encoded = await compress(raw, {
            params: { [constants.BROTLI_PARAM_QUALITY]: 11, [constants.BROTLI_PARAM_MODE]: constants.BROTLI_MODE_TEXT }
          })
          if (encoded.length < raw.length) await writeFile(`${path}.br`, encoded)
        }
      }
      await Promise.all(Array.from({ length: Math.min(concurrency, targets.length) }, worker))
    }
  }
}

function manualChunks(id: string): string | undefined {
  const normalized = id.replaceAll('\\', '/')
  if (!normalized.includes('/node_modules/')) return
  if (normalized.includes('/node_modules/zrender/')) return 'zrender'
  if (
    normalized.includes('/node_modules/echarts/lib/component/tooltip/') ||
    normalized.includes('/node_modules/echarts/lib/component/title/') ||
    normalized.includes('/node_modules/echarts/lib/component/aria/') ||
    normalized.includes('/node_modules/echarts/lib/renderer/')
  ) {
    return 'echarts-ui'
  }
  if (normalized.includes('/node_modules/echarts/')) return 'echarts'
  if (normalized.includes('/node_modules/leaflet/')) return 'leaflet'
  if (normalized.includes('/node_modules/@element-plus/icons-vue/')) return 'element-icons'
  if (
    normalized.includes('/node_modules/dayjs/') ||
    normalized.includes('/node_modules/element-plus/es/components/table/') ||
    normalized.includes('/node_modules/element-plus/es/components/date-picker/') ||
    normalized.includes('/node_modules/element-plus/es/components/date-picker-panel/') ||
    normalized.includes('/node_modules/element-plus/es/components/time-picker/')
  ) {
    return 'element-data'
  }
  if (normalized.includes('/node_modules/element-plus/') || normalized.includes('/node_modules/@element-plus/')) {
    return 'element-plus'
  }
  if (
    normalized.includes('/node_modules/vue/') ||
    normalized.includes('/node_modules/@vue/') ||
    normalized.includes('/node_modules/vue-router/')
  ) {
    return 'vue-vendor'
  }
}

export default defineConfig({
  plugins: [vue(), precompress()],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  server: { proxy: { '/api/v1': 'http://127.0.0.1:8795', '/openapi.json': 'http://127.0.0.1:8795' } },
  build: {
    target: 'chrome120',
    sourcemap: false,
    cssCodeSplit: true,
    rolldownOptions: {
      output: {
        manualChunks,
        minify: { compress: { dropConsole: true, dropDebugger: true } }
      }
    }
  }
})
