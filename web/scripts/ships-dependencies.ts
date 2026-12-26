import type { Plugin } from 'vite';
import lock from '../package-lock.json' with { type: 'json' };

type Packages = Record<string, { dev?: boolean; devOptional?: boolean } | undefined>;

/** Of the modules of a chunk, those of a package the lock file has for development only, or lacks. */
export function developmentModules(moduleIds: string[], packages: Packages): string[] {
  return moduleIds.filter((id) => {
    const at = /\/(node_modules\/(?:.*\/node_modules\/)?(?:@[^/]+\/)?[^/]+)/.exec(id.replaceAll('\\', '/'))?.[1];
    if (at === undefined) return false;
    const pkg = packages[at];
    return !pkg || pkg.dev === true || pkg.devOptional === true;
  });
}

/**
 * Fails the build when the page would ship code of a package that only the build and the tests use.
 * The third-party notices list the packages under package.json's "dependencies" and what those need
 * (internal/release/notices, Npm), so what ships must be one of them.
 */
export function shipsDependenciesOnly(): Plugin {
  return {
    name: 'jk:ships-dependencies-only',
    apply: 'build',
    generateBundle(_, bundle) {
      for (const chunk of Object.values(bundle)) {
        if (chunk.type !== 'chunk') continue;
        const [first] = developmentModules(chunk.moduleIds, lock.packages as Packages);
        if (first !== undefined) {
          this.error(`${chunk.fileName} ships ${first}: move its package to "dependencies" in package.json`);
        }
      }
    },
  };
}
