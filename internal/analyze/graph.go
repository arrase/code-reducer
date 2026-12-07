package analyze

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

const maxRepoMapFilesPerModule = 8

func buildGraph(snap *RepoSnapshot) {
	resolveDependencies(snap)
	snap.Modules = topoSortModules(snap.Modules)

	for _, mod := range snap.Modules {
		mod.StaticFacts = formatModuleStaticFacts(mod)
		mod.StaticFactsHash = sha256Hex(mod.StaticFacts)
	}

	snap.RepoMap = formatRepoMap(snap)
	snap.RepoMapHash = sha256Hex(snap.RepoMap)
	snap.DependencyMermaid = buildDependencyMermaid(snap.Modules)
}

func resolveDependencies(snap *RepoSnapshot) {
	usedBySets := make(map[string]map[string]bool, len(snap.Modules))
	for _, mod := range snap.Modules {
		usedBySets[mod.Path] = make(map[string]bool)
	}

	for _, mod := range snap.Modules {
		resolveModuleDependencies(snap, mod, usedBySets)
	}

	for _, mod := range snap.Modules {
		mod.UsedBy = sortedKeys(usedBySets[mod.Path])
	}
}

func resolveModuleDependencies(snap *RepoSnapshot, mod *Module, usedBySets map[string]map[string]bool) {
	deps := make(map[string]bool)
	extDeps := make(map[string]bool)

	for i := range mod.Files {
		recordFileDependencies(snap, mod.Path, &mod.Files[i], deps, extDeps, usedBySets)
	}

	mod.DependsOn = sortedKeys(deps)
	mod.ExternalDeps = sortedKeys(extDeps)
}

func recordFileDependencies(snap *RepoSnapshot, modPath string, f *FileInfo, deps, extDeps map[string]bool, usedBySets map[string]map[string]bool) {
	for _, imp := range f.Imports {
		if target, ok := resolveInternalImport(snap, modPath, f.Language, imp); ok {
			if target != modPath {
				deps[target] = true
				usedBySets[target][modPath] = true
			}
			continue
		}
		if ext, ok := classifyExternalImport(f.Language, imp); ok {
			extDeps[ext] = true
		}
	}
}

func resolveInternalImport(snap *RepoSnapshot, fromDir, lang, imp string) (string, bool) {
	switch lang {
	case "go":
		if snap.ModuleRoot == "" {
			return "", false
		}
		if imp == snap.ModuleRoot {
			_, ok := snap.ModuleByPath["."]
			return ".", ok
		}
		prefix := snap.ModuleRoot + "/"
		if !strings.HasPrefix(imp, prefix) {
			return "", false
		}
		rel := strings.TrimPrefix(imp, prefix)
		_, ok := snap.ModuleByPath[rel]
		return rel, ok

	case "javascript", "typescript", "terraform", "hcl":
		if !strings.HasPrefix(imp, "./") && !strings.HasPrefix(imp, "../") {
			return "", false
		}
		return matchRelativeModule(snap.ModuleByPath, fromDir, imp)

	case "python":
		return resolvePythonImport(snap.ModuleByPath, fromDir, imp)
	}
	return "", false
}

func matchRelativeModule(moduleByPath map[string]*Module, fromDir, relImport string) (string, bool) {
	joined := path.Clean(path.Join(fromDir, relImport))
	if _, ok := moduleByPath[joined]; ok {
		return joined, true
	}
	parent := path.Dir(joined)
	if _, ok := moduleByPath[parent]; ok {
		return parent, true
	}
	return "", false
}

func resolvePythonImport(moduleByPath map[string]*Module, fromDir, imp string) (string, bool) {
	if strings.HasPrefix(imp, ".") {
		dots := 0
		for dots < len(imp) && imp[dots] == '.' {
			dots++
		}
		base := fromDir
		for i := 1; i < dots; i++ {
			base = path.Dir(base)
		}
		rest := strings.ReplaceAll(strings.TrimPrefix(imp[dots:], "."), ".", "/")
		if rest == "" {
			_, ok := moduleByPath[base]
			return base, ok
		}
		return matchRelativeModule(moduleByPath, base, rest)
	}

	asPath := strings.ReplaceAll(imp, ".", "/")
	if _, ok := moduleByPath[asPath]; ok {
		return asPath, true
	}
	parent := path.Dir(asPath)
	if parent != "." {
		if _, ok := moduleByPath[parent]; ok {
			return parent, true
		}
	}
	return "", false
}

func classifyExternalImport(lang, imp string) (string, bool) {
	switch lang {
	case "go":
		firstSeg, _, _ := strings.Cut(imp, "/")
		if strings.Contains(firstSeg, ".") {
			return imp, true
		}
		return "", false
	case "javascript", "typescript":
		if strings.HasPrefix(imp, ".") || strings.HasPrefix(imp, "node:") {
			return "", false
		}
		return imp, true
	case "terraform", "hcl":
		if strings.HasPrefix(imp, "./") || strings.HasPrefix(imp, "../") {
			return "", false
		}
		return imp, true
	}
	return "", false
}

// topoSortModules orders modules deterministically: foundations with no internal
// dependencies first, entrypoints last, breaking ties alphabetically and handling cycles safely.
func topoSortModules(modules []*Module) []*Module {
	byPath := make(map[string]*Module, len(modules))
	inDegree := make(map[string]int, len(modules))
	remaining := make(map[string]bool, len(modules))
	for _, m := range modules {
		byPath[m.Path] = m
		inDegree[m.Path] = len(m.DependsOn)
		remaining[m.Path] = true
	}

	ordered := make([]*Module, 0, len(modules))
	for len(ordered) < len(modules) {
		nextPath := nextTopoModule(remaining, inDegree)
		delete(remaining, nextPath)
		mod := byPath[nextPath]
		ordered = append(ordered, mod)

		for _, dependent := range mod.UsedBy {
			if remaining[dependent] && inDegree[dependent] > 0 {
				inDegree[dependent]--
			}
		}
	}

	return ordered
}

func nextTopoModule(remaining map[string]bool, inDegree map[string]int) string {
	var ready []string
	for p := range remaining {
		if inDegree[p] == 0 {
			ready = append(ready, p)
		}
	}
	if len(ready) > 0 {
		sort.Strings(ready)
		return ready[0]
	}
	// Cycle fallback: pick lowest (inDegree, Path) deterministically.
	return pickCycleBreaker(remaining, inDegree)
}

func pickCycleBreaker(remaining map[string]bool, inDegree map[string]int) string {
	best := ""
	bestDeg := 0
	for p := range remaining {
		deg := inDegree[p]
		if best == "" || deg < bestDeg || (deg == bestDeg && p < best) {
			best = p
			bestDeg = deg
		}
	}
	return best
}

func formatModuleStaticFacts(mod *Module) string {
	var b strings.Builder
	totalLines := 0
	for _, f := range mod.Files {
		totalLines += f.LineCount
	}

	fmt.Fprintf(&b, "Module: %s (package: %s)\n", mod.Path, mod.PackageName)
	fmt.Fprintf(&b, "DocPath: %s\n", mod.DocPath)
	testLabel := "test files"
	if mod.TestFileCount == 1 {
		testLabel = "test file"
	}
	fmt.Fprintf(&b, "Files (%d, %d lines, %d %s):\n", len(mod.Files), totalLines, mod.TestFileCount, testLabel)
	for _, f := range mod.Files {
		fmt.Fprintf(&b, "- %s (%s, %d lines)\n", f.BaseName, f.Language, f.LineCount)
	}

	fmt.Fprintf(&b, "Depends On: %s\n", joinOrNone(mod.DependsOn))
	fmt.Fprintf(&b, "Used By: %s\n", joinOrNone(mod.UsedBy))
	if len(mod.ExternalDeps) > 0 {
		fmt.Fprintf(&b, "External Dependencies: %s\n", strings.Join(mod.ExternalDeps, ", "))
	}

	if len(mod.PublicSymbols) > 0 {
		b.WriteString("Exported Symbols:\n")
		for _, s := range mod.PublicSymbols {
			fmt.Fprintf(&b, "- [%s] %s (%s:%d)\n", s.Kind, s.Signature, s.File, s.Line)
		}
	}
	return strings.TrimSpace(b.String())
}

func formatRepoMap(snap *RepoSnapshot) string {
	var b strings.Builder
	if snap.ModuleRoot != "" {
		fmt.Fprintf(&b, "Repository: %s (module: %s)\n", snap.RepoName, snap.ModuleRoot)
	} else {
		fmt.Fprintf(&b, "Repository: %s\n", snap.RepoName)
	}
	fmt.Fprintf(&b, "Modules (%d):\n", len(snap.Modules))

	for _, mod := range snap.Modules {
		b.WriteString(formatRepoMapLine(mod))
		b.WriteByte('\n')
	}

	return strings.TrimSpace(b.String())
}

func formatRepoMapLine(mod *Module) string {
	fileLabel := "files"
	if len(mod.Files) == 1 {
		fileLabel = "file"
	}
	return fmt.Sprintf("- %s [%s] (%d %s: %s%s) | deps: %s | used by: %s",
		mod.Path,
		mod.DocPath,
		len(mod.Files),
		fileLabel,
		summarizeModuleFiles(mod.Files),
		formatTestSuffix(mod.TestFileCount),
		joinOrNone(mod.DependsOn),
		joinOrNone(mod.UsedBy),
	)
}

func summarizeModuleFiles(files []FileInfo) string {
	fileNames := make([]string, len(files))
	for i, f := range files {
		fileNames[i] = f.BaseName
	}
	if len(fileNames) > maxRepoMapFilesPerModule {
		extra := len(fileNames) - maxRepoMapFilesPerModule
		return fmt.Sprintf("%s (+%d more)", strings.Join(fileNames[:maxRepoMapFilesPerModule], ", "), extra)
	}
	return strings.Join(fileNames, ", ")
}

func formatTestSuffix(count int) string {
	switch {
	case count == 1:
		return "; 1 test"
	case count > 1:
		return fmt.Sprintf("; %d tests", count)
	default:
		return ""
	}
}

func joinOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}

func buildDependencyMermaid(modules []*Module) string {
	type edge struct {
		from string
		to   string
	}
	var edges []edge
	connected := make(map[string]bool)

	sortedMods := make([]*Module, len(modules))
	copy(sortedMods, modules)
	sort.Slice(sortedMods, func(i, j int) bool {
		return sortedMods[i].Path < sortedMods[j].Path
	})

	for _, m := range sortedMods {
		for _, dep := range m.DependsOn {
			edges = append(edges, edge{from: m.Path, to: dep})
			connected[m.Path] = true
			connected[dep] = true
		}
	}
	if len(edges) == 0 {
		return ""
	}

	var nodes []string
	for p := range connected {
		nodes = append(nodes, p)
	}
	sort.Strings(nodes)

	nodeIDs := make(map[string]string, len(nodes))
	var b strings.Builder
	b.WriteString("flowchart LR\n")
	for i, p := range nodes {
		id := fmt.Sprintf("m%d", i)
		nodeIDs[p] = id
		label := p
		if label == "." {
			label = "root (.)"
		}
		fmt.Fprintf(&b, "    %s[%q]\n", id, label)
	}
	for _, e := range edges {
		fmt.Fprintf(&b, "    %s --> %s\n", nodeIDs[e.from], nodeIDs[e.to])
	}
	return strings.TrimSpace(b.String())
}
