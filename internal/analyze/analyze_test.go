package analyze

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func seedGoTestRepo(t *testing.T, root string) {
	t.Helper()
	writeTestFile(t, root, ".gitignore", "ignored_dir/\n*.log\n")
	writeTestFile(t, root, "go.mod", "module example.com/demo\n\ngo 1.26.0\n")
	writeTestFile(t, root, "Makefile", "test:\n\tgo test ./...\n")
	writeTestFile(t, root, ".golangci.yml", "version: \"2\"\n")
	writeTestFile(t, root, ".github/workflows/ci.yml", "name: CI\n")
	writeTestFile(t, root, "go.sum", "example.com/dep v1.0.0 h1:abc\n")
	writeTestFile(t, root, "wiki/architecture.md", "# Old Docs\n")
	writeTestFile(t, root, "ignored_dir/skip.go", "package skip\n")
	writeTestFile(t, root, "extra_ignored/skip.go", "package extra\n")
	writeTestFile(t, root, "tests_only/foo_test.go", "package tests_only\n")

	// Root entrypoint
	writeTestFile(t, root, "main.go", `package main

import (
	"fmt"
	"example.com/demo/internal/app"
)

func main() {
	fmt.Println(app.Run())
}
`)

	// Leaf package internal/sec (with CRLF line endings + test file + binary file)
	secGo := strings.Join([]string{
		"package sec",
		"",
		"import (",
		"\t\"errors\"",
		"\t\"sync\"",
		")",
		"",
		"// ErrDenied signals access failure. Extra detail ignored in first sentence.",
		"var ErrDenied = errors.New(\"denied\")",
		"",
		"// DefaultMode controls strict checks.",
		"const DefaultMode = \"strict\"",
		"",
		"// LongPrompt tests multiline literal truncation.",
		"const LongPrompt = `line1",
		"line2`",
		"",
		"// Guard protects shared access.",
		"type Guard struct {",
		"\tName   string `json:\"name\"`",
		"\tsecret string",
		"\tmu     sync.Mutex",
		"}",
		"",
		"// Checker verifies permissions.",
		"type Checker interface {",
		"\tCheck(path string) error",
		"}",
		"",
		"// Verify checks input path.",
		"func (g *Guard) Verify(p string) error { return nil }",
		"",
		"func helper() {}",
		"",
		"type hidden struct{}",
		"func (h *hidden) ExportedOnUnexported() {}",
	}, "\r\n")
	writeTestFile(t, root, "internal/sec/guard.go", secGo)
	writeTestFile(t, root, "internal/sec/guard_test.go", "package sec\n")
	writeTestFile(t, root, "internal/sec/blob.dat", "ab\x00cd")

	// Mid-layer package internal/app depending on internal/sec + external dep
	writeTestFile(t, root, "internal/app/app.go", `package app

import (
	"example.com/demo/internal/sec"
	"github.com/spf13/cobra"
)

// Run executes the app workflow.
func Run() string {
	_ = sec.DefaultMode
	_ = cobra.Command{}
	return "ok"
}
`)
}

func assertGoRepoManifestsAndOrder(t *testing.T, snap *RepoSnapshot) {
	t.Helper()
	if snap.ModuleRoot != "example.com/demo" {
		t.Errorf("ModuleRoot = %q, want example.com/demo", snap.ModuleRoot)
	}

	// Verify manifests captured including dotfiles (.golangci.yml, .github/workflows/ci.yml)
	var manifestPaths []string
	for _, m := range snap.Manifests {
		manifestPaths = append(manifestPaths, m.RelPath)
	}
	wantManifests := []string{".github/workflows/ci.yml", ".golangci.yml", "Makefile", "go.mod"}
	if !reflect.DeepEqual(manifestPaths, wantManifests) {
		t.Errorf("Manifests = %v, want %v", manifestPaths, wantManifests)
	}
	if snap.ManifestsHash == "" {
		t.Error("Expected non-empty ManifestsHash")
	}

	// Verify empty container "internal" and test-only dir "tests_only" are NOT modules
	if _, exists := snap.ModuleByPath["internal"]; exists {
		t.Error("Empty container dir 'internal' must not become a Module")
	}
	if _, exists := snap.ModuleByPath["tests_only"]; exists {
		t.Error("Test-only dir 'tests_only' must not become a Module")
	}

	// Verify topological order: internal/sec -> internal/app -> .
	gotOrder := make([]string, len(snap.Modules))
	for i, m := range snap.Modules {
		gotOrder[i] = m.Path
	}
	wantOrder := []string{"internal/sec", "internal/app", "."}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("Topological order = %v, want %v", gotOrder, wantOrder)
	}

	// Verify DocPath conventions
	if snap.ModuleByPath["."].DocPath != "modules/root.md" {
		t.Errorf("root DocPath = %q, want modules/root.md", snap.ModuleByPath["."].DocPath)
	}
	if snap.ModuleByPath["internal/sec"].DocPath != "modules/internal/sec.md" {
		t.Errorf("sec DocPath = %q, want modules/internal/sec.md", snap.ModuleByPath["internal/sec"].DocPath)
	}
}

func assertGoRepoDependencies(t *testing.T, snap *RepoSnapshot) {
	t.Helper()
	secMod := snap.ModuleByPath["internal/sec"]
	appMod := snap.ModuleByPath["internal/app"]
	rootMod := snap.ModuleByPath["."]

	if secMod.TestFileCount != 1 {
		t.Errorf("sec TestFileCount = %d, want 1", secMod.TestFileCount)
	}
	if len(secMod.Files) != 1 || secMod.Files[0].BaseName != "guard.go" {
		t.Errorf("sec Files = %+v, want only guard.go", secMod.Files)
	}
	if strings.Contains(secMod.Files[0].Content, "\r\n") {
		t.Error("Expected CRLF normalized to LF in FileInfo.Content")
	}
	if !reflect.DeepEqual(secMod.UsedBy, []string{"internal/app"}) {
		t.Errorf("sec UsedBy = %v, want [internal/app]", secMod.UsedBy)
	}
	if !reflect.DeepEqual(appMod.DependsOn, []string{"internal/sec"}) {
		t.Errorf("app DependsOn = %v, want [internal/sec]", appMod.DependsOn)
	}
	if !reflect.DeepEqual(appMod.ExternalDeps, []string{"github.com/spf13/cobra"}) {
		t.Errorf("app ExternalDeps = %v, want [github.com/spf13/cobra]", appMod.ExternalDeps)
	}
	if !reflect.DeepEqual(rootMod.DependsOn, []string{"internal/app"}) {
		t.Errorf("root DependsOn = %v, want [internal/app]", rootMod.DependsOn)
	}
}

func assertGoRepoSymbols(t *testing.T, secMod *Module) {
	t.Helper()
	symByName := make(map[string]Symbol)
	for _, s := range secMod.PublicSymbols {
		symByName[s.Name] = s
	}
	for _, wantName := range []string{"ErrDenied", "DefaultMode", "LongPrompt", "Guard", "Checker", "(*Guard).Verify"} {
		if _, ok := symByName[wantName]; !ok {
			t.Errorf("Missing expected Go symbol %q; got %+v", wantName, secMod.PublicSymbols)
		}
	}
	if _, ok := symByName["helper"]; ok {
		t.Error("Unexported func 'helper' must not be extracted")
	}
	if _, ok := symByName["(*hidden).ExportedOnUnexported"]; ok {
		t.Error("Method on unexported receiver must not be extracted")
	}
	if symByName["ErrDenied"].Doc != "ErrDenied signals access failure." {
		t.Errorf("ErrDenied.Doc = %q, want first sentence only", symByName["ErrDenied"].Doc)
	}
	if strings.Contains(symByName["Guard"].Signature, "secret") {
		t.Errorf("Guard signature leaked unexported field: %q", symByName["Guard"].Signature)
	}
	if !strings.Contains(symByName["Guard"].Signature, `Name string `+"`json:\"name\"`") {
		t.Errorf("Guard signature missing exported field/tag: %q", symByName["Guard"].Signature)
	}
	if strings.Contains(symByName["LongPrompt"].Signature, "line1") {
		t.Errorf("Multiline constant literal should be omitted from signature: %q", symByName["LongPrompt"].Signature)
	}
	if symByName["(*Guard).Verify"].Line != 31 {
		t.Errorf("(*Guard).Verify line = %d, want 31", symByName["(*Guard).Verify"].Line)
	}
}

func assertGoRepoOutputs(t *testing.T, snap *RepoSnapshot, secMod *Module) {
	t.Helper()
	if snap.RepoMapHash == "" || !strings.Contains(snap.RepoMap, "internal/sec [modules/internal/sec.md]") {
		t.Errorf("Unexpected RepoMap:\n%s", snap.RepoMap)
	}
	if secMod.StaticFactsHash == "" || !strings.Contains(secMod.StaticFacts, "func (g *Guard) Verify(p string) error") {
		t.Errorf("Unexpected StaticFacts:\n%s", secMod.StaticFacts)
	}
	if !strings.HasPrefix(snap.DependencyMermaid, "flowchart LR\n") {
		t.Errorf("Unexpected DependencyMermaid:\n%s", snap.DependencyMermaid)
	}
	if !strings.Contains(snap.DependencyMermaid, `"internal/sec"`) || !strings.Contains(snap.DependencyMermaid, "-->") {
		t.Errorf("DependencyMermaid missing expected nodes/edges:\n%s", snap.DependencyMermaid)
	}
}

func TestAnalyzeGoRepository(t *testing.T) {
	root := t.TempDir()
	seedGoTestRepo(t, root)

	snap, err := Analyze(root, "wiki", []string{"extra_ignored"})
	if err != nil {
		t.Fatalf("Analyze() failed: %v", err)
	}

	assertGoRepoManifestsAndOrder(t, snap)
	assertGoRepoDependencies(t, snap)
	secMod := snap.ModuleByPath["internal/sec"]
	assertGoRepoSymbols(t, secMod)
	assertGoRepoOutputs(t, snap, secMod)
}

func TestAnalyzePolyglotExtractors(t *testing.T) {
	root := t.TempDir()

	// Python modules with relative import + test file
	writeTestFile(t, root, "pyapp/core/model.py", `import json

class Engine:
    pass

def run_task(x: int) -> str:
    return str(x)

def _private_helper():
    pass
`)
	writeTestFile(t, root, "pyapp/api/server.py", `from ..core import model
import os

async def handle_request(req):
    return model.run_task(1)
`)
	writeTestFile(t, root, "pyapp/api/test_server.py", "def test_ok(): pass\n")

	// TypeScript modules with relative & external imports
	writeTestFile(t, root, "web/utils/fmt.ts", `export interface FormatOpts {
  indent: number;
}

export function formatTitle(s: string): string {
  return s.trim();
}

export const DEFAULT_TITLE = "wiki";
`)
	writeTestFile(t, root, "web/app/index.ts", `import { formatTitle } from '../utils/fmt';
import express from 'express';

export class AppServer {}
`)
	writeTestFile(t, root, "web/app/index.test.ts", "test('ok', () => {});\n")

	// Rust module
	writeTestFile(t, root, "rustlib/lib.rs", `use std::fmt;

pub struct Config {
    pub port: u16,
}

pub enum Mode {
    Fast,
}

pub trait Runner {}

pub async fn start_server(cfg: Config) {}
`)

	// Terraform modules with local module source dependency
	writeTestFile(t, root, "infra/modules/vpc/main.tf", `variable "cidr_block" {}

resource "aws_vpc" "main" {
  cidr_block = var.cidr_block
}

output "vpc_id" {
  value = aws_vpc.main.id
}
`)
	writeTestFile(t, root, "infra/main.tf", `data "aws_caller_identity" "current" {}

module "network" {
  source = "./modules/vpc"
}
`)

	snap, err := Analyze(root, "wiki", nil)
	if err != nil {
		t.Fatalf("Analyze() failed: %v", err)
	}

	assertPolyglotPythonAndTS(t, snap)
	assertPolyglotRustAndTerraform(t, snap)
}

func requireModule(t *testing.T, snap *RepoSnapshot, modPath string) *Module {
	t.Helper()
	mod := snap.ModuleByPath[modPath]
	if mod == nil {
		t.Fatalf("Missing %s module", modPath)
	}
	return mod
}

func assertPolyglotPythonAndTS(t *testing.T, snap *RepoSnapshot) {
	t.Helper()
	pyAPI := requireModule(t, snap, "pyapp/api")
	if pyAPI.TestFileCount != 1 {
		t.Errorf("pyapp/api TestFileCount = %d, want 1", pyAPI.TestFileCount)
	}
	if !reflect.DeepEqual(pyAPI.DependsOn, []string{"pyapp/core"}) {
		t.Errorf("pyapp/api DependsOn = %v, want [pyapp/core]", pyAPI.DependsOn)
	}
	pyCore := requireModule(t, snap, "pyapp/core")
	if len(pyCore.PublicSymbols) != 2 {
		t.Errorf("pyapp/core PublicSymbols = %+v, want Engine and run_task", pyCore.PublicSymbols)
	}

	webApp := requireModule(t, snap, "web/app")
	if webApp.TestFileCount != 1 {
		t.Errorf("web/app TestFileCount = %d, want 1", webApp.TestFileCount)
	}
	if !reflect.DeepEqual(webApp.DependsOn, []string{"web/utils"}) {
		t.Errorf("web/app DependsOn = %v, want [web/utils]", webApp.DependsOn)
	}
	if !reflect.DeepEqual(webApp.ExternalDeps, []string{"express"}) {
		t.Errorf("web/app ExternalDeps = %v, want [express]", webApp.ExternalDeps)
	}
	webUtils := requireModule(t, snap, "web/utils")
	if len(webUtils.PublicSymbols) != 3 {
		t.Errorf("web/utils PublicSymbols = %+v, want 3 exported symbols", webUtils.PublicSymbols)
	}
}

func assertPolyglotRustAndTerraform(t *testing.T, snap *RepoSnapshot) {
	t.Helper()
	rustMod := requireModule(t, snap, "rustlib")
	if len(rustMod.PublicSymbols) != 4 {
		t.Errorf("rustlib PublicSymbols = %+v, want 4 symbols", rustMod)
	}

	infraMod := requireModule(t, snap, "infra")
	if !reflect.DeepEqual(infraMod.DependsOn, []string{"infra/modules/vpc"}) {
		t.Errorf("infra DependsOn = %v, want [infra/modules/vpc]", infraMod.DependsOn)
	}
	vpcMod := requireModule(t, snap, "infra/modules/vpc")
	if len(vpcMod.PublicSymbols) != 3 {
		t.Errorf("infra/modules/vpc PublicSymbols = %+v, want 3 symbols", vpcMod)
	}
}

func TestTopoSortHandlesCyclesDeterministically(t *testing.T) {
	a := &Module{Path: "a", DependsOn: []string{"b"}, UsedBy: []string{"b"}}
	b := &Module{Path: "b", DependsOn: []string{"a"}, UsedBy: []string{"a"}}
	c := &Module{Path: "c", DependsOn: nil, UsedBy: []string{"a"}}
	a.DependsOn = []string{"b", "c"}

	got := topoSortModules([]*Module{b, a, c})
	gotPaths := []string{got[0].Path, got[1].Path, got[2].Path}
	wantPaths := []string{"c", "a", "b"}
	if !reflect.DeepEqual(gotPaths, wantPaths) {
		t.Errorf("topoSortModules(cycle) = %v, want %v", gotPaths, wantPaths)
	}
}

func TestDependencyMermaidEmptyWhenNoEdges(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "pkg/a.go", "package pkg\n\nfunc Hello() {}\n")

	snap, err := Analyze(root, "wiki", nil)
	if err != nil {
		t.Fatalf("Analyze() failed: %v", err)
	}
	if snap.DependencyMermaid != "" {
		t.Errorf("Expected empty DependencyMermaid with 0 edges, got:\n%s", snap.DependencyMermaid)
	}
}

func TestManifestTruncation(t *testing.T) {
	root := t.TempDir()
	bigMakefile := strings.Repeat("a", maxManifestBytes+500)
	writeTestFile(t, root, "Makefile", bigMakefile)
	writeTestFile(t, root, "main.go", "package main\nfunc main() {}\n")

	snap, err := Analyze(root, "wiki", nil)
	if err != nil {
		t.Fatalf("Analyze() failed: %v", err)
	}
	if len(snap.Manifests) != 1 {
		t.Fatalf("Expected 1 manifest, got %d", len(snap.Manifests))
	}
	if !strings.HasSuffix(snap.Manifests[0].Content, "... (truncated)") {
		t.Error("Expected large manifest to be truncated cleanly")
	}
}

func TestAnalyzeSelfRepository(t *testing.T) {
	// Resolve repository root from internal/analyze/
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "go.mod")); err != nil {
		t.Skip("go.mod not found at expected parent directory")
	}

	snap, err := Analyze(repoRoot, "wiki", []string{"examples", "screenshots"})
	if err != nil {
		t.Fatalf("Analyze(code-reducer) failed: %v", err)
	}

	if snap.ModuleRoot != "github.com/arrase/code-reducer" {
		t.Errorf("ModuleRoot = %q, want github.com/arrase/code-reducer", snap.ModuleRoot)
	}
	if _, exists := snap.ModuleByPath["internal"]; exists {
		t.Error("Empty container dir 'internal' should not be a module")
	}
	secMod := snap.ModuleByPath["internal/security"]
	toolsMod := snap.ModuleByPath["internal/tools"]
	analyzeMod := snap.ModuleByPath["internal/analyze"]
	if secMod == nil || toolsMod == nil || analyzeMod == nil {
		t.Fatalf("Expected security, tools, and analyze modules in snapshot; got %v", snap.RepoMap)
	}
	if !reflect.DeepEqual(toolsMod.DependsOn, []string{"internal/security"}) {
		t.Errorf("internal/tools DependsOn = %v, want [internal/security]", toolsMod.DependsOn)
	}
	if !reflect.DeepEqual(analyzeMod.DependsOn, []string{"internal/security", "internal/tools"}) {
		t.Errorf("internal/analyze DependsOn = %v, want [internal/security internal/tools]", analyzeMod.DependsOn)
	}
	if snap.DependencyMermaid == "" || !strings.HasPrefix(snap.DependencyMermaid, "flowchart LR\n") {
		t.Errorf("Expected valid DependencyMermaid, got:\n%s", snap.DependencyMermaid)
	}
}
