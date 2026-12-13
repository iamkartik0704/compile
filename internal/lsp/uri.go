package lsp

import (
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
)

// ToLspURI produces a canonical file:// URI byte-identical to Monaco's monaco.Uri.file().
// On Windows, "C:\foo\bar baz.cpp" becomes "file:///c%3A/foo/bar%20baz.cpp".
func ToLspURI(absPath string) string {
	absPath = strings.TrimSpace(absPath)
	if absPath == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(absPath), "file://") {
		return absPath
	}

	cleaned, err := filepath.Abs(absPath)
	if err == nil {
		absPath = cleaned
	}

	slashed := filepath.ToSlash(absPath)
	parts := strings.Split(slashed, "/")
	for i, p := range parts {
		if i == 0 && runtime.GOOS == "windows" && len(p) == 2 && p[1] == ':' {
			// Lowercase drive letter + percent-encoded colon ("c%3A")
			parts[i] = strings.ToLower(p[:1]) + "%3A"
			continue
		}
		parts[i] = url.PathEscape(p)
	}

	joined := strings.Join(parts, "/")
	if !strings.HasPrefix(joined, "/") {
		joined = "/" + joined
	}
	return "file://" + joined
}

// URIToPath converts an LSP file:// URI back to an OS filesystem path preserving casing.
func URIToPath(uri string) string {
	uri = strings.TrimSpace(uri)
	if uri == "" {
		return ""
	}

	u, err := url.Parse(uri)
	if err != nil || !strings.EqualFold(u.Scheme, "file") {
		p := strings.TrimPrefix(uri, "file://")
		if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		return filepath.Clean(p)
	}

	decoded, err := url.PathUnescape(u.Path)
	if err != nil {
		decoded = u.Path
	}
	if runtime.GOOS == "windows" && len(decoded) >= 3 && decoded[0] == '/' && decoded[2] == ':' {
		decoded = decoded[1:]
	}
	return filepath.FromSlash(decoded)
}

// NormalizeCanonicalPath builds the lowercase forward-slash lookup key for diagnosticCache.
func NormalizeCanonicalPath(filePath string) string {
	if filePath == "" {
		return ""
	}
	cleaned := filePath
	if unescaped, err := url.PathUnescape(filePath); err == nil {
		cleaned = unescaped
	}
	lower := strings.ToLower(cleaned)
	switch {
	case strings.HasPrefix(lower, "file:///"):
		cleaned = cleaned[len("file:///"):]
	case strings.HasPrefix(lower, "file://"):
		cleaned = cleaned[len("file://"):]
	}
	cleaned = strings.ReplaceAll(cleaned, "\\", "/")
	cleaned = strings.TrimRight(cleaned, "/")
	return strings.TrimSpace(strings.ToLower(cleaned))
}
