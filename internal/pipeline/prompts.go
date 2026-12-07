package pipeline

import (
	"fmt"
	"strings"

	"github.com/arrase/code-reducer/internal/analyze"
	"github.com/arrase/code-reducer/internal/config"
)

const (
	promptSectionSeparator = "\n---\n"

	// DefaultFileBriefPrompt is used in Stage 1 only when a module exceeds the Stage 2 input budget.
	DefaultFileBriefPrompt = `Write a concise technical brief for the target source file below using these exact fields:
- **Role:** 1-2 sentences explaining why this file exists and what it owns.
- **Key Mechanics:** Up to 5 concise bullets covering non-obvious algorithms, data flows, state transitions, concurrency, or I/O behavior. Skip trivial getters, setters, and boilerplate.
- **Invariants & Gotchas:** Non-obvious constraints, ordering requirements, security boundaries, or subtle failure modes (omit this field if none apply).
- **Collaborators:** Internal modules or external libraries this file directly interacts with and why.`

	fileBriefConsolidationInstruction = `Consolidate the partial briefs for the file above into ONE unified brief with the exact same four fields (**Role:**, **Key Mechanics:**, **Invariants & Gotchas:**, **Collaborators:**). Merge duplicates, resolve cross-chunk interactions, and drop trivial details.`

	// DefaultModulePrompt generates semantic module documentation for Stage 2.
	DefaultModulePrompt = `Write the semantic documentation body for the target module using these exact H2 sections in order:
## Purpose & Responsibilities
## Key Flows & Interactions
## Design Decisions, Invariants & Gotchas
## Component Roles

Requirements:
- Under ## Component Roles, list every source file from Static Facts with a single-line responsibility (- ` + "`filename`" + `: ...). Only when a file actually defines CLI commands, flags, or environment variables, name them verbatim; if it defines none, omit any mention of CLI commands, flags, or environment variables. Do not invent or omit files.
- Inside ## Key Flows & Interactions, include at most one compact fenced mermaid diagram (flowchart TD or sequenceDiagram, max 8 nodes) ONLY if the module has genuinely multi-step interactions. Quote any node label containing (), [], {}, :, or ; (for example: A["parse(input)"]), avoid raw angle brackets (< or >) in labels, and never use lowercase "end" as a flowchart node ID.
- Do NOT include an H1 title, provenance header, source code blocks, or a ## Public API section (those are rendered deterministically).`

	// DefaultArchitecturePrompt generates architecture.md in Stage 3.
	DefaultArchitecturePrompt = `Write the system architecture document using these exact H2 sections in order:
## System Overview
## Module Boundaries & Ownership
## End-to-End Workflows
## Cross-Cutting Invariants & Mechanisms
## Tradeoffs & Limitations

Requirements:
- A deterministic ## Module Dependency Graph is injected separately; do NOT emit a duplicate module dependency diagram.
- Inside ## End-to-End Workflows, you may include at most one compact fenced mermaid sequenceDiagram or flowchart TD (max 8 nodes) for the primary end-to-end runtime flow. Quote any node label containing (), [], {}, :, or ;, avoid raw angle brackets (< or >) in labels, and never use lowercase "end" as a node ID.
- Ground every module, file path, flag, and symbol strictly in the provided context. Do NOT include an H1 title.`

	// DefaultQuickstartPrompt generates quickstart.md in Stage 3.
	DefaultQuickstartPrompt = `Write the developer quickstart guide using these exact H2 sections in order:
## Prerequisites & Stack
## Build, Test & Lint
## Configuration & CLI Surface
## Task Routing

Requirements:
- Ground tool versions, dependencies, build/test/lint commands, CLI commands, flags, config keys, and environment variables strictly in the provided manifests and module capsules. Never guess or invent commands, flags, env vars, or file paths.
- Under ## Task Routing, include a Markdown table with exact columns:
  | Task | Source Files | Module Doc |
  Use ONLY exact existing repository file paths from the provided context and clickable relative module doc links formatted as [modules/<path>.md](modules/<path>.md).
- Do NOT include an H1 title.`
)

// SystemPrompt returns the single byte-identical system prompt used for every LLM call in a run.
func SystemPrompt(language, extraInstructions string) string {
	lang := strings.TrimSpace(language)
	if lang == "" {
		lang = config.DefaultLanguage
	}

	var b strings.Builder
	b.WriteString("You are a senior software architect writing concise, high-signal technical documentation.\n")
	b.WriteString("Mandatory rules:\n")
	b.WriteString("1. Provide architectural insight that adds value beyond reading the code directly.\n")
	b.WriteString("2. Ground every statement strictly in the provided context: reference ONLY exact file paths, CLI flags, environment variables, and symbol identifiers present in the context. Never invent filenames, flags, env vars, or symbols.\n")
	b.WriteString("3. Never narrate code line-by-line or restate trivial getter, setter, or helper mechanics.\n")
	b.WriteString("4. Never write negative assertions (e.g., \"no mutexes\", \"no channels\", \"no network I/O\", \"no external state\").\n")
	b.WriteString("5. Never paste source code blocks or repeat the Public API table (it is rendered deterministically).\n")
	b.WriteString("6. Output only the requested Markdown with no conversational filler or preamble.\n")
	fmt.Fprintf(&b, "7. Write all prose in %s. Keep code identifiers, file paths, CLI flags, environment variables, and Markdown syntax in their exact original spelling.", lang)

	if extra := strings.TrimSpace(extraInstructions); extra != "" {
		b.WriteString("\n\nProject-specific instructions:\n")
		b.WriteString(extra)
	}
	return b.String()
}

func resolvePrompt(override, fallback string) string {
	if trimmed := strings.TrimSpace(override); trimmed != "" {
		return trimmed
	}
	return fallback
}

// FileBriefPrefix builds the static KV-cacheable prefix shared by all Stage 1 calls.
func FileBriefPrefix(prompt, repoMap string) string {
	return strings.TrimSpace(prompt) + "\n\n### Repository Map\n" + strings.TrimSpace(repoMap)
}

// BuildFileBriefUserMessage builds a prefix-first Stage 1 user prompt for a file or chunk.
func BuildFileBriefUserMessage(prefix string, file analyze.FileInfo, chunkContent string, chunkIndex, chunkCount int) string {
	var b strings.Builder
	b.WriteString(prefix)
	b.WriteString(promptSectionSeparator)
	if chunkCount > 1 {
		fmt.Fprintf(&b, "### Target File: %s (chunk %d/%d)\n\n", file.RelPath, chunkIndex, chunkCount)
	} else {
		fmt.Fprintf(&b, "### Target File: %s\n\n", file.RelPath)
		if strings.TrimSpace(file.Outline) != "" {
			b.WriteString("#### Static Outline\n")
			b.WriteString(file.Outline)
			b.WriteString("\n\n")
		}
	}

	fence := codeFence(chunkContent)
	b.WriteString("#### Source\n")
	fmt.Fprintf(&b, "%s%s\n%s\n%s", fence, file.Language, strings.TrimRight(chunkContent, "\n"), fence)
	return b.String()
}

// BuildFileConsolidationUserMessage builds a prefix-first consolidation prompt for a multi-chunk file.
func BuildFileConsolidationUserMessage(prefix string, file analyze.FileInfo, chunkBriefs []string) string {
	var b strings.Builder
	b.WriteString(prefix)
	b.WriteString(promptSectionSeparator)
	fmt.Fprintf(&b, "### Target File: %s\n\n", file.RelPath)
	if strings.TrimSpace(file.Outline) != "" {
		b.WriteString("#### Static Outline\n")
		b.WriteString(file.Outline)
		b.WriteString("\n\n")
	}
	b.WriteString("#### Partial Chunk Briefs\n")
	for i, brief := range chunkBriefs {
		fmt.Fprintf(&b, "##### Chunk %d\n%s\n\n", i+1, strings.TrimSpace(brief))
	}
	b.WriteString(fileBriefConsolidationInstruction)
	return b.String()
}

// ModulePrefix builds the static KV-cacheable prefix shared by all Stage 2 calls.
func ModulePrefix(prompt, repoMap string) string {
	return strings.TrimSpace(prompt) + "\n\n### Repository Map\n" + strings.TrimSpace(repoMap)
}

// BuildModuleUserMessage builds a prefix-first Stage 2 user prompt for a module.
func BuildModuleUserMessage(prefix string, mod *analyze.Module, depSummaries []string, fileBriefs map[string]string, useRawSource bool) string {
	return prefix + promptSectionSeparator + formatModulePayload(mod, depSummaries, fileBriefs, useRawSource)
}

func formatModulePayload(mod *analyze.Module, depSummaries []string, fileBriefs map[string]string, useRawSource bool) string {
	var b strings.Builder
	b.WriteString("### Target Module Static Facts\n")
	b.WriteString(strings.TrimSpace(mod.StaticFacts))
	b.WriteString("\n")

	if len(depSummaries) > 0 {
		b.WriteString("\n### Direct Dependencies\n")
		for _, summary := range depSummaries {
			b.WriteString(strings.TrimSpace(summary))
			b.WriteString("\n\n")
		}
	}

	if useRawSource {
		b.WriteString("\n### Module Source Files\n")
		for _, f := range mod.Files {
			fence := codeFence(f.Content)
			fmt.Fprintf(&b, "\n#### %s\n%s%s\n%s\n%s\n", f.RelPath, fence, f.Language, strings.TrimRight(f.Content, "\n"), fence)
		}
	} else {
		b.WriteString("\n### File Briefs\n")
		for _, f := range mod.Files {
			fmt.Fprintf(&b, "\n#### %s\n%s\n", f.RelPath, strings.TrimSpace(fileBriefs[f.RelPath]))
		}
	}

	return strings.TrimSpace(b.String())
}

// BuildGlobalProjectContext builds the single byte-identical leading context shared by
// architecture.md and quickstart.md so Stage 3 achieves maximum Ollama KV/SSM prefix reuse.
func BuildGlobalProjectContext(snapshot *analyze.RepoSnapshot, moduleCapsules map[string]string) string {
	var b strings.Builder
	b.WriteString("### Repository Map\n")
	b.WriteString(strings.TrimSpace(snapshot.RepoMap))
	b.WriteString("\n")

	if len(snapshot.Manifests) > 0 {
		b.WriteString("\n### Project Manifests\n")
		for _, m := range snapshot.Manifests {
			fence := codeFence(m.Content)
			fmt.Fprintf(&b, "\n#### %s\n%s\n%s\n%s\n", m.RelPath, fence, strings.TrimRight(m.Content, "\n"), fence)
		}
	}

	b.WriteString("\n### Module Capsules\n")
	for _, mod := range snapshot.Modules {
		fmt.Fprintf(&b, "\n#### %s (%s)\n%s\n", mod.Path, mod.DocPath, strings.TrimSpace(moduleCapsules[mod.Path]))
	}

	return strings.TrimSpace(b.String())
}

// BuildGlobalUserMessage appends the stage-specific task prompt after the shared GlobalProjectContext.
func BuildGlobalUserMessage(globalCtx, taskPrompt string) string {
	return globalCtx + promptSectionSeparator + strings.TrimSpace(taskPrompt)
}

func codeFence(content string) string {
	maxRun := 0
	curRun := 0
	for i := range len(content) {
		if content[i] == '`' {
			curRun++
			if curRun > maxRun {
				maxRun = curRun
			}
		} else {
			curRun = 0
		}
	}
	if maxRun < 3 {
		return "```"
	}
	return strings.Repeat("`", maxRun+1)
}
