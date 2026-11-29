// SPDX-License-Identifier: Apache-2.0
// Where the suites find the dashboard's shipped assets: web/static beside this directory, or
// JK_APP_DIR when a harness staged them elsewhere. web/package.json says "type": "module", so the
// SPA's bare .js files load as ES modules straight from the tree.
import { fileURLToPath } from 'node:url';

export const APP_DIR = process.env.JK_APP_DIR || fileURLToPath(new URL('../static/', import.meta.url));
