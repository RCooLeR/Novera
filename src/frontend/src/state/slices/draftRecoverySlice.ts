import type { StateCreator } from "zustand";
import { DraftRecovery, type RecoveryDraft } from "../../api/services";
import { languageForPath } from "../../lib/workspace/lang";
import { nextTabInstanceId } from "../operations";
import { baseName } from "../reconcile";
import type { State, Tab } from "../storeTypes";

const NO_DRAFTS: readonly RecoveryDraft[] = [];
const MAX_DRAFTS = 16;
const MAX_DRAFT_BYTES = 512 * 1024;
const MAX_SNAPSHOT_BYTES = 4 * 1024 * 1024;
const SNAPSHOT_INTERVAL_MS = 250;

function eligibleDraft(tab: Tab): boolean {
  return tab.kind === "file" && !tab.binary && !tab.tooLarge && (Boolean(tab.recovery) || tab.content !== tab.savedContent);
}

function permittedName(path: string): boolean {
  return !path.split(/[\\/]/).some((part) => {
    const name = part.toLowerCase().replace(/[. ]+$/, "");
    return /^(?:\.novera|\.git|\.hg|\.svn|\.ssh|\.aws|\.gnupg|\.kube|\.netrc|_netrc|\.npmrc|\.pypirc|\.git-credentials|\.envrc|id_rsa|id_dsa|id_ed25519|id_ecdsa)$/.test(name) ||
      /^(?:\.env|credentials|secrets|service-account)(?:\.|$)/.test(name) ||
      /\.(?:env|pem|key|p12|pfx|ppk|jks|kdbx)$|~\d/.test(name);
  });
}

function snapshotDrafts(state: State): { drafts: RecoveryDraft[]; capped: boolean } {
  const drafts: RecoveryDraft[] = [];
  const encoder = new TextEncoder();
  let totalBytes = 0;
  let capped = false;
  for (const tab of state.tabs) {
    if (!eligibleDraft(tab)) continue;
    const path = tab.recovery?.originalPath ?? tab.path;
    if (!permittedName(path) || !permittedName(state.root)) continue;
    const textBytes = tab.content.length > MAX_DRAFT_BYTES ? tab.content.length : encoder.encode(tab.content).length;
    const revision = tab.recovery?.revision ?? tab.revision;
    const encoding = tab.encoding ?? "";
    const bytes = textBytes + encoder.encode(path + revision + encoding).length;
    if (textBytes > MAX_DRAFT_BYTES || totalBytes + bytes > MAX_SNAPSHOT_BYTES || drafts.length === MAX_DRAFTS) {
      capped = true;
      continue;
    }
    totalBytes += bytes;
    drafts.push({ path, revision, encoding, content: tab.content, detached: Boolean(tab.recovery) });
  }
  return { drafts, capped };
}

export interface DraftRecoverySlice {
  draftRecoveryPending: readonly RecoveryDraft[];
  draftRecoveryWorking: boolean;
  draftRecoveryError: string | null;
  enableDraftRecovery: () => void;
  restoreDraftRecovery: () => void;
  discardDraftRecovery: () => Promise<void>;
}

export const createDraftRecoverySlice: StateCreator<State, [], [], DraftRecoverySlice> = (set, get, store) => {
  let enabled = false;
  let owner = 0;
  let lease: string | null = null;
  let sequence = 0;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let snapshotWarning = false;
  let attachedRoot: string | null = null;
  let writesInFlight = 0;
  let queuedWrite = false;
  let queuedClear = false;

  const flush = async (clearing = false) => {
    if (timer !== undefined) clearTimeout(timer);
    timer = undefined;
    const state = get();
    const requested = owner;
    if (!lease || state.workspaceTransitioning || state.draftRecoveryPending.length) return;
    if (writesInFlight >= (clearing ? 2 : 1)) {
      queuedWrite = true;
      queuedClear ||= clearing;
      return;
    }
    writesInFlight++;
    try {
      const { drafts, capped } = snapshotDrafts(state);
      const version = ++sequence;
      const accepted = await DraftRecovery.Store(lease, version, drafts);
      if (requested !== owner || version !== sequence) return;
      if ((capped || !accepted) && !snapshotWarning) {
        snapshotWarning = true;
        state.setStatus("Some text drafts are ineligible for in-memory recovery. Save those edits to keep them.", "info");
      }
    } catch {
      if (requested === owner && !snapshotWarning) {
        snapshotWarning = true;
        state.setStatus("In-memory draft recovery could not update. Save your edits to keep them.", "error");
      }
    } finally {
      if (requested === owner) {
        writesInFlight--;
        if (queuedWrite) {
          const clear = queuedClear;
          queuedWrite = false;
          queuedClear = false;
          void flush(clear);
        }
      }
    }
  };

  const attach = async (state: State) => {
    const request = ++owner;
    if (timer !== undefined) clearTimeout(timer);
    timer = undefined;
    lease = null;
    sequence = 0;
    writesInFlight = 0;
    queuedWrite = false;
    queuedClear = false;
    snapshotWarning = false;
    if (!state.isOpen || state.workspaceTransitioning) {
      if (state.draftRecoveryWorking) set({ draftRecoveryWorking: false });
      return;
    }
    set({ draftRecoveryWorking: true, draftRecoveryPending: NO_DRAFTS, draftRecoveryError: null });
    try {
      const result = await DraftRecovery.Begin(state.root);
      if (request !== owner) return;
      lease = result.lease;
      const drafts = result.drafts ?? NO_DRAFTS;
      const currentTabs = get().tabs;
      const pending = attachedRoot === state.root
        ? drafts.filter((draft) => !currentTabs.some((tab) => tab.kind === "file" && !tab.binary && !tab.tooLarge && (
          draft.detached
            ? tab.recovery?.originalPath === draft.path && tab.content === draft.content && tab.recovery.revision === draft.revision
            : !tab.recovery && tab.path === draft.path
        )))
        : drafts;
      attachedRoot = state.root;
      // Never send an empty initial editor snapshot while host drafts await
      // an explicit restore or discard decision.
      set({ draftRecoveryPending: pending, draftRecoveryWorking: false });
      if (!pending.length && (drafts.length || currentTabs.some(eligibleDraft))) void flush();
    } catch {
      if (request !== owner) return;
      set({ draftRecoveryWorking: false });
      get().setStatus("In-memory draft recovery is unavailable for this folder.", "error");
    }
  };

  store.subscribe((state, previous) => {
    if (!enabled) return;
    if (state.workspaceInstanceId !== previous.workspaceInstanceId || state.workspaceTransitioning !== previous.workspaceTransitioning ||
      state.root !== previous.root || state.isOpen !== previous.isOpen) {
      void attach(state);
      return;
    }
    if (!lease || state.draftRecoveryPending.length || state.tabs === previous.tabs) return;
    const drafts = state.tabs.filter(eligibleDraft);
    const previousDrafts = previous.tabs.filter(eligibleDraft);
    if (drafts.length === previousDrafts.length && drafts.every((draft, i) => draft === previousDrafts[i])) return;
    // Start clearing an acknowledged save/discard immediately. Edits use a
    // bounded cadence, including when a person types continuously.
    if (previousDrafts.some((old) => !drafts.some((draft) => draft.instanceId === old.instanceId && draft.revision === old.revision))) {
      void flush(true);
    } else if (timer === undefined) {
      timer = setTimeout(() => void flush(), SNAPSHOT_INTERVAL_MS);
    }
  });

  return {
    draftRecoveryPending: NO_DRAFTS,
    draftRecoveryWorking: false,
    draftRecoveryError: null,
    enableDraftRecovery: () => {
      if (enabled) return;
      enabled = true;
      void attach(get());
    },
    restoreDraftRecovery: () => {
      const state = get();
      if (!lease || state.draftRecoveryWorking || state.workspaceTransitioning || !state.draftRecoveryPending.length) return;
      const recovered: Tab[] = state.draftRecoveryPending.map((draft) => {
        const instanceId = nextTabInstanceId();
        return {
          instanceId, path: `/recovery/${instanceId}`, name: `${baseName(draft.path)} (recovered)`, kind: "file",
          language: languageForPath(draft.path), content: draft.content, savedContent: "", revision: "",
          binary: false, tooLarge: false, encoding: draft.encoding,
          recovery: { originalPath: draft.path, revision: draft.revision },
        };
      });
      set({ tabs: [...state.tabs, ...recovered], activePath: recovered[0].path, draftRecoveryPending: NO_DRAFTS, draftRecoveryError: null });
      state.showWorkspace();
    },
    discardDraftRecovery: async () => {
      const state = get();
      const request = owner;
      if (!lease || state.draftRecoveryWorking || state.workspaceTransitioning || !state.draftRecoveryPending.length) return;
      set({ draftRecoveryWorking: true, draftRecoveryError: null });
      try {
        const saved = await DraftRecovery.Store(lease, ++sequence, snapshotDrafts(state).drafts);
        if (!saved) throw new Error();
        if (request === owner) set({ draftRecoveryPending: NO_DRAFTS, draftRecoveryWorking: false });
      } catch {
        if (request === owner) set({ draftRecoveryWorking: false, draftRecoveryError: "Could not discard the recovery drafts. Try again." });
      }
    },
  };
};
