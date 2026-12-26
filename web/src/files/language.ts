import type { LanguageRegistration } from 'shiki/core';

type Grammar = () => Promise<{ default: LanguageRegistration[] }>;

/**
 * The grammars: the languages jk builds, and the kinds of file its outline tier reads. Each is a
 * chunk of its own, which is fetched when a file of it is opened.
 */
export const GRAMMARS = {
  codeowners: () => import('shiki/langs/codeowners.mjs'),
  css: () => import('shiki/langs/css.mjs'),
  dockerfile: () => import('shiki/langs/dockerfile.mjs'),
  dotenv: () => import('shiki/langs/dotenv.mjs'),
  go: () => import('shiki/langs/go.mjs'),
  groovy: () => import('shiki/langs/groovy.mjs'),
  hcl: () => import('shiki/langs/hcl.mjs'),
  html: () => import('shiki/langs/html.mjs'),
  java: () => import('shiki/langs/java.mjs'),
  javascript: () => import('shiki/langs/javascript.mjs'),
  json: () => import('shiki/langs/json.mjs'),
  jsonc: () => import('shiki/langs/jsonc.mjs'),
  jsx: () => import('shiki/langs/jsx.mjs'),
  kotlin: () => import('shiki/langs/kotlin.mjs'),
  makefile: () => import('shiki/langs/makefile.mjs'),
  markdown: () => import('shiki/langs/markdown.mjs'),
  properties: () => import('shiki/langs/properties.mjs'),
  proto: () => import('shiki/langs/proto.mjs'),
  shellscript: () => import('shiki/langs/shellscript.mjs'),
  sql: () => import('shiki/langs/sql.mjs'),
  svelte: () => import('shiki/langs/svelte.mjs'),
  terraform: () => import('shiki/langs/terraform.mjs'),
  toml: () => import('shiki/langs/toml.mjs'),
  tsx: () => import('shiki/langs/tsx.mjs'),
  typescript: () => import('shiki/langs/typescript.mjs'),
  vue: () => import('shiki/langs/vue.mjs'),
  xml: () => import('shiki/langs/xml.mjs'),
  yaml: () => import('shiki/langs/yaml.mjs'),
} satisfies Record<string, Grammar>;

export type Language = keyof typeof GRAMMARS;

const BY_NAME: Record<string, Language> = {
  codeowners: 'codeowners',
  containerfile: 'dockerfile',
  dockerfile: 'dockerfile',
  gnumakefile: 'makefile',
  makefile: 'makefile',
  jenkinsfile: 'groovy',
  'tsconfig.json': 'jsonc',
};

const BY_EXTENSION: Record<string, Language> = {
  bash: 'shellscript',
  cjs: 'javascript',
  css: 'css',
  cts: 'typescript',
  dockerfile: 'dockerfile',
  env: 'dotenv',
  go: 'go',
  gradle: 'groovy',
  groovy: 'groovy',
  hcl: 'hcl',
  htm: 'html',
  html: 'html',
  java: 'java',
  js: 'javascript',
  json: 'json',
  jsonc: 'jsonc',
  jsx: 'jsx',
  kt: 'kotlin',
  kts: 'kotlin',
  markdown: 'markdown',
  md: 'markdown',
  mjs: 'javascript',
  mk: 'makefile',
  mts: 'typescript',
  properties: 'properties',
  proto: 'proto',
  sh: 'shellscript',
  sql: 'sql',
  svelte: 'svelte',
  svg: 'xml',
  tf: 'terraform',
  tfvars: 'terraform',
  toml: 'toml',
  ts: 'typescript',
  tsx: 'tsx',
  vue: 'vue',
  xml: 'xml',
  xsd: 'xml',
  yaml: 'yaml',
  yml: 'yaml',
  zsh: 'shellscript',
};

/** The language a file is in, by its name; undefined for one there is no grammar for, which shows as plain text. */
export function languageOf(path: string): Language | undefined {
  const name = path.slice(path.lastIndexOf('/') + 1).toLowerCase();
  const own = (table: Record<string, Language>, key: string) => (Object.hasOwn(table, key) ? table[key] : undefined);
  // `Dockerfile.dev` and `api.Dockerfile` are Dockerfiles both.
  return (
    own(BY_NAME, name) ??
    (name.includes('.') ? own(BY_EXTENSION, name.slice(name.lastIndexOf('.') + 1)) : undefined) ??
    (/^(dockerfile|containerfile)\./.test(name) ? 'dockerfile' : undefined)
  );
}
