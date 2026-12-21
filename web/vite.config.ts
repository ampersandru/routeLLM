import { defineConfig } from 'vite';

export default defineConfig({
  build: {
    outDir: '../internal/ui/dist',
    emptyOutDir: true,
    sourcemap: false,
    minify: 'esbuild',
  },
});
