package secret

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

func (s *Store) load() {
	s.data = map[string]string{}
	s.healthErr = nil
	s.malformedDigest = [32]byte{}
	b, err := readSecretStoreFile(s.path)
	if err != nil {
		if errors.Is(err, errSecretStoreTooLarge) {
			s.healthErr = &StoreCorruptionError{Path: s.path, Cause: err}
		} else if !os.IsNotExist(err) {
			s.healthErr = fmt.Errorf("read encrypted secret store %q: %w", s.path, err)
		}
		return
	}
	loaded, err := parseSecretStore(b)
	if err != nil {
		s.malformedDigest = sha256.Sum256(b)
		s.healthErr = &StoreCorruptionError{Path: s.path, Cause: err}
		return
	}
	s.data = loaded
}

func readSecretStoreFile(path string) ([]byte, error) {
	if err := inspectSecretStorePath(path); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSecretStoreBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxSecretStoreBytes {
		return nil, fmt.Errorf("%w (%d-byte limit)", errSecretStoreTooLarge, maxSecretStoreBytes)
	}
	return b, nil
}

// parseSecretStore retains compatibility with the unversioned ref->ciphertext
// object written by every released Novera version. It tokenizes the object
// before constructing the map so duplicate keys cannot be silently resolved by
// encoding/json's last-value-wins behavior.
func parseSecretStore(data []byte) (map[string]string, error) {
	if len(data) > maxSecretStoreBytes {
		return nil, fmt.Errorf("%w (%d-byte limit)", errSecretStoreTooLarge, maxSecretStoreBytes)
	}
	if !utf8.Valid(data) {
		return nil, errors.New("secret store is not valid UTF-8 JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	first, err := dec.Token()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("secret store is empty")
		}
		return nil, fmt.Errorf("decode top-level secret store: %w", err)
	}
	opening, ok := first.(json.Delim)
	if !ok || opening != '{' {
		return nil, errors.New("top-level JSON value must be an object")
	}

	loaded := make(map[string]string)
	for dec.More() {
		keyToken, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("decode secret ref: %w", err)
		}
		ref, ok := keyToken.(string)
		if !ok {
			return nil, errors.New("secret store object contains a non-string key")
		}
		if len(ref) == 0 || strings.TrimSpace(ref) == "" {
			return nil, errors.New("secret store contains an empty ref")
		}
		if len(ref) > maxSecretRefBytes {
			return nil, fmt.Errorf("secret ref exceeds the %d-byte limit", maxSecretRefBytes)
		}
		if _, duplicate := loaded[ref]; duplicate {
			return nil, fmt.Errorf("secret store contains duplicate ref %q", ref)
		}
		if len(loaded) >= maxSecretEntries {
			return nil, fmt.Errorf("secret store exceeds the %d-entry limit", maxSecretEntries)
		}

		var ciphertext string
		if err := dec.Decode(&ciphertext); err != nil {
			return nil, fmt.Errorf("decode ciphertext for ref %q: %w", ref, err)
		}
		if err := validateCiphertextShape(ciphertext); err != nil {
			return nil, fmt.Errorf("ciphertext for ref %q is invalid: %w", ref, err)
		}
		loaded[ref] = ciphertext
	}
	closing, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("decode closing secret store object: %w", err)
	}
	if delim, ok := closing.(json.Delim); !ok || delim != '}' {
		return nil, errors.New("secret store object is not properly terminated")
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("multiple top-level JSON values")
		}
		return nil, fmt.Errorf("decode trailing secret store data: %w", err)
	}
	return loaded, nil
}
