package security

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	StateDirName = ".code-reducer"
	LockFileName = "lock"
	stateDirPerm = 0755
	lockFilePerm = 0600
)

var (
	// ErrPathTraversal is returned when a path resolves outside the repository root.
	ErrPathTraversal = errors.New("security violation: path traversal detected")
	// ErrLockHeld is returned when another code-reducer process holds the file lock.
	ErrLockHeld = errors.New("lock is already held by another process")
)

// SafeResolve cleans the input path and ensures it lies strictly inside the repository.
// It resolves symlinks on the existing ancestor parts to prevent path traversal via symlinks.
func SafeResolve(repoRoot, inputPath string) (string, error) {
	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return "", fmt.Errorf("failed to get absolute root path: %w", err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", fmt.Errorf("failed to resolve symlinks for root path: %w", err)
	}

	target := filepath.Clean(filepath.Join(resolvedRoot, inputPath))
	current := target
	var nonExistentSuffix []string

	// Find the closest physically existing ancestor
	for {
		_, err := os.Lstat(current)
		if err == nil {
			break
		}
		if !os.IsNotExist(err) {
			return "", fmt.Errorf("failed to stat path component: %w", err)
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		nonExistentSuffix = append(nonExistentSuffix, filepath.Base(current))
		current = parent
	}

	// Evaluate symlinks on the existing ancestor path
	resolvedAncestor, err := filepath.EvalSymlinks(current)
	if err != nil {
		return "", fmt.Errorf("failed to resolve symlinks for ancestor path: %w", err)
	}

	// Rebuild the resolved full path
	resolvedPath := resolvedAncestor
	for i := len(nonExistentSuffix) - 1; i >= 0; i-- {
		resolvedPath = filepath.Join(resolvedPath, nonExistentSuffix[i])
	}

	// Verify that resolvedPath is inside resolvedRoot
	rel, err := filepath.Rel(resolvedRoot, resolvedPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, fmt.Sprintf("..%c", filepath.Separator)) {
		return "", fmt.Errorf("%w: %q", ErrPathTraversal, inputPath)
	}

	return resolvedPath, nil
}

type SimpleLock struct {
	lockPath string
	file     *os.File
	mu       sync.Mutex
	closed   bool
}

// Unlock releases the lock by closing the file and removing it.
// It is idempotent and thread-safe.
func (l *SimpleLock) Unlock() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true

	err := l.file.Close()
	if removeErr := os.Remove(l.lockPath); removeErr != nil && !os.IsNotExist(removeErr) {
		if err == nil {
			err = removeErr
		}
	}
	return err
}

// AcquireLock acquires a file lock at <repoRoot>/.code-reducer/lock.
// It creates the state directory if needed and uses O_EXCL for atomic creation.
func AcquireLock(repoRoot string) (*SimpleLock, error) {
	lockPath, err := SafeResolve(repoRoot, filepath.Join(StateDirName, LockFileName))
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(filepath.Dir(lockPath), stateDirPerm); err != nil {
		return nil, fmt.Errorf("failed to create lock directory: %w", err)
	}

	f, err := os.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, lockFilePerm)
	if err != nil {
		if os.IsExist(err) {
			return nil, fmt.Errorf("%w: %s. If you are sure no other code-reducer process is running, delete this stale lockfile manually", ErrLockHeld, lockPath)
		}
		return nil, fmt.Errorf("failed to acquire lock at %s: %w", lockPath, err)
	}

	if _, err := fmt.Fprintf(f, "%d\n", os.Getpid()); err != nil {
		_ = f.Close()
		_ = os.Remove(lockPath)
		return nil, fmt.Errorf("failed to write pid to lockfile: %w", err)
	}

	return &SimpleLock{lockPath: lockPath, file: f}, nil
}
