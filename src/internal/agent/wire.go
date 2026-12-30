package agent

import "encoding/json"

type completion struct {
	Content   string
	ToolCalls []wireToolCall
}

type wireMsg struct {
	Role       string         `json:"role"`
	Content    string         `json:"content,omitempty"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	Name       string         `json:"name,omitempty"`
}

// An empty successful tool response still needs an explicit content field.
func (msg wireMsg) MarshalJSON() ([]byte, error) {
	type payload wireMsg
	if msg.Role != "tool" {
		return json.Marshal(payload(msg))
	}
	return json.Marshal(struct {
		payload
		Content string `json:"content"`
	}{payload(msg), msg.Content})
}

type wireToolCall struct {
	ID       string   `json:"id"`
	Type     string   `json:"type"`
	Function wireFunc `json:"function"`
}

type wireFunc struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type wireToolDef struct {
	Type     string       `json:"type"`
	Function wireToolFunc `json:"function"`
}

type wireToolFunc struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

type completionRequest struct {
	Model      string        `json:"model"`
	Messages   []wireMsg     `json:"messages"`
	Tools      []wireToolDef `json:"tools,omitempty"`
	Stream     bool          `json:"stream"`
	ToolChoice string        `json:"tool_choice,omitempty"`
}

type completionResponse struct {
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content   string         `json:"content"`
			ToolCalls []wireToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
}
