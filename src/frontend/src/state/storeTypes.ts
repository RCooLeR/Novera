// Public store types and the State union of all slices.
import type { SchemaResult, DumpSummary } from "../api/services";
import type { TaskSlice } from "./slices/taskSlice";
import type { TreeSlice } from "./slices/treeSlice";
import type { WorkspaceSlice } from "./slices/workspaceSlice";
import type { EditorSlice } from "./slices/editorSlice";
import type { DraftRecoverySlice } from "./slices/draftRecoverySlice";
import type { SaveSlice } from "./slices/saveSlice";
import type { ToolsSlice } from "./slices/toolsSlice";
import type { GitSlice } from "./slices/gitSlice";
import type { AssistantSlice } from "./slices/assistantSlice";
import type { AgentSlice } from "./slices/agentSlice";
import type { StreamSlice } from "./slices/streamSlice";
import type { SettingsSlice } from "./slices/settingsSlice";
import type { DbSlice } from "./slices/dbSlice";
import type { FileOpsSlice } from "./slices/fileOpsSlice";
import type { SearchSlice } from "./slices/searchSlice";
import type { ArtifactSlice } from "./slices/artifactSlice";
import type { UiSlice } from "./slices/uiSlice";
import type { LayoutSlice } from "./slices/layoutSlice";

// Result of a Tools-menu utility, shown in the ToolsModal.
export type ToolResult =
  | { kind: "schema"; title: string; rel: string; schema: SchemaResult }
  | { kind: "dump"; title: string; rel: string; dump: DumpSummary }
  | { kind: "sql"; title: string; rel: string; table: string; out: string; sql: string }
  | { kind: "error"; title: string; message: string };

export type ViewId = "tasks" | "explorer" | "search" | "git" | "db" | "artifacts";
export type StatusKind = "info" | "error" | "success";
export type TabKind = "file" | "diff" | "db" | "table";

// A save caller must be able to distinguish a confirmed write from a handled
// error. In particular, close flows may only discard the in-memory tab after a
// successful write of the snapshot they asked to save.
export type TabSaveResult =
  | { ok: true; outcome: "saved" | "unchanged"; submittedContent: string; warning?: string }
  | { ok: false; outcome: "failed" | "superseded" | "unavailable"; submittedContent?: string; message?: string };

export type ToolOutcome = "success" | "error" | "denied" | "timed_out" | "canceled" | "stale" | "skipped";

export interface ChatMsg {
  agent?: boolean;
  id: string;
  role: "user" | "assistant" | "tool";
  content: string;
  streaming?: boolean;
  error?: boolean;
  // tool messages (agent mode)
  tool?: string;
  args?: string;
  result?: string;
  outcome?: ToolOutcome;
  stoppedMayHaveCompleted?: boolean; // cancellation cannot undo a tool that already ran
  stoppedReceipt?: { workspaceInstanceId: number; seq: number };
  agentHistoryContext?: "stopped" | "rolledBack" | "interrupted";
  callId?: string;
  runId?: string;
  approval?: "pending" | "approved" | "denied";
  intent?: string;
  intentDigest?: string;
  expiresAt?: string;
  // continuePrompt messages are the "keep going at a step checkpoint?" cards
  // (content holds the step count); they reuse the approval flow.
  continuePrompt?: boolean;
}

export type PlanStatus = "todo" | "in_progress" | "done";
export interface PlanStep {
  title: string;
  status: PlanStatus;
}

export interface AgentEvent {
  taskId?: string;
  runId: string;
  seq?: number;
  type: string;
  canceled?: boolean;
  rolledBack?: boolean;
  text?: string;
  callId?: string;
  tool?: string;
  args?: string;
  intent?: string;
  intentDigest?: string;
  expiresAt?: string;
  result?: string;
  outcome?: ToolOutcome;
  plan?: PlanStep[];
}

export interface LLMConfig {
  provider: string;
  baseURL: string;
  model: string;
  apiKeyRef: string;
  requestTimeoutSec: number;
}

export interface AgentConfig {
  maxToolOutputChars: number;
  stepBatch: number;
  maxTotalSteps: number;
  historyWindowGroups: number;
  commandTimeoutSec: number;
}

export type LLMCredentialState = "missing" | "verified" | "quarantined" | "unavailable";

export interface FileMenu {
  x: number;
  y: number;
  rel: string;
  isDir: boolean;
  name: string;
}
export interface PendingFileOp {
  type: "newFile" | "newFolder" | "rename";
  targetRel: string; // parent dir for new ops; the entry itself for rename
  initial: string;
  title: string;
}
export interface PendingDelete {
  review: string;
  rel: string;
  name: string;
  isDir: boolean;
}

export interface Tab {
  instanceId: number; // stable identity across edits/reloads; never reused for a reopened tab
  path: string; // unique key — files use rel path; diffs use "diff:<rel>"
  name: string;
  kind: TabKind;
  language: string;
  // file tabs
  content: string;
  savedContent: string;
  revision: string;
  binary: boolean;
  tooLarge: boolean;
  forceLargeFileViewer?: boolean; // explicit CSV/TSV viewer choice survives refresh
  missingOnDisk?: boolean; // observed removal; recreating must use a create-only write
  largeFileSessionId?: string;
  largeFileRevision?: string;
  largeFileDirty?: boolean;
  encoding?: string; // detected on-disk encoding (utf-8, utf-16le, latin-1, …); save round-trips it
  staleOnDisk?: boolean; // changed on disk by another program
  staleRevision?: string; // exact external revision observed for explicit conflict overwrite
  sourceVersion?: number; // invalidates non-text views after a watcher event
  saveRequestToken?: number; // globally unique identity of the latest save started for this tab instance
  recovery?: { originalPath: string; revision: string }; // detached text uses Save As and never writes the original
  // diff tabs
  diffOld?: string;
  diffNew?: string;
  rel?: string;
  // db tabs
  connId?: string;
}

export interface Status {
  message: string;
  kind: StatusKind;
}

// The store state is the union of its slices (state/slices/*).
export type State = WorkspaceSlice &
  TreeSlice &
  EditorSlice &
  DraftRecoverySlice &
  SaveSlice &
  ToolsSlice &
  GitSlice &
  AssistantSlice &
  AgentSlice &
  StreamSlice &
  TaskSlice &
  SettingsSlice &
  DbSlice &
  FileOpsSlice &
  SearchSlice &
  LayoutSlice &
  ArtifactSlice &
  UiSlice;
