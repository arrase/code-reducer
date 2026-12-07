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

// FinalizeMarkdown sanitizes Mermaid blocks and normalizes/verifies internal links
// without mutating content inside non-Mermaid fenced code blocks or inline code spans.
func FinalizeMarkdown(content, docRelPath, docsDir string, validDocs map[string]struct{}, snapshot *analyze.RepoSnapshot) string {
	sanitized := sanitizeMermaidBlocks(content)
	verified := normalizeAndVerifyLinks(sanitized, docRelPath, docsDir, validDocs, snapshot)
	return collapseBlankLines(verified) + "\n"
}

func sanitizeMermaidBlocks(content string) string {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	var out, blockLines []string
	var inFence, isMermaid bool
	var fenceChar byte
	var fenceCount int

	for _, line := range lines {
		if !inFence {
			if ch, count, info, ok := tools.ParseFenceOpen(line); ok {
				inFence, fenceChar, fenceCount = true, ch, count
				isMermaid = strings.EqualFold(strings.TrimSpace(info), "mermaid")
				blockLines = nil
				if !isMermaid {
					out = append(out, line)
				}
				continue
			}
			out = append(out, line)
			continue
		}

		if tools.IsFenceClose(line, fenceChar, fenceCount) {
			if isMermaid {
				if cleaned, ok := sanitizeMermaid(blockLines); ok {
					out = append(out, "```mermaid")
					out = append(out, cleaned...)
					out = append(out, "```")
				}
			} else {
				out = append(out, line)
			}
			inFence, isMermaid, blockLines = false, false, nil
			continue
		}

		if isMermaid {
			blockLines = append(blockLines, line)
		} else {
			out = append(out, line)
		}
	}

	if inFence && !isMermaid {
		out = append(out, strings.Repeat(string(fenceChar), fenceCount))
	}
	return strings.Join(out, "\n")
}

func sanitizeMermaid(lines []string) ([]string, bool) {
	start, end := 0, len(lines)
	for start < end && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	trimmed := lines[start:end]
	if len(trimmed) < 2 {
		return nil, false
	}

	out := make([]string, 0, len(trimmed))
	diagramType := ""
	contentLines := 0
	blockDepth, braceDepth := 0, 0

	for _, raw := range trimmed {
		s := strings.TrimSpace(raw)
		if s == "" || strings.HasPrefix(s, "%%") {
			out = append(out, raw)
			continue
		}
		if diagramType == "" {
			fields := strings.Fields(s)
			first := strings.ToLower(fields[0])
			if !validMermaidHeaders[first] {
				return nil, false
			}
			diagramType = first
			out = append(out, raw)
			continue
		}

		contentLines++
		switch diagramType {
		case "flowchart", "graph":
			cleaned, ok := sanitizeFlowchartLine(raw, &blockDepth)
			if !ok {
				return nil, false
			}
			out = append(out, cleaned)
		case "sequencediagram":
			if !trackSequenceBlockDepth(s, &blockDepth) {
				return nil, false
			}
			out = append(out, raw)
		default:
			braceDepth += strings.Count(s, "{") - strings.Count(s, "}")
			if braceDepth < 0 {
				return nil, false
			}
			out = append(out, raw)
		}
	}

	if diagramType == "" || contentLines == 0 || blockDepth != 0 || braceDepth != 0 {
		return nil, false
	}
	return out, true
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
	lower := strings.ToLower(strings.TrimSpace(line))
	if strings.HasPrefix(lower, "subgraph ") || lower == "subgraph" {
		*subgraphDepth++
		return line, true
	}
	if lower == "end" {
		*subgraphDepth--
		return line, *subgraphDepth >= 0
	}
	for _, kw := range []string{"style ", "classdef ", "class ", "linkstyle ", "click ", "direction "} {
		if strings.HasPrefix(lower, kw) {
			return line, true
		}
	}

	var b strings.Builder
	for i := 0; i < len(line); {
		ch := line[i]
		if ch == '|' {
			end := strings.IndexByte(line[i+1:], '|')
			if end == -1 {
				return "", false
			}
			b.WriteString(line[i : i+end+2])
			i += end + 2
			continue
		}
		if isNodeIDChar(ch) && (i == 0 || !isNodeIDChar(line[i-1])) {
			start := i
			for i < len(line) && isNodeIDChar(line[i]) {
				i++
			}
			id := line[start:i]
			if id == "end" && isFlowchartNodeContext(line, start, i) {
				id = "endNode"
			}
			b.WriteString(id)
			if i < len(line) && (line[i] == '[' || line[i] == '(' || line[i] == '{') {
				openTok, closeTok := matchShapeDelimiters(line[i:])
				innerStart := i + len(openTok)
				closeIdx := findShapeClose(line, innerStart, openTok, closeTok)
				if closeIdx == -1 {
					return "", false
				}
				b.WriteString(openTok)
				b.WriteString(quoteMermaidLabelIfNeeded(line[innerStart:closeIdx]))
				b.WriteString(closeTok)
				i = closeIdx + len(closeTok)
			}
			continue
		}
		b.WriteByte(ch)
		i++
	}

	result := b.String()
	return result, strings.Count(result, `"`)%2 == 0
}

func isFlowchartNodeContext(line string, start, end int) bool {
	if end < len(line) && (line[end] == '[' || line[end] == '(' || line[end] == '{') {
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
		if len(closeTok) == 2 && depth == 1 && strings.HasPrefix(s[i:], closeTok) {
			return i
		}
		if s[i] == openCh {
			depth++
		} else if s[i] == closeCh {
			depth--
			if depth == 0 && len(closeTok) == 1 {
				return i
			}
		}
	}
	return -1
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

func normalizeAndVerifyLinks(content, docRelPath, docsDir string, validDocs map[string]struct{}, snapshot *analyze.RepoSnapshot) string {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	var inFence bool
	var fenceChar byte
	var fenceCount int

	for i, line := range lines {
		if !inFence {
			if ch, count, _, ok := tools.ParseFenceOpen(line); ok {
				inFence, fenceChar, fenceCount = true, ch, count
				continue
			}
		} else {
			if tools.IsFenceClose(line, fenceChar, fenceCount) {
				inFence = false
			}
			continue
		}
		lines[i] = rewriteLinksInLine(line, docRelPath, docsDir, validDocs, snapshot)
	}
	return strings.Join(lines, "\n")
}

func rewriteLinksInLine(line, docRelPath, docsDir string, validDocs map[string]struct{}, snapshot *analyze.RepoSnapshot) string {
	var b strings.Builder
	for i := 0; i < len(line); {
		if line[i] == '`' {
			end := skipInlineCode(line, i)
			b.WriteString(line[i:end])
			i = end
			continue
		}
		if line[i] == '[' && (i == 0 || line[i-1] != '!') {
			labelEnd := findLinkLabelEnd(line, i+1)
			if labelEnd != -1 && labelEnd+1 < len(line) && line[labelEnd+1] == '(' {
				targetEnd := strings.IndexByte(line[labelEnd+2:], ')')
				if targetEnd != -1 {
					label := line[i+1 : labelEnd]
					target := strings.TrimSpace(line[labelEnd+2 : labelEnd+2+targetEnd])
					b.WriteString(resolveMarkdownLink(label, target, docRelPath, docsDir, validDocs, snapshot))
					i = labelEnd + 2 + targetEnd + 1
					continue
				}
			}
		}
		b.WriteByte(line[i])
		i++
	}
	return b.String()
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

func resolveMarkdownLink(label, target, docRelPath, docsDir string, validDocs map[string]struct{}, snapshot *analyze.RepoSnapshot) string {
	lower := strings.ToLower(target)
	if target == "" || strings.HasPrefix(target, "#") ||
		strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "ftp://") {
		return fmt.Sprintf("[%s](%s)", label, target)
	}

	rawPath, anchor, hasAnchor := strings.Cut(target, "#")
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" {
		return fmt.Sprintf("[%s](%s)", label, target)
	}

	joined := path.Clean(path.Join(path.Dir(docRelPath), rawPath))
	if _, ok := validDocs[joined]; ok {
		return fmt.Sprintf("[%s](%s)", label, target)
	}

	if resolved, ok := lookupNormalizedDoc(rawPath, docsDir, validDocs, snapshot); ok {
		rel := relDocLink(docRelPath, resolved)
		if hasAnchor && anchor != "" {
			return fmt.Sprintf("[%s](%s#%s)", label, rel, anchor)
		}
		return fmt.Sprintf("[%s](%s)", label, rel)
	}
	return label
}

func lookupNormalizedDoc(rawPath, docsDir string, validDocs map[string]struct{}, snapshot *analyze.RepoSnapshot) (string, bool) {
	cleaned := strings.TrimPrefix(strings.TrimPrefix(path.Clean(filepath.ToSlash(rawPath)), "./"), "/")
	docsPrefix := strings.Trim(filepath.ToSlash(filepath.Clean(docsDir)), "/")
	if docsPrefix != "" && docsPrefix != "." {
		cleaned = strings.TrimPrefix(cleaned, docsPrefix+"/")
	}
	if _, ok := validDocs[cleaned]; ok {
		return cleaned, true
	}

	candidate := strings.TrimPrefix(cleaned, "modules/")
	candidate = strings.TrimSuffix(candidate, "/README.md")
	candidate = strings.TrimSuffix(candidate, "README.md")
	candidate = strings.TrimSuffix(candidate, ".md")
	candidate = strings.Trim(candidate, "/")
	if candidate == "" || candidate == "root" {
		candidate = "."
	}

	if snapshot != nil {
		if mod, ok := snapshot.ModuleByPath[candidate]; ok {
			if _, valid := validDocs[mod.DocPath]; valid {
				return mod.DocPath, true
			}
		}
	}
	return "", false
}

// PruneDocs removes orphaned markdown files and empty directories under <docsDir>/modules/,
// as well as legacy <docsDir>/.metadata.json and <docsDir>/.lock files if present.
func PruneDocs(repoRoot, docsDir string, validDocs map[string]struct{}) ([]string, error) {
	var pruned []string

	for _, legacy := range []string{".metadata.json", ".lock"} {
		rel := filepath.Join(docsDir, legacy)
		if tools.FileExistsSafely(repoRoot, rel) {
			if err := tools.RemoveFileSafely(repoRoot, rel); err != nil {
				return pruned, fmt.Errorf("remove legacy %s: %w", legacy, err)
			}
			pruned = append(pruned, legacy)
		}
	}

	docsAbs, err := security.SafeResolve(repoRoot, docsDir)
	if err != nil {
		return pruned, err
	}
	modulesAbs := filepath.Join(docsAbs, "modules")
	if _, err := os.Stat(modulesAbs); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			sort.Strings(pruned)
			return pruned, nil
		}
		return pruned, fmt.Errorf("stat modules directory: %w", err)
	}

	var dirs []string
	err = filepath.WalkDir(modulesAbs, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if p != modulesAbs {
				dirs = append(dirs, p)
			}
			return nil
		}
		if !strings.EqualFold(filepath.Ext(d.Name()), ".md") {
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
		pruned = append(pruned, slashRel)
		return nil
	})
	if err != nil {
		return pruned, err
	}

	sort.Slice(dirs, func(i, j int) bool {
		return strings.Count(dirs[i], string(filepath.Separator)) > strings.Count(dirs[j], string(filepath.Separator))
	})
	for _, dir := range dirs {
		if entries, readErr := os.ReadDir(dir); readErr == nil && len(entries) == 0 {
			_ = os.Remove(dir)
		}
	}

	sort.Strings(pruned)
	return pruned, nil
}
