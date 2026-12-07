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

	var para []string
	var fence fenceState
	for _, raw := range splitLinesLF(section) {
		if fence.step(raw) {
			continue
		}
		var stop bool
		if para, stop = appendPurposeLine(para, strings.TrimSpace(raw)); stop {
			break
		}
	}

	text := strings.Join(strings.Fields(strings.Join(para, " ")), " ")
	return tools.TruncateRunes(text, maxPurposeRunes)
}

func appendPurposeLine(para []string, trimmed string) ([]string, bool) {
	if isPurposeBreakLine(trimmed) {
		return para, len(para) > 0
	}
	if isPurposeSkipLine(trimmed) {
		return para, false
	}
	if cleaned := strings.TrimSpace(strings.TrimLeft(trimmed, "-* ")); cleaned != "" {
		para = append(para, cleaned)
	}
	return para, isBulletLine(trimmed)
}

func isPurposeBreakLine(trimmed string) bool {
	if trimmed == "" {
		return true
	}
	_, _, ok := tools.ParseATXHeading(trimmed)
	return ok
}

func isPurposeSkipLine(trimmed string) bool {
	return strings.HasPrefix(trimmed, ">") || strings.HasPrefix(trimmed, "|")
}

func isBulletLine(trimmed string) bool {
	return strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ")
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

	writeCapsuleBulletSection(&b, "Component Roles", llmBody, "component roles", maxCapsuleRoles)

	if len(mod.PublicSymbols) > 0 {
		limit := min(len(mod.PublicSymbols), maxCapsuleSymbols)
		syms := make([]string, limit)
		for i := range limit {
			syms[i] = mod.PublicSymbols[i].Signature
		}
		fmt.Fprintf(&b, "Key Symbols: %s\n", strings.Join(syms, "; "))
	}

	writeCapsuleBulletSection(&b, "Key Flows", llmBody, "key flows & interactions", 4)
	writeCapsuleBulletSection(&b, "Invariants", llmBody, "design decisions, invariants & gotchas", maxInvariants)

	return tools.TruncateRunes(strings.TrimSpace(b.String()), maxRunes)
}

func writeCapsuleBulletSection(b *strings.Builder, label, llmBody, heading string, limit int) {
	lines := extractBulletLines(extractH2Section(llmBody, heading), limit)
	if len(lines) == 0 {
		return
	}
	b.WriteString(label)
	b.WriteString(":\n")
	for _, line := range lines {
		b.WriteString(line)
		b.WriteByte('\n')
	}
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

type fenceState struct {
	active bool
	char   byte
	count  int
}

func (f *fenceState) step(line string) bool {
	if !f.active {
		if ch, count, _, ok := tools.ParseFenceOpen(line); ok {
			f.active, f.char, f.count = true, ch, count
			return true
		}
		return false
	}
	if tools.IsFenceClose(line, f.char, f.count) {
		f.active = false
	}
	return true
}

func splitLinesLF(s string) []string {
	return strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
}

type bodyCleaner struct {
	dropSet         map[string]bool
	fence           fenceState
	out             []string
	skippingSection bool
	seenContent     bool
}

func cleanLLMBody(raw string, dropSections ...string) string {
	dropSet := make(map[string]bool, len(dropSections))
	for _, s := range dropSections {
		dropSet[strings.ToLower(strings.TrimSpace(s))] = true
	}

	c := bodyCleaner{dropSet: dropSet}
	for _, line := range splitLinesLF(raw) {
		c.processLine(line)
	}
	return collapseBlankLines(strings.TrimSpace(strings.Join(c.out, "\n")))
}

func (c *bodyCleaner) processLine(line string) {
	if c.fence.step(line) {
		if !c.skippingSection {
			c.out = append(c.out, line)
			c.seenContent = true
		}
		return
	}

	trimmed := strings.TrimSpace(line)
	if !c.seenContent && isLeadingBoilerplate(line, trimmed) {
		return
	}
	if c.updateSkipSection(line) || c.skippingSection {
		return
	}

	c.out = append(c.out, line)
	if trimmed != "" {
		c.seenContent = true
	}
}

func (c *bodyCleaner) updateSkipSection(line string) bool {
	level, title, ok := tools.ParseATXHeading(line)
	if !ok || level > 2 {
		return false
	}
	if level == 2 && c.dropSet[strings.ToLower(strings.TrimSpace(title))] {
		c.skippingSection = true
		return true
	}
	c.skippingSection = false
	return false
}

func isLeadingBoilerplate(line, trimmed string) bool {
	if trimmed == "" {
		return true
	}
	if level, _, ok := tools.ParseATXHeading(line); ok && level == 1 {
		return true
	}
	return strings.HasPrefix(trimmed, "> **Module:**") || strings.HasPrefix(trimmed, "> **Depends On:**")
}

func extractH2Section(markdown, targetTitleLower string) string {
	var out []string
	var fence fenceState
	capturing := false

	for _, line := range splitLinesLF(markdown) {
		isBoundary, isTarget := checkH2Boundary(&fence, line, targetTitleLower)
		if isBoundary {
			if capturing {
				break
			}
			capturing = isTarget
			continue
		}
		if capturing {
			out = append(out, line)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func checkH2Boundary(fence *fenceState, line, targetTitleLower string) (isBoundary, isTarget bool) {
	if fence.step(line) {
		return false, false
	}
	level, title, ok := tools.ParseATXHeading(line)
	if !ok || level > 2 {
		return false, false
	}
	return true, level == 2 && strings.ToLower(strings.TrimSpace(title)) == targetTitleLower
}

func extractBulletLines(section string, limit int) []string {
	if section == "" {
		return nil
	}
	var out []string
	for line := range strings.SplitSeq(section, "\n") {
		trimmed := strings.TrimSpace(line)
		if isBulletLine(trimmed) {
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
