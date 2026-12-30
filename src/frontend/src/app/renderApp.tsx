import ReactDOM, { type Root } from "react-dom/client";
import App from "../App";
import RecoveryBoundary from "../components/RecoveryBoundary";
import { recordRendererDiagnostic, reportRendererFailure } from "./rendererDiagnostics";
import { prefersDark, resolveTheme, startupTheme } from "../lib/theme";
import { attachTerminalRenderer } from "../features/terminal/terminalAttachment";
import "../styles/tokens.css";
import "../styles/global.css";
import "../features/explorer/fileTree.css";
import "../features/editor/editor.css";
import "../app/welcome.css";
import "../features/git/sourceControl.css";
import "../features/assistant/toolCards.css";
import "../features/db/panel.css";
import "../features/table/grid.css";
import "../features/palette/palette.css";
import "../features/bigfile/viewer/rows.css";
import "../features/about/about.css";
import "../styles/workbench.css";
import "../styles/conversation.css";
import "../styles/dock.css";
import "../styles/editor-workflows.css";
import "../features/db/database.css";
import "../styles/splash.css";

export function renderApp(): Root {
  document.documentElement.dataset.theme = resolveTheme(startupTheme, prefersDark());
  // TerminalView shares this attachment promise and surfaces a failed handshake
  // if the user opens the dock. Other views initialize independently.
  void attachTerminalRenderer().catch(() => {});
  const host = document.getElementById("root");
  if (!host) throw new Error("Renderer host is missing.");
  const root = ReactDOM.createRoot(host, {
    onCaughtError: () => {}, // RecoveryBoundary records a fixed category.
    onUncaughtError: () => reportRendererFailure("NVR-RENDER"),
    onRecoverableError: () => recordRendererDiagnostic("NVR-RECOVERED"),
  });
  root.render(<RecoveryBoundary label="application"><App /></RecoveryBoundary>);
  return root;
}
