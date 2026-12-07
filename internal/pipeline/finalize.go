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
	"github.com/arrase/code-reducer/internal/security"
	"github.com/arrase/code-reducer/internal/tools"
)

var validMermaidHeaders = map[string]bool{
	"flowchart":       true,
	"graph":           true,
	"sequencediagram": true,
	"statediagram":    true,
	"statediagram-v2": true,
	"classdiagram":    true,
	"erdiagram":       true,
}

var shapeDelimiters = [][2]string{
	{"([", "])"},
	{"[(", ")]"},
	{"[[", "]]"},
	{"((", "))"},
	{"{{", "}}"},
	{"[", "]"},
	{"(", ")"},
	{"{", "}"},
}

var flowchartPassThroughKeywords = []string{
	"style ",
	"classdef ",
	"class ",
	"linkstyle ",
	"click ",
	"direction ",
}

// FinalizeMarkdown sanitizes Mermaid blocks and normalizes/verifies internal links
// without mutating content inside non-Mermaid fenced code blocks or inline code spans.
func FinalizeMarkdown(content, docRelPath, docsDir string, validDocs map[string]struct{}, snapshot *analyze.RepoSnapshot) string {
	sanitized := sanitizeMermaidBlocks(content)
	resolver := linkResolver{
		docRelPath: docRelPath,
		docsDir:    docsDir,
		validDocs:  validDocs,
		snapshot:   snapshot,
	}
	verified := resolver.normalizeAndVerify(sanitized)
	return collapseBlankLines(verified) + "\n"
}

type mermaidBlockFilter struct {
	out        []string
	blockLines []string
	inFence    bool
	isMermaid  bool
	fenceChar  byte
	fenceCount int
}

func sanitizeMermaidBlocks(content string) string {
	var f mermaidBlockFilter
	for _, line := range splitLinesLF(content) {
		f.processLine(line)
	}
	if f.inFence && !f.isMermaid {
		f.out = append(f.out, strings.Repeat(string(f.fenceChar), f.fenceCount))
	}
	return strings.Join(f.out, "\n")
}

func (f *mermaidBlockFilter) processLine(line string) {
	if !f.inFence {
		f.processOutsideFence(line)
		return
	}
	if tools.IsFenceClose(line, f.fenceChar, f.fenceCount) {
		f.closeFence(line)
		return
	}
	if f.isMermaid {
		f.blockLines = append(f.blockLines, line)
		return
	}
	f.out = append(f.out, line)
}

func (f *mermaidBlockFilter) processOutsideFence(line string) {
	ch, count, info, ok := tools.ParseFenceOpen(line)
	if !ok {
		f.out = append(f.out, line)
		return
	}
	f.inFence, f.fenceChar, f.fenceCount = true, ch, count
	f.isMermaid = strings.EqualFold(strings.TrimSpace(info), "mermaid")
	f.blockLines = nil
	if !f.isMermaid {
		f.out = append(f.out, line)
	}
}

func (f *mermaidBlockFilter) closeFence(line string) {
	if f.isMermaid {
		if cleaned, ok := sanitizeMermaid(f.blockLines); ok {
			f.out = append(f.out, "```mermaid")
			f.out = append(f.out, cleaned...)
			f.out = append(f.out, "```")
		}
	} else {
		f.out = append(f.out, line)
	}
	f.inFence, f.isMermaid, f.blockLines = false, false, nil
}

type mermaidSanitizer struct {
	diagramType  string
	contentLines int
	blockDepth   int
	braceDepth   int
}

func sanitizeMermaid(lines []string) ([]string, bool) {
	trimmed := trimBlankLines(lines)
	if len(trimmed) < 2 {
		return nil, false
	}

	out := make([]string, 0, len(trimmed))
	var state mermaidSanitizer
	for _, raw := range trimmed {
		cleaned, ok := state.processLine(raw)
		if !ok {
			return nil, false
		}
		out = append(out, cleaned)
	}

	if state.diagramType == "" || state.contentLines == 0 || state.blockDepth != 0 || state.braceDepth != 0 {
		return nil, false
	}
	return out, true
}

func trimBlankLines(lines []string) []string {
	start, end := 0, len(lines)
	for start < end && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	return lines[start:end]
}

func (m *mermaidSanitizer) processLine(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "%%") {
		return raw, true
	}
	if m.diagramType == "" {
		fields := strings.Fields(s)
		first := strings.ToLower(fields[0])
		if !validMermaidHeaders[first] {
			return "", false
		}
		m.diagramType = first
		return raw, true
	}

	m.contentLines++
	return m.sanitizeBodyLine(raw, s)
}

func (m *mermaidSanitizer) sanitizeBodyLine(raw, trimmed string) (string, bool) {
	switch m.diagramType {
	case "flowchart", "graph":
		return sanitizeFlowchartLine(raw, &m.blockDepth)
	case "sequencediagram":
		if !trackSequenceBlockDepth(trimmed, &m.blockDepth) {
			return "", false
		}
		return raw, true
	default:
		m.braceDepth += strings.Count(trimmed, "{") - strings.Count(trimmed, "}")
		return raw, m.braceDepth >= 0
	}
}

func trackSequenceBlockDepth(trimmed string, depth *int) bool {
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return true
	}
	switch strings.ToLower(fields[0]) {
	case "loop", "alt", "opt", "par", "critical", "break", "rect":
		*depth++
	case "end":
		*depth--
		if *depth < 0 {
			return false
		}
	}
	return true
}

func sanitizeFlowchartLine(line string, subgraphDepth *int) (string, bool) {
	if handled, ok := handleFlowchartDirective(line, subgraphDepth); handled {
		return line, ok
	}

	var b strings.Builder
	for i := 0; i < len(line); {
		seg, next, ok := consumeFlowchartToken(line, i)
		if !ok {
			return "", false
		}
		b.WriteString(seg)
		i = next
	}

	result := b.String()
	return result, strings.Count(result, `"`)%2 == 0
}

func handleFlowchartDirective(line string, subgraphDepth *int) (handled, ok bool) {
	lower := strings.ToLower(strings.TrimSpace(line))
	if strings.HasPrefix(lower, "subgraph ") || lower == "subgraph" {
		*subgraphDepth++
		return true, true
	}
	if lower == "end" {
		*subgraphDepth--
		return true, *subgraphDepth >= 0
	}
	for _, kw := range flowchartPassThroughKeywords {
		if strings.HasPrefix(lower, kw) {
			return true, true
		}
	}
	return false, true
}

func consumeFlowchartToken(line string, i int) (string, int, bool) {
	if line[i] == '|' {
		return consumePipeLabel(line, i)
	}
	if isNodeIDStart(line, i) {
		return consumeFlowchartNode(line, i)
	}
	return line[i : i+1], i + 1, true
}

func consumePipeLabel(line string, start int) (string, int, bool) {
	end := strings.IndexByte(line[start+1:], '|')
	if end == -1 {
		return "", 0, false
	}
	next := start + end + 2
	return line[start:next], next, true
}

func consumeFlowchartNode(line string, start int) (string, int, bool) {
	i := start
	for i < len(line) && isNodeIDChar(line[i]) {
		i++
	}
	id := line[start:i]
	if id == "end" && isFlowchartNodeContext(line, start, i) {
		id = "endNode"
	}
	if i >= len(line) || !isShapeOpenByte(line[i]) {
		return id, i, true
	}
	openTok, closeTok := matchShapeDelimiters(line[i:])
	innerStart := i + len(openTok)
	closeIdx := findShapeClose(line, innerStart, openTok, closeTok)
	if closeIdx == -1 {
		return "", 0, false
	}
	quoted := openTok + quoteMermaidLabelIfNeeded(line[innerStart:closeIdx]) + closeTok
	return id + quoted, closeIdx + len(closeTok), true
}

func isFlowchartNodeContext(line string, start, end int) bool {
	if end < len(line) && isShapeOpenByte(line[end]) {
		return true
	}
	before, after := strings.TrimSpace(line[:start]), strings.TrimSpace(line[end:])
	for _, tok := range []string{"-->", "---", "-.->", "==>", "|", "&"} {
		if strings.HasSuffix(before, tok) || strings.HasPrefix(after, tok) {
			return true
		}
	}
	return false
}

func isNodeIDStart(line string, i int) bool {
	return isNodeIDChar(line[i]) && (i == 0 || !isNodeIDChar(line[i-1]))
}

func isShapeOpenByte(ch byte) bool {
	return ch == '[' || ch == '(' || ch == '{'
}

func isNodeIDChar(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_'
}

func matchShapeDelimiters(rest string) (string, string) {
	for _, p := range shapeDelimiters {
		if strings.HasPrefix(rest, p[0]) {
			return p[0], p[1]
		}
	}
	return rest[:1], rest[:1]
}

func findShapeClose(s string, start int, openTok, closeTok string) int {
	openCh, closeCh := openTok[len(openTok)-1], closeTok[0]
	depth, inQuote := 1, false

	for i := start; i < len(s); i++ {
		if s[i] == '"' {
			inQuote = !inQuote
			continue
		}
		if inQuote {
			continue
		}
		matched, nextDepth := stepShapeClose(s[i:], openCh, closeCh, closeTok, depth)
		if matched {
			return i
		}
		depth = nextDepth
	}
	return -1
}

func stepShapeClose(rest string, openCh, closeCh byte, closeTok string, depth int) (bool, int) {
	if len(closeTok) == 2 && depth == 1 && strings.HasPrefix(rest, closeTok) {
		return true, depth
	}
	switch rest[0] {
	case openCh:
		return false, depth + 1
	case closeCh:
		depth--
		return depth == 0 && len(closeTok) == 1, depth
	}
	return false, depth
}

var mermaidLabelReplacer = strings.NewReplacer(
	`"`, `'`,
	"`", `'`,
	"<", "&lt;",
	">", "&gt;",
)

func quoteMermaidLabelIfNeeded(label string) string {
	trimmed := strings.TrimSpace(label)
	alreadyQuoted := len(trimmed) >= 2 && trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"'
	inner := trimmed
	if alreadyQuoted {
		inner = trimmed[1 : len(trimmed)-1]
	}
	if !alreadyQuoted && !strings.ContainsAny(inner, "()[]{}:;<>`") {
		return label
	}
	return `"` + mermaidLabelReplacer.Replace(inner) + `"`
}

type linkResolver struct {
	docRelPath string
	docsDir    string
	validDocs  map[string]struct{}
	snapshot   *analyze.RepoSnapshot
}

func (r linkResolver) normalizeAndVerify(content string) string {
	lines := splitLinesLF(content)
	var fence fenceState
	for i, line := range lines {
		if fence.step(line) {
			continue
		}
		lines[i] = r.rewriteLine(line)
	}
	return strings.Join(lines, "\n")
}

func (r linkResolver) rewriteLine(line string) string {
	var b strings.Builder
	for i := 0; i < len(line); {
		if line[i] == '`' {
			end := skipInlineCode(line, i)
			b.WriteString(line[i:end])
			i = end
			continue
		}
		if rewritten, next, ok := r.tryRewriteLink(line, i); ok {
			b.WriteString(rewritten)
			i = next
			continue
		}
		b.WriteByte(line[i])
		i++
	}
	return b.String()
}

func (r linkResolver) tryRewriteLink(line string, start int) (string, int, bool) {
	if line[start] != '[' || (start > 0 && line[start-1] == '!') {
		return "", 0, false
	}
	labelEnd := findLinkLabelEnd(line, start+1)
	if labelEnd == -1 || labelEnd+1 >= len(line) || line[labelEnd+1] != '(' {
		return "", 0, false
	}
	targetEnd := strings.IndexByte(line[labelEnd+2:], ')')
	if targetEnd == -1 {
		return "", 0, false
	}
	label := line[start+1 : labelEnd]
	target := strings.TrimSpace(line[labelEnd+2 : labelEnd+2+targetEnd])
	return r.resolve(label, target), labelEnd + 2 + targetEnd + 1, true
}

func skipInlineCode(line string, start int) int {
	ticks := 0
	for start+ticks < len(line) && line[start+ticks] == '`' {
		ticks++
	}
	if end := strings.Index(line[start+ticks:], line[start:start+ticks]); end != -1 {
		return start + ticks + end + ticks
	}
	return start + ticks
}

func findLinkLabelEnd(line string, start int) int {
	depth, inCode := 1, false
	for i := start; i < len(line); i++ {
		if line[i] == '`' {
			inCode = !inCode
			continue
		}
		if inCode {
			continue
		}
		switch line[i] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func formatMarkdownLink(label, target string) string {
	return fmt.Sprintf("[%s](%s)", label, target)
}

func isExternalOrAnchorTarget(target string) bool {
	if target == "" || strings.HasPrefix(target, "#") {
		return true
	}
	lower := strings.ToLower(target)
	return strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "mailto:") ||
		strings.HasPrefix(lower, "ftp://")
}

func (r linkResolver) resolve(label, target string) string {
	if isExternalOrAnchorTarget(target) {
		return formatMarkdownLink(label, target)
	}

	rawPath, anchor, hasAnchor := strings.Cut(target, "#")
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" {
		return formatMarkdownLink(label, target)
	}

	joined := path.Clean(path.Join(path.Dir(r.docRelPath), rawPath))
	if _, ok := r.validDocs[joined]; ok {
		return formatMarkdownLink(label, target)
	}

	if resolved, ok := r.lookupNormalized(rawPath); ok {
		rel := relDocLink(r.docRelPath, resolved)
		if hasAnchor && anchor != "" {
			return fmt.Sprintf("[%s](%s#%s)", label, rel, anchor)
		}
		return formatMarkdownLink(label, rel)
	}
	return label
}

func (r linkResolver) lookupNormalized(rawPath string) (string, bool) {
	cleaned := strings.TrimPrefix(strings.TrimPrefix(path.Clean(filepath.ToSlash(rawPath)), "./"), "/")
	docsPrefix := strings.Trim(filepath.ToSlash(filepath.Clean(r.docsDir)), "/")
	if docsPrefix != "" && docsPrefix != "." {
		cleaned = strings.TrimPrefix(cleaned, docsPrefix+"/")
	}
	if _, ok := r.validDocs[cleaned]; ok {
		return cleaned, true
	}

	candidate := normalizeModuleCandidate(cleaned)
	if r.snapshot == nil {
		return "", false
	}
	mod, ok := r.snapshot.ModuleByPath[candidate]
	if !ok {
		return "", false
	}
	if _, valid := r.validDocs[mod.DocPath]; valid {
		return mod.DocPath, true
	}
	return "", false
}

func normalizeModuleCandidate(cleaned string) string {
	candidate := strings.TrimPrefix(cleaned, "modules/")
	candidate = strings.TrimSuffix(candidate, "/README.md")
	candidate = strings.TrimSuffix(candidate, "README.md")
	candidate = strings.TrimSuffix(candidate, ".md")
	candidate = strings.Trim(candidate, "/")
	if candidate == "" || candidate == "root" {
		return "."
	}
	return candidate
}

// PruneDocs removes orphaned markdown files and empty directories under <docsDir>/modules/,
// as well as legacy <docsDir>/.metadata.json and <docsDir>/.lock files if present.
func PruneDocs(repoRoot, docsDir string, validDocs map[string]struct{}) ([]string, error) {
	pruned, err := pruneLegacyStateFiles(repoRoot, docsDir)
	if err != nil {
		return pruned, err
	}

	docsAbs, err := security.SafeResolve(repoRoot, docsDir)
	if err != nil {
		return pruned, err
	}

	orphanPruned, err := pruneModulesDir(docsAbs, validDocs)
	pruned = append(pruned, orphanPruned...)
	if err != nil {
		return pruned, err
	}

	sort.Strings(pruned)
	return pruned, nil
}

func pruneLegacyStateFiles(repoRoot, docsDir string) ([]string, error) {
	var pruned []string
	for _, legacy := range []string{".metadata.json", ".lock"} {
		rel := filepath.Join(docsDir, legacy)
		if !tools.FileExistsSafely(repoRoot, rel) {
			continue
		}
		if err := tools.RemoveFileSafely(repoRoot, rel); err != nil {
			return pruned, fmt.Errorf("remove legacy %s: %w", legacy, err)
		}
		pruned = append(pruned, legacy)
	}
	return pruned, nil
}

func pruneModulesDir(docsAbs string, validDocs map[string]struct{}) ([]string, error) {
	modulesAbs := filepath.Join(docsAbs, "modules")
	if _, err := os.Stat(modulesAbs); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("stat modules directory: %w", err)
	}

	pruned, dirs, err := walkAndPruneOrphans(docsAbs, modulesAbs, validDocs)
	if err != nil {
		return pruned, err
	}
	removeEmptyDirs(dirs)
	return pruned, nil
}

func walkAndPruneOrphans(docsAbs, modulesAbs string, validDocs map[string]struct{}) ([]string, []string, error) {
	var pruned, dirs []string
	err := filepath.WalkDir(modulesAbs, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if p != modulesAbs {
				dirs = append(dirs, p)
			}
			return nil
		}
		return pruneModuleDocEntry(docsAbs, p, d.Name(), validDocs, &pruned)
	})
	return pruned, dirs, err
}

func pruneModuleDocEntry(docsAbs, p, name string, validDocs map[string]struct{}, pruned *[]string) error {
	if !strings.EqualFold(filepath.Ext(name), ".md") {
		return nil
	}
	relToDocs, err := filepath.Rel(docsAbs, p)
	if err != nil {
		return err
	}
	slashRel := filepath.ToSlash(relToDocs)
	if _, keep := validDocs[slashRel]; keep {
		return nil
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove orphan doc %s: %w", slashRel, err)
	}
	*pruned = append(*pruned, slashRel)
	return nil
}

func removeEmptyDirs(dirs []string) {
	sort.Slice(dirs, func(i, j int) bool {
		return strings.Count(dirs[i], string(filepath.Separator)) > strings.Count(dirs[j], string(filepath.Separator))
	})
	for _, dir := range dirs {
		if entries, readErr := os.ReadDir(dir); readErr == nil && len(entries) == 0 {
			_ = os.Remove(dir)
		}
	}
}
