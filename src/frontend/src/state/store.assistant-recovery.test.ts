import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { useStore, type ChatMsg } from "./store";
import { agentEventQueues, agentEventQueueFailures } from "./assistantEvents";

const api = vi.hoisted(() => ({ start: vi.fn(), cancel: vi.fn(), approve: vi.fn() }));
vi.mock("../api/services", () => ({
  Workspace: {}, Settings: {}, Git: {}, LLM: {}, Agent: { Start: api.start, Cancel: api.cancel, ApproveIntent: api.approve },
  Db: {}, Watcher: {}, Jobs: {}, Artifacts: {}, BigFile: {}, SecretService: {}, Shell: {}, errMessage: (error: unknown) => String(error),
}));
const refresh = vi.fn();
function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}
function install(tool = "run_command") {
  const card: ChatMsg = { id: "tool", role: "tool", content: "", tool, runId: "run", callId: "call", approval: "approved" };
  useStore.setState({ ...useStore.getInitialState(), isOpen: true, workspaceTrusted: true, root: "root", workspaceInstanceId: 1,
    agentRunId: "run", chatStreaming: true, chat: [card], refreshWorkspaceFiles: refresh,
  }, true);
  return useStore.getState();
}
beforeEach(() => {
  vi.resetAllMocks();
  agentEventQueues.clear();
  agentEventQueueFailures.clear();
  api.cancel.mockResolvedValue(undefined);
});
afterEach(() => {
  useStore.getState().dismissStatus();
  useStore.setState(useStore.getInitialState(), true);
});

it("keeps the run busy during cancellation and labels unfinished tool work as possibly completed", async () => {
  const state = install();
  const cancellation = deferred<void>();
  api.cancel.mockReturnValue(cancellation.promise);
  state.cancelChat();
  expect(useStore.getState()).toMatchObject({ agentStopping: true, chatStreaming: true, agentRunId: "run" });
  expect(useStore.getState().chat[0].outcome).toBeUndefined();
  await state.sendAgent("another request");
  state.cancelChat();
  expect(api.start).not.toHaveBeenCalled();
  expect(api.cancel).toHaveBeenCalledTimes(1);
  cancellation.resolve();
  await vi.waitFor(() => expect(useStore.getState().chatStreaming).toBe(false));
  expect(useStore.getState().chat[0]).toMatchObject({ outcome: "canceled", stoppedMayHaveCompleted: true });
  expect(refresh).toHaveBeenCalledTimes(1);
});

it("retains stopped explanations and audit warnings without resending them in the next Agent request", async () => {
  const state = install();
  state.handleAgentEvent({ runId: "run", seq: 1, type: "assistant_text", text: "Synthetic work already performed." });
  state.handleAgentEvent({ runId: "run", seq: 2, type: "audit_warning", text: "Synthetic audit log unavailable." });
  state.cancelChat();
  await vi.waitFor(() => expect(useStore.getState().agentRunId).toBeNull());
  const retained = useStore.getState().chat.filter((message) => message.runId === "run" && message.role === "assistant");
  expect(retained.map((message) => message.content)).toEqual(["Synthetic work already performed.", "Synthetic audit log unavailable."]);
  expect(retained.every((message) => message.agentHistoryContext === "stopped" && !message.streaming)).toBe(true);
  expect(retained[1].error).toBe(true);
  api.start.mockResolvedValue("next-run");
  await useStore.getState().sendAgent("Continue after inspection.");
  const sent = JSON.stringify(api.start.mock.calls);
  expect(sent).toContain("Continue after inspection.");
  expect(sent).not.toContain("Synthetic work already performed.");
  expect(sent).not.toContain("Synthetic audit log unavailable.");
});

it("retains warning history on authoritative rollback and marks its context", () => {
  const state = install();
  state.handleAgentEvent({ runId: "run", seq: 1, type: "assistant_text", text: "Synthetic explanation." });
  state.handleAgentEvent({ runId: "run", seq: 2, type: "audit_warning", text: "Synthetic audit warning." });
  state.handleAgentEvent({ runId: "run", seq: 3, type: "error", text: "Run failed.", rolledBack: true });
  expect(useStore.getState().chat.find((message) => message.content === "Synthetic explanation.")).toMatchObject({ agentHistoryContext: "rolledBack" });
  expect(useStore.getState().chat.find((message) => message.content === "Synthetic audit warning.")).toMatchObject({ agentHistoryContext: "rolledBack", error: true });
});

it("marks an interrupted run's retained explanation uncertain until rollback is confirmed", () => {
  const state = install();
  state.handleAgentEvent({ runId: "run", seq: 1, type: "assistant_text", text: "Synthetic explanation." });
  state.handleAgentEvent({ runId: "run", seq: 2, type: "error", text: "Run interrupted.", canceled: true });
  expect(useStore.getState().chat.find((message) => message.content === "Synthetic explanation.")).toMatchObject({ agentHistoryContext: "interrupted", streaming: false });
});

it("does not unlock pending approvals while a run is stopping", async () => {
  const state = install();
  api.cancel.mockReturnValue(new Promise<void>(() => {}));
  useStore.setState({ chat: [{ ...state.chat[0], approval: "pending", intentDigest: "a".repeat(64), expiresAt: "2033-01-01T10:00:00Z" }] });
  state.cancelChat();
  expect(useStore.getState().chat[0].approval).toBe("denied");
  await state.approveAgent("call", true, "a".repeat(64));
  expect(api.approve).not.toHaveBeenCalled();
});

it("settles on an authoritative terminal event before Cancel returns without refreshing twice", async () => {
  const state = install("move_file");
  const cancellation = deferred<void>();
  api.cancel.mockReturnValue(cancellation.promise);
  state.cancelChat();
  state.handleAgentEvent({ runId: "run", seq: 1, type: "error", text: "Run cancelled.", canceled: true, rolledBack: true });
  expect(useStore.getState()).toMatchObject({ agentStopping: false, chatStreaming: false, agentRunId: null });
  expect(useStore.getState().chat[0]).toMatchObject({ outcome: "canceled", stoppedMayHaveCompleted: true });
  cancellation.resolve();
  await cancellation.promise;
  expect(refresh).toHaveBeenCalledTimes(1);
});

it("keeps an unconfirmed cancellation retryable instead of losing the active run", async () => {
  const state = install();
  api.cancel.mockRejectedValueOnce(new Error("transport failed"));
  state.cancelChat();
  await vi.waitFor(() => expect(useStore.getState().agentStopping).toBe(false));
  expect(useStore.getState()).toMatchObject({ chatStreaming: true, agentRunId: "run" });
  state.cancelChat();
  await vi.waitFor(() => expect(useStore.getState().chatStreaming).toBe(false));
  expect(api.cancel).toHaveBeenCalledTimes(2);
});

it("holds Stop across a pending Start reply and cancels its returned identity", async () => {
  install();
  useStore.setState({ chatStreaming: false, agentRunId: null, chat: [] });
  const start = deferred<string>();
  const cancellation = deferred<void>();
  api.start.mockReturnValue(start.promise);
  api.cancel.mockReturnValue(cancellation.promise);
  const sending = useStore.getState().sendAgent("first request");
  useStore.getState().cancelChat();
  expect(useStore.getState()).toMatchObject({ agentStarting: true, agentStopping: true, chatStreaming: true });
  await useStore.getState().sendAgent("second request");
  expect(api.start).toHaveBeenCalledTimes(1);
  start.resolve("late-run");
  await sending;
  expect(api.cancel).toHaveBeenCalledWith("late-run");
  expect(useStore.getState().chatStreaming).toBe(true);
  cancellation.resolve();
  await vi.waitFor(() => expect(useStore.getState().chatStreaming).toBe(false));
});

it.each(["csv_to_sql", "extract_dump_table", "dump_table_to_csv", "clean_sql_dump", "csv_select_columns", "csv_add_column", "split_dump", "create_artifact", "run_command"])("refreshes file views after approved %s even when its result is an error", (tool) => {
  const state = install(tool);
  state.handleAgentEvent({ runId: "run", seq: 1, type: "tool_result", tool, callId: "call", result: "failed after starting", outcome: "error" });
  expect(refresh).toHaveBeenCalledTimes(1);
});

it("does not refresh file views for a denied data tool that never ran", () => {
  const state = install("csv_to_sql");
  useStore.setState({ chat: [{ ...state.chat[0], approval: "denied" }] });
  state.handleAgentEvent({ runId: "run", seq: 1, type: "tool_result", tool: "csv_to_sql", callId: "call", result: "denied", outcome: "denied" });
  expect(refresh).not.toHaveBeenCalled();
});
