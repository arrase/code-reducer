package tools_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/arrase/code-reducer/internal/tools"
)

func TestWriteAndReadFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "nested", "hello.txt")

	if err := tools.WriteFileAtomic(target, []byte("hello world")); err != nil {
		t.Fatalf("WriteFileAtomic() failed: %v", err)
	}

	got, err := tools.ReadFile(target)
	if err != nil {
		t.Fatalf("ReadFile() failed: %v", err)
	}
	if got != "hello world" {
		t.Errorf("ReadFile() = %q, want %q", got, "hello world")
	}
}

func TestSafeFileOperations(t *testing.T) {
	repoRoot := t.TempDir()

	if tools.FileExistsSafely(repoRoot, "src/app.go") {
		t.Fatal("Expected FileExistsSafely to be false for missing file")
	}
	if err := tools.WriteFileSafely(repoRoot, "src/app.go", []byte("package src")); err != nil {
		t.Fatalf("WriteFileSafely() failed: %v", err)
	}
	if !tools.FileExistsSafely(repoRoot, "src/app.go") {
		t.Fatal("Expected FileExistsSafely to be true for existing file")
	}

	raw, err := tools.ReadFileSafely(repoRoot, "src/app.go")
	if err != nil {
		t.Fatalf("ReadFileSafely() failed: %v", err)
	}
	if string(raw) != "package src" {
		t.Errorf("ReadFileSafely() = %q, want %q", string(raw), "package src")
	}

	if tools.FileExistsSafely(repoRoot, "../outside.go") {
		t.Fatal("Expected FileExistsSafely to be false on path traversal")
	}
	if err := tools.RemoveFileSafely(repoRoot, "src/app.go"); err != nil {
		t.Fatalf("RemoveFileSafely() failed: %v", err)
	}
	if tools.FileExistsSafely(repoRoot, "src/app.go") {
		t.Fatal("Expected FileExistsSafely to be false after removal")
	}
	if err := tools.RemoveFileSafely(repoRoot, "src/app.go"); err != nil {
		t.Fatalf("RemoveFileSafely() on non-existent file failed: %v", err)
	}
	if err := tools.RemoveFileSafely(repoRoot, "../outside.go"); err == nil {
		t.Fatal("Expected RemoveFileSafely to error on path traversal")
	}
}

func TestLoadGitignoreAndMatcher(t *testing.T) {
	repoRoot := t.TempDir()

	patterns, err := tools.LoadGitignore(repoRoot)
	if err != nil {
		t.Fatalf("LoadGitignore() failed when file is missing: %v", err)
	}
	if len(patterns) != 0 {
		t.Errorf("Expected no patterns, got %v", patterns)
	}

	content := []byte("# Comment\n*.log\n\nbuild/\n")
	if err := os.WriteFile(filepath.Join(repoRoot, ".gitignore"), content, 0644); err != nil {
		t.Fatal(err)
	}

	patterns, err = tools.LoadGitignore(repoRoot)
	if err != nil {
		t.Fatalf("LoadGitignore() failed: %v", err)
	}
	expected := []string{"*.log", "build/"}
	if !reflect.DeepEqual(patterns, expected) {
		t.Errorf("LoadGitignore() = %v, want %v", patterns, expected)
	}

	matcher, err := tools.LoadGitignoreMatcher(repoRoot, "examples/")
	if err != nil {
		t.Fatalf("LoadGitignoreMatcher() failed: %v", err)
	}
	if !matcher.MatchesPath("app.log") || !matcher.MatchesPath("build/out.bin") || !matcher.MatchesPath("examples/demo.go") {
		t.Error("Expected matcher to match .gitignore and extra patterns")
	}
	if matcher.MatchesPath("cmd/root.go") {
		t.Error("Did not expect matcher to match cmd/root.go")
	}
}

func TestEnsureGitignoreEntry(t *testing.T) {
	repoRoot := t.TempDir()
	gitignorePath := filepath.Join(repoRoot, ".gitignore")

	if err := os.WriteFile(gitignorePath, []byte("*.log"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := tools.EnsureGitignoreEntry(repoRoot, ".code-reducer/"); err != nil {
		t.Fatalf("EnsureGitignoreEntry() failed: %v", err)
	}
	if err := tools.EnsureGitignoreEntry(repoRoot, ".code-reducer/"); err != nil {
		t.Fatalf("EnsureGitignoreEntry() second call failed: %v", err)
	}
	// Normalized match without trailing slash should also be idempotent.
	if err := tools.EnsureGitignoreEntry(repoRoot, ".code-reducer"); err != nil {
		t.Fatalf("EnsureGitignoreEntry() normalized call failed: %v", err)
	}

	got, err := tools.ReadFile(gitignorePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(got, ".code-reducer") != 1 {
		t.Errorf("Expected exactly one .code-reducer entry, got:\n%s", got)
	}
}

func TestVerifyGitRepo(t *testing.T) {
	nonGitDir := t.TempDir()
	if err := tools.VerifyGitRepo(nonGitDir); err == nil {
		t.Fatal("Expected error for non-git directory, got nil")
	}
}
