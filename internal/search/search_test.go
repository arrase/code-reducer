package search

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/arrase/code-reducer/internal/security"
)

func writeTestDoc(t *testing.T, repoRoot, relPath, content string) {
	t.Helper()
	full := filepath.Join(repoRoot, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		t.Fatalf("failed to create dir for %s: %v", relPath, err)
	}
	if err := os.WriteFile(full, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write %s: %v", relPath, err)
	}
}

func TestSearchWiki_FlatLayoutProvenanceAndFencedHeadings(t *testing.T) {
	repoRoot := t.TempDir()

	writeTestDoc(t, repoRoot, "wiki/index.md", "# Documentation Index\n\n## Overview\n\nBuildGlobalProjectContext index entry that should be ignored.\n")
	writeTestDoc(t, repoRoot, "wiki/.hidden.md", "# Hidden\n\n## Secret\n\nBuildGlobalProjectContext hidden content.\n")

	pipelineDoc := `# Module: internal/pipeline

> **Module:** ` + "`internal/pipeline`" + ` | **Source Files:** ` + "`prompts.go`" + `, ` + "`runner.go`" + `
> **Depends On:** [` + "`internal/ollama`" + `](ollama.md), [` + "`internal/cache`" + `](cache.md) | **Used By:** [` + "`cmd`" + `](../cmd.md)

## Key Flows & Interactions

Stage 3 calls ` + "`BuildGlobalProjectContext`" + ` once so ` + "`architecture.md`" + ` and ` + "`quickstart.md`" + ` share the KV prefix.

` + "```markdown" + `
## Fake Heading Inside Fence
This fake heading must not split the section.
` + "```" + `

Still inside Key Flows after fenced block: ` + "`BuildGlobalProjectContext`" + ` runs deterministically.

## Design Decisions, Invariants & Gotchas

Uses ` + "`SplitFileStructurally`" + ` when a module exceeds ` + "`InputBudget`" + `.
`
	writeTestDoc(t, repoRoot, "wiki/modules/internal/pipeline.md", pipelineDoc)

	rootDoc := `# Module: .

> **Module:** ` + "`.`" + ` | **Source Files:** ` + "`main.go`" + `
> **Depends On:** [` + "`cmd`" + `](cmd.md) | **Used By:** none

## Purpose & Responsibilities

Binary entrypoint invoking Cobra root command.
`
	writeTestDoc(t, repoRoot, "wiki/modules/root.md", rootDoc)

	results, err := SearchWiki(repoRoot, "wiki", "BuildGlobalProjectContext", nil, 10)
	if err != nil {
		t.Fatalf("SearchWiki failed: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 matching section (index.md, .hidden.md, and fenced ## ignored), got %d: %+v", len(results), results)
	}

	top := results[0]
	if top.Target != "modules/internal/pipeline.md#key-flows--interactions" {
		t.Errorf("expected target modules/internal/pipeline.md#key-flows--interactions, got %s", top.Target)
	}
	if top.Heading != "Key Flows & Interactions" {
		t.Errorf("expected heading 'Key Flows & Interactions', got %q", top.Heading)
	}
	if !reflect.DeepEqual(top.Sources, []string{"prompts.go", "runner.go"}) {
		t.Errorf("unexpected Sources: %v", top.Sources)
	}
	if !reflect.DeepEqual(top.DependsOn, []string{"internal/ollama", "internal/cache"}) {
		t.Errorf("unexpected DependsOn: %v", top.DependsOn)
	}
	if !reflect.DeepEqual(top.UsedBy, []string{"cmd"}) {
		t.Errorf("unexpected UsedBy: %v", top.UsedBy)
	}
	if !strings.Contains(top.Snippet, "BuildGlobalProjectContext") {
		t.Errorf("expected snippet to mention BuildGlobalProjectContext, got %q", top.Snippet)
	}

	rootResults, err := SearchWiki(repoRoot, "wiki", "entrypoint", []string{"main.go"}, 5)
	if err != nil {
		t.Fatalf("SearchWiki root failed: %v", err)
	}
	if len(rootResults) != 1 || rootResults[0].Page != "modules/root.md" {
		t.Fatalf("expected modules/root.md match, got %+v", rootResults)
	}
	if !reflect.DeepEqual(rootResults[0].DependsOn, []string{"cmd"}) || len(rootResults[0].UsedBy) != 0 {
		t.Errorf("unexpected root provenance deps=%v usedBy=%v", rootResults[0].DependsOn, rootResults[0].UsedBy)
	}
}

func TestSearchWiki_PathHintsAndFlatModuleInference(t *testing.T) {
	repoRoot := t.TempDir()

	// Without explicit provenance line, modPath should be inferred from modules/<path>.md.
	ollamaDoc := `# Module: internal/ollama

## Configuration Usage

Reads configuration values for model execution.
`
	configDoc := `# Module: internal/config

> **Module:** ` + "`internal/config`" + ` | **Source Files:** ` + "`resolve.go`" + `, ` + "`config.go`" + `
> **Depends On:** [` + "`internal/ollama`" + `](ollama.md) | **Used By:** [` + "`cmd`" + `](../cmd.md)

## Configuration Usage

Reads configuration values for model execution.
`
	writeTestDoc(t, repoRoot, "wiki/modules/internal/ollama.md", ollamaDoc)
	writeTestDoc(t, repoRoot, "wiki/modules/internal/config.md", configDoc)

	resultsHintOllama, err := SearchWiki(repoRoot, "wiki", "configuration values", []string{"internal/ollama/client.go"}, 5)
	if err != nil {
		t.Fatalf("SearchWiki with ollama hint failed: %v", err)
	}
	if len(resultsHintOllama) < 2 {
		t.Fatalf("expected at least 2 results, got %d", len(resultsHintOllama))
	}
	if resultsHintOllama[0].Page != "modules/internal/ollama.md" {
		t.Errorf("expected internal/ollama.md first when hinted, got %s", resultsHintOllama[0].Page)
	}

	resultsHintConfig, err := SearchWiki(repoRoot, "wiki", "configuration values", []string{"resolve.go"}, 5)
	if err != nil {
		t.Fatalf("SearchWiki with config hint failed: %v", err)
	}
	if len(resultsHintConfig) < 2 {
		t.Fatalf("expected at least 2 results, got %d", len(resultsHintConfig))
	}
	if resultsHintConfig[0].Page != "modules/internal/config.md" {
		t.Errorf("expected internal/config.md first when hinted, got %s", resultsHintConfig[0].Page)
	}
	if resultsHintConfig[0].Score <= resultsHintConfig[1].Score {
		t.Errorf("expected hinted score (%f) > non-hinted score (%f)", resultsHintConfig[0].Score, resultsHintConfig[1].Score)
	}
}

func TestSearchWiki_LimitAndEmptyQuery(t *testing.T) {
	repoRoot := t.TempDir()

	doc := `# Overview

## Section One
Alpha token appears here.

## Section Two
Alpha token appears here too.

## Section Three
Alpha token appears here as well.
`
	writeTestDoc(t, repoRoot, "wiki/architecture.md", doc)

	emptyRes, err := SearchWiki(repoRoot, "wiki", "   ", nil, 5)
	if err != nil {
		t.Fatalf("unexpected error on empty query: %v", err)
	}
	if len(emptyRes) != 0 {
		t.Errorf("expected 0 results on empty query, got %d", len(emptyRes))
	}

	limitedRes, err := SearchWiki(repoRoot, "wiki", "alpha", nil, 2)
	if err != nil {
		t.Fatalf("unexpected error on limited query: %v", err)
	}
	if len(limitedRes) != 2 {
		t.Errorf("expected limit=2 results, got %d", len(limitedRes))
	}
}

func TestReadWikiSection(t *testing.T) {
	repoRoot := t.TempDir()

	archContent := "# System Architecture\n\n## System Overview\n\nOverview details.\n"
	writeTestDoc(t, repoRoot, "wiki/architecture.md", archContent)

	modContent := `# Module: internal/pipeline

> **Module:** ` + "`internal/pipeline`" + ` | **Source Files:** ` + "`runner.go`" + `
> **Depends On:** none | **Used By:** [` + "`cmd`" + `](../cmd.md)

## Public API

Top-level API description.

### Functions

- ` + "`Run()`" + `

` + "```go" + `
// ## Not a heading inside code fence
func Run() {}
` + "```" + `

## Details

First details section.

## Details

Second duplicate details section.
`
	writeTestDoc(t, repoRoot, "wiki/modules/internal/pipeline.md", modContent)

	t.Run("read full page with and without docsDir prefix", func(t *testing.T) {
		got, err := ReadWikiSection(repoRoot, "wiki", "architecture.md")
		if err != nil || got != archContent {
			t.Errorf("unexpected full page read: err=%v got=%q", err, got)
		}
		got, err = ReadWikiSection(repoRoot, "wiki", "wiki/architecture.md")
		if err != nil || got != archContent {
			t.Errorf("unexpected full page read with prefix: err=%v got=%q", err, got)
		}
	})

	t.Run("read specific H2 section including nested H3 and fenced code", func(t *testing.T) {
		got, err := ReadWikiSection(repoRoot, "wiki", "modules/internal/pipeline.md#public-api")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.HasPrefix(got, "## Public API") || !strings.Contains(got, "func Run() {}") {
			t.Errorf("unexpected section content: %q", got)
		}
		if strings.Contains(got, "First details section") {
			t.Errorf("section should stop before next H2: %q", got)
		}
	})

	t.Run("read duplicate heading anchors", func(t *testing.T) {
		first, err := ReadWikiSection(repoRoot, "wiki", "modules/internal/pipeline.md#details")
		if err != nil || !strings.Contains(first, "First details section.") || strings.Contains(first, "Second duplicate") {
			t.Errorf("unexpected #details: err=%v got=%q", err, first)
		}
		second, err := ReadWikiSection(repoRoot, "wiki", "modules/internal/pipeline.md#details-1")
		if err != nil || !strings.Contains(second, "Second duplicate details section.") || strings.Contains(second, "First details") {
			t.Errorf("unexpected #details-1: err=%v got=%q", err, second)
		}
	})

	t.Run("error on missing anchor lists available anchors", func(t *testing.T) {
		_, err := ReadWikiSection(repoRoot, "wiki", "modules/internal/pipeline.md#non-existent")
		if err == nil || !strings.Contains(err.Error(), "public-api") || !strings.Contains(err.Error(), "details-1") {
			t.Errorf("expected available anchors in error, got: %v", err)
		}
	})

	t.Run("error on path traversal", func(t *testing.T) {
		writeTestDoc(t, repoRoot, "secret.md", "# Secret\n")
		for _, bad := range []string{"../../etc/passwd", "../secret.md", "/etc/passwd"} {
			if _, err := ReadWikiSection(repoRoot, "wiki", bad); !errors.Is(err, security.ErrPathTraversal) {
				t.Errorf("expected ErrPathTraversal for %q, got %v", bad, err)
			}
		}
	})

	t.Run("reject hidden and non-markdown files", func(t *testing.T) {
		writeTestDoc(t, repoRoot, "wiki/.hidden/secret.md", "# Hidden\n")
		writeTestDoc(t, repoRoot, "wiki/notes.txt", "plain text")
		for _, bad := range []string{".hidden/secret.md", "notes.txt"} {
			if _, err := ReadWikiSection(repoRoot, "wiki", bad); err == nil {
				t.Errorf("expected error for %q", bad)
			}
		}
	})
}

func TestSearchWiki_AcronymCamelCaseAndH3Fallback(t *testing.T) {
	repoRoot := t.TempDir()

	doc := `# Markdown Utilities

### Heading Parser

Uses ` + "`parseATXHeading`" + ` to extract heading levels and titles.
`
	writeTestDoc(t, repoRoot, "wiki/modules/internal/tools.md", doc)

	results, err := SearchWiki(repoRoot, "wiki", "atx heading", nil, 5)
	if err != nil {
		t.Fatalf("SearchWiki failed: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 result from H3-only doc via acronym camelCase split, got %d: %+v", len(results), results)
	}
	if results[0].Target != "modules/internal/tools.md#heading-parser" {
		t.Errorf("expected H3 fallback target modules/internal/tools.md#heading-parser, got %s", results[0].Target)
	}
}
