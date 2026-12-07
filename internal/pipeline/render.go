package pipeline

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/arrase/code-reducer/internal/analyze"
	"github.com/arrase/code-reducer/internal/tools"
)

const (
	agentsStartMarker  = "<!-- code-reducer:start -->"
	agentsEndMarker    = "<!-- code-reducer:end -->"
	maxPurposeRunes    = 220
	maxIndexFilesShown = 6
	maxCapsuleRoles    = 16
	maxCapsuleSymbols  = 10
)

// RenderModuleDoc assembles a module Markdown page with deterministic title, provenance
// headers, cleaned LLM semantic body, and deterministic Public API table.
func RenderModuleDoc(mod *analyze.Module, llmBody string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Module: %s\n\n", mod.Path)

	fileTags := make([]string, len(mod.Files))
	for i, f := range mod.Files {
		fileTags[i] = "`" + f.BaseName + "`"
	}
	fmt.Fprintf(&b, "> **Module:** `%s` | **Source Files:** %s\n", mod.Path, strings.Join(fileTags, ", "))
	fmt.Fprintf(&b, "> **Depends On:** %s | **Used By:** %s\n",
		formatModuleLinks(mod.DocPath, mod.DependsOn),
		formatModuleLinks(mod.DocPath, mod.UsedBy),
	)

	if body := cleanLLMBody(llmBody, "public api"); body != "" {
		b.WriteString("\n")
		b.WriteString(body)
		b.WriteString("\n")
	}

	if len(mod.PublicSymbols) > 0 {
		b.WriteString("\n## Public API\n\n")
		b.WriteString("| Symbol | Kind | Signature | Source |\n")
		b.WriteString("| --- | --- | --- | --- |\n")
		for _, sym := range mod.PublicSymbols {
			fmt.Fprintf(&b, "| %s | %s | %s | %s |\n",
				inlineCode(escapeTableCell(sym.Name)),
				escapeTableCell(sym.Kind),
				inlineCode(escapeTableCell(sym.Signature)),
				inlineCode(fmt.Sprintf("%s:%d", escapeTableCell(sym.File), sym.Line)),
			)
		}
	}

	return strings.TrimRight(b.String(), "\n") + "\n"
}

// RenderArchitectureDoc assembles architecture.md with the deterministic dependency graph
// and the cleaned LLM architectural narrative.
func RenderArchitectureDoc(snapshot *analyze.RepoSnapshot, llmBody string) string {
	var b strings.Builder
	b.WriteString("# System Architecture\n")

	if snapshot.DependencyMermaid != "" {
		b.WriteString("\n## Module Dependency Graph\n\n```mermaid\n")
		b.WriteString(strings.TrimSpace(snapshot.DependencyMermaid))
		b.WriteString("\n```\n")
	}

	if body := cleanLLMBody(llmBody, "module dependency graph"); body != "" {
		b.WriteString("\n")
		b.WriteString(body)
		b.WriteString("\n")
	}

	return strings.TrimRight(b.String(), "\n") + "\n"
}

// RenderQuickstartDoc assembles quickstart.md with a deterministic H1 title and cleaned LLM body.
func RenderQuickstartDoc(_ *analyze.RepoSnapshot, llmBody string) string {
	var b strings.Builder
	b.WriteString("# Developer Quickstart\n")
	if body := cleanLLMBody(llmBody); body != "" {
		b.WriteString("\n")
		b.WriteString(body)
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// RenderIndexDoc renders a 100% deterministic wiki index page.
func RenderIndexDoc(snapshot *analyze.RepoSnapshot, modulePurposes map[string]string) string {
	totalFiles := 0
	totalTests := 0
	for _, mod := range snapshot.Modules {
		totalFiles += len(mod.Files)
		totalTests += mod.TestFileCount
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# %s Documentation\n\n", snapshot.RepoName)

	if snapshot.ModuleRoot != "" {
		fmt.Fprintf(&b, "> **Modules:** %d | **Source Files:** %d | **Test Files:** %d | **Module Root:** `%s`\n\n",
			len(snapshot.Modules), totalFiles, totalTests, snapshot.ModuleRoot)
	} else {
		fmt.Fprintf(&b, "> **Modules:** %d | **Source Files:** %d | **Test Files:** %d\n\n",
			len(snapshot.Modules), totalFiles, totalTests)
	}

	b.WriteString("- [System Architecture](architecture.md) — System overview, module boundaries, end-to-end workflows, and invariants.\n")
	b.WriteString("- [Developer Quickstart](quickstart.md) — Prerequisites, build/test/lint commands, configuration, CLI surface, and task routing.\n")

	if snapshot.DependencyMermaid != "" {
		b.WriteString("\n## Module Dependency Graph\n\n```mermaid\n")
		b.WriteString(strings.TrimSpace(snapshot.DependencyMermaid))
		b.WriteString("\n```\n")
	}

	sortedMods := make([]*analyze.Module, len(snapshot.Modules))
	copy(sortedMods, snapshot.Modules)
	sort.Slice(sortedMods, func(i, j int) bool {
		return sortedMods[i].Path < sortedMods[j].Path
	})

	b.WriteString("\n## Modules\n\n")
	b.WriteString("| Module | Purpose | Files | Dependencies | Doc |\n")
	b.WriteString("| --- | --- | --- | --- | --- |\n")
	for _, mod := range sortedMods {
		purpose := strings.TrimSpace(modulePurposes[mod.Path])
		if purpose == "" {
			purpose = fmt.Sprintf("Package `%s`.", mod.PackageName)
		}
		deps := "—"
		if len(mod.DependsOn) > 0 {
			depTags := make([]string, len(mod.DependsOn))
			for i, d := range mod.DependsOn {
				depTags[i] = "`" + d + "`"
			}
			deps = strings.Join(depTags, ", ")
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s | [%s](%s) |\n",
			escapeTableCell(mod.Path),
			escapeTableCell(purpose),
			escapeTableCell(formatIndexFiles(mod.Files)),
			escapeTableCell(deps),
			mod.DocPath,
			mod.DocPath,
		)
	}

	return strings.TrimRight(b.String(), "\n") + "\n"
}

// ExtractModulePurpose returns a concise 1-2 sentence purpose string from a module LLM body.
func ExtractModulePurpose(llmBody string) string {
	section := extractH2Section(llmBody, "purpose & responsibilities")
	if section == "" {
		section = llmBody
	}

	lines := strings.Split(strings.ReplaceAll(section, "\r\n", "\n"), "\n")
	var para []string
	var inFence bool
	var fenceChar byte
	var fenceCount int

	for _, raw := range lines {
		if !inFence {
			if ch, count, _, ok := tools.ParseFenceOpen(raw); ok {
				inFence, fenceChar, fenceCount = true, ch, count
				continue
			}
		} else {
			if tools.IsFenceClose(raw, fenceChar, fenceCount) {
				inFence = false
			}
			continue
		}

		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			if len(para) > 0 {
				break
			}
			continue
		}
		if _, _, ok := tools.ParseATXHeading(trimmed); ok {
			if len(para) > 0 {
				break
			}
			continue
		}
		if strings.HasPrefix(trimmed, ">") || strings.HasPrefix(trimmed, "|") {
			continue
		}

		cleaned := strings.TrimSpace(strings.TrimLeft(trimmed, "-* "))
		if cleaned != "" {
			para = append(para, cleaned)
		}
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			break
		}
	}

	text := strings.Join(para, " ")
	text = strings.Join(strings.Fields(text), " ")
	return tools.TruncateRunes(text, maxPurposeRunes)
}

// ExtractModuleCapsule builds a bounded module summary for Stage 3 GlobalProjectContext
// preserving full Component Roles, Key Symbols, Key Flows, and Invariants.
func ExtractModuleCapsule(mod *analyze.Module, llmBody string) string {
	return buildModuleCapsule(mod, llmBody, maxGlobalCapsuleRunes, 6)
}

func extractDepCapsule(mod *analyze.Module, llmBody string) string {
	return buildModuleCapsule(mod, llmBody, maxDepCapsuleRunes, 4)
}

func buildModuleCapsule(mod *analyze.Module, llmBody string, maxRunes, maxInvariants int) string {
	var b strings.Builder

	filePaths := make([]string, len(mod.Files))
	for i, f := range mod.Files {
		filePaths[i] = f.RelPath
	}
	fmt.Fprintf(&b, "Doc: %s\n", mod.DocPath)
	fmt.Fprintf(&b, "Files: %s\n", strings.Join(filePaths, ", "))
	if len(mod.DependsOn) > 0 {
		fmt.Fprintf(&b, "Depends On: %s\n", strings.Join(mod.DependsOn, ", "))
	}
	if len(mod.UsedBy) > 0 {
		fmt.Fprintf(&b, "Used By: %s\n", strings.Join(mod.UsedBy, ", "))
	}
	if purpose := ExtractModulePurpose(llmBody); purpose != "" {
		fmt.Fprintf(&b, "Purpose: %s\n", purpose)
	}

	if roles := extractBulletLines(extractH2Section(llmBody, "component roles"), maxCapsuleRoles); len(roles) > 0 {
		b.WriteString("Component Roles:\n")
		for _, r := range roles {
			b.WriteString(r)
			b.WriteByte('\n')
		}
	}

	if len(mod.PublicSymbols) > 0 {
		limit := min(len(mod.PublicSymbols), maxCapsuleSymbols)
		syms := make([]string, limit)
		for i := range limit {
			syms[i] = mod.PublicSymbols[i].Signature
		}
		fmt.Fprintf(&b, "Key Symbols: %s\n", strings.Join(syms, "; "))
	}

	if flows := extractBulletLines(extractH2Section(llmBody, "key flows & interactions"), 4); len(flows) > 0 {
		b.WriteString("Key Flows:\n")
		for _, fl := range flows {
			b.WriteString(fl)
			b.WriteByte('\n')
		}
	}

	if notes := extractBulletLines(extractH2Section(llmBody, "design decisions, invariants & gotchas"), maxInvariants); len(notes) > 0 {
		b.WriteString("Invariants:\n")
		for _, n := range notes {
			b.WriteString(n)
			b.WriteByte('\n')
		}
	}

	return tools.TruncateRunes(strings.TrimSpace(b.String()), maxRunes)
}

// SyncAgentsMD idempotently writes or updates <repoRoot>/AGENTS.md with links to the generated docs.
func SyncAgentsMD(repoRoot, docsDir string) error {
	cleanDocs := strings.Trim(filepath.ToSlash(filepath.Clean(docsDir)), "/")
	if cleanDocs == "" || cleanDocs == "." {
		cleanDocs = "wiki"
	}

	block := buildAgentsManagedBlock(cleanDocs)
	existingBytes, err := tools.ReadFileSafely(repoRoot, "AGENTS.md")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read AGENTS.md: %w", err)
	}

	var updated string
	if errors.Is(err, os.ErrNotExist) || isLegacyAgentsMD(string(existingBytes)) {
		updated = block + "\n"
	} else {
		updated = mergeAgentsBlock(string(existingBytes), block)
	}

	if err == nil && string(existingBytes) == updated {
		return nil
	}
	return tools.WriteFileSafely(repoRoot, "AGENTS.md", []byte(updated))
}

func buildAgentsManagedBlock(docsDir string) string {
	return fmt.Sprintf(`%s
# AI Agent Guidelines

This repository contains generated architecture and module documentation under `+"`%s/`"+`:

- **Documentation Index**: Start with [%s/index.md](%s/index.md) for the module map and dependency graph.
- **System Blueprint**: Read [%s/architecture.md](%s/architecture.md) for system boundaries, end-to-end workflows, and cross-cutting invariants.
- **Developer Quickstart**: Read [%s/quickstart.md](%s/quickstart.md) for build/test/lint commands, configuration, CLI flags, and task routing.
- **Module Details**: Browse `+"`%s/modules/`"+` (or run `+"`code-reducer search`"+` / `+"`code-reducer read`"+`) for per-module documentation and public APIs.
%s`, agentsStartMarker, docsDir, docsDir, docsDir, docsDir, docsDir, docsDir, docsDir, docsDir, agentsEndMarker)
}

func isLegacyAgentsMD(content string) bool {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return true
	}
	return strings.HasPrefix(trimmed, "# AI Agent Guidelines") &&
		!strings.Contains(trimmed, agentsStartMarker) &&
		strings.Contains(trimmed, "automatically generated documentation under the")
}

func mergeAgentsBlock(existing, block string) string {
	startIdx := strings.Index(existing, agentsStartMarker)
	endIdx := strings.Index(existing, agentsEndMarker)
	if startIdx != -1 && endIdx != -1 && endIdx > startIdx {
		before := existing[:startIdx]
		after := existing[endIdx+len(agentsEndMarker):]
		return strings.TrimRight(before+block+after, "\n") + "\n"
	}
	return strings.TrimRight(existing, "\n") + "\n\n" + block + "\n"
}

func formatModuleLinks(fromDocPath string, modPaths []string) string {
	if len(modPaths) == 0 {
		return "none"
	}
	links := make([]string, len(modPaths))
	for i, mp := range modPaths {
		target := moduleDocPathFor(mp)
		rel := relDocLink(fromDocPath, target)
		links[i] = fmt.Sprintf("[`%s`](%s)", mp, rel)
	}
	return strings.Join(links, ", ")
}

func moduleDocPathFor(modPath string) string {
	if modPath == "." {
		return "modules/root.md"
	}
	return "modules/" + modPath + ".md"
}

func relDocLink(fromDocPath, toDocPath string) string {
	fromDir := path.Dir(fromDocPath)
	rel, err := filepath.Rel(filepath.FromSlash(fromDir), filepath.FromSlash(toDocPath))
	if err != nil {
		return toDocPath
	}
	return filepath.ToSlash(rel)
}

func formatIndexFiles(files []analyze.FileInfo) string {
	limit := min(len(files), maxIndexFilesShown)
	names := make([]string, limit)
	for i := range limit {
		names[i] = "`" + files[i].BaseName + "`"
	}
	summary := strings.Join(names, ", ")
	if len(files) > maxIndexFilesShown {
		summary += fmt.Sprintf(" (+%d more)", len(files)-maxIndexFilesShown)
	}
	return summary
}

func escapeTableCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, "|", `\|`)
}

// inlineCode wraps s in a CommonMark-compliant inline code span that safely handles
// embedded backticks (such as Go struct tags) using a longer delimiter fence.
func inlineCode(s string) string {
	maxRun, curRun := 0, 0
	for i := range len(s) {
		if s[i] == '`' {
			curRun++
			if curRun > maxRun {
				maxRun = curRun
			}
		} else {
			curRun = 0
		}
	}
	delim := strings.Repeat("`", maxRun+1)
	needsPad := len(s) > 0 && (s[0] == '`' || s[len(s)-1] == '`' || (s[0] == ' ' && s[len(s)-1] == ' ' && strings.TrimSpace(s) != ""))
	if needsPad {
		return delim + " " + s + " " + delim
	}
	return delim + s + delim
}

func cleanLLMBody(raw string, dropSections ...string) string {
	dropSet := make(map[string]bool, len(dropSections))
	for _, s := range dropSections {
		dropSet[strings.ToLower(strings.TrimSpace(s))] = true
	}

	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var out []string
	var inFence bool
	var fenceChar byte
	var fenceCount int
	skippingSection := false
	seenContent := false

	for _, line := range lines {
		if !inFence {
			if ch, count, _, ok := tools.ParseFenceOpen(line); ok {
				inFence, fenceChar, fenceCount = true, ch, count
				if !skippingSection {
					out = append(out, line)
					seenContent = true
				}
				continue
			}
		} else {
			if tools.IsFenceClose(line, fenceChar, fenceCount) {
				inFence = false
			}
			if !skippingSection {
				out = append(out, line)
			}
			continue
		}

		trimmed := strings.TrimSpace(line)
		if !seenContent {
			if trimmed == "" {
				continue
			}
			if level, _, ok := tools.ParseATXHeading(line); ok && level == 1 {
				continue
			}
			if strings.HasPrefix(trimmed, "> **Module:**") || strings.HasPrefix(trimmed, "> **Depends On:**") {
				continue
			}
		}

		if level, title, ok := tools.ParseATXHeading(line); ok {
			if level <= 2 {
				if level == 2 && dropSet[strings.ToLower(strings.TrimSpace(title))] {
					skippingSection = true
					continue
				}
				skippingSection = false
			}
		}

		if skippingSection {
			continue
		}
		out = append(out, line)
		if trimmed != "" {
			seenContent = true
		}
	}

	return collapseBlankLines(strings.TrimSpace(strings.Join(out, "\n")))
}

func extractH2Section(markdown, targetTitleLower string) string {
	lines := strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n")
	var out []string
	var inFence bool
	var fenceChar byte
	var fenceCount int
	capturing := false

	for _, line := range lines {
		if !inFence {
			if ch, count, _, ok := tools.ParseFenceOpen(line); ok {
				inFence, fenceChar, fenceCount = true, ch, count
				if capturing {
					out = append(out, line)
				}
				continue
			}
		} else {
			if tools.IsFenceClose(line, fenceChar, fenceCount) {
				inFence = false
			}
			if capturing {
				out = append(out, line)
			}
			continue
		}

		if level, title, ok := tools.ParseATXHeading(line); ok && level <= 2 {
			if capturing {
				break
			}
			if level == 2 && strings.ToLower(strings.TrimSpace(title)) == targetTitleLower {
				capturing = true
			}
			continue
		}

		if capturing {
			out = append(out, line)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func extractBulletLines(section string, limit int) []string {
	if section == "" {
		return nil
	}
	var out []string
	for line := range strings.SplitSeq(section, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			out = append(out, trimmed)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

func collapseBlankLines(s string) string {
	var b strings.Builder
	blankCount := 0
	for i, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) == "" {
			blankCount++
			if blankCount > 1 {
				continue
			}
		} else {
			blankCount = 0
		}
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
	}
	return strings.TrimSpace(b.String())
}
