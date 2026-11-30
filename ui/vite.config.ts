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
      '/statements': 'http://127.0.0.1:9100',
      '/health': 'http://127.0.0.1:9100',
      '/oauth': 'http://127.0.0.1:9100',
    },
  },
  build: {
    outDir: '../cmd/broker-sim/web/dist',
    emptyOutDir: true,
  },
});
