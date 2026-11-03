/// <reference types="vitest/config" />
import { defineConfig } from 'vite';
import solid from 'vite-plugin-solid';

// The control API that `npm run dev` talks to (a running `mock serve`).
const api = process.env.MOCKCTL_API ?? 'http://127.0.0.1:8890';
// The API checks Host (against DNS rebinding) and refuses requests from other
// web origins, so forwarded requests carry the API's own Host and Origin.
const forward = { target: api, changeOrigin: true, headers: { origin: new URL(api).origin } };

export default defineConfig({
  plugins: [solid()],
  build: {
    outDir: 'dist',
    // dist/.gitkeep must survive: Go embeds dist/ and needs it to exist before the first build.
    // The prebuild script removes the old output instead.
    emptyOutDir: false,
    target: 'es2022',
    modulePreload: { polyfill: false },
    // The body editor (CodeMirror + its languages, ~525 kB) is one lazy chunk,
    // fetched once the page is idle; it is never on the startup path.
    chunkSizeWarningLimit: 600,
  },
  server: {
    host: '127.0.0.1',
    port: 5173,
    strictPort: true,
    proxy: { '/api': forward, '/login': forward },
  },
  test: { environment: 'jsdom' },
});
