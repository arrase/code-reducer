package pipeline

import (
	"strings"

	"github.com/arrase/code-reducer/internal/analyze"
	"github.com/arrase/code-reducer/internal/ollama"
)

const (
	budgetSafetyMarginTokens = 512
	minChunkTokens           = 256
	maxDepCapsuleRunes       = 1500
	maxGlobalCapsuleRunes    = 4200
	maxDepCapsuleTokens      = 520
)

var topLevelDeclPrefixes = []string{
	"func ",
	"type ",
	"const ",
	"var ",
	"class ",
	"def ",
	"async def ",
	"export ",
	"function ",
	"pub ",
	"fn ",
	"struct ",
	"enum ",
	"impl ",
	"trait ",
	"interface ",
	"resource ",
	"module ",
	"data ",
	"variable ",
	"output ",
}

// EstimateTokens returns a conservative token estimate for source code and markdown (~3 bytes/token).
func EstimateTokens(s string) int {
	if s == "" {
		return 0
	}
	return (len(s) + 2) / 3
}

// InputBudget computes the available token budget for variable user payload after reserving
// output/thinking headroom, system prompt, static KV prefix, and a safety margin.
func InputBudget(profile *ollama.ModelProfile, think *ollama.ThinkValue, systemPrompt, staticPrefix string) int {
	budget := profile.NumCtx -
		profile.OutputReserve(think) -
		EstimateTokens(systemPrompt) -
		EstimateTokens(staticPrefix) -
		budgetSafetyMarginTokens
	if budget < 0 {
		return 0
	}
	return budget
}

// ModuleFitsDirectly reports whether a module's full source files, static facts, and direct
// dependency summaries fit inside inputBudget without Stage 1 file brief compression.
func ModuleFitsDirectly(mod *analyze.Module, depSummaries []string, inputBudget int) bool {
	if inputBudget <= 0 {
		return false
	}
	payload := formatModulePayload(mod, depSummaries, nil, true)
	return EstimateTokens(payload) <= inputBudget
}

func moduleFitsDirectlyWithDepReserve(mod *analyze.Module, inputBudget int) bool {
	if inputBudget <= 0 {
		return false
	}
	payload := formatModulePayload(mod, nil, nil, true)
	reservedForDeps := len(mod.DependsOn) * maxDepCapsuleTokens
	return EstimateTokens(payload)+reservedForDeps <= inputBudget
}

// SplitFileStructurally splits an oversized source file along blank lines and top-level
// declaration boundaries so each chunk fits within maxTokens. On multi-chunk splits, it
// prepends a compact static outline when that outline fits cleanly inside half the chunk budget.
func SplitFileStructurally(file analyze.FileInfo, maxTokens int) []string {
	if maxTokens < minChunkTokens {
		maxTokens = minChunkTokens
	}
	if EstimateTokens(file.Content) <= maxTokens {
		return []string{file.Content}
	}

	outlinePrefix := ""
	if trimmed := strings.TrimSpace(file.Outline); trimmed != "" {
		candidate := "// Static outline:\n" + trimmed + "\n\n"
		if EstimateTokens(candidate) < maxTokens/2 {
			outlinePrefix = candidate
		}
	}

	bodyBudget := maxTokens - EstimateTokens(outlinePrefix)
	if bodyBudget < minChunkTokens/2 {
		outlinePrefix = ""
		bodyBudget = maxTokens
	}

	blocks := splitStructuralBlocks(file.Content)
	chunks := packBlocks(blocks, bodyBudget)
	if len(chunks) > 1 && outlinePrefix != "" {
		for i := range chunks {
			chunks[i] = outlinePrefix + chunks[i]
		}
	}
	return chunks
}

func splitStructuralBlocks(content string) []string {
	lines := strings.Split(content, "\n")
	var blocks []string
	var cur []string
	prevWasBlank := false
	prevWasComment := false

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			prevWasBlank = true
			prevWasComment = false
			if len(cur) > 0 {
				cur = append(cur, line)
			}
			continue
		}

		if len(cur) > 0 && startsNewBlock(line, prevWasBlank, prevWasComment) {
			blocks = appendStructuralBlock(blocks, cur)
			cur = nil
		}

		cur = append(cur, line)
		prevWasBlank = false
		prevWasComment = isCommentOrAttrLine(trimmed)
	}
	return appendStructuralBlock(blocks, cur)
}

func startsNewBlock(line string, prevWasBlank, prevWasComment bool) bool {
	return prevWasBlank || (!prevWasComment && isTopLevelBoundary(line))
}

func appendStructuralBlock(blocks, cur []string) []string {
	if len(cur) == 0 {
		return blocks
	}
	if block := strings.Trim(strings.Join(cur, "\n"), "\n"); block != "" {
		return append(blocks, block)
	}
	return blocks
}

func isTopLevelBoundary(line string) bool {
	if line == "" || line[0] == ' ' || line[0] == '\t' {
		return false
	}
	for _, prefix := range topLevelDeclPrefixes {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

func isCommentOrAttrLine(trimmed string) bool {
	return strings.HasPrefix(trimmed, "//") ||
		strings.HasPrefix(trimmed, "#") ||
		strings.HasPrefix(trimmed, "/*") ||
		strings.HasPrefix(trimmed, "*") ||
		strings.HasPrefix(trimmed, "@")
}

func packBlocks(blocks []string, maxTokens int) []string {
	var chunks []string
	var cur strings.Builder

	flush := func() {
		if cur.Len() > 0 {
			chunks = append(chunks, cur.String())
			cur.Reset()
		}
	}

	for _, block := range blocks {
		if EstimateTokens(block) > maxTokens {
			flush()
			chunks = append(chunks, splitOversizedBlock(block, maxTokens)...)
			continue
		}
		if cur.Len() == 0 {
			cur.WriteString(block)
			continue
		}
		candidate := cur.String() + "\n\n" + block
		if EstimateTokens(candidate) <= maxTokens {
			cur.WriteString("\n\n")
			cur.WriteString(block)
		} else {
			flush()
			cur.WriteString(block)
		}
	}
	flush()
	return chunks
}

func splitOversizedBlock(block string, maxTokens int) []string {
	maxBytes := maxTokens * 3
	if maxBytes < 64 {
		maxBytes = 64
	}

	lines := strings.Split(block, "\n")
	var chunks []string
	var cur strings.Builder

	flush := func() {
		if cur.Len() > 0 {
			chunks = append(chunks, cur.String())
			cur.Reset()
		}
	}

	for _, line := range lines {
		if EstimateTokens(line) > maxTokens {
			flush()
			chunks = append(chunks, splitLongLine(line, maxBytes)...)
			continue
		}
		if cur.Len() == 0 {
			cur.WriteString(line)
			continue
		}
		if EstimateTokens(cur.String()+"\n"+line) <= maxTokens {
			cur.WriteByte('\n')
			cur.WriteString(line)
		} else {
			flush()
			cur.WriteString(line)
		}
	}
	flush()
	return chunks
}

func splitLongLine(line string, maxBytes int) []string {
	var parts []string
	var cur strings.Builder
	for _, r := range line {
		if cur.Len() > 0 && cur.Len()+len(string(r)) > maxBytes {
			parts = append(parts, cur.String())
			cur.Reset()
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		parts = append(parts, cur.String())
	}
	return parts
}
