import './scripts/typescript-6.js';
import js from '@eslint/js';
import solid from 'eslint-plugin-solid/configs/v2-strict';
import { defineConfig, globalIgnores } from 'eslint/config';
import tseslint from 'typescript-eslint';

export default defineConfig(
  // static/ and test/ are the Vue dashboard's.
  globalIgnores(['dist/', 'static/', 'test/']),
  js.configs.recommended,
  tseslint.configs.strict,
  { files: ['src/**/*.{ts,tsx}'], ...solid },
);
