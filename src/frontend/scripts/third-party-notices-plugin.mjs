import { generateNotices, noticeFilename, inventoryFilename } from "./third-party-notices.mjs";

export function thirdPartyNotices() {
  const virtualId = "virtual:novera-notices";
  const resolvedId = "\0" + virtualId;
  let serving = false;
  let generated;
  const load = () => generated ??= generateNotices();
  return {
    name: "novera-third-party-notices",
    configResolved(config) { serving = config.command === "serve"; },
    resolveId(id) { if (id === virtualId) return resolvedId; },
    async load(id) {
      if (id !== resolvedId) return;
      if (serving) return 'export default "/__novera_third_party_notices.txt";';
      const { text, inventory } = await load();
      const asset = this.emitFile({ type: "asset", fileName: noticeFilename, source: text });
      this.emitFile({ type: "asset", fileName: inventoryFilename, source: JSON.stringify(inventory, null, 2) + "\n" });
      return `export default import.meta.ROLLUP_FILE_URL_${asset};`;
    },
    async generateBundle(_options, bundle) {
      const { inventory } = await load();
      const known = new Set(inventory.components.filter((component) => component.ecosystem === "npm").map((component) => component.name));
      for (const output of Object.values(bundle)) {
        if (output.type !== "chunk") continue;
        for (const id of Object.keys(output.modules)) {
          const matches = [...id.replace(/\\/g, "/").matchAll(/\/node_modules\/((?:@[^/]+\/)?[^/]+)/g)];
          const name = matches.at(-1)?.[1];
          if (name && !known.has(name)) throw new Error(`Bundled npm dependency has no generated notice: ${name}`);
        }
      }
    },
    configureServer(server) {
      server.middlewares.use("/__novera_third_party_notices.txt", async (_request, response) => {
        try {
          const { text } = await load();
          response.setHeader("Content-Type", "text/plain; charset=utf-8");
          response.end(text);
        } catch {
          response.statusCode = 503;
          response.end("Dependency notices are unavailable. Populate the pinned Go module cache and npm dependencies, then restart the development server.");
        }
      });
    },
  };
}
