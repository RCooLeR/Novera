import test from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, mkdir, writeFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { parseJSONStream, noticeFiles, npmComponents } from "./third-party-notices.mjs";
import { createHash } from "node:crypto";
import { verifyNotices } from "./check-third-party-notices.mjs";
import { thirdPartyNotices } from "./third-party-notices-plugin.mjs";

async function fixture(t) {
  const root = await mkdtemp(path.join(tmpdir(), "novera-notices-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  return root;
}
async function put(root, name, content) {
  const filename = path.join(root, name);
  await mkdir(path.dirname(filename), { recursive: true });
  await writeFile(filename, typeof content === "object" ? JSON.stringify(content) : content);
}
test("Go JSON stream preserves quoted braces and rejects truncation", () => {
  assert.deepEqual(parseJSONStream('{"name":"{test}"}\n{"version":2}'), [{ name: "{test}" }, { version: 2 }]);
  assert.throws(() => parseJSONStream('{"name":'), /Incomplete/);
  assert.throws(() => parseJSONStream('warning'), /Unexpected/);
});
test("collects nested upstream notices, normalizes newlines and excludes fixtures", async (t) => {
  const root = await fixture(t);
  await put(root, "LICENSE", "root\r\nnotice");
  await put(root, "bundled/library/NOTICE.txt", "upstream");
  await put(root, "node_modules/ignored/LICENSE", "excluded");
  await put(root, "examples/LICENSE", "excluded");
  const notices = await noticeFiles(root);
  assert.deepEqual(notices.map((notice) => notice.name), ["bundled/library/NOTICE.txt", "LICENSE"]);
  assert.equal(notices[1].text, "root\nnotice");
  assert.match(notices[0].sha256, /^[a-f0-9]{64}$/);
});
test("missing license text fails closed", async (t) => {
  await assert.rejects(noticeFiles(await fixture(t)), /No local LICENSE/);
});
test("production closure uses exact locked versions and full local text", async (t) => {
  const root = await fixture(t);
  await put(root, "package.json", { dependencies: { library: "1.0.0" }, devDependencies: { dev: "2.0.0" } });
  const lock = { packages: { "node_modules/library": { version: "1.0.0" }, "node_modules/child": { version: "2.0.0" } } };
  await put(root, "package-lock.json", lock);
  await put(root, "node_modules/library/package.json", { name: "library", version: "1.0.0", dependencies: { child: "2.0.0" } });
  await put(root, "node_modules/library/LICENSE", "library terms");
  await put(root, "node_modules/child/package.json", { name: "child", version: "2.0.0" });
  await put(root, "node_modules/child/LICENSE", "child terms");
  const components = await npmComponents(root);
  assert.deepEqual(components.map((component) => component.name), ["child", "library"]);
  assert.equal(components[1].notices[0].text, "library terms");
  lock.packages["node_modules/library"].version = "9.0.0";
  await put(root, "package-lock.json", lock);
  await assert.rejects(npmComponents(root), /differs from lock/);
});
test("development virtual module is lazy and needs no Go cache", async () => {
  const plugin = thirdPartyNotices();
  plugin.configResolved({ command: "serve" });
  assert.equal(plugin.resolveId("unrelated"), undefined);
  assert.equal(await plugin.load(plugin.resolveId("virtual:novera-notices")), 'export default "/__novera_third_party_notices.txt";');
});

test("packaging verification rejects notice/inventory tampering", async (t) => {
  const root = await fixture(t);
  const text = "Original bundled notices";
  const component = { version: "1", source: "https://example.invalid/source", notices: [{ name: "LICENSE", sha256: "fixture" }] };
  const inventory = { version: 1, noticeSha256: createHash("sha256").update(text).digest("hex"),
    assets: [{ name: "Codicon font", sha256: "fixture", notice: "attribution" }],
    components: [...["react", "monaco-editor", "dompurify"].map((name) => ({ ...component, name, ecosystem: "npm" })),
      { ...component, name: "fixture", ecosystem: "Go module", targets: ["windows/amd64", "windows/arm64"] }] };
  await put(root, "THIRD-PARTY-NOTICES.txt", text);
  await put(root, "THIRD-PARTY-INVENTORY.json", inventory);
  await verifyNotices(root);
  await put(root, "THIRD-PARTY-NOTICES.txt", "modified");
  await assert.rejects(verifyNotices(root), /does not match/);
});
