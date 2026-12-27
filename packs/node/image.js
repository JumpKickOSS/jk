// Lays a built Node server out for a container image: <out>/deps holds the packages it needs and
// <out>/app the rest, both to land in /app. Run by node -e with: the build's output directory, <out>,
// the install root, a JSON spec (imageSpec in image.go), "--", npm's argv, "--", the install's argv.
"use strict";
const fs = require("fs"), path = require("path"), cp = require("child_process");
const [built, out, installRoot, specText, , ...rest] = process.argv.slice(1);
const spec = JSON.parse(specText);
const npm = rest.slice(0, rest.indexOf("--")), install = rest.slice(rest.indexOf("--") + 1);
const app = path.join(out, "app"), deps = path.join(out, "deps"), work = path.join(out, "work");

function fail(message) {
  console.error(message);
  process.exit(1);
}
const copy = (from, to) => fs.cpSync(from, to, { recursive: true, verbatimSymlinks: true });
const exists = (p) => fs.lstatSync(p, { throwIfNoEntry: false }) !== undefined;

// run starts a command; a single word is a batch file's line for the command interpreter (spawnWords).
function run(argv, cwd) {
  const batch = argv.length === 1;
  if (batch && !process.env.SystemRoot) fail("SystemRoot is not set, so cmd.exe is not found to run the install: " + argv[0]);
  if (batch) argv = [process.env.SystemRoot + "\\System32\\cmd.exe", ...argv];
  const r = cp.spawnSync(argv[0], argv.slice(1), { cwd, stdio: "inherit", windowsHide: true, windowsVerbatimArguments: batch });
  if (r.error) fail(argv[0] + ": " + r.error.message);
  if (r.status !== 0) process.exit(r.status || 1);
}

// moveModules puts the node_modules directory at rel of the application among the dependencies.
function moveModules(rel) {
  const from = path.join(app, rel);
  if (!exists(from)) return;
  fs.mkdirSync(path.dirname(path.join(deps, rel)), { recursive: true });
  fs.renameSync(from, path.join(deps, rel));
}

function* walk(dir) {
  for (const e of fs.readdirSync(dir, { withFileTypes: true })) {
    const p = path.join(dir, e.name);
    if (e.isDirectory()) yield* walk(p);
    else yield p;
  }
}

function next() {
  const tree = path.join(built, "standalone");
  if (!exists(tree)) fail("no " + spec.built + '/standalone in the build: output in next.config is not "standalone"');
  copy(tree, app);
  // In a workspace Next.js keeps the server at the member's path below the root it traced from.
  let at = "";
  if (!exists(path.join(app, "server.js"))) {
    const segs = process.cwd().split(path.sep);
    for (let i = 1; i < segs.length && !at; i++) {
      const rel = segs.slice(i).join("/");
      if (exists(path.join(app, rel, "server.js"))) at = rel;
    }
    if (!at) fail("no server.js in .next/standalone");
    fs.writeFileSync(path.join(app, "server.js"), "import(" + JSON.stringify("./" + at + "/server.js") + ");\n");
  }
  if (exists(path.join(built, "static"))) copy(path.join(built, "static"), path.join(app, at, ".next", "static"));
  if (exists("public")) copy("public", path.join(app, at, "public"));
  moveModules("node_modules");
  if (at) moveModules(path.join(at, "node_modules"));
}

function sveltekit() {
  copy(built, path.join(app, spec.rel, "build"));
  fs.copyFileSync("package.json", path.join(app, spec.rel, "package.json"));
  if (!install.length) return;
  // The install runs in a copy of what it reads, so the project's own node_modules stays.
  fs.mkdirSync(work, { recursive: true });
  const take = (rel) => {
    const from = path.join(installRoot, rel);
    if (!exists(from)) return;
    fs.mkdirSync(path.dirname(path.join(work, rel)), { recursive: true });
    fs.cpSync(from, path.join(work, rel), { recursive: true });
  };
  for (const f of spec.files) {
    if (f === "**/package.json") manifests("");
    else take(f.replace(/\/\*\*$/, ""));
  }
  function manifests(rel) {
    for (const e of fs.readdirSync(path.join(installRoot, rel), { withFileTypes: true })) {
      if (e.isDirectory() && e.name !== "node_modules" && e.name !== "target" && e.name[0] !== ".") manifests(path.join(rel, e.name));
      else if (e.name === "package.json") take(path.join(rel, e.name));
    }
  }
  run(install, work);
  for (const rel of new Set(["node_modules", path.join(spec.rel, "node_modules")])) {
    const from = path.join(work, rel);
    if (!exists(from)) continue;
    fs.mkdirSync(path.dirname(path.join(deps, rel)), { recursive: true });
    fs.renameSync(from, path.join(deps, rel));
  }
  for (const name of packages(path.join(deps, "node_modules"))) {
    const p = path.join(deps, "node_modules", name);
    if (fs.lstatSync(p).isSymbolicLink() && !path.resolve(path.dirname(p), fs.readlinkSync(p)).startsWith(path.resolve(deps)))
      fail(name + ": the server depends on a package outside node_modules (a workspace's or a file: one): make it a devDependency, which the build bundles");
  }
}

// packages are the names in a node_modules directory.
function packages(dir) {
  if (!exists(dir)) return [];
  return fs.readdirSync(dir).filter((n) => n[0] !== ".").flatMap((n) =>
    n[0] === "@" ? fs.readdirSync(path.join(dir, n)).map((s) => n + "/" + s) : [n]).sort();
}

// fits says whether a native module is one the image can load: ELF, of its architecture and C library.
function fits(file) {
  const b = fs.readFileSync(file);
  if (b.length < 20 || b.readUInt32BE(0) !== 0x7f454c46) return false;
  if (b.readUInt16LE(18) !== { x64: 62, arm64: 183 }[spec.arch]) return false;
  if (b.includes("libc.musl-")) return spec.libc === "musl";
  if (b.includes("ld-linux-") || b.includes("libc.so.6")) return spec.libc === "glibc";
  return true;
}

const manifestOf = (dir) => {
  try {
    return JSON.parse(fs.readFileSync(path.join(dir, "package.json"), "utf8"));
  } catch {
    return {};
  }
};

// packageOf is the installed package a file is of: the directory below the last node_modules.
function packageOf(file) {
  const segs = file.split(path.sep), i = segs.lastIndexOf("node_modules");
  if (i < 0) return null;
  const name = segs[i + 1][0] === "@" ? segs[i + 1] + "/" + segs[i + 2] : segs[i + 1];
  return { name, modules: segs.slice(0, i + 1).join(path.sep), dir: path.join(segs.slice(0, i + 1).join(path.sep), name) };
}

// nativeModules checks what was compiled: a package holds a module that fits the image, or is swapped
// for the one its owner names for the image's platform, or is refused by name.
function nativeModules() {
  const found = new Map(); // package dir -> { name, modules, dir, fits, file }
  for (const root of [deps, app]) {
    for (const f of walk(root)) {
      if (!f.endsWith(".node")) continue;
      const p = packageOf(f) || { name: path.relative(app, f), modules: null, dir: f };
      const seen = found.get(p.dir) || { ...p, fits: false };
      seen.fits ||= fits(f);
      found.set(p.dir, seen);
    }
  }
  const image = "linux/" + { x64: "amd64", arm64: "arm64" }[spec.arch] + (spec.libc === "musl" ? " (musl)" : "");
  for (const p of found.values()) {
    if (p.fits) continue;
    const owner = p.modules && packages(p.modules).find((n) => p.name in (manifestOf(path.join(p.modules, n)).optionalDependencies || {}));
    if (!owner) fail(p.name + ": its native module is not built for " + image + ", and it names no package that is. Install the project's packages on that platform, or do without it");
    swap(p, owner, image);
  }
  if (!spec.cross) return;
  // An install without scripts left what would have been compiled uncompiled.
  for (const f of walk(deps)) {
    if (path.basename(f) !== "binding.gyp") continue;
    const p = packageOf(f);
    if (p && path.dirname(f) === p.dir && !found.has(p.dir))
      fail(p.name + ": its native module is compiled when it is installed, which jk cannot do for " + image + " on this machine. Build the image on that platform, or do without it");
  }
}

// swap takes a package of another platform out and puts in those its owner names for the image's.
function swap(p, owner, image) {
  const wanted = manifestOf(path.join(p.modules, owner)).optionalDependencies;
  const dir = path.join(work, "swap");
  fs.rmSync(dir, { recursive: true, force: true });
  fs.mkdirSync(dir, { recursive: true });
  if (exists(path.join(installRoot, ".npmrc"))) fs.copyFileSync(path.join(installRoot, ".npmrc"), path.join(dir, ".npmrc"));
  fs.writeFileSync(path.join(dir, "package.json"), JSON.stringify({ name: "swap", version: "0.0.0", private: true, optionalDependencies: wanted }));
  run([...npm, "install", "--ignore-scripts", "--no-audit", "--no-fund", "--prefer-offline", "--os=linux", "--cpu=" + spec.arch, "--libc=" + spec.libc], dir);
  const got = packages(path.join(dir, "node_modules"));
  if (!got.some((n) => n in wanted)) fail(p.name + ": " + owner + " has no package for " + image);
  // What was fetched is what the lock names, where it names it.
  const locked = lockedIntegrity();
  const lock = JSON.parse(fs.readFileSync(path.join(dir, "package-lock.json"), "utf8")).packages || {};
  for (const n of got) {
    const { version, integrity } = lock["node_modules/" + n] || {};
    const want = locked[n + "@" + version];
    if (want && integrity && want !== integrity) fail(n + "@" + version + ": the registry's package is not the one package-lock.json names");
  }
  for (const n of Object.keys(wanted)) fs.rmSync(path.join(p.modules, n), { recursive: true, force: true });
  for (const n of got) {
    const to = path.join(p.modules, n);
    if (exists(to) && !(n in wanted) && manifestOf(to).version === manifestOf(path.join(dir, "node_modules", n)).version) continue;
    if (exists(to)) {
      if (!Object.keys(wanted).some((w) => w.split("/")[0] === n.split("/")[0] && n[0] === "@")) fail(n + ": " + owner + "'s package for " + image + " needs another version of it than the server has");
      fs.rmSync(to, { recursive: true, force: true });
    }
    fs.mkdirSync(path.dirname(to), { recursive: true });
    fs.renameSync(path.join(dir, "node_modules", n), to);
  }
  console.log(p.name + ": replaced by " + got.join(", ") + " for " + image);
}

function lockedIntegrity() {
  const out = {};
  try {
    const lock = JSON.parse(fs.readFileSync(path.join(installRoot, "package-lock.json"), "utf8"));
    for (const [at, e] of Object.entries(lock.packages || {})) {
      const i = at.lastIndexOf("node_modules/");
      if (i >= 0 && e.integrity) out[at.slice(i + 13) + "@" + e.version] = e.integrity;
    }
  } catch {
    // another manager's lock: npm checked the registry's own digest
  }
  return out;
}

fs.rmSync(out, { recursive: true, force: true });
for (const d of [app, deps]) fs.mkdirSync(d, { recursive: true });
if (spec.framework === "next") next();
else if (spec.framework === "sveltekit") sveltekit();
else {
  copy(built, app);
  moveModules(path.join("server", "node_modules"));
}
nativeModules();
fs.rmSync(work, { recursive: true, force: true });
