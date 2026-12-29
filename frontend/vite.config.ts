import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import path from 'path';

export default defineConfig({
  plugins: [react()],
  resolve: {
    alias: {
      '@': path.resolve(__dirname, './src'),
    },
  },
  server: {
    port: 9101,
    proxy: {
      '/sim': 'http://127.0.0.1:9100',
      '/my/': 'http://127.0.0.1:9100',
      '/login': 'http://127.0.0.1:9100',
      '/logout': 'http://127.0.0.1:9100',
      '/statements': 'http://127.0.0.1:9100',
      '/health': 'http://127.0.0.1:9100',
      '/oauth': 'http://127.0.0.1:9100',
      '/authorize': 'http://127.0.0.1:9100',
      '/token': 'http://127.0.0.1:9100',
      '/jwks': 'http://127.0.0.1:9100',
      '/.well-known': 'http://127.0.0.1:9100',
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  },
});
