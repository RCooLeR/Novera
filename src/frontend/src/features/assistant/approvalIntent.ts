import type { ChatMsg } from "../../state/storeTypes";

export const APPROVAL_INTENT_PAGE_CHARS = 4_000;

export function formatApprovalIntent(raw: string): string {
  // The backend already emits deterministic, indented canonical JSON. Keep it
  // byte-for-byte so the displayed text is exactly what its SHA-256 covers.
  return raw;
}

export function approvalIntentPages(raw: string, pageChars = APPROVAL_INTENT_PAGE_CHARS): string[] {
  const formatted = formatApprovalIntent(raw);
  const size = Math.max(1, Math.floor(pageChars));
  if (formatted.length === 0) return [""];
  const pages: string[] = [];
  for (let offset = 0; offset < formatted.length;) {
    let end = Math.min(formatted.length, offset + size);
    if (end < formatted.length && /[\uD800-\uDBFF]/u.test(formatted[end - 1])) end++;
    pages.push(formatted.slice(offset, end));
    offset = end;
  }
  return pages;
}

// Show directional controls, zero-width characters and non-printing bytes
// explicitly, but retain line breaks and tabs in editable text and patches.
export function visibleApprovalText(value: string): string {
  return value.replace(/[\p{Cc}\p{Cf}\p{Zl}\p{Zp}\p{Default_Ignorable_Code_Point}\p{Zs}\u2800]/gu, (character) => {
    if (character === " " || character === "\n" || character === "\t") return character;
    return "⟦U+" + character.codePointAt(0)!.toString(16).toUpperCase().padStart(4, "0") + "⟧";
  });
}

function record(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

interface ApprovalField {
  label: string;
  value: string;
}

function actionFields(tool: string, args: Record<string, unknown>): ApprovalField[] {
  const fields: ApprovalField[] = [];
  const add = (key: string, label: string) => {
    const value = args[key];
    if (value !== undefined) fields.push({ label, value: typeof value === "string" ? value : JSON.stringify(value, null, 2) });
  };
  switch (tool) {
    case "write_file":
    case "append_file":
      add("content", tool === "write_file" ? "New contents" : "Text to append");
      break;
    case "apply_edit":
      add("oldText", "Remove");
      add("newText", "Insert");
      break;
    case "apply_patch":
      add("patch", "Patch");
      break;
    case "copy_file":
    case "move_file":
      add("from", "Source");
      add("to", "Destination");
      break;
    case "http_request":
      add("headers", "Request headers");
      add("body", "Request body");
      break;
    case "db_query":
      add("connectionId", "Connection");
      add("sql", "SQL");
      break;
    case "db_list_tables":
      add("connectionId", "Connection");
      break;
    case "create_artifact":
      add("title", "Title");
      add("content", "Content");
      break;
  }
  return fields;
}

export function approvalReview(msg: ChatMsg) {
  if (!msg.intent || !msg.intentDigest || !/^[a-f0-9]{64}$/u.test(msg.intentDigest) ||
      !msg.runId || !msg.callId || !msg.tool || !msg.expiresAt) return null;
  try {
    const intent: unknown = JSON.parse(msg.intent);
    if (!record(intent) || intent.version !== 1 || intent.runId !== msg.runId || intent.callId !== msg.callId ||
        intent.tool !== msg.tool || intent.expiresAt !== msg.expiresAt || !Number.isFinite(Date.parse(msg.expiresAt)) ||
        typeof intent.workspaceRoot !== "string" || !intent.workspaceRoot || !record(intent.args)) return null;
    const fields: ApprovalField[] = [{ label: "Workspace", value: intent.workspaceRoot }];
    if (intent.resources !== undefined) {
      if (!Array.isArray(intent.resources)) return null;
      for (const resource of intent.resources) {
        if (!record(resource) || typeof resource.path !== "string" || typeof resource.state !== "string") return null;
        fields.push({ label: "File · " + resource.state, value: resource.path });
        if (typeof resource.linkTarget === "string") fields.push({ label: "Link target", value: resource.linkTarget });
      }
    }
    if (intent.database !== undefined) {
      const database = intent.database;
      if (!record(database) || typeof database.name !== "string" || typeof database.kind !== "string" ||
        (database.rowLimit !== undefined && (typeof database.rowLimit !== "number" ||
          !Number.isSafeInteger(database.rowLimit) || database.rowLimit < 1))) return null;
      fields.push({ label: "Database", value: database.name }, { label: "Database type", value: database.kind });
      if (database.rowLimit !== undefined) fields.push({ label: "Row limit", value: String(database.rowLimit) });
    }
    if (typeof intent.rollback === "string") fields.push({ label: "Undo", value: intent.rollback });
    fields.push(...actionFields(msg.tool, intent.args));
    return { args: JSON.stringify(intent.args), fields, expiresAt: Date.parse(msg.expiresAt) };
  } catch {
    return null;
  }
}
