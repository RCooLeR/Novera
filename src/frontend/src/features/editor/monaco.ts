// Monaco bootstrap: bundle the workers (offline desktop — no CDN), register
// both Daylight themes, and point @monaco-editor/react at this
// local instance via loader.config so it never fetches Monaco from the network.
import * as monaco from "monaco-editor";
import { loader } from "@monaco-editor/react";
import { errMessage, Shell } from "../../api/services";
import { useStore } from "../../state/store";
import { monacoThemes } from "./monacoThemes";

// Monaco 0.56 exposes worker entry points through package exports. Import the
// public subpaths so Vite/Rolldown does not depend on the package's disk layout.
import editorWorker from "monaco-editor/editor/editor.worker.js?worker";
import jsonWorker from "monaco-editor/language/json/json.worker.js?worker";
import cssWorker from "monaco-editor/language/css/css.worker.js?worker";
import htmlWorker from "monaco-editor/language/html/html.worker.js?worker";
import tsWorker from "monaco-editor/language/typescript/ts.worker.js?worker";

(self as unknown as { MonacoEnvironment: monaco.Environment }).MonacoEnvironment = {
  getWorker(_workerId: string, label: string) {
    switch (label) {
      case "json":
        return new jsonWorker();
      case "css":
      case "scss":
      case "less":
        return new cssWorker();
      case "html":
      case "handlebars":
      case "razor":
        return new htmlWorker();
      case "typescript":
      case "javascript":
        return new tsWorker();
      default:
        return new editorWorker();
    }
  },
};

for (const [theme, data] of Object.entries(monacoThemes)) {
  monaco.editor.defineTheme(`novera-${theme}`, data);
}

monaco.editor.registerLinkOpener({
  async open(resource) {
    if (resource.scheme === "file" && monaco.editor.getModel(resource)) return false;
    if (!["http", "https", "mailto"].includes(resource.scheme.toLowerCase())) return true;
    const target = resource.toString(true);
    if (resource.authority.includes("@")) return true;
    try {
      await Shell.OpenExternal(target);
    } catch (error) {
      useStore.getState().setStatus(errMessage(error), "error");
    }
    return true;
  },
});

// This editor opens individual documents without a TypeScript project graph.
// Keep syntax markers while suppressing semantic errors from unresolved imports.
for (const defaults of [monaco.typescript.typescriptDefaults, monaco.typescript.javascriptDefaults]) {
  defaults.setDiagnosticsOptions({ noSemanticValidation: true, noSuggestionDiagnostics: true });
  defaults.setCompilerOptions({ ...defaults.getCompilerOptions(), jsx: monaco.typescript.JsxEmit.Preserve });
}

loader.config({ monaco });

export { monaco };
