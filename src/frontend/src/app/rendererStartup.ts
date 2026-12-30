import { recordRendererDiagnostic, rendererDiagnosticLocation } from "./rendererDiagnostics";

export async function startRenderer(load: () => Promise<unknown>): Promise<void> {
  try {
    await load();
  } catch {
    recordRendererDiagnostic("NVR-STARTUP");
    const root = document.getElementById("root");
    if (!root) return;
    const fallback = document.createElement("section");
    fallback.className = "renderer-startup-failure";
    fallback.setAttribute("role", "alert");
    const title = document.createElement("h1");
    title.textContent = "Novera could not start";
    const detail = document.createElement("p");
    detail.textContent = `Restart Novera to try again. Error code: NVR-STARTUP. ${rendererDiagnosticLocation}`;
    fallback.append(title, detail);
    root.replaceChildren(fallback);
  }
}
