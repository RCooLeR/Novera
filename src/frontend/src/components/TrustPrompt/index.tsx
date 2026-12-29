import { ShieldCheck } from "lucide-react";
import { useStore } from "../../state/store";

export default function TrustPrompt({ feature }: { feature: "Git" | "Terminal" | "Agent" }) {
  const requestTrust = useStore((s) => s.requestWorkspaceTrust);
  const waiting = useStore((s) => !!s.trustRequestId || s.workspaceTransitioning);
  return (
    <div className="trust-prompt">
      <strong>{feature} needs folder trust</strong>
      <p>You can browse and edit files in restricted mode. Trust enables Git, the terminal and Agent for this session.</p>
      <button className="btn" disabled={waiting} onClick={requestTrust}>
        <ShieldCheck size={15} aria-hidden="true" /> {waiting ? "Waiting…" : "Review folder"}
      </button>
    </div>
  );
}
