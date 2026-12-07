# Security Sandbox & Concurrency Controls

The `internal/security` and `internal/tools` packages enforce filesystem containment, cross-process locking, and atomic writes across all documentation generation and query operations.

---

## Path Traversal Guard (`security.SafeResolve`)

Every repository file read, write, deletion, and wiki query resolves through `security.SafeResolve(repoRoot, inputPath)`:

1. Resolves `repoRoot` with `filepath.Abs` and `filepath.EvalSymlinks`.
2. Walks upward from the cleaned target path to find the closest physically existing ancestor (`os.Lstat`).
3. Evaluates symlinks on that existing ancestor (`filepath.EvalSymlinks`) and reconstructs the non-existent suffix.
4. Verifies `filepath.Rel(resolvedRoot, resolvedPath)` does not escape via `..`, returning `security.ErrPathTraversal` otherwise.

In addition, `search.ReadWikiSection` rejects hidden dot-prefixed files/directories and non-`.md` files inside `<docs_dir>`.

---

## Atomic Process Locking (`security.AcquireLock`)

To prevent concurrent `generate` runs from racing on docs or cache updates, `pipeline.Run` acquires an exclusive lock at `<repoRoot>/.code-reducer/lock`:

1. Resolves `<repoRoot>/.code-reducer/lock` through `SafeResolve` and creates `.code-reducer/` (`0755`) if needed.
2. Creates the lockfile atomically with `os.O_WRONLY | os.O_CREATE | os.O_EXCL` (`0600`), failing immediately with `security.ErrLockHeld` if another process holds it.
3. Writes the current PID to the lockfile for attribution.
4. Calls `tools.EnsureGitignoreEntry(repoRoot, ".code-reducer/")` so state and cache files stay untracked in Git.
5. Releases the lock via `(*SimpleLock).Unlock()`, which is mutex-guarded and idempotent.

---

## Atomic File I/O (`tools.WriteFileAtomic`, `cache.Store.Put`, `config.Save`)

All persistent writes (generated docs, cache blobs, `.code-reducer.yaml`, `.gitignore`, `AGENTS.md`) follow the atomic temp-file replacement pattern:

1. Create a temporary file in the target directory (`os.CreateTemp`).
2. Set explicit permissions (`0600` for `.code-reducer.yaml` and cache blobs, `0644` for wiki Markdown / `.gitignore` / `AGENTS.md`), write payload bytes (calling `Sync()` in `tools.WriteFileAtomic`), and close the descriptor.
3. Atomically replace the destination via `os.Rename`, cleaning up the temp file on any error path.
