import { defineConfig, mergeConfig } from 'vitest/config';
import app from './vite.config.ts';

export default mergeConfig(
  app,
  defineConfig({
    test: {
      environment: 'jsdom',
      include: ['{src,scripts}/**/*.spec.{ts,tsx}'],
      setupFiles: ['./src/testing/setup.ts'],
    },
  }),
);
