// Database profile mutation queue and the authoritative profile load.
import { Db, errMessage, type DbProfile } from "../api/services";
import type { DbCredentialStatus } from "../lib/db/dbCredential";

// Database profile creates and deletes share one persisted array. Serialize UI
// mutations so a slow bridge response cannot make an older reconciliation
// overwrite a newer one in renderer state.
let dbMutationQueue: Promise<void> = Promise.resolve();
export const inFlightDbCreates = new WeakMap<DbProfile, Promise<DbProfile | null>>();

export function enqueueDbMutation<T>(operation: () => Promise<T>): Promise<T> {
  const result = dbMutationQueue.then(operation, operation);
  dbMutationQueue = result.then(
    () => undefined,
    () => undefined,
  );
  return result;
}

interface AuthoritativeDatabaseState {
  profiles: DbProfile[];
  credentialStatuses: Record<string, DbCredentialStatus>;
  loadError: string | null;
  credentialStatusError: string | null;
}

export async function loadAuthoritativeDatabaseState(): Promise<AuthoritativeDatabaseState> {
  const profiles = await Db.ListProfiles();
  let loadError: string | null;
  let credentialStatusError: string | null = null;
  const credentialStatuses: Record<string, DbCredentialStatus> = {};
  try {
    loadError = (await Db.LoadError()).trim() || null;
  } catch {
    // Without the backend's latched safety diagnostic, allowing mutations could
    // overwrite preserved evidence. Keep the renderer fail-closed.
    loadError = "Database profile safety status is unavailable. Profile changes are disabled until it can be verified.";
  }
  try {
    const profilesByID = new Map(profiles.map((profile) => [profile.id, profile]));
    for (const entry of await Db.CredentialStatuses()) {
      const profile = profilesByID.get(entry.profileId);
      // ListProfiles and CredentialStatuses are separate bridge calls. Correlate
      // the backend-owned handle so an external concurrent scope edit can only
      // make the renderer fail closed, never apply a verified state to stale
      // profile metadata with the same ID.
      if (profile && profile.secretRef.trim() === entry.secretRef.trim() && ["none", "verified", "quarantined", "unavailable"].includes(entry.status)) {
        credentialStatuses[entry.profileId] = entry.status as DbCredentialStatus;
      }
    }
  } catch (error) {
    // Missing entries are intentionally rendered as unavailable, never stored.
    credentialStatusError = `Database credential status is unavailable: ${errMessage(error)}`;
  }
  return { profiles, credentialStatuses, loadError, credentialStatusError };
}
