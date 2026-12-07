package tools_test

import (
	"testing"

	"github.com/arrase/code-reducer/internal/tools"
)

func TestMarkdownHelpers(t *testing.T) {
	ch, n, info, ok := tools.ParseFenceOpen("  ```mermaid ")
	if !ok || ch != '`' || n != 3 || info != "mermaid" {
		t.Fatalf("ParseFenceOpen unexpected: ch=%q n=%d info=%q ok=%v", ch, n, info, ok)
	}
	if !tools.IsFenceClose("```", '`', 3) || tools.IsFenceClose("``", '`', 3) {
		t.Fatal("IsFenceClose mismatch")
	}

	level, title, ok := tools.ParseATXHeading("## Key Flows & Interactions ##")
	if !ok || level != 2 || title != "Key Flows & Interactions" {
		t.Fatalf("ParseATXHeading unexpected: level=%d title=%q ok=%v", level, title, ok)
	}

	seen := make(map[string]int)
	if got := tools.NextHeadingAnchor("Key Flows & Interactions", seen); got != "key-flows--interactions" {
		t.Errorf("first anchor = %q", got)
	}
	if got := tools.NextHeadingAnchor("Key Flows & Interactions", seen); got != "key-flows--interactions-1" {
		t.Errorf("second anchor = %q", got)
	}

	if got := tools.TruncateRunes("hello world", 8); got != "hello..." {
		t.Errorf("TruncateRunes = %q, want %q", got, "hello...")
	}
	if got := tools.TruncateRunes("short", 10); got != "short" {
		t.Errorf("TruncateRunes(short) = %q, want %q", got, "short")
	}
}
