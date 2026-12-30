import { readFileSync } from "node:fs";
import { thirdPartyNotices } from "./scripts/third-party-notices-plugin.mjs";
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import wails from "@wailsio/runtime/plugins/vite";
import { cspForVite } from "./src/lib/security/cspPolicy.ts";
import { checkMonacoSanitizer, resolveMonacoSanitizer } from "./scripts/monaco-sanitizer.ts";

// https://vitejs.dev/config/
export default defineConfig(({ command, mode }) => {
  const csp = cspForVite(command, mode);
  return {
    optimizeDeps: { rolldownOptions: { plugins: [resolveMonacoSanitizer()] } },
    plugins: [
      thirdPartyNotices(),
      resolveMonacoSanitizer(),
      checkMonacoSanitizer(),
      {
        name: "novera-renderer-csp",
        transformIndexHtml(html) {
          if (!html.includes("__NOVERA_CSP__")) {
            throw new Error("index.html is missing the Novera CSP placeholder");
          }
          return html.replace("__NOVERA_CSP__", csp);
        },
      },
      {
        name: "novera-desktop-assets",
        apply: "build",
        buildStart() {
          // The entire dist tree is embedded in the desktop executable.
          // Ship only the public artwork used by the renderer.
          for (const fileName of ["novera-logo.png", "novera-loader-logo.png", "novera-loader-bg.jpg"]) {
            const source = readFileSync(new URL("./public/" + fileName, import.meta.url));
            this.emitFile({ type: "asset", fileName, source });
          }
        },
      },
      react(),
      wails("./bindings"),
    ],
    build: {
      // WebView2 on Windows 11 tracks recent Chromium, so target modern output.
      target: "es2022",
      // No source maps in the shipped binary (smaller, and the embed is internal).
      sourcemap: false,
      // EditorPane and TerminalView are dynamic imports. Let Rolldown preserve
      // those natural boundaries: assigning their packages to manual chunks
      // pulled shared React exports into the editor chunk and made it eager.
      manifest: true,
      copyPublicDir: false,
    },
  };
});
