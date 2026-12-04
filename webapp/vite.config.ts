import { nginxUiPlugin } from '@nginxui/plugin-sdk/vite'
import vue from '@vitejs/plugin-vue'
import { defineConfig } from 'vite'

export default defineConfig({
  plugins: [
    vue(),
    nginxUiPlugin({ id: 'io.github.ferensz.technitium-sync', entry: 'src/index.ts' }),
  ],
  define: {
    'process.env.NODE_ENV': JSON.stringify('production'),
  },
})
