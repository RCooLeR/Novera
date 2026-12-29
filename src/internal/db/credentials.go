package db

import (
	"crypto/sha256"
	"fmt"
	"log"
	"strings"
)

// SecretStore is the narrow store surface needed for profile-owned database
// credentials. The bound renderer never receives this object.
type SecretStore interface {
	Get(ref string) (string, bool)
	Set(ref, value string) error
	Delete(ref string) error
}

type secretStoreHealthReporter interface {
	Health() error
}

type checkedSecretStore interface {
	GetChecked(ref string) (value string, found bool, err error)
}

type checkedManySecretStore interface {
	GetManyChecked(refs []string) (map[string]string, error)
}

type replacingSecretStore interface {
	Replace(oldRef, newRef, value string) error
}

type secretPresenceStore interface {
	Has(ref string) bool
}

func secretStoreHealth(store SecretStore) error {
	if reporter, ok := store.(secretStoreHealthReporter); ok {
		return reporter.Health()
	}
	return nil
}

func secretStoreGetChecked(store SecretStore, ref string) (string, bool, error) {
	if checked, ok := store.(checkedSecretStore); ok {
		return checked.GetChecked(ref)
	}
	value, found := store.Get(ref)
	return value, found, nil
}

func legacyDBCredentialRef(id string) string {
	return "db.cred." + strings.TrimSpace(id)
}

// ownedDBCredentialRef returns only a credential reference that this exact
// profile is allowed to own. The legacy form is purpose-bound by profile ID;
// arbitrary caller-selected or cross-subsystem references are never accepted.
func ownedDBCredentialRef(p Profile) string {
	ref := strings.TrimSpace(p.SecretRef)
	if ref == "" || dbCredentialRef(p) == "" {
		return ""
	}
	if ref == dbCredentialRef(p) {
		return ref
	}
	if strings.TrimSpace(p.ID) != "" && ref == legacyDBCredentialRef(p.ID) {
		return ref
	}
	return ""
}

// dbCredentialRef binds a password to one backend-issued profile ID and its
// complete connection/security scope. Editing the host, user, database, kind,
// port, or TLS mode therefore cannot silently carry the old password to the new
// destination; the user must provide it again.
func dbCredentialRef(p Profile) string {
	id := strings.TrimSpace(p.ID)
	kind := strings.ToLower(strings.TrimSpace(p.Kind))
	if id == "" || kind == "" || kind == "sqlite" {
		return ""
	}
	host := strings.ToLower(strings.TrimSpace(firstNonEmpty(p.Host, "localhost")))
	port := p.Port
	if port == 0 {
		if kind == "postgres" {
			port = 5432
		} else if kind == "mysql" {
			port = 3306
		}
	}
	scope := strings.Join([]string{
		id,
		kind,
		host,
		fmt.Sprintf("%d", port),
		strings.TrimSpace(p.Database),
		strings.TrimSpace(p.User),
		strings.ToLower(strings.TrimSpace(p.SSLMode)),
	}, "\n")
	sum := sha256.Sum256([]byte(scope))
	return fmt.Sprintf("db.cred.v1.%x", sum[:])
}

// sanitizeLoadedCredentialRefsLocked accepts only the current scoped handle or
// the exact per-profile handle emitted by old releases. An arbitrary ref (for
// example an LLM key or a different profile's key) is detached, never copied.
func (s *Service) sanitizeLoadedCredentialRefsLocked() (changed bool, deleteAfter []string) {
	var (
		healthErr     error
		checkedValues map[string]string
		checkedMany   bool
	)
	if bulk, ok := s.secrets.(checkedManySecretStore); ok {
		refs := make([]string, 0, len(s.profiles))
		seen := make(map[string]struct{}, len(s.profiles))
		for _, profile := range s.profiles {
			ref := strings.TrimSpace(profile.SecretRef)
			if ref == "" {
				continue
			}
			expected := dbCredentialRef(profile)
			legacy := legacyDBCredentialRef(profile.ID)
			if (ref == expected || ref == legacy) && expected != "" {
				candidates := []string{ref}
				if ref == legacy {
					// Include the exact derived ref in the same authenticated
					// snapshot so startup can recognize a published explicit
					// replacement whose profile metadata commit was interrupted.
					candidates = append(candidates, expected)
				}
				for _, candidate := range candidates {
					if _, duplicate := seen[candidate]; !duplicate {
						seen[candidate] = struct{}{}
						refs = append(refs, candidate)
					}
				}
			}
		}
		checkedValues, healthErr = bulk.GetManyChecked(refs)
		checkedMany = true
	} else {
		healthErr = secretStoreHealth(s.secrets)
	}
	if healthErr != nil {
		log.Printf("db: preserving owned credential references while secret storage is unavailable: %v", healthErr)
	}
	for i := range s.profiles {
		p := &s.profiles[i]
		ref := strings.TrimSpace(p.SecretRef)
		if ref == "" {
			continue
		}
		expected := dbCredentialRef(*p)
		if expected == "" || s.secrets == nil {
			p.SecretRef = ""
			changed = true
			continue
		}
		if ref == expected {
			if healthErr != nil {
				continue
			}
			if checkedMany {
				if _, found := checkedValues[ref]; !found {
					p.SecretRef = ""
					changed = true
				}
				continue
			}
			if presence, ok := s.secrets.(secretPresenceStore); ok {
				if !presence.Has(ref) {
					p.SecretRef = ""
					changed = true
				}
				continue
			}
			_, found, readErr := secretStoreGetChecked(s.secrets, ref)
			if readErr != nil {
				log.Printf("db: preserving scoped credential reference for profile %q after checked-read failure: %v", p.ID, readErr)
				continue
			}
			if !found {
				p.SecretRef = ""
				changed = true
			}
			continue
		}
		legacy := legacyDBCredentialRef(p.ID)
		if ref != legacy {
			p.SecretRef = ""
			changed = true
			continue
		}
		if healthErr != nil {
			continue
		}
		var (
			legacyValue string
			legacyFound bool
			scopedValue string
			scopedFound bool
			readErr     error
		)
		if checkedMany {
			legacyValue, legacyFound = checkedValues[legacy]
			scopedValue, scopedFound = checkedValues[expected]
		} else {
			legacyValue, legacyFound, readErr = secretStoreGetChecked(s.secrets, legacy)
			if readErr != nil {
				log.Printf("db: deferring legacy credential inspection for profile %q after checked-read failure: %v", p.ID, readErr)
				continue
			}
			if !legacyFound || legacyValue == "" {
				scopedValue, scopedFound, readErr = secretStoreGetChecked(s.secrets, expected)
				if readErr != nil {
					log.Printf("db: deferring interrupted legacy replacement recovery for profile %q after checked-read failure: %v", p.ID, readErr)
					continue
				}
			}
		}
		if legacyFound && legacyValue != "" {
			// The historical ref authenticates only the profile ID, not its host,
			// database, user, or TLS scope. Automatically copying it would trust
			// editable profile metadata and could redirect the credential. Preserve
			// it as quarantined recovery evidence; point-of-use refuses it until the
			// user explicitly re-enters the password for the current destination.
			log.Printf("db: legacy credential for profile %q is preserved but quarantined until its password is re-entered", p.ID)
			continue
		}
		if scopedFound && scopedValue != "" {
			p.SecretRef = expected
			changed = true
			log.Printf("db: recovered credential ownership for profile %q after an interrupted explicit legacy replacement", p.ID)
			continue
		}
		p.SecretRef = ""
		changed = true
	}
	return changed, deleteAfter
}
