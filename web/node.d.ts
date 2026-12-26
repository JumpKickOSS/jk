// What the build's scripts and the browser tests use of Node, whose types are a package that nothing
// else here needs.
declare module 'node:crypto' {
  interface Hash {
    update(data: string | Uint8Array): Hash;
    digest(encoding: 'hex' | 'base64'): string;
  }
  export function createHash(algorithm: 'sha256'): Hash;
}
declare module 'node:child_process' {
  export function execFile(
    file: string,
    args: string[],
    options: { cwd: string },
    done: (error: Error | null, stdout: string, stderr: string) => void,
  ): void;
}
declare module 'node:fs' {
  export function existsSync(path: string): boolean;
  export function readFileSync(path: string, encoding: 'utf8'): string;
  export function rmSync(path: string, options: { force: true }): void;
  export function writeFileSync(path: string, text: string): void;
}
declare module 'node:fs/promises' {
  export function mkdir(path: string): Promise<void>;
  export function mkdtemp(prefix: string): Promise<string>;
  export function readdir(path: string): Promise<string[]>;
  export function readFile(path: string | URL, encoding: 'utf8'): Promise<string>;
  export function rm(path: string, options: { recursive: true; force: true }): Promise<void>;
  export function writeFile(path: string, text: string): Promise<void>;
}
declare module 'node:os' {
  export function tmpdir(): string;
}
declare module 'node:path' {
  export function join(...parts: string[]): string;
}
declare module 'node:url' {
  export function fileURLToPath(url: URL): string;
}
declare const process: { env: Record<string, string | undefined>; platform: string };
