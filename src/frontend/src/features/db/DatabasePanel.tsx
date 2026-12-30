import { useEffect, useRef, useState } from "react";
import { Dialogs } from "@wailsio/runtime";
import { ChevronDown, ChevronRight, Database, FolderOpen, Loader2, Pencil, Plus, Table2, Trash2, Zap } from "lucide-react";
import { useStore } from "../../state/store";
import { Db, errMessage } from "../../api/services";
import type { DbProfile, DbColumn, DbTable } from "../../api/services";
import { dbCredentialPresentation } from "../../lib/db/dbCredential";
import ConfirmModal from "../../components/ConfirmModal";

const emptyProfile = (): DbProfile => ({
  id: "",
  name: "",
  kind: "sqlite",
  file: "",
  host: "",
  port: 0,
  database: "",
  user: "",
  sslMode: "",
  secretRef: "",
  password: "",
  removePassword: false,
});

const tableKey = (table: DbTable) => `${table.schema}\0${table.name}`;
const tableLabel = (table: DbTable) => (table.schema && table.schema !== "main" ? `${table.schema}.${table.name}` : table.name);
const editableProfileFields = ["name", "kind", "file", "host", "port", "database", "user", "sslMode", "password", "removePassword"] as const;

export default function DatabasePanel({ visible }: { visible: boolean }) {
  const dbProfiles = useStore((s) => s.dbProfiles);
  const dbCredentialStatuses = useStore((s) => s.dbCredentialStatuses);
  const loadError = useStore((s) => s.dbError);
  const activeDbId = useStore((s) => s.activeDbId);
  const dbTables = useStore((s) => s.dbTables);
  const dbTablesError = useStore((s) => s.dbTablesError);
  const dbTablesLoading = useStore((s) => s.dbTablesLoading);
  const loadDbProfiles = useStore((s) => s.loadDbProfiles);
  const saveDbProfile = useStore((s) => s.saveDbProfile);
  const deleteDbProfile = useStore((s) => s.deleteDbProfile);
  const testDb = useStore((s) => s.testDb);
  const selectDb = useStore((s) => s.selectDb);
  const openDbQuery = useStore((s) => s.openDbQuery);
  const openDbTable = useStore((s) => s.openDbTable);

  const setStatus = useStore((s) => s.setStatus);
  const [draft, setDraft] = useState<DbProfile | null>(null);
  const [draftChange, setDraftChange] = useState<{ next: DbProfile | null } | null>(null);
  const initialDraft = useRef<DbProfile | null>(null);
  const [cols, setCols] = useState<Record<string, DbColumn[]>>({});
  const [openCols, setOpenCols] = useState<Record<string, boolean>>({});
  const [toDelete, setToDelete] = useState<DbProfile | null>(null);
  const [testing, setTesting] = useState<string | null>(null); // connection id being tested
  const [deleting, setDeleting] = useState<string | null>(null); // connection id being deleted
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState("");
  const [refreshing, setRefreshing] = useState(false);
  const [browsing, setBrowsing] = useState(false);
  const [testResult, setTestResult] = useState<{ id: string; ok: boolean; message: string } | null>(null);
  const [columnErrors, setColumnErrors] = useState<Record<string, string>>({});
  const saveInFlight = useRef(false);
  const saveAttempt = useRef(0);
  const columnScope = useRef(0);
  const columnRequests = useRef<Record<string, number>>({});

  useEffect(() => {
    void loadDbProfiles();
  }, [loadDbProfiles]);

  // Keep the form when folding to the rail, but never leave a hidden
  // delete confirmation trapping the keyboard or awaiting a future click.
  useEffect(() => {
    if (!visible) {
      setToDelete(null);
      setDraftChange(null);
    }
  }, [visible]);

  // Reset the column cache when the active connection changes.
  useEffect(() => {
    columnScope.current++;
    columnRequests.current = {};
    setCols({});
    setOpenCols({});
    setColumnErrors({});
  }, [activeDbId, dbTables]);

  const toggleCols = async (table: DbTable) => {
    const key = `${table.schema}\0${table.name}`;
    const open = !openCols[key];
    const request = (columnRequests.current[key] ?? 0) + 1;
    columnRequests.current[key] = request;
    setOpenCols((o) => ({ ...o, [key]: open }));
    // Refetch on every expand — columns can change on disk, and the previous
    // cache was never invalidated, so a stale schema could linger.
    if (open && activeDbId) {
      const connectionId = activeDbId;
      const scope = columnScope.current;
      setCols(({ [key]: _previous, ...rest }) => rest);
      setColumnErrors((m) => ({ ...m, [key]: "" }));
      try {
        const c = await Db.ListColumns(connectionId, table.schema, table.name);
        if (
          columnScope.current !== scope ||
          columnRequests.current[key] !== request ||
          useStore.getState().activeDbId !== connectionId
        ) {
          return;
        }
        setCols((m) => ({ ...m, [key]: c }));
      } catch (e) {
        if (
          columnScope.current === scope &&
          columnRequests.current[key] === request &&
          useStore.getState().activeDbId === connectionId
        ) {
          setColumnErrors((m) => ({ ...m, [key]: errMessage(e) }));
        }
      }
    }
  };

  const patch = (p: Partial<DbProfile>) => setDraft((d) => (d ? { ...d, ...p } : d));

  const browse = async () => {
    const attempt = saveAttempt.current;
    setBrowsing(true);
    try {
      const file = await Dialogs.OpenFile({
        Title: "Choose an existing SQLite database",
        CanChooseFiles: true,
        CanChooseDirectories: false,
        AllowsMultipleSelection: false,
        Filters: [
          { DisplayName: "SQLite databases", Pattern: "*.db;*.sqlite;*.sqlite3" },
          { DisplayName: "All files", Pattern: "*" },
        ],
      });
      if (!file || attempt !== saveAttempt.current) return;
      setDraft((d) => d?.kind === "sqlite"
        ? { ...d, file, name: d.name || file.split(/[\\/]/).pop() || "SQLite" }
        : d);
    } catch (e) {
      if (attempt === saveAttempt.current) setStatus(errMessage(e), "error");
    } finally {
      setBrowsing(false);
    }
  };

  const save = async (test = false) => {
    if (!draft || saveInFlight.current) return;
    const attempt = ++saveAttempt.current;
    saveInFlight.current = true;
    setSaving(true);
    setSaveError("");
    const toSave = draft.kind === "sqlite"
      ? { ...emptyProfile(), id: draft.id, name: draft.name, file: draft.file, removePassword: draft.removePassword }
      : { ...draft, file: "" };
    // Drop the plaintext password from component state as soon as it's dispatched
    // — it shouldn't linger in the React tree (or survive a save failure).
    patch({ password: "" });
    try {
      const saved = await saveDbProfile(toSave);
      if (attempt !== saveAttempt.current) return;
      if (saved) {
        setDraft(null);
        initialDraft.current = null;
        setTestResult(null);
        void selectDb(saved.id);
        if (test) void runTest(saved.id);
      } else setSaveError(`${useStore.getState().status?.message || "Could not save the connection."}${toSave.password ? " Enter the password again before retrying." : ""}`);
    } catch (error) {
      if (attempt === saveAttempt.current) setSaveError(`${errMessage(error)}${toSave.password ? " Enter the password again before retrying." : ""}`);
    } finally {
      if (attempt === saveAttempt.current) {
        saveInFlight.current = false;
        setSaving(false);
      }
    }
  };

  const replaceDraft = (profile: DbProfile | null) => {
    saveAttempt.current++;
    initialDraft.current = profile;
    setSaveError("");
    setDraft(profile);
  };

  const requestDraftChange = (next: DbProfile | null) => {
    if (saveInFlight.current || browsing) return;
    const initial = initialDraft.current;
    if (draft && initial && editableProfileFields.some((field) => draft[field] !== initial[field])) {
      setDraftChange({ next });
    } else {
      replaceDraft(next);
    }
  };

  const runTest = async (id: string) => {
    setTesting(id);
    try {
      const result = await testDb(id);
      setTestResult({ id, ok: result.ok, message: result.message });
    } finally {
      setTesting(null);
    }
  };

  const openTable = (table: DbTable) => {
    if (!activeDbId) return;
    void openDbTable(activeDbId, table);
  };

  const isNetwork = draft && draft.kind !== "sqlite";
  const persistedDraft = draft?.id ? dbProfiles.find((profile) => profile.id === draft.id) : undefined;
  const credential = draft
    ? dbCredentialPresentation(draft, persistedDraft, draft.id ? dbCredentialStatuses[draft.id] : undefined)
    : null;

  const invalid = !draft?.name.trim() || Boolean(loadError) || saving || browsing || testing !== null ||
    (isNetwork ? !Number.isInteger(draft.port) || draft.port < 0 || draft.port > 65535
      : !draft.file.trim() || Boolean(persistedDraft?.secretRef && !draft.removePassword));

  return (
    <div className="db">
      {loadError && (
        <div className="db__loaderror" role="alert">
          {loadError}
          <button className="btn" disabled={refreshing || saving} onClick={() => {
            setRefreshing(true);
            void loadDbProfiles().finally(() => setRefreshing(false));
          }}>{refreshing ? "Refreshing…" : "Retry"}</button>
        </div>
      )}
      <div className="db__toolbar">
        <button className="btn" onClick={() => requestDraftChange(emptyProfile())} disabled={Boolean(loadError) || saving || browsing}>
          <Plus size={14} /> New connection
        </button>
      </div>

      {draft && (
        <div className="db__form">
          {saveError && <p role="alert">{saveError}</p>}
          {draft.kind === "sqlite" && persistedDraft?.secretRef && !draft.removePassword && <p className="db__warning">SQLite does not use a password. Select “Remove saved password on save” before saving this change.</p>}
          <label>
            Name
            <input value={draft.name} onChange={(e) => patch({ name: e.target.value })} placeholder="My database" disabled={saving} />
          </label>
          <label>
            Type
            <select value={draft.kind} onChange={(e) => patch({ kind: e.target.value, sslMode: "", port: 0, password: "", removePassword: false })} disabled={saving || browsing}>
              <option value="sqlite">SQLite</option>
              <option value="postgres">PostgreSQL</option>
              <option value="mysql">MySQL</option>
            </select>
          </label>
          {draft.kind === "sqlite" && (
            <>
              <label>
                Existing database
                <input value={draft.file} spellCheck={false} onChange={(e) => patch({ file: e.target.value })}
                  placeholder="Absolute file path" disabled={saving || browsing} />
              </label>
              <button className="btn" onClick={() => void browse()} disabled={saving || browsing}>
                <FolderOpen size={14} /> Browse…
              </button>
              <span className="db__info">SQLite opens read-only. Missing files are never created.</span>
            </>
          )}
          {isNetwork && (
            <>
              <span className="db__info">Connection test only. Queries and schema browsing are unavailable.</span>
              <div className="db__row2">
                <label>
                  Host
                  <input value={draft.host} onChange={(e) => patch({ host: e.target.value })} placeholder="localhost" disabled={saving} />
                </label>
                <label className="db__port">
                  Port
                  <input
                    type="number" min={1} max={65535}
                    value={draft.port || ""}
                    onChange={(e) => patch({ port: Number(e.target.value) || 0 })}
                    placeholder={draft.kind === "postgres" ? "5432" : "3306"}
                    disabled={saving}
                  />
                </label>
              </div>
              <label>
                Database
                <input value={draft.database} onChange={(e) => patch({ database: e.target.value })} disabled={saving} />
              </label>
              <label>
                User
                <input value={draft.user} onChange={(e) => patch({ user: e.target.value })} disabled={saving} />
              </label>
              <label>
                TLS
                <select value={draft.sslMode} onChange={(e) => patch({ sslMode: e.target.value, password: "" })} disabled={saving}>
                  <option value="">Auto · verify network hosts</option>
                  <option value="verify-full">Verify certificate and host</option>
                  <option value="require">Encrypt only</option>
                  <option value="disable">Disabled</option>
                  {draft.sslMode && !["verify-full", "require", "disable"].includes(draft.sslMode) && (
                    <option value={draft.sslMode}>{draft.sslMode} (saved)</option>
                  )}
                </select>
              </label>
              {draft.sslMode && draft.sslMode !== "verify-full" && (
                <span className="db__warning">{draft.sslMode === "require"
                  ? "Server identity may be unverified." : "This mode may allow unverified or unencrypted connections."}</span>
              )}
              <label>
                Password{" "}
                {credential?.label ? (
                  <span className={credential.verified ? "db__keyset" : "db__keypending"}>{credential.label}</span>
                ) : null}
                <input
                  type="password"
                  value={draft.password ?? ""}
                  onChange={(e) => patch({ password: e.target.value })}
                  placeholder={credential?.placeholder ?? ""}
                  autoComplete="new-password"
                  disabled={saving || draft.removePassword}
                />
              </label>
            </>
          )}
          {persistedDraft?.secretRef && (
            <label className="db__remove">
              <input type="checkbox" checked={draft.removePassword ?? false} disabled={saving}
                onChange={(e) => patch({ removePassword: e.target.checked, password: "" })} />
              Remove saved password on save
            </label>
          )}
          <button className="btn" disabled={invalid} onClick={() => void save(true)}>
            <Zap size={13} /> Save and test
          </button>
          <div className="db__formactions">
            <button className="btn btn--primary" onClick={() => void save()} disabled={invalid}>
              {saving ? <Loader2 size={13} className="spin" /> : null} Save
            </button>
            <button className="btn" onClick={() => requestDraftChange(null)} disabled={saving || browsing}>
              Cancel
            </button>
          </div>
        </div>
      )}

      <div className="db__list">
        {dbProfiles.length === 0 && !draft && !loadError && <div className="db__empty">No connections yet.</div>}
        {dbProfiles.map((p) => (
          <div key={p.id}>
            <div className={`db__conn ${activeDbId === p.id ? "active" : ""}`}>
              <button className="db__select" aria-expanded={activeDbId === p.id}
                onClick={() => {
                  void selectDb(p.id);
                  if (p.kind === "sqlite") openDbQuery(p.id);
                }}
                title={`${p.kind} · ${p.name}`}>
                <Database size={14} />
                <span className="db__connname">{p.name}</span>
                <span className="db__kind">{p.kind}</span>
              </button>
              <span className="db__connactions">
                <button
                  className="icon-btn"
                  title="Test connection"
                  disabled={Boolean(testing) || deleting === p.id || saving}
                  onClick={() => void runTest(p.id)}
                >
                  {testing === p.id ? <Loader2 size={13} className="spin" /> : <Zap size={13} />}
                </button>
                <button
                  className="icon-btn"
                  title="Edit"
                  disabled={deleting === p.id || saving || browsing || testing === p.id}
                  onClick={() => requestDraftChange({ ...emptyProfile(), ...p, password: "" })}
                >
                  <Pencil size={13} />
                </button>
                <button
                  className="icon-btn"
                  title="Delete"
                  disabled={deleting === p.id || Boolean(loadError) || saving || testing === p.id}
                  onClick={() => setToDelete(p)}
                >
                  {deleting === p.id ? <Loader2 size={13} className="spin" /> : <Trash2 size={13} />}
                </button>
              </span>
            </div>
            {testResult?.id === p.id && (
              <div role="status" className={testResult.ok ? "db__test db__keyset" : "db__test db__warning"}>{testResult.message}</div>
            )}
            {activeDbId === p.id && (
              <div className="db__tables">
                {p.kind !== "sqlite" ? (
                  <div className="db__tablesempty">Connection test only. Use SQLite to run queries.</div>
                ) : dbTablesError ? (
                  <div className="db__tablesempty" role="alert">
                    {dbTablesError} <button className="btn" onClick={() => void selectDb(p.id)}>Retry</button>
                  </div>
                ) : dbTablesLoading ? (
                  <div className="db__tablesempty">
                    <Loader2 size={12} className="spin" /> Loading tables…
                  </div>
                ) : (
                  dbTables.length === 0 && <div className="db__tablesempty">No tables</div>
                )}
                {dbTables.map((t) => (
                  <div key={tableKey(t)}>
                    <div className="db__table" title={`${t.type} ${tableLabel(t)}`}>
                      <button
                        className="db__coltoggle"
                        title="Show columns"
                        aria-label={`Columns of ${tableLabel(t)}`}
                        aria-expanded={Boolean(openCols[tableKey(t)])}
                        onClick={(e) => {
                          e.stopPropagation();
                          void toggleCols(t);
                        }}
                      >
                        {openCols[tableKey(t)] ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
                      </button>
                      <Table2 size={13} color={t.type === "view" ? "var(--purple)" : "var(--cyan)"} />
                      <button className="db__tablename" onClick={() => openTable(t)}>
                        {tableLabel(t)}
                      </button>
                    </div>
                    {openCols[tableKey(t)] && !cols[tableKey(t)] && (
                      <div className="db__tablesempty" role="status">{columnErrors[tableKey(t)] || "Loading columns…"}</div>
                    )}
                    {openCols[tableKey(t)] &&
                      (cols[tableKey(t)] ?? []).map((c) => (
                        <div key={c.name} className="db__col">
                          <span className="db__colname">{c.name}</span>
                          <span className="db__coltype">
                            {c.type}
                            {c.nullable ? "" : " ·NN"}
                          </span>
                        </div>
                      ))}
                  </div>
                ))}
              </div>
            )}
          </div>
        ))}
      </div>

      {visible && draftChange && (
        <ConfirmModal
          title="Discard connection changes?"
          body="Changes to this connection will be lost."
          confirmLabel="Discard changes"
          cancelLabel="Keep editing"
          danger
          onConfirm={() => {
            replaceDraft(draftChange.next);
            setDraftChange(null);
          }}
          onCancel={() => setDraftChange(null)}
        />
      )}
      {visible && toDelete && (
        <ConfirmModal
          title={`Delete connection "${toDelete.name}"?`}
          body="This removes the saved connection and its stored password. It can't be undone."
          confirmLabel="Delete"
          danger
          onConfirm={() => {
            const id = toDelete.id;
            setToDelete(null);
            setDeleting(id);
            void deleteDbProfile(id).finally(() => setDeleting(null));
          }}
          onCancel={() => setToDelete(null)}
        />
      )}
    </div>
  );
}
