import { defineConfig } from 'vitest/config';
import react from '@vitejs/plugin-react';
import { loadEnv } from 'vite';

export default defineConfig(({ mode }) => {
  const showcase = mode === 'showcase';
  const environment = loadEnv(mode, process.cwd(), '');
  const apiOrigin =
    environment.ZTAPI_API_ORIGIN || 'http://localhost:3000';
  const proxy = Object.fromEntries(
    ['/api', '/pg', '/v1', '/v1beta'].map((route) => [
      route,
      {
        target: apiOrigin,
        changeOrigin: false,
      },
    ]),
  );

  return {
    plugins: [react()],
    // Keep the anonymous showcase's entire entry graph inside its deliberately
    // narrow static CDN allowance, without changing the console's asset paths.
    publicDir: showcase ? false : 'public',
    build: showcase ? {
      emptyOutDir: false,
      rollupOptions: {
        input: 'showcase/index.html',
        output: {
          hashCharacters: 'hex',
          entryFileNames: 'brand/showcase-20261221/entry-[hash:16].js',
          chunkFileNames: 'brand/showcase-20261221/chunk-[hash:16].js',
          assetFileNames: 'brand/showcase-20261221/asset-[hash:16][extname]',
        },
      },
    } : { rollupOptions: { input: 'index.html' } },
    server: { proxy },
    test: {
      environment: 'jsdom',
      globals: true,
      setupFiles: './src/test/setup.ts',
      testTimeout: 20_000,
      hookTimeout: 20_000,
    },
  };
});
