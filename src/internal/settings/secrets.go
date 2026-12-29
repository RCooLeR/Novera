package settings

// SecretStore is the narrow credential-store surface needed to own the LLM
// credential lifecycle. Keeping ownership here means the renderer can update a
// provider configuration, but cannot choose which existing secret it uses.
type SecretStore interface {
	Get(ref string) (string, bool)
	Set(ref, value string) error
	Has(ref string) bool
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

func secretStoreGetManyChecked(store SecretStore, refs []string) (map[string]string, error) {
	if checked, ok := store.(checkedManySecretStore); ok {
		return checked.GetManyChecked(refs)
	}
	values := make(map[string]string, len(refs))
	for _, ref := range refs {
		value, found, err := secretStoreGetChecked(store, ref)
		if err != nil {
			return nil, err
		}
		if found {
			values[ref] = value
		}
	}
	return values, nil
}
