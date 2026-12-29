package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"

	"novera/internal/netsafe"
)

func (s *Service) runHTTPRequest(parent context.Context, args map[string]any) (string, error) {
	method, err := httpToolMethod(getStr(args, "method"))
	if err != nil {
		return "", err
	}
	rawURL, err := normalizeHTTPToolURL(getStr(args, "url"))
	if err != nil {
		return "", err
	}
	body := getStr(args, "body")
	if len([]byte(body)) > httpToolMaxBodyBytes {
		return "", fmt.Errorf("request body is too large: %d bytes exceeds %d", len([]byte(body)), httpToolMaxBodyBytes)
	}
	headers, err := httpToolHeaders(args)
	if err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(parent, httpToolTimeout)
	defer cancel()

	var reader io.Reader = http.NoBody
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Novera-Agent/1.0")
	for name, value := range headers {
		req.Header.Set(name, value)
	}

	resp, err := agentHTTPClient().Do(req)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", fmt.Errorf("HTTP request timed out after %s", httpToolTimeout)
		}
		if parent.Err() != nil {
			return "", errors.New("HTTP request cancelled")
		}
		return "", err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, httpToolMaxResponseBytes+1))
	if err != nil {
		return "", err
	}
	truncated := len(raw) > httpToolMaxResponseBytes
	if truncated {
		raw = raw[:httpToolMaxResponseBytes]
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n", resp.Proto, resp.Status)
	fmt.Fprintf(&b, "url: %s\n", resp.Request.URL.String())
	if ct := strings.TrimSpace(resp.Header.Get("Content-Type")); ct != "" {
		fmt.Fprintf(&b, "content-type: %s\n", ct)
	}
	if resp.ContentLength >= 0 {
		fmt.Fprintf(&b, "content-length: %d\n", resp.ContentLength)
	}
	fmt.Fprintf(&b, "body-bytes-read: %d", len(raw))
	if truncated {
		b.WriteString(" (truncated)")
	}
	b.WriteString("\n\n")

	if len(raw) == 0 {
		b.WriteString("(empty body)")
		return b.String(), nil
	}
	if !isTextHTTPResponse(resp.Header.Get("Content-Type"), raw) {
		b.WriteString("(binary or non-UTF-8 response body omitted)")
		return b.String(), nil
	}
	b.Write(raw)
	return b.String(), nil
}

func httpToolMethod(raw string) (string, error) {
	method := strings.ToUpper(strings.TrimSpace(raw))
	if method == "" {
		method = http.MethodGet
	}
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return method, nil
	default:
		return "", fmt.Errorf("unsupported HTTP method %q", raw)
	}
}

func normalizeHTTPToolURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("url is required")
	}
	if len([]byte(raw)) > httpToolMaxURLBytes {
		return "", fmt.Errorf("url is too long: %d bytes exceeds %d", len([]byte(raw)), httpToolMaxURLBytes)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.User != nil {
		return "", errors.New("refusing URL-embedded credentials; pass explicit headers only when the user approves them")
	}
	u.Fragment = ""
	out := u.String()
	if err := netsafe.ValidateEndpoint(out); err != nil {
		return "", err
	}
	return out, nil
}

func httpToolHeaders(args map[string]any) (map[string]string, error) {
	raw, ok := args["headers"]
	if !ok || raw == nil {
		return nil, nil
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New("headers must be an object")
	}
	if len(obj) > httpToolMaxHeaders {
		return nil, fmt.Errorf("too many headers: %d exceeds %d", len(obj), httpToolMaxHeaders)
	}
	out := make(map[string]string, len(obj))
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, rawName := range keys {
		name := http.CanonicalHeaderKey(strings.TrimSpace(rawName))
		if !isHTTPHeaderToken(name) {
			return nil, fmt.Errorf("invalid header name %q", rawName)
		}
		if isForbiddenHTTPToolHeader(name) {
			return nil, fmt.Errorf("header %q is not allowed for this tool", name)
		}
		value, ok := obj[rawName].(string)
		if !ok {
			return nil, fmt.Errorf("header %q must have a string value", rawName)
		}
		if strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("header %q contains a newline", rawName)
		}
		if len([]byte(value)) > httpToolMaxHeaderValueBytes {
			return nil, fmt.Errorf("header %q is too large", rawName)
		}
		out[name] = value
	}
	return out, nil
}

func isForbiddenHTTPToolHeader(name string) bool {
	switch strings.ToLower(name) {
	case "host", "content-length", "transfer-encoding", "connection", "upgrade", "cookie":
		return true
	default:
		return false
	}
}

func isHTTPHeaderToken(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case strings.ContainsRune("!#$%&'*+-.^_`|~", r):
		default:
			return false
		}
	}
	return true
}

func isTextHTTPResponse(contentType string, body []byte) bool {
	if bytes.Contains(body, []byte{0}) || !utf8.Valid(body) {
		return false
	}
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	if ct == "" {
		return true
	}
	if strings.HasPrefix(ct, "text/") {
		return true
	}
	switch {
	case ct == "application/json", ct == "application/xml", ct == "application/javascript", ct == "application/x-www-form-urlencoded":
		return true
	case strings.HasSuffix(ct, "+json"), strings.HasSuffix(ct, "+xml"):
		return true
	default:
		return false
	}
}

func agentHTTPClient() *http.Client {
	redirectPolicy := netsafe.RedirectPolicy(5)
	return &http.Client{
		Transport: netsafe.NewTransport(),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if err := netsafe.ValidateEndpoint(req.URL.String()); err != nil {
				return err
			}
			if err := redirectPolicy(req, via); err != nil {
				if len(via) > 0 && sameHTTPToolRedirectHost(req.URL, via[0].URL) {
					return nil
				}
				return err
			}
			return nil
		},
	}
}

func sameHTTPToolRedirectHost(next, original *url.URL) bool {
	if next == nil || original == nil {
		return false
	}
	if !strings.EqualFold(next.Scheme, original.Scheme) {
		return false
	}
	nextHost := strings.ToLower(strings.TrimSuffix(next.Hostname(), "."))
	origHost := strings.ToLower(strings.TrimSuffix(original.Hostname(), "."))
	if nextHost == "" || origHost == "" || net.ParseIP(nextHost) != nil || net.ParseIP(origHost) != nil {
		return false
	}
	nextBase, nextWWW := stripHTTPToolWWW(nextHost)
	origBase, origWWW := stripHTTPToolWWW(origHost)
	if nextBase == "" || nextBase != origBase || nextWWW == origWWW {
		return false
	}
	return canonicalHTTPToolPort(next) == canonicalHTTPToolPort(original)
}

func stripHTTPToolWWW(host string) (string, bool) {
	if strings.HasPrefix(host, "www.") {
		return strings.TrimPrefix(host, "www."), true
	}
	return host, false
}

func canonicalHTTPToolPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}
