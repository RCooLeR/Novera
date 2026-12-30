import { readFile, readdir, realpath } from "node:fs/promises";
import { createHash } from "node:crypto";
import { execFileSync } from "node:child_process";
import path from "node:path";
import { fileURLToPath } from "node:url";

export const frontendRoot = path.resolve(fileURLToPath(new URL("../", import.meta.url)));
export const noticeFilename = "THIRD-PARTY-NOTICES.txt";
export const inventoryFilename = "THIRD-PARTY-INVENTORY.json";
const noticeName = /(?:^|[._ -])(?:licen[sc]e|notice|copying|copyright|patents)(?:[._ -]|$)|third.?party.?notices/iu;
const excluded = new Set(["node_modules", ".git", "testdata", "tests", "test", "__tests__", "fixtures", "examples", "samples"]);
const sha256 = (text) => createHash("sha256").update(text).digest("hex");
const slash = (value) => value.split(path.sep).join("/");

export function parseJSONStream(source) {
  const values = [];
  let start = -1, depth = 0, quoted = false, escaped = false;
  for (let i = 0; i < source.length; i++) {
    const ch = source[i];
    if (quoted) {
      if (escaped) escaped = false;
      else if (ch === "\\") escaped = true;
      else if (ch === '"') quoted = false;
      continue;
    }
    if (ch === '"') quoted = true;
    else if (ch === "{") { if (depth++ === 0) start = i; }
    else if (ch === "}" && --depth === 0) values.push(JSON.parse(source.slice(start, i + 1)));
    else if (depth === 0 && !/\s/u.test(ch)) throw new Error("Unexpected Go inventory output");
  }
  if (depth || quoted) throw new Error("Incomplete Go inventory output");
  return values;
}

async function json(filename) { return JSON.parse(await readFile(filename, "utf8")); }
function sourceURL(repository, fallback) {
  const value = typeof repository === "string" ? repository : repository?.url;
  if (!value) return fallback;
  return value.replace(/^git\+/u, "").replace(/^git:\/\//u, "https://").replace(/\.git$/u, "");
}

export async function noticeFiles(root, directories = [root]) {
  const files = new Map();
  const visited = new Set();
  let count = 0;
  async function scan(dir, recursive) {
    const key = `${dir}:${recursive}`;
    if (visited.has(key)) return;
    visited.add(key);
    const entries = await readdir(dir, { withFileTypes: true });
    for (const entry of entries.sort((a, b) => a.name.localeCompare(b.name, "en"))) {
      if (++count > 100000) throw new Error("Dependency notice scan exceeded its file budget");
      const filename = path.join(dir, entry.name);
      if (entry.isDirectory() && recursive && !excluded.has(entry.name)) await scan(filename, true);
      else if (entry.isFile() && noticeName.test(entry.name)) {
        const data = await readFile(filename);
        if (data.length > 4 * 1024 * 1024) throw new Error("Dependency notice exceeds its byte budget");
        files.set(slash(path.relative(root, filename)), new TextDecoder("utf-8", { fatal: true }).decode(data).replace(/\r\n/g, "\n"));
      }
    }
  }
  await scan(root, false);
  for (const directory of [...new Set(directories)].sort()) {
    let ancestor = directory;
    while (ancestor !== root && ancestor.startsWith(root + path.sep)) {
      await scan(ancestor, false);
      ancestor = path.dirname(ancestor);
    }
    await scan(directory, true);
  }
  if (!files.size) throw new Error(`No local LICENSE/NOTICE text for ${path.basename(root)}`);
  return [...files].sort(([a], [b]) => a.localeCompare(b, "en")).map(([name, text]) => ({ name, text, sha256: sha256(text) }));
}

export async function npmComponents(root = frontendRoot, upstreamNotices = () => null) {
  const lock = await json(path.join(root, "package-lock.json"));
  const manifest = await json(path.join(root, "package.json"));
  const components = new Map();
  async function resolve(name, from) {
    let directory = from;
    while (directory.startsWith(root)) {
      const candidate = path.join(directory, "node_modules", name);
      try { await readFile(path.join(candidate, "package.json")); return candidate; } catch (error) {
        if (error.code !== "ENOENT") throw error;
      }
      if (directory === root) break;
      directory = path.dirname(directory);
    }
    throw new Error(`Production npm dependency ${name} is not installed`);
  }
  async function visit(name, from) {
    const directory = await resolve(name, from);
    const relative = slash(path.relative(root, directory));
    if (components.has(relative)) return;
    const pkg = await json(path.join(directory, "package.json"));
    const locked = lock.packages[relative];
    if (!locked || locked.version !== pkg.version || locked.dev === true) throw new Error(`Installed production version differs from lock: ${name}`);
    let notices;
    let licenseSource;
    try { notices = await noticeFiles(directory); } catch (error) {
      if (!error.message.startsWith("No local LICENSE/NOTICE")) throw error;
      const upstream = upstreamNotices(pkg.name, pkg.version);
      if (!upstream) throw error;
      notices = upstream.notices;
      licenseSource = upstream.source;
    }
    const component = {
      ecosystem: "npm", name: pkg.name, version: pkg.version,
      source: sourceURL(pkg.repository, `https://www.npmjs.com/package/${pkg.name}/v/${pkg.version}`),
      archive: locked.resolved ?? "", integrity: locked.integrity ?? "", license: pkg.license ?? "See notice texts",
      notices, ...(licenseSource ? { licenseSource } : {}),
    };
    components.set(relative, component);
    for (const dependency of Object.keys(pkg.dependencies ?? {}).sort()) await visit(dependency, directory);
    for (const dependency of Object.keys(pkg.optionalDependencies ?? {}).sort()) {
      if (Object.hasOwn(pkg.dependencies ?? {}, dependency)) continue;
      try { await visit(dependency, directory); } catch (error) {
        if (!error.message.includes("is not installed")) throw error;
      }
    }
  }
  for (const name of Object.keys(manifest.dependencies).sort()) await visit(name, root);
  return [...components.values()].sort((a, b) => `${a.name}@${a.version}`.localeCompare(`${b.name}@${b.version}`, "en"));
}

function go(args, cwd, extraEnv = {}) {
  return execFileSync("go", args, { cwd, env: { ...process.env, GOTOOLCHAIN: "local", GOPROXY: "off", GOSUMDB: "off", ...extraEnv },
    encoding: "utf8", maxBuffer: 64 * 1024 * 1024, timeout: 120000 });
}
function targets() {
  const result = new Set(["windows/amd64", "windows/arm64"]);
  const os = { win32: "windows", darwin: "darwin", linux: "linux" }[process.platform];
  const arch = { x64: "amd64", arm64: "arm64" }[process.arch];
  if (!os || !arch) throw new Error("Unsupported notice-generation host");
  result.add(`${os}/${arch}`);
  if (os === "darwin") { result.add("darwin/amd64"); result.add("darwin/arm64"); }
  return [...result].sort();
}

export async function goComponents(root = path.resolve(frontendRoot, "..")) {
  const environment = JSON.parse(go(["env", "-json", "GOROOT", "GOVERSION"], root));
  const runtimeRoot = await realpath(environment.GOROOT);
  const runtime = { ecosystem: "Go runtime", name: "Go", version: environment.GOVERSION,
    source: `https://go.googlesource.com/go/+/refs/tags/${environment.GOVERSION}`, notices: await noticeFiles(runtimeRoot, []), targets: targets() };
  const modules = new Map();
  const vendorDirs = new Set();
  for (const target of targets()) {
    const [GOOS, GOARCH] = target.split("/");
    const packages = parseJSONStream(go(["list", "-e", "-deps", "-mod=readonly", "-tags", "production", "-json=ImportPath,Dir,Standard,Module,Error", "."], root, { GOOS, GOARCH, CGO_ENABLED: GOOS === "windows" ? "0" : "1" }));
    for (const pkg of packages) {
      // A clean checkout has no embedded renderer yet. Package discovery must
      // work before Vite writes dist; no other dependency errors are ignored.
      if (pkg.Error && !(pkg.ImportPath === "novera" && /pattern .*frontend\/dist|frontend\/dist.*no matching files/u.test(pkg.Error.Err))) {
        throw new Error(`Go notice inventory failed for ${target}: ${pkg.ImportPath}: ${pkg.Error.Err}`);
      }
      if (pkg.Standard && pkg.Dir?.startsWith(path.join(runtimeRoot, "src", "vendor") + path.sep)) vendorDirs.add(pkg.Dir);
      if (!pkg.Module || pkg.Module.Main) continue;
      if (pkg.Module.Replace) throw new Error(`Review local/replaced module notices explicitly: ${pkg.Module.Path}`);
      const key = `${pkg.Module.Path}@${pkg.Module.Version}`;
      if (!modules.has(key)) modules.set(key, { module: pkg.Module, directories: new Set(), targets: new Set() });
      const item = modules.get(key);
      item.directories.add(pkg.Dir);
      item.targets.add(target);
    }
  }
  if (vendorDirs.size) runtime.notices = await noticeFiles(runtimeRoot, [...vendorDirs]);
  const components = [runtime];
  for (const [key, { module, directories, targets }] of [...modules].sort(([a], [b]) => a.localeCompare(b, "en"))) {
    let origin = {};
    try { origin = (await json(module.GoMod.replace(/\.mod$/u, ".info"))).Origin ?? {}; } catch { /* Version link remains available for older cache entries. */ }
    components.push({ ecosystem: "Go module", name: module.Path, version: module.Version,
      source: origin.URL ?? `https://pkg.go.dev/${key}`, revision: origin.Hash ?? "", checksum: module.Sum ?? "",
      targets: [...targets].sort(), notices: await noticeFiles(module.Dir, [...directories]) });
  }
  return components;
}

export async function generateNotices(root = frontendRoot) {
  const runtimeComponents = await goComponents(path.resolve(root, ".."));
  const npm = await npmComponents(root, (name, version) => {
    if (name !== "@wailsio/runtime") return null;
    const upstream = runtimeComponents.find((component) => component.name === "github.com/wailsapp/wails/v3" && component.version === "v" + version);
    const notice = upstream?.notices.find((item) => item.name === "LICENSE");
    return notice ? { source: `${upstream.name}@${upstream.version}/LICENSE`, notices: [notice] } : null;
  });
  const components = [...npm, ...runtimeComponents];
  const monaco = components.find((component) => component.name === "monaco-editor");
  if (!monaco?.notices.some((notice) => /ThirdPartyNotices/iu.test(notice.name))) throw new Error("Monaco bundled third-party notices are missing");
  const fontPath = "node_modules/monaco-editor/esm/vs/base/browser/ui/codicons/codicon/codicon.ttf";
  const font = await readFile(path.join(root, fontPath));
  const css = await readFile(path.join(root, fontPath.replace(/\.ttf$/u, ".css")), "utf8");
  const fontNotice = css.match(/^\/\*[\s\S]*?\*\//u)?.[0];
  if (!fontNotice) throw new Error("Codicon accompanying source attribution is missing");
  const asset = { name: "Codicon font", version: monaco.version, path: fontPath.replace(/^node_modules\//u, ""), sha256: sha256(font),
    source: monaco.source, notice: fontNotice };
  const sections = ["Novera third-party notices", "Generated from installed, locked production dependencies and local Go source caches. No license choice or distribution-rights determination is implied.",
    "Go target inventories include Windows amd64/arm64 (CGO disabled) and this build host. Bundled notices may describe further upstream components."];
  for (const component of components) {
    sections.push(`\n${"=".repeat(72)}\n${component.ecosystem}: ${component.name} ${component.version}\nSource: ${component.source}`);
    for (const key of ["archive", "integrity", "revision", "checksum", "licenseSource"]) if (component[key]) sections.push(`${key}: ${component[key]}`);
    if (component.targets) sections.push(`Targets: ${component.targets.join(", ")}`);
    for (const notice of component.notices) sections.push(`\n--- ${notice.name} ---\n${notice.text.trimEnd()}\n`);
  }
  sections.push(`\nBundled asset: ${asset.name} (monaco-editor ${asset.version})\nPath: ${asset.path}\nSHA-256: ${asset.sha256}\nSource: ${asset.source}\nAccompanying codicon.css attribution:\n${asset.notice}\nMonaco LICENSE and ThirdPartyNotices.txt are included above.`);
  const text = sections.join("\n") + "\n";
  if (Buffer.byteLength(text) > 16 * 1024 * 1024) throw new Error("Combined dependency notices exceed the display byte budget");
  const inventory = { version: 1, noticeSha256: sha256(text), assets: [asset], components: components.map(({ notices, ...component }) => ({ ...component,
    notices: notices.map(({ name, sha256 }) => ({ name, sha256 })) })) };
  return { text, inventory };
}
