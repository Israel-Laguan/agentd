package sandbox

import (
	"fmt"
	"regexp"
	"strings"
)

const redactedToken = "[REDACTED]"

type Scrubber interface {
	Scrub(value string) string
}

type regexScrubber struct {
	patterns []*regexp.Regexp
}

func NewScrubber(customPatterns []string) Scrubber {
	patterns := make([]*regexp.Regexp, 0, len(defaultScrubPatterns)+len(customPatterns))
	for _, pattern := range defaultScrubPatterns {
		patterns = append(patterns, regexp.MustCompile(pattern))
	}
	for _, pattern := range customPatterns {
		trimmed := strings.TrimSpace(pattern)
		if trimmed == "" {
			continue
		}
		compiled, err := regexp.Compile(trimmed)
		if err != nil {
			continue
		}
		patterns = append(patterns, compiled)
	}
	return regexScrubber{patterns: patterns}
}

// ValidateScrubPatterns reports the first custom pattern NewScrubber would
// silently drop because it does not compile, so a bad redaction rule is a
// load-time error instead of a secret that leaks.
func ValidateScrubPatterns(customPatterns []string) error {
	for _, pattern := range customPatterns {
		trimmed := strings.TrimSpace(pattern)
		if trimmed == "" {
			continue
		}
		if _, err := regexp.Compile(trimmed); err != nil {
			return fmt.Errorf("invalid pattern %q: %w", pattern, err)
		}
	}
	return nil
}

func (s regexScrubber) Scrub(value string) string {
	scrubbed := value
	for _, pattern := range s.patterns {
		scrubbed = pattern.ReplaceAllString(scrubbed, redactedToken)
	}
	return scrubbed
}

var defaultScrubPatterns = []string{
	`(?i)sk-[A-Za-z0-9]{20,}`,
	`gh[pousr]_[A-Za-z0-9]{30,}`,
	`github_pat_[A-Za-z0-9_]{20,}`,
	`AKIA[0-9A-Z]{16}`,
	`xox[abprs]-[A-Za-z0-9-]+`,
	// A key inside JSON has escaped newlines, and a cut one has no END line.
	// An encrypted one starts with header lines, such as DEK-Info.
	`-----BEGIN [A-Z ]*PRIVATE KEY-----((\s|\\+[nr])+[A-Za-z][A-Za-z-]*:[^\n\\]*)*[A-Za-z0-9+/=\s\\]*(-----END [A-Z ]*PRIVATE KEY-----)?`,
	`Bearer\s+[A-Za-z0-9._~+/\-]+=*`,
	`(?i)bearer\s+[A-Za-z0-9._~+/\-]{8,}=*`,
	// A quoted key, as in JSON, itself quoted or not: only its value goes, not the fields after it.
	`(?i)(api[_-]?key|secret|token|password|passwd|credential)[\\"']+\s*[=:]\s*(\\+".*?\\+"|"([^"\\]|\\.)*"|'[^']*'|[\\"']*[^"',\s\\}]+)`,
	`(?i)(api[_-]?key|secret|token|password|passwd|credential)\s*[=:]\s*\S+`,
}
