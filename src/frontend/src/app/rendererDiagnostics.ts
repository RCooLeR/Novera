export const MAX_RENDERER_DIAGNOSTICS = 32;
const categories = {
  "NVR-STARTUP": "startup",
  "NVR-ERROR": "global-error",
  "NVR-REJECTION": "unhandled-promise",
  "NVR-RENDER": "render",
  "NVR-RECOVERED": "recoverable-render",
} as const;
export type RendererDiagnosticCode = keyof typeof categories;
export interface RendererDiagnostic {
  timestamp: number;
  code: RendererDiagnosticCode;
  operation: typeof categories[RendererDiagnosticCode];
}
const diagnostics: RendererDiagnostic[] = [];
export const rendererDiagnosticLocation = "Diagnostics are kept only in this window's memory and cleared when it closes.";

// Accept fixed codes only. Error values, stacks, messages and event payloads
// never cross this boundary, even when a caller supplies an invalid code.
export function recordRendererDiagnostic(code: RendererDiagnosticCode): void {
  if (!Object.hasOwn(categories, code)) return;
  diagnostics.push({ timestamp: Date.now(), code, operation: categories[code] });
  if (diagnostics.length > MAX_RENDERER_DIAGNOSTICS) diagnostics.shift();
}
export function readRendererDiagnostics(): RendererDiagnostic[] {
  return diagnostics.map((entry) => ({ ...entry }));
}
export function clearRendererDiagnostics(): void {
  diagnostics.length = 0;
}

export function reportRendererFailure(code: RendererDiagnosticCode): void {
  recordRendererDiagnostic(code);
  if (!Object.hasOwn(categories, code)) return;
  let notice = document.getElementById("renderer-diagnostic-notice");
  if (!notice) {
    notice = document.createElement("section");
    notice.id = "renderer-diagnostic-notice";
    notice.className = "renderer-diagnostic-notice";
    notice.setAttribute("role", "alert");
    document.body.append(notice);
  }
  const title = document.createElement("strong");
  title.textContent = "Novera encountered an unexpected error.";
  const detail = document.createElement("p");
  detail.textContent = `Error code: ${code}. ${rendererDiagnosticLocation}`;
  const dismiss = document.createElement("button");
  dismiss.type = "button";
  dismiss.textContent = "Dismiss and clear diagnostics";
  dismiss.addEventListener("click", () => {
    clearRendererDiagnostics();
    notice?.remove();
  });
  notice.replaceChildren(title, detail, dismiss);
}

export function installRendererDiagnostics(): () => void {
  // Deliberately never inspect the ErrorEvent or rejection reason: those values
  // may contain credentials, workspace contents or complete service responses.
  const onError = (event: ErrorEvent) => {
    event.preventDefault();
    reportRendererFailure("NVR-ERROR");
  };
  const onRejection = (event: PromiseRejectionEvent) => {
    event.preventDefault();
    reportRendererFailure("NVR-REJECTION");
  };
  window.addEventListener("error", onError);
  window.addEventListener("unhandledrejection", onRejection);
  return () => {
    window.removeEventListener("error", onError);
    window.removeEventListener("unhandledrejection", onRejection);
  };
}
