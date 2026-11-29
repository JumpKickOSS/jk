# Vendored dashboard libraries

Each directory is `<name>-<version>/`: the published npm files byte for byte (the tarball's
`dist.integrity` checked against the registry), with the package's licence beside them. The
dashboard loads nothing from any other origin.

| name | version | licence (SPDX) | source |
|---|---|---|---|
| vue | 3.5.39 | MIT | https://registry.npmjs.org/vue/-/vue-3.5.39.tgz |
| marked | 15.0.12 | MIT | https://registry.npmjs.org/marked/-/marked-15.0.12.tgz |
| dompurify | 3.2.5 | MPL-2.0 OR Apache-2.0 | https://registry.npmjs.org/dompurify/-/dompurify-3.2.5.tgz |
| echarts | 5.5.1 | Apache-2.0 | https://registry.npmjs.org/echarts/-/echarts-5.5.1.tgz |
| monaco-editor | 0.56.0 | MIT | https://registry.npmjs.org/monaco-editor/-/monaco-editor-0.56.0.tgz |
| @asciidoctor/core | 3.0.4 | MIT | https://registry.npmjs.org/@asciidoctor/core/-/core-3.0.4.tgz |
| mermaid | 11.6.0 | MIT | https://registry.npmjs.org/mermaid/-/mermaid-11.6.0.tgz |
| @viz-js/viz | 3.11.0 | MIT AND EPL-1.0 | https://registry.npmjs.org/@viz-js/viz/-/viz-3.11.0.tgz |
| @fontsource-variable/jetbrains-mono | 5.3.0 | OFL-1.1 | https://registry.npmjs.org/@fontsource-variable/jetbrains-mono/-/jetbrains-mono-5.3.0.tgz |

Notes:

- `echarts-5.5.1/` keeps `dist/echarts.min.js` with the package's `LICENSE` and `NOTICE`.
- `monaco-editor-0.56.0/` keeps the `min/vs` files the AMD loader reaches from
  `vs/editor/editor.main` (its module dependencies, `require.toUrl` targets and lazily required
  grammars), plus `LICENSE` and `ThirdPartyNotices.txt`. Left out: `nls/lang/` (loaded only when
  `vs/nls.availableLanguages` is configured, which the dashboard never does), the unbundled
  `language/*/` workers and `editor/editor.worker.js` with its helpers (`editor.main` starts the
  bundled workers in `assets/` instead), `esm/`, `dev/` and the typings.
- `asciidoctor-core-3.0.4/` is `dist/browser/asciidoctor.js` (the ES module build).
- `viz-js-3.11.0/` is `lib/viz-standalone.js`. The npm package ships no licence file, so `LICENSE`
  is the viz-js repository's at tag `release-viz-3.11.0`; the bundle contains Graphviz 12.2.0
  (EPL-1.0, `LICENSE.graphviz` from graphviz tag `12.2.0`) and Expat 2.6.3 (MIT, `COPYING.expat`
  from libexpat tag `R_2_6_3`).
- `jetbrains-mono-5.3.0/` holds the latin and latin-ext variable (`wght`) woff2 files of
  JetBrains Mono, the package's `LICENSE` as `OFL.txt`, and `jetbrains-mono.css`, written here: the
  package's `@font-face` rules for those two subsets under the family name `JetBrains Mono`.
