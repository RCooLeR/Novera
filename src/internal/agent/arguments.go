package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
)

func parseArgs(raw string) map[string]any {
	out := map[string]any{}
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &out); err != nil {
		return nil
	}
	return out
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
		prop, _ := properties[key].(map[string]any)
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
			_, valid = value.(map[string]any)
		case "integer":
			n, ok := value.(float64)
			valid = ok && float64(int64(n)) == n
		default:
			continue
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
