package syncengine

import (
	"path"
	"strings"
)

// DefaultIgnorePatterns are always excluded so temporary files and Syncthing migration artifacts never sync.
var DefaultIgnorePatterns = []string{
	".kitchensync-tmp-*",
	".stfolder",
	".stversions",
	".stversions/**",
	".stignore",
	".DS_Store",
	"Thumbs.db",
}

type IgnoreMatcher struct {
	patterns []string
}

func NewIgnoreMatcher(rawPatterns string) *IgnoreMatcher {
	patterns := append([]string{}, DefaultIgnorePatterns...)
	for _, line := range strings.Split(rawPatterns, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		patterns = append(patterns, strings.TrimPrefix(line, "/"))
	}
	return &IgnoreMatcher{patterns: patterns}
}

// Match returns true if relPath (forward-slash separated, relative to folder root) should be ignored.
func (m *IgnoreMatcher) Match(relPath string) bool {
	relPath = strings.TrimPrefix(path.Clean(strings.ReplaceAll(relPath, "\\", "/")), "/")
	if relPath == "" || relPath == "." {
		return false
	}
	segments := strings.Split(relPath, "/")

	for _, pat := range m.patterns {
		pat = strings.TrimSuffix(pat, "/")
		if pat == "" {
			continue
		}
		if strings.HasSuffix(pat, "/**") {
			prefix := strings.TrimSuffix(pat, "/**")
			if relPath == prefix || strings.HasPrefix(relPath, prefix+"/") {
				return true
			}
			continue
		}
		if strings.Contains(pat, "/") {
			if ok, _ := path.Match(pat, relPath); ok {
				return true
			}
			continue
		}
		// Pattern without slash matches any path segment (file or parent directory).
		for _, seg := range segments {
			if ok, _ := path.Match(pat, seg); ok {
				return true
			}
		}
	}
	return false
}
