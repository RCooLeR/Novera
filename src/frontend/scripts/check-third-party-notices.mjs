import { readFile } from "node:fs/promises";
import { createHash } from "node:crypto";
import { execFileSync } from "node:child_process";
import path from "node:path";
import { frontendRoot, noticeFilename, inventoryFilename, generateNotices } from "./third-party-notices.mjs";

export async function verifyNotices(directory, binary) {
  const text = await readFile(path.join(directory, noticeFilename), "utf8");
  const inventory = JSON.parse(await readFile(path.join(directory, inventoryFilename), "utf8"));
  const hash = createHash("sha256").update(text).digest("hex");
  if (inventory.version !== 1 || inventory.noticeSha256 !== hash) throw new Error("Notice text does not match its generated inventory");
  for (const component of inventory.components) {
    if (!component.version || !component.source || !component.notices?.length) throw new Error("Incomplete third-party notice entry");
  }
  for (const name of ["monaco-editor", "react", "dompurify"]) {
    if (!inventory.components.some((component) => component.ecosystem === "npm" && component.name === name)) throw new Error(`Missing production notice ${name}`);
  }
  if (!inventory.assets.some((asset) => asset.name === "Codicon font" && asset.sha256 && asset.notice)) throw new Error("Missing bundled Codicon attribution");
  for (const target of ["windows/amd64", "windows/arm64"]) {
    if (!inventory.components.some((component) => component.ecosystem === "Go module" && component.targets.includes(target))) throw new Error(`Missing Go inventory ${target}`);
  }
  if (binary) {
    const build = execFileSync("go", ["version", "-m", path.resolve(binary)], { encoding: "utf8", timeout: 30000 });
    const runtime = inventory.components.find((component) => component.ecosystem === "Go runtime");
    if (!build.split("\n")[0].endsWith(runtime.version)) throw new Error("Binary Go runtime differs from embedded notice inventory");
    for (const line of build.split("\n")) {
      const match = line.match(/^\s*dep\s+(\S+)\s+(\S+)/u);
      if (match && !inventory.components.some((component) => component.ecosystem === "Go module" && component.name === match[1] && component.version === match[2])) {
        throw new Error(`Binary dependency missing from notices: ${match[1]} ${match[2]}`);
      }
    }
  }
  return inventory;
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) {
  if (process.argv.includes("--generate-check")) {
    const { inventory } = await generateNotices();
    console.log(`Local notice generation verified: ${inventory.components.length} components`);
  } else {
    await verifyNotices(path.join(frontendRoot, "dist"), process.argv[2]);
    console.log("Embedded dependency notices verified");
  }
}
