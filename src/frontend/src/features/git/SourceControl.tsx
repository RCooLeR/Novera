import { useEffect, useMemo, useState } from "react";
import { Check, Folder, List, ListPlus, ListTree, Minus, Plus, RefreshCw } from "lucide-react";
import { useStore } from "../../state/store";
import type { GitFileChange } from "../../api/services";

function baseName(p: string): string {
  const parts = p.split("/").filter(Boolean);
  return parts[parts.length - 1] || p;
}
function dirName(p: string): string {
  const i = p.replace(/\/$/, "").lastIndexOf("/");
  return i > 0 ? p.slice(0, i) : "";
}
function summaryColor(summary: string): string {
  switch (summary) {
    case "modified":
      return "var(--git-modified)";
    case "added":
    case "untracked":
      return "var(--git-added)";
    case "deleted":
      return "var(--git-deleted)";
    case "renamed":
      return "var(--purple)";
    case "conflicted":
      return "var(--red)";
    default:
      return "var(--text-muted)";
  }
}
function badge(summary: string): string {
  switch (summary) {
    case "modified":
      return "M";
    case "added":
      return "A";
    case "untracked":
      return "U";
    case "deleted":
      return "D";
    case "renamed":
      return "R";
    case "conflicted":
      return "!";
    default:
      return "•";
  }
}

interface TNode {
  name: string;
  path: string;
  change?: GitFileChange;
  children: Map<string, TNode>;
}
type FlatRow = { name: string; path: string; depth: number; change?: GitFileChange };

function buildTree(changes: GitFileChange[]): Map<string, TNode> {
  const root: TNode = { name: "", path: "", children: new Map() };
  for (const c of changes) {
    const parts = c.path.split("/").filter(Boolean);
    let node = root;
    parts.forEach((seg, i) => {
      const leaf = i === parts.length - 1;
      const key = leaf ? `file:${c.path}` : `dir:${seg}`;
      let child = node.children.get(key);
      if (!child) {
        child = { name: seg, path: node.path ? `${node.path}/${seg}` : seg, children: new Map(), change: leaf ? c : undefined };
        node.children.set(key, child);
      }
      node = child;
    });
  }
  return root.children;
}

function flatten(nodes: Map<string, TNode>, depth: number, out: FlatRow[]) {
  const sorted = [...nodes.values()].sort((a, b) => {
    const ad = !a.change;
    const bd = !b.change;
    if (ad !== bd) return ad ? -1 : 1;
    return a.name.localeCompare(b.name);
  });
  for (const n of sorted) {
    if (n.change) out.push({ name: n.name, path: n.change.path, depth, change: n.change });
    else {
      out.push({ name: n.name, path: n.path, depth });
      flatten(n.children, depth + 1, out);
    }
  }
}

function FileRow({ change, staged, indent }: { change: GitFileChange; staged: boolean; indent: number }) {
  const openDiff = useStore((s) => s.openDiff);
  const stageFile = useStore((s) => s.stageFile);
  const unstageFile = useStore((s) => s.unstageFile);
  const gitBusy = useStore((s) => s.gitBusy);
  const workspaceTransitioning = useStore((s) => s.workspaceTransitioning);
  const controlsDisabled = gitBusy || workspaceTransitioning;
  return (
    <div className="sc__row"
      title={change.path}
      style={indent ? { paddingLeft: 8 + indent * 14 } : undefined}
    >
      {change.path.endsWith("/") ? (
        <span className="sc__open">
          <Folder size={13} aria-hidden="true" />
          <span className="sc__name">{baseName(change.path)}</span>
          {indent === 0 && <span className="sc__dir">{dirName(change.path)}</span>}
          <span className="sc__badge" style={{ color: summaryColor(change.summary) }}>U</span>
        </span>
      ) : (
        <button
          type="button"
          className="sc__open"
          disabled={controlsDisabled}
          onClick={() => void openDiff(change.path, change.oldPath, staged)}
          aria-label={`Open ${staged ? "staged" : "unstaged"} ${change.summary} diff for ${change.path}`}
        >
          <span className="sc__name">{baseName(change.path)}</span>
          <span className="sc__dir">{indent === 0 ? dirName(change.path) : ""}</span>
          <span className="sc__badge" style={{ color: summaryColor(change.summary) }} aria-hidden="true">
            {badge(change.summary)}
          </span>
        </button>
      )}
      <span className="sc__rowactions">
        {staged ? (
          <button className="icon-btn" title="Unstage" aria-label={`Unstage ${change.path}`} disabled={controlsDisabled} onClick={() => void unstageFile(change.path)}>
            <Minus size={14} />
          </button>
        ) : (
          <button className="icon-btn" title={change.summary === "conflicted" ? "Resolve conflicts in Terminal before staging" : "Stage"} aria-label={`Stage ${change.path}`} disabled={controlsDisabled || change.summary === "conflicted"} onClick={() => void stageFile(change.path)}>
            <Plus size={14} />
          </button>
        )}
      </span>
    </div>
  );
}

const PAGE_SIZE = 100;

function Section({ changes, staged, tree }: { changes: GitFileChange[]; staged: boolean; tree: boolean }) {
  const [page, setPage] = useState(0);
  const rows = useMemo(() => {
    if (!tree) return changes.map((change): FlatRow => ({ name: baseName(change.path), path: change.path, depth: 0, change }));
    const rows: FlatRow[] = [];
    flatten(buildTree(changes), 0, rows);
    return rows;
  }, [changes, tree]);
  const lastPage = Math.max(0, Math.ceil(rows.length / PAGE_SIZE) - 1);
  const currentPage = Math.min(page, lastPage);
  const start = currentPage * PAGE_SIZE;
  const end = Math.min(start + PAGE_SIZE, rows.length);
  return (
    <>
      {rows.length > PAGE_SIZE && (
        <div className="sc__pages" role="group" aria-label={staged ? "Staged changes pages" : "Changes pages"}>
          <button className="btn" disabled={currentPage === 0} onClick={() => setPage(currentPage - 1)}>Previous</button>
          <span role="status">{start + 1}–{end} of {rows.length}</span>
          <button className="btn" disabled={currentPage === lastPage} onClick={() => setPage(currentPage + 1)}>Next</button>
        </div>
      )}
      {rows.slice(start, end).map((r) =>
        !r.change ? (
          <div key={`d:${r.path}`} className="sc__dirrow" style={{ paddingLeft: 8 + r.depth * 14 }}>
            <Folder size={13} color="var(--accent)" />
            <span>{r.name}</span>
          </div>
        ) : (
          <FileRow key={`${staged}:${r.path}`} change={r.change} staged={staged} indent={r.depth} />
        ),
      )}
    </>
  );
}

export default function SourceControl() {
  const gitStatus = useStore((s) => s.gitStatus);
  const gitReviewRequired = useStore((s) => s.gitReviewRequired);
  const acknowledgeGitReview = useStore((s) => s.acknowledgeGitReview);
  const workspaceInstanceId = useStore((s) => s.workspaceInstanceId);
  const loadGitStatus = useStore((s) => s.loadGitStatus);
  const stageAll = useStore((s) => s.stageAll);
  const commit = useStore((s) => s.commit);
  const gitBusy = useStore((s) => s.gitBusy);
  const root = useStore((s) => s.root);
  const message = useStore((s) => s.gitCommitDrafts[s.root] ?? "");
  const setMessage = useStore((s) => s.setGitCommitDraft);
  const workspaceTransitioning = useStore((s) => s.workspaceTransitioning);
  const [tree, setTree] = useState(false);
  const controlsDisabled = gitBusy || workspaceTransitioning;

  useEffect(() => {
    const refresh = () => {
      if (!useStore.getState().gitBusy) void loadGitStatus(true);
    };
    refresh();
    window.addEventListener("focus", refresh);
    return () => window.removeEventListener("focus", refresh);
  }, [root, loadGitStatus]);

  if (!gitStatus) {
    return <div className="sc__empty">Loading…</div>;
  }
  if (!gitStatus.available) {
    return <div className="sc__empty" role="status">
      {gitStatus.message || "No Git repository available."}{" "}
      <button type="button" className="btn btn--link" disabled={controlsDisabled} onClick={() => void loadGitStatus()}>Refresh</button>
    </div>;
  }

  const staged = gitStatus.staged ?? [];
  const unstaged = gitStatus.unstaged ?? [];
  const commitRestriction = gitStatus.branch === "detached" ? "Commit from Terminal while HEAD is detached."
    : unstaged.some((change) => change.summary === "conflicted") ? "Resolve Git conflicts before committing."
    : "Refresh Source Control to review the staged contents.";

  const doCommit = async () => {
    const full = message.trim();
    if (!full || controlsDisabled || gitReviewRequired || !gitStatus.reviewToken) return;
    // Git convention: first line is the subject, the remainder (after the first
    // newline) is the body — so the textarea's extra lines aren't discarded.
    const nl = full.indexOf("\n");
    const subject = (nl >= 0 ? full.slice(0, nl) : full).trim();
    const body = nl >= 0 ? full.slice(nl + 1).trim() : "";
    if (!subject) return;
    const ok = await commit(subject, body);
    if (ok && useStore.getState().gitCommitDrafts[root] === message) setMessage(root, "");
  };

  return (
    <div className="sc">
      <div className="sc__commit">
        <textarea
          className="sc__msg"
          placeholder={`Message (commit on ${gitStatus.branch})`}
          aria-label={`Commit message for ${gitStatus.branch}`}
          value={message}
          readOnly={workspaceTransitioning}
          onChange={(e) => setMessage(root, e.target.value)}
          onKeyDown={(e) => {
            if ((e.ctrlKey || e.metaKey) && e.key === "Enter") void doCommit();
          }}
        />
        <div className="sc__commitbar">
          <button
            className="btn btn--primary"
            disabled={!message.trim() || !gitStatus.reviewToken || gitReviewRequired || controlsDisabled}
            onClick={() => void doCommit()}
          >
            <Check size={15} /> {gitBusy ? "Working…" : `Commit (${staged.length})`}
          </button>
          <button type="button" className="icon-btn" title="Refresh Source Control" aria-label="Refresh Source Control" disabled={controlsDisabled} onClick={() => void loadGitStatus()}>
            <RefreshCw size={15} />
          </button>
          <button
            className="icon-btn"
            title={tree ? "Show as list" : "Show as tree"}
            onClick={() => setTree((t) => !t)}
          >
            {tree ? <List size={15} /> : <ListTree size={15} />}
          </button>
        </div>
      </div>
      {staged.length > 0 && gitReviewRequired && <div className="sc__empty" role="status">
        The branch or staged content changed. Open the staged diffs and review the current changes before committing.
        <button type="button" className="btn" disabled={controlsDisabled || !gitStatus.reviewToken}
          onClick={() => acknowledgeGitReview(workspaceInstanceId, gitStatus)}>
          I reviewed the current staged changes
        </button>
      </div>}
      {staged.length > 0 && !gitStatus.reviewToken && <div className="sc__empty" role="status">
        {commitRestriction}
      </div>}

      {staged.length > 0 && (
        <>
          <div className="sc__section-title">
            <span>Staged Changes</span>
            <span className="sc__count">{staged.length}</span>
          </div>
          <Section key={`staged:${root}:${tree}`} changes={staged} staged tree={tree} />
        </>
      )}

      {unstaged.some((change) => change.summary === "conflicted") && <div className="sc__empty" role="status">
        Resolve conflicts and stage the resolved files in Terminal. Stage all is unavailable while conflicts remain.
      </div>}
      <div className="sc__section-title">
        <span>Changes</span>
        <span style={{ display: "flex", alignItems: "center", gap: 6 }}>
          {unstaged.length > 0 && (
            <button className="icon-btn" title="Stage all except .novera workspace metadata" aria-label="Stage all" disabled={controlsDisabled || unstaged.some((change) => change.summary === "conflicted")} onClick={() => void stageAll()}>
              <ListPlus size={14} />
            </button>
          )}
          <span className="sc__count">{unstaged.length}</span>
        </span>
      </div>
      {unstaged.length === 0 && staged.length === 0 ? (
        <div className="sc__empty">No changes</div>
      ) : (
        <Section key={`unstaged:${root}:${tree}`} changes={unstaged} staged={false} tree={tree} />
      )}
    </div>
  );
}
