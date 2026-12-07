package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/arrase/code-reducer/internal/security"
	ignore "github.com/sabhiram/go-gitignore"
)

const (
	defaultDirPerm  = 0755
	defaultFilePerm = 0644
)

// FileExistsSafely resolves relPath inside repoRoot and reports whether it exists.
func FileExistsSafely(repoRoot, relPath string) bool {
	safePath, err := security.SafeResolve(repoRoot, relPath)
	if err != nil {
		return false
	}
	_, err = os.Stat(safePath)
	return err == nil
}

// RemoveFileSafely resolves relPath inside repoRoot and removes it if present.
func RemoveFileSafely(repoRoot, relPath string) error {
	safePath, err := security.SafeResolve(repoRoot, relPath)
	if err != nil {
		return err
	}
	if err := os.Remove(safePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ReadFileSafely resolves relPath inside repoRoot and reads its raw bytes.
func ReadFileSafely(repoRoot, relPath string) ([]byte, error) {
	safePath, err := security.SafeResolve(repoRoot, relPath)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(safePath)
}

// ReadFile reads a file at path and returns its contents as a string.
func ReadFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// WriteFileAtomic writes data to path atomically via a temp file + rename.
func WriteFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, defaultDirPerm); err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}

	tmpFile, err := os.CreateTemp(dir, filepath.Base(path)+".tmp.*")
	if err != nil {
		return fmt.Errorf("failed to create temp file: %w", err)
	}
	tmpName := tmpFile.Name()

	var success bool
	defer func() {
		if !success {
			tmpFile.Close()
			os.Remove(tmpName)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		return fmt.Errorf("failed to write temp file: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		return fmt.Errorf("failed to sync temp file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("failed to close temp file: %w", err)
	}
	if err := os.Chmod(tmpName, defaultFilePerm); err != nil {
		return fmt.Errorf("failed to chmod temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("failed to rename temp file: %w", err)
	}

	success = true
	return nil
}

// WriteFileSafely resolves relPath inside repoRoot and writes content atomically.
func WriteFileSafely(repoRoot, relPath string, content []byte) error {
	safePath, err := security.SafeResolve(repoRoot, relPath)
	if err != nil {
		return err
	}
	return WriteFileAtomic(safePath, content)
}

// EnsureGitignoreEntry ensures entry is listed in <repoRoot>/.gitignore.
func EnsureGitignoreEntry(repoRoot, entry string) error {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return nil
	}

	gitignorePath, err := security.SafeResolve(repoRoot, ".gitignore")
	if err != nil {
		return err
	}

	data, err := os.ReadFile(gitignorePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("error reading .gitignore: %w", err)
	}

	want := strings.TrimSuffix(entry, "/")
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSuffix(strings.TrimSpace(line), "/") == want {
			return nil
		}
	}

	toAppend := entry + "\n"
	if len(data) > 0 && data[len(data)-1] != '\n' {
		toAppend = "\n" + toAppend
	}
	data = append(data, []byte(toAppend)...)
	return WriteFileAtomic(gitignorePath, data)
}

// LoadGitignore reads <repoRoot>/.gitignore and returns its active non-comment patterns.
func LoadGitignore(repoRoot string) ([]string, error) {
	data, err := ReadFileSafely(repoRoot, ".gitignore")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	var patterns []string
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		patterns = append(patterns, line)
	}
	return patterns, nil
}

// LoadGitignoreMatcher compiles <repoRoot>/.gitignore together with extraPatterns.
func LoadGitignoreMatcher(repoRoot string, extraPatterns ...string) (*ignore.GitIgnore, error) {
	patterns, err := LoadGitignore(repoRoot)
	if err != nil {
		return nil, err
	}
	all := make([]string, 0, len(patterns)+len(extraPatterns))
	all = append(all, patterns...)
	all = append(all, extraPatterns...)
	return ignore.CompileIgnoreLines(all...), nil
}
