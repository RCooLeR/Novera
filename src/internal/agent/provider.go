package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"novera/internal/netsafe"
	"novera/internal/providerhttp"
)

// --- completion (non-streaming, tools) ---

func (s *Service) complete(ctx context.Context, runID, base, model, key string, msgs []wireMsg, tools []wireToolDef) (completion, error) {
	// Re-check at the request boundary as defense in depth. Start performs the
	// same checks before admitting a run, while this guard also protects direct
	// callers and future retry paths from ever attaching a key to remote HTTP.
	if err := netsafe.ValidateEndpoint(base); err != nil {
		return completion{}, err
	}
	if err := netsafe.ValidateCredentialTransport(base, key); err != nil {
		return completion{}, err
	}
	if err := validateProviderMessages(msgs); err != nil {
		return completion{}, err
	}
	body := completionRequest{Model: model, Messages: msgs, Stream: false}
	if len(tools) > 0 {
		body.Tools = tools
		body.ToolChoice = "auto"
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return completion{}, err
	}
	endpoint := strings.TrimRight(base, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return completion{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	started := time.Now()
	resp, err := s.http.Do(req)
	if err != nil {
		s.recordCompletionDebug(runID, model, endpoint, msgs, tools, len(raw), 0, time.Since(started), nil, err)
		return completion{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		detail := providerhttp.ReadErrorDetail(resp, key)
		s.recordCompletionDebug(runID, model, endpoint, msgs, tools, len(raw), resp.StatusCode, time.Since(started), []byte(detail), nil)
		return completion{}, fmt.Errorf("provider HTTP %d: %s", resp.StatusCode, detail)
	}
	rawResp, readErr := providerhttp.ReadAll(resp, providerhttp.MaxCompletionResponseBytes)
	s.recordCompletionDebug(runID, model, endpoint, msgs, tools, len(raw), resp.StatusCode, time.Since(started), rawResp, readErr)
	if readErr != nil {
		return completion{}, fmt.Errorf("could not read provider response: %w", readErr)
	}
	var parsed completionResponse
	if err := json.Unmarshal(rawResp, &parsed); err != nil {
		return completion{}, err
	}
	if len(parsed.Choices) == 0 {
		return completion{}, errors.New("provider returned no choices")
	}
	if err := providerhttp.CheckFinishReason(parsed.Choices[0].FinishReason); err != nil {
		return completion{}, err
	}
	result := completion{Content: parsed.Choices[0].Message.Content, ToolCalls: parsed.Choices[0].Message.ToolCalls}
	if err := validateCompletionPayload(result); err != nil {
		return completion{}, err
	}
	return result, nil
}

func (s *Service) recordCompletionDebug(runID, model, endpoint string, msgs []wireMsg, tools []wireToolDef, requestBytes, statusCode int, duration time.Duration, rawResp []byte, err error) {
	if s == nil || s.debug == nil {
		return
	}
	body, truncated, redacted := debugResponsePreview(rawResp)
	entry := AgentDebugEntry{
		RunID:             runID,
		Event:             "completion_response",
		Model:             model,
		Endpoint:          auditURLSummary(endpoint),
		StatusCode:        statusCode,
		DurationMs:        duration.Milliseconds(),
		MessageCount:      len(msgs),
		Tools:             debugToolNames(tools),
		ToolsDisabled:     len(tools) == 0,
		RequestBytes:      requestBytes,
		ResponseBytes:     len(rawResp),
		ResponseTruncated: truncated || errors.Is(err, providerhttp.ErrResponseTooLarge),
		ResponseRedacted:  redacted,
		ResponsePreview:   body,
	}
	if err != nil {
		if errors.Is(err, providerhttp.ErrResponseTooLarge) {
			entry.Error = err.Error()
		} else {
			entry.Error = fmt.Sprintf("%T (details redacted)", err)
		}
	}
	s.debug.record(entry)
}

func debugToolNames(tools []wireToolDef) []string {
	if len(tools) == 0 {
		return nil
	}
	out := make([]string, 0, len(tools))
	for _, t := range tools {
		out = append(out, t.Function.Name)
	}
	return out
}
