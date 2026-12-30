// Renderer-side queues, counters and generations that keep async store work ordered.
import { Git, type GitStatus } from "../api/services";
import { ExclusiveOperation } from "../lib/async/exclusiveOperation";
import { LatestRequest } from "../lib/async/latestRequest";

let uidCounter = 0;
export const uid = () => `m${++uidCounter}`;
let saveRequestTokenCounter = 0;
let closeAttemptTokenCounter = 0;
let tabInstanceIdCounter = 0;
let workspaceInstanceIdCounter = 0;

export const nextSaveRequestToken = () => ++saveRequestTokenCounter;
export const nextCloseAttemptToken = () => ++closeAttemptTokenCounter;
export const nextTabInstanceId = () => ++tabInstanceIdCounter;
export const nextWorkspaceInstanceId = () => ++workspaceInstanceIdCounter;

// Workspace.Open/Close mutate one process-global backend root. Keep those
// transitions ordered even when several UI intents overlap, and let queued
// intents check whether they are still the latest before touching the backend.
// This complements workspaceInstanceId, which protects renderer-side commits.
let workspaceTransitionQueue: Promise<void> = Promise.resolve();

export function enqueueWorkspaceTransition<T>(operation: () => Promise<T>): Promise<T> {
  const result = workspaceTransitionQueue.then(operation, operation);
  workspaceTransitionQueue = result.then(
    () => undefined,
    () => undefined,
  );
  return result;
}

let watchOperationQueue: Promise<void> = Promise.resolve();

export function enqueueWatchOperation<T>(operation: () => Promise<T>): Promise<T> {
  const result = watchOperationQueue.then(operation, operation);
  watchOperationQueue = result.then(
    () => undefined,
    () => undefined,
  );
  return result;
}

// Explorer mutations all target the same process-global workspace tree. Keep
// them ordered, reject queued intents whose file-tree generation is stale, and
// expose their affected paths to editor saves so a rename/delete cannot race a
// write to the old path.
let fileOperationQueue: Promise<void> = Promise.resolve();
export let workspaceFileStateGeneration = 0;
export let workspacePathStateGeneration = 0;
let pathMutationHistoryFloor = 0;
const pathMutationHistory: { generation: number; oldRel: string; newRel?: string }[] = [];
let fileMutationHistoryFloor = 0;
const fileMutationHistory: { generation: number; oldRel: string; newRel?: string }[] = [];
const activeFileMutationPaths = new Map<string, { workspaceInstanceId: number; rel: string; refs: number }>();
let directoryLoadAttemptCounter = 0;
export const latestDirectoryLoadAttempts = new Map<string, number>();
export const toolOperation = new ExclusiveOperation();
export const workspaceSearchRequests = new LatestRequest();
export const diagnosticsRequests = new LatestRequest();
export const fileIndexRequests = new LatestRequest();

export function stopWorkspaceScans() {
  workspaceSearchRequests.invalidate();
  diagnosticsRequests.invalidate();
  fileIndexRequests.invalidate();
  return { searching: false, loadingDiagnostics: false, loadingAllFiles: false };
}

export const jobsListRequests = new LatestRequest();
export const artifactListRequests = new LatestRequest();
export const auditLogRequests = new LatestRequest();

export function enqueueFileOperation<T>(operation: () => Promise<T>): Promise<T> {
  const result = fileOperationQueue.then(operation, operation);
  fileOperationQueue = result.then(
    () => undefined,
    () => undefined,
  );
  return result;
}

export function recordFileStateMutation(oldRel: string, newRel?: string): number {
  const pathGeneration = ++workspacePathStateGeneration;
  pathMutationHistory.push({ generation: pathGeneration, oldRel, newRel });
  if (pathMutationHistory.length > 256) pathMutationHistoryFloor = pathMutationHistory.shift()!.generation;
  return recordFileContentMutation(oldRel, newRel);
}

export function pathStructureChangedSince(generation: number, path: string): boolean {
  if (generation < pathMutationHistoryFloor) return true;
  return pathMutationHistory.some((mutation) => mutation.generation > generation &&
    (pathAtOrBelow(path, mutation.oldRel) || (!!mutation.newRel && pathAtOrBelow(path, mutation.newRel))));
}

export function recordFileContentMutation(oldRel: string, newRel?: string): number {
  const generation = ++workspaceFileStateGeneration;
  fileMutationHistory.push({ generation, oldRel, newRel });
  if (fileMutationHistory.length > 256) {
    fileMutationHistoryFloor = fileMutationHistory.shift()!.generation;
  }
  return generation;
}

export function pathChangedSince(generation: number, path: string): boolean {
  if (generation < fileMutationHistoryFloor) return true;
  return fileMutationHistory.some(
    (mutation) =>
      mutation.generation > generation &&
      (pathAtOrBelow(path, mutation.oldRel) || (!!mutation.newRel && pathAtOrBelow(path, mutation.newRel))),
  );
}

export function pathAtOrBelow(path: string, rel: string): boolean {
  return path === rel || path.startsWith(rel + "/");
}

function fileMutationKey(workspaceInstanceId: number, rel: string): string {
  return `${workspaceInstanceId}\0${rel}`;
}

export function claimFileMutationPath(workspaceInstanceId: number, rel: string): () => void {
  const key = fileMutationKey(workspaceInstanceId, rel);
  const existing = activeFileMutationPaths.get(key);
  if (existing) existing.refs++;
  else activeFileMutationPaths.set(key, { workspaceInstanceId, rel, refs: 1 });
  return () => {
    const current = activeFileMutationPaths.get(key);
    if (!current) return;
    if (--current.refs === 0) activeFileMutationPaths.delete(key);
  };
}

export function hasActiveFileMutation(workspaceInstanceId: number, path: string): boolean {
  for (const mutation of activeFileMutationPaths.values()) {
    if (mutation.workspaceInstanceId === workspaceInstanceId && pathAtOrBelow(path, mutation.rel)) return true;
  }
  return false;
}

export function claimDirectoryLoad(workspaceInstanceId: number, path: string): { key: string; attempt: number } {
  const key = `${workspaceInstanceId}\0${path}`;
  const attempt = ++directoryLoadAttemptCounter;
  latestDirectoryLoadAttempts.set(key, attempt);
  return { key, attempt };
}

export function invalidateDirectoryLoads(workspaceInstanceId: number, rel: string): void {
  const prefix = `${workspaceInstanceId}\0`;
  for (const key of latestDirectoryLoadAttempts.keys()) {
    if (key.startsWith(prefix) && pathAtOrBelow(key.slice(prefix.length), rel)) {
      latestDirectoryLoadAttempts.delete(key);
    }
  }
}

// Wails cancellation calls are promises in production, but keeping the call
// itself inside try/catch also makes synchronous bridge/version-skew failures
// observable and keeps test doubles from creating unhandled rejections.
export function invokeBestEffort(operation: () => unknown, onError: (error: unknown) => void): void {
  try {
    void Promise.resolve(operation()).catch(onError);
  } catch (error) {
    onError(error);
  }
}

// Git.Status and index mutations all observe one process-global repository
// root. Keep them in a single renderer queue so an older status read can never
// land after a newer mutation result. Workspace identity checks at execution
// and commit time prevent queued work from crossing a root transition.
let gitOperationQueue: Promise<void> = Promise.resolve();
let gitOperationAttemptCounter = 0;
export let latestGitOperationAttempt = 0;

export function claimGitOperation(): number {
  latestGitOperationAttempt = ++gitOperationAttemptCounter;
  return latestGitOperationAttempt;
}

export function enqueueGitOperation<T>(operation: () => Promise<T>): Promise<T> {
  const result = gitOperationQueue.then(operation, operation);
  gitOperationQueue = result.then(
    () => undefined,
    () => undefined,
  );
  return result;
}

export interface GitMutationOutcome<T> {
  result?: T;
  mutationError?: unknown;
  status?: GitStatus;
  refreshError?: unknown;
}

export async function mutateAndRefreshGit<T>(
  mutation: () => Promise<T>,
  fallbackStatus: (result: T) => GitStatus | null,
): Promise<GitMutationOutcome<T>> {
  const outcome: GitMutationOutcome<T> = {};
  let mutationSucceeded = false;
  try {
    outcome.result = await mutation();
    mutationSucceeded = true;
  } catch (error) {
    outcome.mutationError = error;
  }

  // A bridge rejection is ambiguous: the backend may have completed the index
  // change before delivery failed. Always re-read the repository, on success
  // and failure alike, before rendering another actionable snapshot.
  try {
    outcome.status = await Git.Status();
  } catch (error) {
    outcome.refreshError = error;
    if (mutationSucceeded) outcome.status = fallbackStatus(outcome.result as T) ?? undefined;
  }
  return outcome;
}

// Settings are persisted as one object, while several independent controls and
// RememberWorkspace can mutate it. Keep all renderer-originated settings
// mutations in one queue so out-of-order bridge dispatch cannot let an older
// whole-object save overwrite a newer one.
let settingsMutationQueue: Promise<void> = Promise.resolve();
let settingsMutationCounter = 0;
export let latestSettingsMutation = 0;

export function claimSettingsMutation(): number {
  latestSettingsMutation = ++settingsMutationCounter;
  return latestSettingsMutation;
}

export function enqueueSettingsMutation<T>(operation: () => Promise<T>): Promise<T> {
  const result = settingsMutationQueue.then(operation, operation);
  settingsMutationQueue = result.then(
    () => undefined,
    () => undefined,
  );
  return result;
}

// Serialize ordinary saves and encoding conversions through one queue per
// relative path. Besides complementing the backend's write lock, this lets a
// later save capture the revision returned by its predecessor instead of
// starting from an already-obsolete editor snapshot.
const tabSaveQueues = new Map<string, Promise<void>>();

export async function waitForTabSaves(workspaceInstanceId: number, rel: string): Promise<void> {
  const prefix = `${workspaceInstanceId}\0`;
  const pending: Promise<void>[] = [];
  for (const [key, tail] of tabSaveQueues) {
    if (key.startsWith(prefix) && pathAtOrBelow(key.slice(prefix.length), rel)) pending.push(tail);
  }
  if (pending.length) await Promise.all(pending);
}

export function enqueueTabSave<T>(workspaceInstanceId: number, path: string, operation: () => Promise<T>): Promise<T> {
  const queueKey = `${workspaceInstanceId}\0${path}`;
  const preceding = tabSaveQueues.get(queueKey);
  // Preserve ordinary save-at-click semantics for an idle path; only requests
  // that actually have a predecessor defer their snapshot capture.
  const result = preceding ? preceding.then(operation) : operation();
  // Queue tails never reject, so one unexpected failure cannot strand later
  // requests for the path. The caller still receives the original result.
  const tail = result.then(
    () => undefined,
    () => undefined,
  );
  tabSaveQueues.set(queueKey, tail);
  void tail.then(() => {
    if (tabSaveQueues.get(queueKey) === tail) tabSaveQueues.delete(queueKey);
  });
  return result;
}
