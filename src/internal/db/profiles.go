package db

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"

	"novera/internal/persistfile"
	"novera/internal/sqlguard"
)

// ListProfiles returns saved profiles (never the password).
func (s *Service) ListProfiles() []Profile {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Profile, len(s.profiles))
	copy(out, s.profiles)
	for i := range out {
		out[i].Password = ""
	}
	return out
}

// CredentialStatuses returns only backend-verified availability states. A
// SecretRef is metadata, not proof that decryptable credential material is
// present. Legacy refs remain deliberately quarantined even when readable.
func (s *Service) CredentialStatuses() []ProfileCredentialStatus {
	s.mu.Lock()
	defer s.mu.Unlock()

	statuses := make([]ProfileCredentialStatus, len(s.profiles))
	refs := make([]string, 0, len(s.profiles))
	seen := make(map[string]struct{}, len(s.profiles))
	for i, profile := range s.profiles {
		ref := strings.TrimSpace(profile.SecretRef)
		statuses[i] = ProfileCredentialStatus{ProfileID: profile.ID, SecretRef: ref, Status: "none"}
		if ref == "" {
			continue
		}
		statuses[i].Status = "unavailable"
		if ownedDBCredentialRef(profile) == "" {
			continue
		}
		if _, duplicate := seen[ref]; !duplicate {
			seen[ref] = struct{}{}
			refs = append(refs, ref)
		}
	}
	if len(refs) == 0 || s.secrets == nil {
		return statuses
	}

	var (
		checkedValues map[string]string
		bulkChecked   bool
		storeErr      error
	)
	if bulk, ok := s.secrets.(checkedManySecretStore); ok {
		checkedValues, storeErr = bulk.GetManyChecked(refs)
		bulkChecked = true
	} else {
		storeErr = secretStoreHealth(s.secrets)
	}
	if storeErr != nil {
		return statuses
	}

	for i, profile := range s.profiles {
		ref := strings.TrimSpace(profile.SecretRef)
		if ref == "" || ownedDBCredentialRef(profile) == "" {
			continue
		}
		var (
			value string
			found bool
			err   error
		)
		if bulkChecked {
			value, found = checkedValues[ref]
		} else {
			value, found, err = secretStoreGetChecked(s.secrets, ref)
		}
		if err != nil || !found || value == "" {
			continue
		}
		if ref == dbCredentialRef(profile) {
			statuses[i].Status = "verified"
		} else if ref == legacyDBCredentialRef(profile.ID) {
			statuses[i].Status = "quarantined"
		}
	}
	return statuses
}

// SaveProfileReconciled converts only the post-publication finalization error
// into a structured success-with-warning. This lets the renderer retain the
// backend-issued ID and reload the visible forward-committed state without a
// duplicate create retry. Ordinary failures remain errors.
func (s *Service) SaveProfileReconciled(p Profile) (SaveProfileResult, error) {
	saved, err := s.SaveProfile(p)
	if errors.Is(err, errCredentialCleanup) {
		return SaveProfileResult{Profile: saved, FinalizationWarning: err.Error()}, nil
	}
	if err == nil {
		return SaveProfileResult{Profile: saved}, nil
	}
	warning := s.LoadError()
	// A secret-store WriteAtomic can also report PublishedError before the
	// profile file is touched. Only SaveProfile's forward-committed profile path
	// returns the backend ID and latches the DB finalization diagnostic.
	if !persistfile.IsPublished(err) || saved.ID == "" || warning == "" {
		return SaveProfileResult{}, err
	}
	return SaveProfileResult{Profile: saved, FinalizationWarning: warning}, nil
}

var errCredentialCleanup = errors.New("the connection was saved without its old password, but the previous credential could not be removed from secure storage")

// SaveProfile creates or updates a profile. Profile IDs and credential refs are
// backend owned: a caller may update an existing ID or create with an empty ID,
// but can never attach a supplied SecretRef. A non-empty Password is stored
// under the ref derived from this exact profile connection scope.
func (s *Service) SaveProfile(p Profile) (Profile, error) {
	if err := validateProfileStrings(p); err != nil {
		return Profile{}, err
	}
	p.Name = strings.TrimSpace(p.Name)
	p.Kind = strings.ToLower(strings.TrimSpace(p.Kind))
	if p.Name == "" {
		return Profile{}, errors.New("a connection name is required")
	}
	if !validKind(p.Kind) {
		return Profile{}, fmt.Errorf("unsupported database kind %q", p.Kind)
	}
	if p.Kind == "sqlite" {
		if err := validateSQLitePath(p.File); err != nil {
			return Profile{}, err
		}
	} else {
		p.Host = strings.TrimSpace(p.Host)
		p.SSLMode = strings.ToLower(strings.TrimSpace(p.SSLMode))
		if p.Port < 0 || p.Port > 65535 {
			return Profile{}, errors.New("database port must be between 1 and 65535 or blank")
		}
		if strings.ContainsAny(p.Host, "\x00\r\n\t /@,") {
			return Profile{}, errors.New("enter one database host name or IP address")
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadErr != "" {
		return Profile{}, errors.New(s.loadErr)
	}
	existingIndex := -1
	if p.ID == "" {
		if len(s.profiles) >= maxProfiles {
			return Profile{}, fmt.Errorf("cannot save more than %d database connection profiles", maxProfiles)
		}
		id, err := newID()
		if err != nil {
			return Profile{}, err
		}
		p.ID = id
	} else {
		for i := range s.profiles {
			if s.profiles[i].ID == p.ID {
				existingIndex = i
				break
			}
		}
		if existingIndex < 0 {
			return Profile{}, errors.New("connection not found; create a profile with an empty id")
		}
	}

	var old Profile
	if existingIndex >= 0 {
		old = s.profiles[existingIndex]
	}
	oldOwnedRef := ownedDBCredentialRef(old)
	oldRef := old.SecretRef
	if oldRef != dbCredentialRef(old) {
		oldRef = ""
	}
	newRef := dbCredentialRef(p)
	password := p.Password
	removePassword := p.RemovePassword
	if removePassword && (password != "" || oldOwnedRef == "") {
		return Profile{}, errors.New("remove an existing stored password separately from setting a new one")
	}
	p.SecretRef = "" // input is never authoritative
	p.Password = ""
	p.RemovePassword = false
	legacyOwned := oldOwnedRef != "" && oldOwnedRef == legacyDBCredentialRef(old.ID) && oldRef == ""
	if oldOwnedRef != "" && newRef == "" && !removePassword {
		return Profile{}, errors.New("explicitly remove the saved password before switching to SQLite")
	}
	if existingIndex >= 0 && oldRef != "" && oldRef != newRef && newRef != "" && password == "" && !removePassword {
		return Profile{}, errors.New("connection security details changed; re-enter the password to bind it to the new destination")
	}
	if legacyOwned && password != "" && newRef != dbCredentialRef(old) {
		// If the secret replacement published but profile persistence failed,
		// startup can derive a recovery ref only from the still-persisted legacy
		// profile. Keep that recovery deterministic by requiring legacy re-entry
		// to retain the credential scope. Once rebound, a second ordinary save can
		// safely change scope with the existing compensation path.
		return Profile{}, errors.New("rebind the legacy credential without changing host, port, database, user, kind, or TLS mode; then save destination changes separately")
	}
	if oldOwnedRef != "" && s.secrets == nil {
		return Profile{}, errors.New("credential storage is unavailable; the connection profile and owned credential were left unchanged")
	}
	// Checked read/Set/Replace validate the whole store on credential writes.
	// Retain a standalone health gate only for metadata-only edits that preserve
	// an existing owned ref, avoiding duplicate full-store decryption per save.
	if s.secrets != nil && password == "" && oldOwnedRef != "" {
		if err := secretStoreHealth(s.secrets); err != nil {
			return Profile{}, fmt.Errorf("credential storage is unavailable; the connection profile and owned credential were left unchanged: %w", err)
		}
	}
	if oldOwnedRef != "" && oldRef == "" && password == "" && !removePassword {
		// This can occur when startup preserved an exact legacy ref while the
		// secret backend was unhealthy and that backend later recovers. Silently
		// treating the legacy handle as absent would persist a detached profile and
		// then delete its only credential. Require an explicit re-entry (which binds
		// a new scoped ref). Startup never copies a legacy credential into an
		// editable destination scope automatically.
		return Profile{}, errors.New("the connection credential still uses a legacy reference; re-enter the password before saving")
	}

	secretChanged := false
	replacedLegacy := false
	previousValue, hadPrevious := "", false
	if password != "" {
		if newRef == "" {
			return Profile{}, errors.New("database passwords are supported only for network profiles")
		}
		if s.secrets == nil {
			return Profile{}, errors.New("credential storage is unavailable")
		}
		replacedLegacy = legacyOwned
		if replacedLegacy {
			replacer, ok := s.secrets.(replacingSecretStore)
			if !ok {
				return Profile{}, errors.New("credential storage cannot atomically replace the quarantined legacy database credential")
			}
			if err := replacer.Replace(oldOwnedRef, newRef, password); err != nil {
				return Profile{}, fmt.Errorf("replace quarantined legacy database credential: %w", err)
			}
		} else {
			var readErr error
			previousValue, hadPrevious, readErr = secretStoreGetChecked(s.secrets, newRef)
			if readErr != nil {
				return Profile{}, fmt.Errorf("credential storage is unavailable; the connection profile was left unchanged: %w", readErr)
			}
			if err := s.secrets.Set(newRef, password); err != nil {
				return Profile{}, err
			}
		}
		secretChanged = true
		p.SecretRef = newRef
	} else if existingIndex >= 0 && oldRef != "" && oldRef == newRef && !removePassword {
		// Preserve an existing password only while every security-relevant profile
		// field still resolves to its exact current scoped handle.
		p.SecretRef = oldRef
	}

	originalProfiles := append([]Profile(nil), s.profiles...)
	if existingIndex >= 0 {
		s.profiles[existingIndex] = p
	} else {
		s.profiles = append(s.profiles, p)
	}
	if err := s.persistLocked(); err != nil {
		if persistfile.IsPublished(err) {
			// The new profile bytes are already visible. Keep memory and the newly
			// written credential aligned with them; rolling either back could leave
			// the published profile pointing at a deleted secret.
			s.latchPersistenceError(fmt.Errorf("save connection profile %q: %w", p.ID, err))
			return p, err
		}
		s.profiles = originalProfiles
		// A published legacy replacement remains forward-committed. Startup can
		// idempotently attach newRef when it sees the old metadata with oldRef
		// absent and the exact derived ref present. Reversing here could destroy a
		// pre-existing destination credential that explicit re-entry replaced.
		if secretChanged && !replacedLegacy {
			if hadPrevious {
				if restoreErr := s.secrets.Set(newRef, previousValue); restoreErr != nil {
					log.Printf("db: failed to restore credential after profile persistence failure: %v", restoreErr)
				}
			} else if restoreErr := s.secrets.Delete(newRef); restoreErr != nil {
				log.Printf("db: failed to remove orphaned credential after profile persistence failure: %v", restoreErr)
			}
		}
		return Profile{}, err
	}
	if oldOwnedRef != "" && oldOwnedRef != p.SecretRef && s.secrets != nil && !replacedLegacy {
		if err := s.secrets.Delete(oldOwnedRef); err != nil {
			return p, errCredentialCleanup
		}
	}
	return p, nil
}

// DeleteProfileReconciled reports a published deletion as a structured
// forward commit with a durable warning. Pre-publication failures remain
// ordinary errors and do not remove renderer state.
func (s *Service) DeleteProfileReconciled(id string) (DeleteProfileResult, error) {
	err := s.DeleteProfile(id)
	if err == nil {
		return DeleteProfileResult{Deleted: true}, nil
	}
	s.mu.Lock()
	warning := s.loadErr
	deleted := true
	for _, profile := range s.profiles {
		if profile.ID == id {
			deleted = false
			break
		}
	}
	s.mu.Unlock()
	// Health may relay a prior secret-store PublishedError while the profile is
	// still present. The DB latch is set only after its own replacement commits.
	if !persistfile.IsPublished(err) || warning == "" || !deleted {
		return DeleteProfileResult{}, err
	}
	return DeleteProfileResult{Deleted: true, FinalizationWarning: warning}, nil
}

// DeleteProfile removes a profile and its stored credential.
func (s *Service) DeleteProfile(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadErr != "" {
		return errors.New(s.loadErr)
	}
	var ref string
	found := false
	originalProfiles := append([]Profile(nil), s.profiles...)
	// Build a separate slice. Reusing s.profiles[:0] would overwrite the live
	// backing array before the secret-health gate below and could therefore
	// mutate in-memory evidence even when deletion is rejected.
	kept := make([]Profile, 0, len(s.profiles))
	for _, p := range s.profiles {
		if p.ID == id {
			found = true
			ref = ownedDBCredentialRef(p)
			continue
		}
		kept = append(kept, p)
	}
	if !found {
		return errors.New("connection not found")
	}
	if ref != "" && s.secrets == nil {
		return errors.New("credential storage is unavailable; the connection profile and owned credential were left unchanged")
	}
	if ref != "" {
		if err := secretStoreHealth(s.secrets); err != nil {
			return fmt.Errorf("credential storage is unavailable; the connection profile and owned credential were left unchanged: %w", err)
		}
	}
	s.profiles = kept
	// Persist the removal FIRST; only drop the credential once the profile is
	// durably gone, so a persist failure can't leave a profile pointing at a
	// secret we already deleted.
	if err := s.persistLocked(); err != nil {
		if persistfile.IsPublished(err) {
			// The deletion is visible but not confirmed durable. Keep the in-memory
			// deletion and retain the credential as recoverable orphan evidence in
			// case a crash exposes the previous directory entry.
			s.latchPersistenceError(fmt.Errorf("delete connection profile %q: %w", id, err))
			return err
		}
		s.profiles = originalProfiles
		return err
	}
	if ref != "" && s.secrets != nil {
		if derr := s.secrets.Delete(ref); derr != nil {
			log.Printf("db: failed to delete credential %q after removing profile: %v", ref, derr)
		}
	}
	return nil
}

// validKind reports whether kind is one the app supports, using sqlguard's
// SupportedKinds as the single source of truth so the query guard and the
// connection layer can never disagree about which engines exist.
func validKind(kind string) bool {
	for _, k := range sqlguard.SupportedKinds {
		if kind == k {
			return true
		}
	}
	return false
}

func newID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
