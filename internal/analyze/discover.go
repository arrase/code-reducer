package analyze

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/arrase/code-reducer/internal/security"
	"github.com/arrase/code-reducer/internal/tools"
)

const (
	maxManifestBytes = 8192
	goModFileName    = "go.mod"
)

var defaultIgnoreDirs = map[string]bool{
	".git":          true,
	".code-reducer": true,
	"node_modules":  true,
	"vendor":        true,
	"dist":          true,
	"build":         true,
	"target":        true,
	".venv":         true,
	"venv":          true,
	"__pycache__":   true,
	"gh-pages":      true,
	"site":          true,
	".scannerwork":  true,
	".idea":         true,
	".vscode":       true,
}

var rootManifestNames = []string{
	goModFileName,
	"Makefile",
	"Dockerfile",
	"package.json",
	"pyproject.toml",
	"Cargo.toml",
	".golangci.yml",
	".golangci.yaml",
}

var skippedCodeFileNames = map[string]bool{
	goModFileName:              true,
	"go.sum":                   true,
	"package.json":             true,
	"package-lock.json":        true,
	"pnpm-lock.yaml":           true,
	"yarn.lock":                true,
	"Cargo.toml":               true,
	"Cargo.lock":               true,
	"pyproject.toml":           true,
	"uv.lock":                  true,
	"poetry.lock":              true,
	"Gemfile.lock":             true,
	"composer.lock":            true,
	"Makefile":                 true,
	"Dockerfile":               true,
	"LICENSE":                  true,
	"mkdocs.yml":               true,
	"mkdocs.yaml":              true,
	"sonar-project.properties": true,
}

var skippedCodeExtensions = map[string]bool{
	".md":    true,
	".txt":   true,
	".rst":   true,
	".lock":  true,
	".sum":   true,
	".png":   true,
	".jpg":   true,
	".jpeg":  true,
	".gif":   true,
	".svg":   true,
	".ico":   true,
	".webp":  true,
	".pdf":   true,
	".zip":   true,
	".tar":   true,
	".gz":    true,
	".bin":   true,
	".exe":   true,
	".so":    true,
	".dylib": true,
	".dll":   true,
	".wasm":  true,
	".pyc":   true,
	".map":   true,
}

var languageByExt = map[string]string{
	".go":      "go",
	".py":      "python",
	".js":      "javascript",
	".jsx":     "javascript",
	".mjs":     "javascript",
	".cjs":     "javascript",
	".ts":      "typescript",
	".tsx":     "typescript",
	".rs":      "rust",
	".tf":      "terraform",
	".tfvars":  "terraform",
	".hcl":     "hcl",
	".java":    "java",
	".kt":      "kotlin",
	".c":       "c",
	".h":       "c",
	".cc":      "cpp",
	".cpp":     "cpp",
	".hpp":     "cpp",
	".cs":      "csharp",
	".rb":      "ruby",
	".php":     "php",
	".swift":   "swift",
	".scala":   "scala",
	".sh":      "shell",
	".bash":    "shell",
	".zsh":     "shell",
	".sql":     "sql",
	".proto":   "protobuf",
	".graphql": "graphql",
	".vue":     "vue",
	".svelte":  "svelte",
	".lua":     "lua",
	".zig":     "zig",
	".ex":      "elixir",
	".exs":     "elixir",
	".hs":      "haskell",
	".dart":    "dart",
	".nix":     "nix",
}

var testFileSuffixes = []string{
	"_test.go",
	"_test.py",
	"_test.rs",
	".test.js",
	".test.jsx",
	".test.ts",
	".test.tsx",
	".spec.js",
	".spec.jsx",
	".spec.ts",
	".spec.tsx",
	"_spec.rb",
	"Test.java",
}

// Analyze performs deterministic static analysis of repoRoot and returns a RepoSnapshot.
func Analyze(repoRoot, docsDir string, extraIgnore []string) (*RepoSnapshot, error) {
	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve repo root: %w", err)
	}

	manifests, moduleRoot, err := discoverManifests(repoRoot)
	if err != nil {
		return nil, err
	}

	docsSlash := normalizeDocsDir(docsDir)
	matcher, err := tools.LoadGitignoreMatcher(repoRoot, buildIgnoreLines(docsSlash, extraIgnore)...)
	if err != nil {
		return nil, fmt.Errorf("load gitignore: %w", err)
	}

	walker := &repoWalker{
		absRoot:       absRoot,
		docsSlash:     docsSlash,
		matchesIgnore: matcher.MatchesPath,
		filesByDir:    make(map[string][]FileInfo),
		pkgNameByDir:  make(map[string]string),
		testCounts:    make(map[string]int),
	}
	if err := filepath.WalkDir(absRoot, walker.visit); err != nil {
		return nil, err
	}

	repoName := filepath.Base(absRoot)
	modules, moduleByPath := buildModules(repoName, walker.filesByDir, walker.pkgNameByDir, walker.testCounts)

	snap := &RepoSnapshot{
		RepoName:      repoName,
		ModuleRoot:    moduleRoot,
		Modules:       modules,
		ModuleByPath:  moduleByPath,
		Manifests:     manifests,
		ManifestsHash: computeManifestsHash(manifests),
	}
	buildGraph(snap)
	return snap, nil
}

func buildIgnoreLines(docsSlash string, extraIgnore []string) []string {
	ignoreLines := make([]string, 0, len(extraIgnore)+2)
	if docsSlash != "" {
		ignoreLines = append(ignoreLines, docsSlash, docsSlash+"/")
	}
	return append(ignoreLines, extraIgnore...)
}

type repoWalker struct {
	absRoot       string
	docsSlash     string
	matchesIgnore func(string) bool
	filesByDir    map[string][]FileInfo
	pkgNameByDir  map[string]string
	testCounts    map[string]int
}

func (w *repoWalker) visit(fullPath string, d os.DirEntry, walkErr error) error {
	if walkErr != nil {
		return fmt.Errorf("walk %s: %w", fullPath, walkErr)
	}
	if fullPath == w.absRoot {
		return nil
	}

	rel, err := filepath.Rel(w.absRoot, fullPath)
	if err != nil {
		return fmt.Errorf("relative path for %s: %w", fullPath, err)
	}
	slashRel := filepath.ToSlash(rel)
	name := d.Name()

	if d.IsDir() {
		if shouldSkipDir(name, slashRel, w.docsSlash, w.matchesIgnore) {
			return filepath.SkipDir
		}
		return nil
	}

	if !d.Type().IsRegular() || strings.HasPrefix(name, ".") || w.matchesIgnore(slashRel) || isSkippedCodeFile(name) {
		return nil
	}
	return w.recordFile(fullPath, slashRel, name)
}

func (w *repoWalker) recordFile(fullPath, slashRel, name string) error {
	dir := path.Dir(slashRel)
	if isTestFile(name) {
		w.testCounts[dir]++
		return nil
	}

	raw, err := os.ReadFile(fullPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", slashRel, err)
	}
	if isBinaryContent(raw) {
		return nil
	}

	content := normalizeLineEndings(string(raw))
	if strings.TrimSpace(content) == "" {
		return nil
	}

	fi, pkgName := extractFile(slashRel, name, content)
	w.filesByDir[dir] = append(w.filesByDir[dir], fi)
	if pkgName != "" && w.pkgNameByDir[dir] == "" {
		w.pkgNameByDir[dir] = pkgName
	}
	return nil
}

func normalizeDocsDir(docsDir string) string {
	cleaned := strings.Trim(filepath.ToSlash(filepath.Clean(strings.TrimSpace(docsDir))), "/")
	if cleaned == "" || cleaned == "." {
		return ""
	}
	return cleaned
}

func shouldSkipDir(name, slashRel, docsSlash string, matchesIgnore func(string) bool) bool {
	if defaultIgnoreDirs[name] || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".egg-info") {
		return true
	}
	if docsSlash != "" && (slashRel == docsSlash || strings.HasPrefix(slashRel, docsSlash+"/")) {
		return true
	}
	return matchesIgnore(slashRel) || matchesIgnore(slashRel+"/")
}

func isSkippedCodeFile(name string) bool {
	if skippedCodeFileNames[name] {
		return true
	}
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, ".min.js") || strings.HasSuffix(lower, ".min.css") {
		return true
	}
	return skippedCodeExtensions[strings.ToLower(filepath.Ext(name))]
}

func isTestFile(name string) bool {
	if strings.HasPrefix(name, "test_") && strings.HasSuffix(name, ".py") {
		return true
	}
	for _, suffix := range testFileSuffixes {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

func isBinaryContent(raw []byte) bool {
	limit := len(raw)
	if limit > 512 {
		limit = 512
	}
	return bytes.IndexByte(raw[:limit], 0) != -1
}

func normalizeLineEndings(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

func countLines(content string) int {
	if content == "" {
		return 0
	}
	n := strings.Count(content, "\n")
	if !strings.HasSuffix(content, "\n") {
		n++
	}
	return n
}

func detectLanguage(baseName string) string {
	if lang, ok := languageByExt[strings.ToLower(filepath.Ext(baseName))]; ok {
		return lang
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(baseName)), ".")
	if ext != "" {
		return ext
	}
	return "text"
}

func extractFile(relPath, baseName, content string) (FileInfo, string) {
	lang := detectLanguage(baseName)
	fi := FileInfo{
		RelPath:     relPath,
		BaseName:    baseName,
		Language:    lang,
		Content:     content,
		ContentHash: sha256Hex(content),
		LineCount:   countLines(content),
	}

	var pkgName string
	if lang == "go" {
		pkgName = extractGoFile(&fi)
	} else {
		extractGenericFile(&fi)
	}

	fi.Outline = buildFileOutline(&fi)
	fi.OutlineHash = sha256Hex(fi.Outline)
	return fi, pkgName
}

func buildModules(repoName string, filesByDir map[string][]FileInfo, pkgNameByDir map[string]string, testCounts map[string]int) ([]*Module, map[string]*Module) {
	dirs := make([]string, 0, len(filesByDir))
	for dir := range filesByDir {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)

	modules := make([]*Module, 0, len(dirs))
	moduleByPath := make(map[string]*Module, len(dirs))

	for _, dir := range dirs {
		mod := buildModule(repoName, dir, pkgNameByDir[dir], filesByDir[dir], testCounts[dir])
		modules = append(modules, mod)
		moduleByPath[dir] = mod
	}

	return modules, moduleByPath
}

func buildModule(repoName, dir, pkgName string, files []FileInfo, testCount int) *Module {
	sort.Slice(files, func(i, j int) bool {
		return files[i].RelPath < files[j].RelPath
	})

	totalBytes := 0
	var publicSymbols []Symbol
	for _, f := range files {
		totalBytes += len(f.Content)
		publicSymbols = append(publicSymbols, f.Symbols...)
	}
	sort.Slice(publicSymbols, func(i, j int) bool {
		if publicSymbols[i].File != publicSymbols[j].File {
			return publicSymbols[i].File < publicSymbols[j].File
		}
		return publicSymbols[i].Line < publicSymbols[j].Line
	})

	return &Module{
		Path:          dir,
		DocPath:       moduleDocPath(dir),
		PackageName:   resolvePackageName(repoName, dir, pkgName),
		Files:         files,
		TestFileCount: testCount,
		PublicSymbols: publicSymbols,
		TotalBytes:    totalBytes,
	}
}

func resolvePackageName(repoName, dir, pkgName string) string {
	if pkgName != "" {
		return pkgName
	}
	if dir == "." {
		return repoName
	}
	return path.Base(dir)
}

func moduleDocPath(dir string) string {
	if dir == "." {
		return "modules/root.md"
	}
	return "modules/" + dir + ".md"
}

func discoverManifests(repoRoot string) ([]Manifest, string, error) {
	var manifests []Manifest
	var moduleRoot string

	for _, name := range rootManifestNames {
		m, ok, err := readManifest(repoRoot, name)
		if err != nil {
			return nil, "", err
		}
		if !ok {
			continue
		}
		if name == goModFileName {
			moduleRoot = parseGoModModulePath(m.Content)
		}
		manifests = append(manifests, m)
	}

	wfManifests, err := discoverWorkflowManifests(repoRoot)
	if err != nil {
		return nil, "", err
	}
	manifests = append(manifests, wfManifests...)

	sort.Slice(manifests, func(i, j int) bool {
		return manifests[i].RelPath < manifests[j].RelPath
	})
	return manifests, moduleRoot, nil
}

func discoverWorkflowManifests(repoRoot string) ([]Manifest, error) {
	wfDir, err := security.SafeResolve(repoRoot, filepath.Join(".github", "workflows"))
	if err != nil {
		return nil, nil
	}
	entries, err := os.ReadDir(wfDir)
	if err != nil {
		return nil, nil
	}

	var manifests []Manifest
	for _, entry := range entries {
		if !isWorkflowYAML(entry) {
			continue
		}
		rel := path.Join(".github/workflows", entry.Name())
		m, ok, err := readManifest(repoRoot, rel)
		if err != nil {
			return nil, err
		}
		if ok {
			manifests = append(manifests, m)
		}
	}
	return manifests, nil
}

func isWorkflowYAML(entry os.DirEntry) bool {
	if entry.IsDir() {
		return false
	}
	ext := strings.ToLower(filepath.Ext(entry.Name()))
	return ext == ".yml" || ext == ".yaml"
}

func readManifest(repoRoot, relPath string) (Manifest, bool, error) {
	safePath, err := security.SafeResolve(repoRoot, filepath.FromSlash(relPath))
	if err != nil {
		return Manifest{}, false, nil
	}
	info, err := os.Stat(safePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Manifest{}, false, nil
		}
		return Manifest{}, false, fmt.Errorf("stat manifest %s: %w", relPath, err)
	}
	if info.IsDir() {
		return Manifest{}, false, nil
	}

	raw, err := os.ReadFile(safePath)
	if err != nil {
		return Manifest{}, false, fmt.Errorf("read manifest %s: %w", relPath, err)
	}
	if isBinaryContent(raw) {
		return Manifest{}, false, nil
	}

	content := normalizeLineEndings(string(raw))
	if len(content) > maxManifestBytes {
		content = content[:maxManifestBytes] + "\n... (truncated)"
	}
	return Manifest{RelPath: filepath.ToSlash(relPath), Content: content}, true, nil
}

func parseGoModModulePath(goModContent string) string {
	for _, line := range strings.Split(goModContent, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "module ") {
			fields := strings.Fields(trimmed)
			if len(fields) >= 2 {
				return strings.Trim(fields[1], `"`)
			}
		}
	}
	return ""
}

func computeManifestsHash(manifests []Manifest) string {
	parts := make([]string, 0, len(manifests)*2)
	for _, m := range manifests {
		parts = append(parts, m.RelPath, m.Content)
	}
	return hashParts(parts...)
}
