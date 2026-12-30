package agent

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"novera/internal/jsonsafe"
)

func parseArgs(raw string) map[string]any {
	out := map[string]any{}
	if err := jsonsafe.Unmarshal([]byte(strings.TrimSpace(raw)), &out); err != nil {
		return nil
	}
	return out
}

// Some providers omit the empty object for parameterless calls. Normalize
// that spelling before both event emission and transcript storage. Invalid
// batches must never become provider history or trigger a partial action.
func prepareToolCalls(calls []wireToolCall) bool {
	for i := range calls {
		if strings.TrimSpace(calls[i].Type) == "" {
			calls[i].Type = "function"
		}
		fn := &calls[i].Function
		if strings.TrimSpace(fn.Name) == "" {
			return false
		}
		if strings.TrimSpace(fn.Arguments) == "" {
			fn.Arguments = "{}"
		} else if parseArgs(fn.Arguments) == nil {
			return false
		}
	}
	return true
}

func getStr(args map[string]any, key string) string {
	if v, ok := args[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func getBool(args map[string]any, key string) bool {
	if v, ok := args[key]; ok {
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return false
}

func getStrSlice(args map[string]any, key string) []string {
	raw, _ := args[key].([]any)
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func clip(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max]) + "\n…(truncated — refine your query or request a specific section to see more)"
	}
	return s
}

// recoveryHint appends an actionable next step to common workspace errors so a
// weak model self-corrects instead of repeating the failing call.
func recoveryHint(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return ` — the path was not found; call list_dir("") or list_files to find the correct workspace-relative path.`
	case strings.Contains(err.Error(), "escapes the workspace"):
		return " — paths must be inside the open workspace (no .. or absolute paths)."
	}
	return ""
}

// Check the tool's declared inputs before preparing an approval. Missing
// content is never interpreted as an intentional request to empty a file.
func validateToolInputs(name string, parameters map[string]any, args map[string]any) error {
	if args == nil {
		return errors.New("arguments must be a JSON object")
	}
	required, _ := parameters["required"].([]string)
	for _, key := range required {
		if value, ok := args[key]; !ok || value == nil {
			return fmt.Errorf("%s is required", key)
		}
	}
	properties, _ := parameters["properties"].(map[string]any)
	for key, value := range args {
		prop, declared := properties[key].(map[string]any)
		if !declared {
			prop, declared = parameters["additionalProperties"].(map[string]any)
			if !declared {
				return fmt.Errorf("unexpected argument %q", clip(key, 100))
			}
		}
		var valid bool
		switch prop["type"] {
		case "string":
			_, valid = value.(string)
		case "boolean":
			_, valid = value.(bool)
		case "array":
			items, ok := value.([]any)
			valid = ok
			schema, _ := prop["items"].(map[string]any)
			for index, item := range items {
				switch schema["type"] {
				case "string":
					if _, ok := item.(string); !ok {
						return fmt.Errorf("%s[%d] must be a string", key, index)
					}
				case "object":
					object, _ := item.(map[string]any)
					if err := validateToolInputs("", schema, object); err != nil {
						return fmt.Errorf("%s[%d]: %w", key, index, err)
					}
				}
			}
		case "object":
			object, ok := value.(map[string]any)
			if ok {
				if err := validateToolInputs("", prop, object); err != nil {
					return fmt.Errorf("%s: %w", key, err)
				}
			}
			valid = ok
		case "integer":
			n, ok := value.(float64)
			valid = ok && float64(int64(n)) == n
		default:
			return fmt.Errorf("unsupported argument type for %q", key)
		}
		if !valid {
			return fmt.Errorf("%s must be of type %v", key, prop["type"])
		}
	}
	if name == "run_command" && strings.ContainsAny(getStr(args, "command"), "\r\n\x00") {
		return errors.New("supply one command line at a time")
	}
	return nil
}

// Directory arguments may carry a trailing separator. Do not Clean them:
// traversal and absolute paths must still reach the containment checks intact.
func directoryArgument(value string) string {
	trimmed := strings.TrimRight(value, "/"+string(filepath.Separator))
	if trimmed == "" && value != "" {
		return value
	}
	return trimmed
}
