'use strict';
// What a framework or a tool uses of a file by the file's place and the names it exports: no code
// says it, so a declaration only such a one uses would read as unused. One table (CONVENTIONS), of
// which usages, delete, rename and signature all hear through the graph (internal/graph, MayName,
// MayPlace and MayMembers).

const fs = require('node:fs');
const path = require('node:path');

const HTTP = 'GET HEAD POST PUT DELETE PATCH OPTIONS';
const JS = '\\.[cm]?[jt]sx?$';
// What a Next.js app directory's page, layout and route files may export beside their default.
const SEGMENT = 'dynamic dynamicParams revalidate fetchCache runtime preferredRegion maxDuration experimental_ppr unstable_instant generateStaticParams';
const META = 'metadata generateMetadata viewport generateViewport';
const KIT = 'prerender ssr csr trailingSlash config entries';
const ROUTE = 'loader action clientLoader clientAction meta links headers handle shouldRevalidate ErrorBoundary HydrateFallback middleware clientMiddleware unstable_middleware unstable_clientMiddleware';

// Each row: the packages of which the file's package names one (none: any project's), the file by its
// path from its package's directory, and the exports used: by their names, but the default one by its
// place alone. * is every one, whatever its name; + is every one, by its name, for the project's own code to use.
const CONVENTIONS = [
  // Next.js, the app router and the pages router
  row('next', `^(src/)?app/(.*/)?route${JS}`, `${HTTP} ${SEGMENT} config`),
  row('next', `^(src/)?app/(.*/)?(page|layout)${JS}`, `default ${SEGMENT} ${META} config`),
  row('next', `^(src/)?app/(.*/)?(template|loading|error|global-error|not-found|global-not-found|default|forbidden|unauthorized)${JS}`, `default ${META}`),
  row('next', `^(src/)?app/(.*/)?(sitemap|robots|manifest|opengraph-image|twitter-image|icon|apple-icon)\\d*${JS}`,
    `default alt size contentType generateImageMetadata generateSitemaps ${SEGMENT}`),
  row('next', `^(src/)?pages/.*${JS}`, 'default getServerSideProps getStaticProps getStaticPaths config runtime preferredRegion maxDuration reportWebVitals'),
  row('next', `^(src/)?(middleware|proxy)${JS}`, 'default middleware proxy config'),
  row('next', `^(src/)?instrumentation(-client)?${JS}`, 'register onRequestError onRouterTransitionStart'),
  row('next', `^(src/)?mdx-components${JS}`, 'useMDXComponents'),
  // SvelteKit
  row('@sveltejs/kit', `^src/routes/(.*/)?\\+(page|layout)(\\.server)?\\.[jt]s$`, `load actions ${KIT}`),
  row('@sveltejs/kit', `^src/routes/(.*/)?\\+server\\.[jt]s$`, `${HTTP} fallback ${KIT}`),
  row('@sveltejs/kit', '^src/hooks(\\.(server|client)|/index)?\\.[jt]s$', 'handle handleError handleFetch handleValidationError init reroute transport'),
  row('@sveltejs/kit', '^src/params/[^/]+\\.[jt]s$', 'match'),
  // Nuxt, whose own sources may lie under app/ or src/, and which imports what these directories export
  row('nuxt', '^((app|src)/)?(pages|layouts|components)/.*\\.vue$|^((app|src)/)?(app|error)\\.vue$', 'default'),
  row('nuxt', `^((app|src)/)?(plugins|middleware|modules)/.*${JS}|^((app|src)/)?(app\\.config|router\\.options|app/router\\.options)${JS}`, 'default'),
  row('nuxt', `^(src/)?server/(api|routes|middleware|plugins|tasks)/.*${JS}`, 'default'),
  row('nuxt', `^((app|src)/)?(composables|utils|stores)/.*${JS}|^(src/)?server/utils/.*${JS}|^shared/(utils|types)/.*${JS}`, '+'),
  // React Router's framework mode and Remix
  row('@react-router/dev @remix-run/dev @remix-run/react', `^app/(root|routes/.*|(.*/)?[^/]*route[^/]*)${JS}`, `default Layout ${ROUTE}`),
  row('@react-router/dev @remix-run/dev @remix-run/react', `^app/(?!root\\.|routes/).*${JS}`, ROUTE),
  row('@react-router/dev @remix-run/dev @remix-run/react', `^app/(entry\\.(server|client|worker)|routes)${JS}`, 'default handleDataRequest handleError streamTimeout unstable_instrumentations'),
  // Astro
  row('astro', '^src/pages/.*\\.[cm]?[jt]s$', `${HTTP} ALL prerender partial getStaticPaths`),
  row('astro', '^src/middleware(/index)?\\.[cm]?[jt]s$', 'onRequest'),
  row('astro', '^src/((content|live)\\.config|content/config)\\.[cm]?[jt]s$', 'collections'),
  row('astro', '^src/actions(/index)?\\.[cm]?[jt]s$', 'server'),
  row('storybook', `\\.stories${JS}`, '*'),
  row('', `(^|/)\\.storybook/[^/]+${JS}`, '*'),
  // A tool's configuration (vite.config.ts, vitest.config.ts, jest.config.js, next.config.mjs, …)
  row('', `(^|/)[\\w-]+(\\.[\\w-]+)*\\.config(\\.[\\w-]+)*${JS}|(^|/)vitest\\.(workspace|projects)${JS}`, 'default'),
];

function row(packages, file, names) {
  return { packages: packages ? packages.split(' ') : [], file: new RegExp(file), names: new Set(names.split(' ')) };
}

// Conventions tells what is used so of the files under root. One a pass: a package.json is read once.
class Conventions {
  constructor(root) {
    this.root = root;
    this.dirs = new Map(); // directory -> {dir, deps} of the package it is in
  }

  // of is who uses the exports of file (absolute), and which: {by, names}, undefined for nobody.
  of(file) {
    const pkg = this.packageOf(path.dirname(file));
    const rel = path.relative(pkg.dir, file).split(path.sep).join('/');
    let out;
    for (const c of CONVENTIONS) {
      if (!c.file.test(rel)) continue;
      const by = c.packages.length === 0 ? toolOf(rel) : c.packages.find((p) => pkg.deps.has(p));
      if (!by) continue;
      if (!out) out = { by, names: new Set() };
      for (const n of c.names) out.names.add(n);
    }
    return out;
  }

  // packageOf is the package that holds dir: the nearest package.json at or above it, to the root.
  packageOf(dir) {
    let got = this.dirs.get(dir);
    if (got) return got;
    let text;
    try {
      text = fs.readFileSync(path.join(dir, 'package.json'), 'utf8');
    } catch {
      text = undefined; // none here, or none that can be read
    }
    const up = path.dirname(dir);
    if (text === undefined && dir !== this.root && up !== dir) {
      got = this.packageOf(up);
    } else {
      got = { dir, deps: new Set() };
      try {
        const j = JSON.parse(text || '{}');
        for (const k of ['dependencies', 'devDependencies', 'peerDependencies', 'optionalDependencies']) for (const n of Object.keys(j[k] || {})) got.deps.add(n);
      } catch {
        // npm says what is wrong with it
      }
    }
    this.dirs.set(dir, got);
    return got;
  }
}

// toolOf is the tool whose configuration the file is: vite of vite.config.ts.
function toolOf(rel) {
  if (/(^|\/)\.storybook\//.test(rel)) return 'storybook';
  return path.posix.basename(rel).split('.')[0];
}

module.exports = { Conventions };
