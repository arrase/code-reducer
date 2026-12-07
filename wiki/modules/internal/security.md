# Module: internal/security

> **Module:** `internal/security` | **Source Files:** `security.go`
> **Depends On:** none | **Used By:** [`cmd`](../cmd.md), [`internal/analyze`](analyze.md), [`internal/pipeline`](pipeline.md), [`internal/search`](search.md), [`internal/tools`](tools.md)

## Purpose & Responsibilities

`internal/security` is the module's containment boundary. It owns two responsibilities that every other package must delegate to rather than reimplement: mapping caller-supplied paths into a form that is guaranteed to live inside the repository, and serialising mutually exclusive process execution through a single on-disk lockfile. Because `cmd`, `internal/analyze`, `internal/pipeline`, `internal/search`, and `internal/tools` all depend on it, the trust rules enforced here define what the rest of the pipeline is allowed to touch. The package is dependency-free at the module level — it imports only the standard library — so it can sit underneath every other module without creating cycles.

## Key Flows & Interactions

`SafeResolve(repoRoot, inputPath)` performs a five-stage containment check: it absolutises and symlink-evaluates the root, joins and cleans the candidate path, walks upward until it finds a physically existing ancestor via `os.Lstat`, resolves symlinks on that ancestor, then re-attaches the missing tail segments and rejects the result if `filepath.Rel` yields `..` or a `..`-prefixed relative path. `AcquireLock(repoRoot)` reuses that function to derive its own lock path, ensures the state directory exists, and creates the lock file atomically with `O_WRONLY|O_CREATE|O_EXCL`, writing `os.Getpid()` into it as a liveness hint.

```mermaid
flowchart TD
    A["SafeResolve(repoRoot, inputPath)"] --> B["filepath.Abs + EvalSymlinks on root"]
    B --> C["walk upward with os.Lstat to nearest existing ancestor"]
    C --> D["EvalSymlinks on ancestor"]
    D --> E["re-join missing suffix segments"]
    E --> F{"filepath.Rel inside root?"}
    F -- no --> G["ErrPathTraversal"]
    F -- yes --> H["AcquireLock resolves .code-reducer/lock"]
    H --> I["MkdirAll then OpenFile with O_EXCL"]
    I --> J["ErrLockHeld or *SimpleLock"]
```

## Design Decisions, Invariants & Gotchas

- **Containment is evaluated after symlink resolution, not before.** `filepath.Clean` alone would let a symlinked directory inside the repository redirect a path outside it. Resolving the root first and then only the *existing prefix* of the target is what makes the final `filepath.Rel` check meaningful; callers must always pass the same `repoRoot` they intend to fence off.
- **Non-existent paths are handled by ancestor probing, not by pre-validation.** The upward `os.Lstat` loop means a caller can pass a not-yet-created file path and still get a safe result, but it also means the returned path is only checked up to the last component that exists on disk.
- **Errors are wrapped, never replaced.** `ErrPathTraversal` and `ErrLockHeld` are sentinel values returned through `fmt.Errorf("%w: ...")`, so consumers can branch with `errors.Is` instead of matching strings.
- **The lock is exclusive-create, not advisory-range.** Exclusivity comes entirely from `O_EXCL` at creation time; there is no kernel-level lock that disappears automatically when the owning process dies. A crashed process leaves the file behind, and the `ErrLockHeld` message tells the operator to delete it manually.
- **`SimpleLock.Unlock` is idempotent and mutex-guarded.** Repeat calls are no-ops, `os.Remove` tolerating `os.IsNotExist` keeps a partially released lock recoverable, and the first error encountered takes precedence over a removal error. Dropping the returned pointer does not release the lock — `Unlock` must be called explicitly.
- **Permissions are fixed constants.** The state directory is created as `0755` and the lock file as `0600`, both applied only at creation time under `MkdirAll`/`OpenFile` semantics, so a pre-existing directory's mode is not rewritten.
- **`StateDirName` and `LockFileName` are exported specifically so the lock path cannot drift** between whoever creates it and whoever reasons about it.

## Component Roles

- `security.go`: The package's entire surface — the `StateDirName`/`LockFileName` constants, the `ErrPathTraversal`/`ErrLockHeld` sentinels, `SafeResolve` for repo-contained path resolution, and `SimpleLock` with `AcquireLock`/`Unlock` for single-process mutual exclusion.

## Public API

| Symbol | Kind | Signature | Source |
| --- | --- | --- | --- |
| `StateDirName` | const | `const StateDirName = ".code-reducer"` | `security.go:13` |
| `LockFileName` | const | `const LockFileName = "lock"` | `security.go:14` |
| `ErrPathTraversal` | var | `var ErrPathTraversal = errors.New("security violation: path traversal detected")` | `security.go:21` |
| `ErrLockHeld` | var | `var ErrLockHeld = errors.New("lock is already held by another process")` | `security.go:23` |
| `SafeResolve` | func | `func SafeResolve(repoRoot, inputPath string) (string, error)` | `security.go:28` |
| `SimpleLock` | struct | `type SimpleLock struct { ... }` | `security.go:80` |
| `(*SimpleLock).Unlock` | method | `func (l *SimpleLock) Unlock() error` | `security.go:89` |
| `AcquireLock` | func | `func AcquireLock(repoRoot string) (*SimpleLock, error)` | `security.go:108` |
