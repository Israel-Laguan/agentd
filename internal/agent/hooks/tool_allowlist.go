package hooks

import "strings"

// ProfileAllowlist normalizes the configured names. nil (empty input) means every
// tool is allowed; a non-empty list of only blank names allows none.
func ProfileAllowlist(tools []string) map[string]bool {
	if len(tools) == 0 {
		return nil
	}
	allowed := make(map[string]bool, len(tools))
	for _, tool := range tools {
		if name := strings.ToLower(strings.TrimSpace(tool)); name != "" {
			allowed[name] = true
		}
	}
	return allowed
}

// AllowsTool reports whether name is allowed by the normalized profile list.
func AllowsTool(allowed map[string]bool, name string) bool {
	if allowed == nil {
		return true
	}
	return allowed[strings.ToLower(strings.TrimSpace(name))]
}
