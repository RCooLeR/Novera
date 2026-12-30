import { installRendererDiagnostics } from "./app/rendererDiagnostics";
import { startRenderer } from "./app/rendererStartup";
import "./styles/rendererDiagnostics.css";

installRendererDiagnostics();
void startRenderer(async () => {
  const { renderApp } = await import("./app/renderApp");
  renderApp();
});
