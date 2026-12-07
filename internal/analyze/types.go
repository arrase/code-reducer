package analyze

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Symbol represents an exported or top-level code symbol extracted statically.
type Symbol struct {
	Name      string
	Kind      string
	Signature string
	File      string
	Line      int
	Doc       string
}

// FileInfo holds deterministic static metadata for a single source file.
type FileInfo struct {
	RelPath     string
	BaseName    string
	Language    string
	Content     string
	ContentHash string
	LineCount   int
	Imports     []string
	Symbols     []Symbol
	Outline     string
	OutlineHash string
}

// Module represents a directory containing one or more non-test source files.
type Module struct {
	Path            string
	DocPath         string
	PackageName     string
	Files           []FileInfo
	TestFileCount   int
	DependsOn       []string
	UsedBy          []string
	ExternalDeps    []string
	PublicSymbols   []Symbol
	TotalBytes      int
	StaticFacts     string
	StaticFactsHash string
}

// Manifest holds the capped contents of a project build/config manifest file.
type Manifest struct {
	RelPath string
	Content string
}

// RepoSnapshot is the complete deterministic static analysis output for a repository.
type RepoSnapshot struct {
	RepoName          string
	ModuleRoot        string
	Modules           []*Module
	ModuleByPath      map[string]*Module
	Manifests         []Manifest
	RepoMap           string
	RepoMapHash       string
	ManifestsHash     string
	DependencyMermaid string
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func hashParts(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s\n", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func buildFileOutline(f *FileInfo) string {
	var b strings.Builder
	fmt.Fprintf(&b, "File: %s (%s, %d lines)\n", f.RelPath, f.Language, f.LineCount)
	if len(f.Imports) > 0 {
		fmt.Fprintf(&b, "Imports: %s\n", strings.Join(f.Imports, ", "))
	}
	if len(f.Symbols) > 0 {
		b.WriteString("Symbols:\n")
		for _, s := range f.Symbols {
			fmt.Fprintf(&b, "- %s %s (L%d)\n", s.Kind, s.Signature, s.Line)
		}
	}
	return strings.TrimSpace(b.String())
}
