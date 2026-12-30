package llm

import (
	"bufio"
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

func (s *Service) stream(ctx context.Context, lease *requestLease, base, key string, raw []byte, timeout time.Duration, cancelTimeout context.CancelFunc) {
	defer s.finishRequest(lease)
	defer cancelTimeout()
	id := lease.id
	seq := 0
	emitError := func(message string) {
		seq++
		s.emit(EventError, errorEvent{ID: id, Seq: seq, Message: message})
	}
	emitDelta := func(delta string) {
		seq++
		s.emit(EventDelta, deltaEvent{ID: id, Seq: seq, Delta: delta})
	}
	emitDone := func() {
		seq++
		s.emit(EventDone, doneEvent{ID: id, Seq: seq})
	}

	if err := netsafe.ValidateCredentialTransport(base, key); err != nil {
		emitError(err.Error())
		return
	}

	endpoint := strings.TrimRight(base, "/") + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		emitError(err.Error())
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}

	resp, err := s.http.Do(httpReq)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return // user cancel or overall deadline
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			emitError(requestTimeoutMessage(timeout, false))
			return
		}
		emitError(friendlyErr(err, base))
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		detail := providerhttp.ReadErrorDetail(resp, key)
		emitError(fmt.Sprintf("Provider HTTP %d: %s", resp.StatusCode, detail))
		return
	}

	streamErr := consumeChatStream(ctx, resp, nil, emitDelta)
	if errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		emitError(requestTimeoutMessage(timeout, seq > 0))
		return
	}
	if streamErr != nil {
		emitError(streamErr.Error())
		return
	}
	emitDone()
}

// consumeChatStream parses one OpenAI-compatible SSE response through hard
// aggregate and per-event byte budgets. SSE data fields are accumulated until
// the blank-line event boundary; an unterminated final event is not dispatched.
func consumeChatStream(ctx context.Context, resp *http.Response, onActivity func(), onDelta func(string)) error {
	r, err := providerhttp.NewBoundedReader(resp, providerhttp.MaxStreamResponseBytes)
	if err != nil {
		return err
	}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	state := streamParseState{}
	var eventData strings.Builder
	hasEventData := false
	firstLine := true

	dispatch := func() (bool, error) {
		payload := eventData.String()
		eventData.Reset()
		hasEventData = false
		return state.consume(payload, onDelta)
	}

	for scanner.Scan() {
		if onActivity != nil {
			onActivity()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		line := scanner.Text()
		if firstLine {
			line = strings.TrimPrefix(line, "\ufeff")
			firstLine = false
		}
		if line == "" {
			if hasEventData {
				done, err := dispatch()
				if err != nil {
					return err
				}
				if done {
					return nil
				}
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}

		field, value := line, ""
		if colon := strings.IndexByte(line, ':'); colon >= 0 {
			field, value = line[:colon], line[colon+1:]
			if strings.HasPrefix(value, " ") {
				value = value[1:]
			}
		}
		if field != "data" {
			continue
		}
		additional := len(value)
		if hasEventData {
			additional++ // SSE joins multiple data fields with one newline.
		}
		if eventData.Len()+additional > maxSSEEventBytes {
			return fmt.Errorf("provider sent an SSE event larger than %d bytes", maxSSEEventBytes)
		}
		if hasEventData {
			eventData.WriteByte('\n')
		}
		eventData.WriteString(value)
		hasEventData = true
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if state.completed {
		return nil
	}
	return errors.New("provider stream ended before a completion marker")
}

type streamParseState struct {
	completed bool
}

func (s *streamParseState) consume(data string, onDelta func(string)) (bool, error) {
	data = strings.TrimSpace(data)
	if data == "" {
		return false, nil
	}
	if data == "[DONE]" {
		return true, nil
	}
	var chunk streamChunk
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		return false, errors.New("provider sent malformed streaming JSON")
	}
	if chunk.Error != nil {
		message := truncateProtocolMessage(strings.TrimSpace(chunk.Error.Message), maxProviderErrorMessageBytes)
		if message == "" {
			message = "unspecified provider error"
		}
		return false, fmt.Errorf("provider stream error: %s", message)
	}

	if len(chunk.Choices) == 0 {
		if chunk.Choices != nil && chunk.Usage == nil && chunk.PromptFilterResults == nil &&
			chunk.PromptAnnotations == nil && chunk.ContentFilterResults == nil {
			return false, nil
		}
		// OpenAI usage frames and Azure OpenAI prompt/content-filter annotation
		// frames legitimately have no choices and do not complete the stream.
		if isJSONObject(chunk.Usage) || isJSONArray(chunk.PromptFilterResults) ||
			isJSONArray(chunk.PromptAnnotations) || isJSONObject(chunk.ContentFilterResults) {
			return false, nil
		}
		return false, errors.New("provider sent a streaming record without choices or recognized metadata")
	}
	if len(chunk.Choices) != 1 {
		return false, errors.New("provider sent an unexpected number of streaming choices")
	}
	choice := chunk.Choices[0]
	if choice == nil {
		return false, errors.New("provider sent a null streaming choice")
	}
	hasText := choice.Delta != nil && choice.Delta.Content != nil && *choice.Delta.Content != ""
	if s.completed {
		if hasText {
			return false, errors.New("provider sent a choice after the stream was already complete")
		}
		// Some providers attach a final empty choice to their usage frame.
		return false, nil
	}

	finished := choice.FinishReason != nil && strings.TrimSpace(*choice.FinishReason) != ""
	if choice.Delta == nil && !isJSONObject(choice.ContentFilterResults) && choice.FinishReason == nil {
		return false, errors.New("provider sent a streaming choice without a delta, finish reason, or annotation")
	}
	if hasText && onDelta != nil {
		onDelta(*choice.Delta.Content)
	}
	if finished {
		if err := providerhttp.CheckFinishReason(*choice.FinishReason); err != nil {
			return false, err
		}
	}
	s.completed = finished
	return false, nil
}

func isJSONObject(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '{'
}

func isJSONArray(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '['
}

func requestTimeoutMessage(timeout time.Duration, partial bool) string {
	if partial {
		return fmt.Sprintf("The response reached the %s request limit. The text received so far is incomplete. Increase Request timeout in Settings to allow longer responses.", timeout)
	}
	return fmt.Sprintf("The provider sent no answer within %s. Check the selected model or increase Request timeout in Settings.", timeout)
}

type streamDelta struct {
	Content *string `json:"content"`
	Role    string  `json:"role"`
}

type streamChoice struct {
	Delta                *streamDelta    `json:"delta"`
	FinishReason         *string         `json:"finish_reason"`
	ContentFilterResults json.RawMessage `json:"content_filter_results"`
}

type streamChunk struct {
	Choices              []*streamChoice `json:"choices"`
	Usage                json.RawMessage `json:"usage"`
	PromptFilterResults  json.RawMessage `json:"prompt_filter_results"`
	PromptAnnotations    json.RawMessage `json:"prompt_annotations"`
	ContentFilterResults json.RawMessage `json:"content_filter_results"`
	Error                *providerError  `json:"error"`
}
