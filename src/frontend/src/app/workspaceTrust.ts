import { Events } from "@wailsio/runtime";
import { useEffect } from "react";
import { useStore } from "../state/store";

export function parseTrustResult(data: unknown) {
  const payload = Array.isArray(data) && data.length === 1 ? data[0] : data;
  if (!payload || typeof payload !== "object" || Array.isArray(payload)) return null;
  const { requestId, root, trusted } = payload as Record<string, unknown>;
  if (typeof requestId !== "string" || !requestId || typeof root !== "string" || !root || typeof trusted !== "boolean") {
    return null;
  }
  return { requestId, root, trusted };
}

// The host owns the decision and checks the folder identity again before
// opening a process. Renderer state only controls which actions are shown.
export function useWorkspaceTrust() {
  const requestId = useStore((s) => s.trustRequestId);
  const root = useStore((s) => s.root);
  const finish = useStore((s) => s.finishWorkspaceTrust);
  useEffect(() => {
    if (!requestId) return;
    const off = Events.On("app:workspace-trust-result", (event: { data: unknown }) => {
      const result = parseTrustResult(event.data);
      if (result) finish(result.requestId, result.root, result.trusted);
    });
    const failed = () => {
      if (useStore.getState().trustRequestId !== requestId) return;
      finish(requestId, root, false);
      useStore.getState().setStatus("Could not verify folder trust. Try again.", "error");
    };
    const timer = window.setTimeout(failed, 125_000);
    void Events.Emit("app:request-workspace-trust", { requestId, root }).catch(failed);
    return () => {
      window.clearTimeout(timer);
      off();
    };
  }, [finish, requestId, root]);
}
