package client

import (
	"path"
	"strings"
)

// CheckNASPath returns why p is not a NAS path the provider sends, or "": it
// must be absolute and clean, without a backslash or NUL, and name at least a
// shared folder. Its first segment is the shared folder.
func CheckNASPath(p string) string {
	switch {
	case !strings.HasPrefix(p, "/") || path.Clean(p) != p:
		return "must be an absolute, clean path such as /share/folder, without a trailing slash"
	case strings.ContainsAny(p, "\\\x00"):
		return "must not contain a backslash or NUL"
	case p == "/":
		return "must name a shared folder"
	}

	return ""
}

// NASPathSegments splits a path CheckNASPath accepts into its segments, the
// shared folder first.
func NASPathSegments(p string) []string {
	return strings.Split(strings.TrimPrefix(p, "/"), "/")
}

// leafProblem returns why name cannot be a single file or folder name, or "".
func leafProblem(name string) string {
	switch {
	case name == "" || name == "." || name == "..":
		return "is not a file or folder name"
	case strings.ContainsAny(name, "/\\\x00"):
		return "contains a slash, backslash or NUL"
	}

	return ""
}
