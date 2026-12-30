import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it, vi } from "vitest";
import type { ChatMsg } from "../../state/storeTypes";
import AssistantPanel from "./AssistantPanel";

const state = vi.hoisted(() => ({
  chat: [] as ChatMsg[], chatStreaming: false, settingsError: "", agentMode: true,
  agentPlan: [], workspaceTrusted: true, conversationResetting: false,
  taskSwitching: false, taskId: "synthetic", chatDraft: "", setStatus: vi.fn(),
}));
vi.mock("../../state/store", () => ({ useStore: (select: (value: typeof state) => unknown) => select(state) }));
vi.mock("./ConversationComposer", () => ({ default: () => null }));
vi.mock("./ToolCard", () => ({ ToolCard: () => null, ContinueCard: () => null }));
vi.mock("../../components/TrustPrompt", () => ({ default: () => null }));

it("shows retained assistant and audit text with explicit stopped and uncertain transcript context", () => {
  state.chat = [
    { id: "text", role: "assistant", content: "Synthetic completed-work explanation.", runId: "run", agentHistoryContext: "stopped" },
    { id: "audit", role: "assistant", content: "Synthetic audit warning.", runId: "run", error: true, agentHistoryContext: "stopped" },
    { id: "interrupted", role: "assistant", content: "Synthetic interrupted explanation.", runId: "other", agentHistoryContext: "interrupted" },
  ];
  const markup = renderToStaticMarkup(createElement(AssistantPanel, { visible: true, singlePane: false }));
  expect(markup).toContain("Synthetic completed-work explanation.");
  expect(markup).toContain("Synthetic audit warning.");
  expect(markup).toContain("not included in later requests");
  expect(markup).toContain("Completed changes may remain.");
  expect(markup).toContain("transcript status is uncertain");
  expect(markup.match(/role="note"/g)).toHaveLength(3);
});
