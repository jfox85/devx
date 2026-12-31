import base from './vite.config.js'
export default {
  ...base, base: '/pilot/',
  build: { outDir: '../pilot-dist', emptyOutDir: true, rollupOptions: { input: 'pilot.html' } },
}
