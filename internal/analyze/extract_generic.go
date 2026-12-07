package analyze

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

var (
	// Python patterns
	rePyImport     = regexp.MustCompile(`^\s*import\s+([A-Za-z0-9_.,\s]+)`)
	rePyFromImport = regexp.MustCompile(`^\s*from\s+(\.+[A-Za-z0-9_.]*|[A-Za-z0-9_.]+)\s+import\s+`)
	rePyClass      = regexp.MustCompile(`^class\s+([A-Za-z][A-Za-z0-9_]*)(\([^)]*\))?\s*:`)
	rePyDef        = regexp.MustCompile(`^(?:async\s+)?def\s+([A-Za-z][A-Za-z0-9_]*)\s*\(([^)]*)\)`)

	// JS / TS patterns
	reJSImportFrom = regexp.MustCompile(`(?:import|export)\s+[^'"]*?\s+from\s+['"]([^'"]+)['"]`)
	reJSImportBare = regexp.MustCompile(`^\s*import\s+['"]([^'"]+)['"]`)
	reJSRequire    = regexp.MustCompile(`require\(\s*['"]([^'"]+)['"]\s*\)`)
	reJSExportFunc = regexp.MustCompile(`^export\s+(?:default\s+)?(?:async\s+)?function\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*\(([^)]*)\)`)
	reJSExportDecl = regexp.MustCompile(`^export\s+(?:default\s+)?(class|interface|type|enum|const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)`)

	// Rust patterns
	reRustUse = regexp.MustCompile(`^\s*use\s+([^;]+);`)
	reRustMod = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?mod\s+([A-Za-z_][A-Za-z0-9_]*)\s*;`)
	reRustFn  = regexp.MustCompile(`^pub(?:\([^)]*\))?\s+(?:async\s+)?fn\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:<[^>]*>)?\s*\(([^)]*)\)`)
	reRustDef = regexp.MustCompile(`^pub(?:\([^)]*\))?\s+(struct|enum|trait|type|const)\s+([A-Za-z_][A-Za-z0-9_]*)`)

	// Terraform / HCL patterns
	reTFResource = regexp.MustCompile(`^(resource|data)\s+"([^"]+)"\s+"([^"]+)"`)
	reTFNamed    = regexp.MustCompile(`^(variable|output|module)\s+"([^"]+)"`)
	reTFSource   = regexp.MustCompile(`^\s*source\s*=\s*"([^"]+)"`)
)

func extractGenericFile(fi *FileInfo) {
	switch fi.Language {
	case "python":
		extractPython(fi)
	case "javascript", "typescript":
		extractJSTS(fi)
	case "rust":
		extractRust(fi)
	case "terraform", "hcl":
		extractTerraform(fi)
	}
}

func extractPython(fi *FileInfo) {
	imports := make(map[string]bool)
	for idx, line := range strings.Split(fi.Content, "\n") {
		extractPythonImports(line, imports)
		if sym, ok := extractPythonSymbol(fi.BaseName, line, idx+1); ok {
			fi.Symbols = append(fi.Symbols, sym)
		}
	}
	fi.Imports = sortedKeys(imports)
}

func extractPythonImports(line string, imports map[string]bool) {
	if m := rePyFromImport.FindStringSubmatch(line); m != nil {
		imports[m[1]] = true
		return
	}
	if m := rePyImport.FindStringSubmatch(line); m != nil {
		for _, part := range strings.Split(m[1], ",") {
			mod := strings.Fields(strings.TrimSpace(part))
			if len(mod) > 0 {
				imports[mod[0]] = true
			}
		}
	}
}

func extractPythonSymbol(baseName, line string, lineNum int) (Symbol, bool) {
	if m := rePyClass.FindStringSubmatch(line); m != nil {
		return Symbol{
			Name:      m[1],
			Kind:      "class",
			Signature: fmt.Sprintf("class %s%s", m[1], m[2]),
			File:      baseName,
			Line:      lineNum,
		}, true
	}
	if m := rePyDef.FindStringSubmatch(line); m != nil {
		return Symbol{
			Name:      m[1],
			Kind:      "func",
			Signature: fmt.Sprintf("def %s(%s)", m[1], collapseSpaces(m[2])),
			File:      baseName,
			Line:      lineNum,
		}, true
	}
	return Symbol{}, false
}

func extractJSTS(fi *FileInfo) {
	imports := make(map[string]bool)
	for idx, line := range strings.Split(fi.Content, "\n") {
		extractJSTSImports(line, imports)
		if sym, ok := extractJSTSSymbol(fi.BaseName, line, idx+1); ok {
			fi.Symbols = append(fi.Symbols, sym)
		}
	}
	fi.Imports = sortedKeys(imports)
}

func extractJSTSImports(line string, imports map[string]bool) {
	if m := reJSImportFrom.FindStringSubmatch(line); m != nil {
		imports[m[1]] = true
	}
	if m := reJSImportBare.FindStringSubmatch(line); m != nil {
		imports[m[1]] = true
	}
	if m := reJSRequire.FindStringSubmatch(line); m != nil {
		imports[m[1]] = true
	}
}

func extractJSTSSymbol(baseName, line string, lineNum int) (Symbol, bool) {
	if m := reJSExportFunc.FindStringSubmatch(line); m != nil {
		return Symbol{
			Name:      m[1],
			Kind:      "func",
			Signature: fmt.Sprintf("export function %s(%s)", m[1], collapseSpaces(m[2])),
			File:      baseName,
			Line:      lineNum,
		}, true
	}
	if m := reJSExportDecl.FindStringSubmatch(line); m != nil {
		kind := m[1]
		if kind == "let" || kind == "var" {
			kind = "var"
		}
		return Symbol{
			Name:      m[2],
			Kind:      kind,
			Signature: fmt.Sprintf("export %s %s", m[1], m[2]),
			File:      baseName,
			Line:      lineNum,
		}, true
	}
	return Symbol{}, false
}

func extractRust(fi *FileInfo) {
	imports := make(map[string]bool)
	for idx, line := range strings.Split(fi.Content, "\n") {
		lineNum := idx + 1
		if m := reRustUse.FindStringSubmatch(line); m != nil {
			imports[strings.TrimSpace(m[1])] = true
		} else if m := reRustMod.FindStringSubmatch(line); m != nil {
			imports["mod::"+m[1]] = true
		}

		if m := reRustFn.FindStringSubmatch(line); m != nil {
			fi.Symbols = append(fi.Symbols, Symbol{
				Name:      m[1],
				Kind:      "func",
				Signature: fmt.Sprintf("pub fn %s(%s)", m[1], collapseSpaces(m[2])),
				File:      fi.BaseName,
				Line:      lineNum,
			})
		} else if m := reRustDef.FindStringSubmatch(line); m != nil {
			fi.Symbols = append(fi.Symbols, Symbol{
				Name:      m[2],
				Kind:      m[1],
				Signature: fmt.Sprintf("pub %s %s", m[1], m[2]),
				File:      fi.BaseName,
				Line:      lineNum,
			})
		}
	}
	fi.Imports = sortedKeys(imports)
}

func extractTerraform(fi *FileInfo) {
	imports := make(map[string]bool)
	inModuleBlock := false
	for idx, line := range strings.Split(fi.Content, "\n") {
		updateTerraformModuleBlock(line, &inModuleBlock, imports)
		if sym, ok := extractTerraformSymbol(fi.BaseName, line, idx+1); ok {
			if sym.Kind == "module" {
				inModuleBlock = true
			}
			fi.Symbols = append(fi.Symbols, sym)
		}
	}
	fi.Imports = sortedKeys(imports)
}

func updateTerraformModuleBlock(line string, inModuleBlock *bool, imports map[string]bool) {
	if !*inModuleBlock {
		return
	}
	if m := reTFSource.FindStringSubmatch(line); m != nil {
		imports[m[1]] = true
	}
	if strings.TrimSpace(line) == "}" {
		*inModuleBlock = false
	}
}

func extractTerraformSymbol(baseName, line string, lineNum int) (Symbol, bool) {
	if m := reTFResource.FindStringSubmatch(line); m != nil {
		return Symbol{
			Name:      m[2] + "." + m[3],
			Kind:      m[1],
			Signature: fmt.Sprintf(`%s "%s" "%s"`, m[1], m[2], m[3]),
			File:      baseName,
			Line:      lineNum,
		}, true
	}
	if m := reTFNamed.FindStringSubmatch(line); m != nil {
		return Symbol{
			Name:      m[2],
			Kind:      m[1],
			Signature: fmt.Sprintf(`%s "%s"`, m[1], m[2]),
			File:      baseName,
			Line:      lineNum,
		}, true
	}
	return Symbol{}, false
}

func sortedKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
