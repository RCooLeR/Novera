package settings

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"novera/internal/netsafe"
)

// Base URLs are persisted in plaintext. Keep query parameters, fragments
// and userinfo out even when reading older settings or malformed input.
func validateProviderURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if strings.ContainsAny(raw, "?#") || sanitizeBaseURL(raw) != raw {
		return errors.New("remove credentials, query parameters and fragments from the provider URL and enter credentials in the API key field")
	}
	if err := netsafe.ValidateEndpoint(raw); err != nil {
		return fmt.Errorf("use a public provider address or localhost for local models: %w", err)
	}
	return nil
}

// sanitizeBaseURL strips any embedded userinfo (user:pass@) from a base URL so
// credentials accidentally pasted into the URL never land in plaintext config;
// credentials belong in the dedicated secret store. Even if URL parsing fails,
// an unambiguous hierarchical authority has its userinfo removed before the
// invalid remainder is retained for the UI to correct.
func sanitizeBaseURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	if raw == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return stripMalformedURLUserinfo(raw)
	}
	if u.User != nil {
		u.User = nil
		return u.String()
	}
	return raw
}

func stripMalformedURLUserinfo(raw string) string {
	authorityStart := -1
	if strings.HasPrefix(raw, "//") {
		authorityStart = 2
	} else if schemeEnd := strings.Index(raw, "://"); schemeEnd > 0 {
		authorityStart = schemeEnd + 3
	}
	if authorityStart < 0 {
		return raw
	}
	authorityEnd := len(raw)
	for _, separator := range []byte{'/', '?', '#'} {
		if index := strings.IndexByte(raw[authorityStart:], separator); index >= 0 && authorityStart+index < authorityEnd {
			authorityEnd = authorityStart + index
		}
	}
	authority := raw[authorityStart:authorityEnd]
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		return raw[:authorityStart] + authority[at+1:] + raw[authorityEnd:]
	}
	return raw
}

// llmCredentialRef returns the backend-owned credential handle for the exact
// provider and network origin. A credential therefore stops being usable when
// either its provider or destination origin changes.
func llmCredentialRef(in LLM) (string, error) {
	provider := strings.ToLower(strings.TrimSpace(in.Provider))
	if provider == "" {
		return "", errors.New("an LLM provider is required")
	}
	raw := sanitizeBaseURL(in.BaseURL)
	u, err := url.Parse(raw)
	if err != nil || u == nil {
		return "", errors.New("the LLM base URL is invalid")
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return "", errors.New("the LLM base URL must use http or https")
	}
	host := strings.ToLower(strings.TrimSpace(u.Host))
	if host == "" || u.Hostname() == "" {
		return "", errors.New("the LLM base URL must include a host")
	}
	// The key is intentionally scoped to the origin, rather than a path. The LLM
	// client appends several API paths under the same origin and never follows a
	// cross-host redirect.
	scope := provider + "\n" + scheme + "://" + host
	sum := sha256.Sum256([]byte(scope))
	return fmt.Sprintf("%s%x", llmAPIKeyPrefix, sum[:]), nil
}

// ExpectedLLMAPIKeyRef returns the backend-owned credential handle for this
// exact provider origin. Secret consumers must compare a persisted APIKeyRef
// with this value again at point of use: a preserved legacy ref represents
// migration/recovery evidence, not authority to send that credential.
func ExpectedLLMAPIKeyRef(in LLM) (string, error) {
	return llmCredentialRef(in)
}

func isLLMAPIKeyRef(ref string) bool {
	return ref == legacyLLMAPIKeyRef || strings.HasPrefix(ref, llmAPIKeyPrefix)
}
