# Module: internal/cache

> **Module:** `internal/cache` | **Source Files:** `cache.go`, `keys.go`
> **Depends On:** none | **Used By:** [`cmd`](../cmd.md), [`internal/pipeline`](pipeline.md)

## Purpose & Responsibilities

`internal/cache` is the persistence layer for generated artifacts. It provides two things: a deterministic **key derivation** scheme (`keys.go`) that turns every semantically relevant input of a generation run into a stable SHA-256 identity, and a **file-backed key/value store** (`cache.go`) that maps those identities onto one JSON document per entry under `<repoRoot>/.code-reducer/cache`.

The module is deliberately content-addressed: nothing is stored by name or by intent, only by hash of what produced it. That makes the cache a pure memoization surface for `cmd` and `internal/pipeline` — a miss is always a valid state, and a stale entry is impossible to read as fresh because the key itself encodes model, sampling, prompt, language, `numCtx`, and every input hash that influenced the output.

## Key Flows & Interactions

```mermaid
flowchart TD
  K["RuntimeKey / FileBriefKey / ModuleKey / ArchKey / QuickstartKey"] --> H["HashStrings: length-prefixed SHA-256"]
  H --> V["validateKey"]
  V --> P["entryPath: dir + key + .json"]
  P --> F["one JSON file per entry under repoRoot/.code-reducer/cache"]
  T["Put: CreateTemp .tmp-* then Rename"] --> F
  PR["Prune(activeKeys) / Clean"] --> F
  S["Get / Stats"] --> V
```

Key derivation is a three-level hierarchy rooted in `RuntimeKey`: the runtime key folds in `schemaVersion`, `modelID`, `samplingCanonical`, `language`, `numCtx` and `systemPrompt`, and every artifact key (`FileBriefKey`, `ModuleKey`, `ArchKey`, `QuickstartKey`) takes it as its first hashed component, so a change to the model or sampling configuration invalidates the entire tree in one move.

Storage is exercised in three shapes: `Get` performs a validated read where a missing file is a benign miss; `Put` publishes via a temp file that is chmod'ed to `0600`, written, closed, and renamed onto the final path; `Prune`/`Clean` sweep the directory against an explicit set of keys the caller still considers live. `Stats` aggregates entry count, on-disk byte total and per-`Kind` counts by decoding each entry file.

## Design Decisions, Invariants & Gotchas

- **The directory listing is the index.** There is no manifest file; `Prune`, `Clean` and `Stats` all derive their view from `os.ReadDir`, filtering on the `.json` suffix (`fileExtension`) and skipping subdirectories. Consequence: the store's contents are exactly the set of files in `Store.Dir()`, which is why `Prune` needs the full active-key set.
- **`validateKey` is a security boundary, not a nicety.** Only `[A-Za-z0-9-_]` is accepted, which guarantees `entryPath` can never escape the cache directory regardless of what a caller passes. All derived keys are hex digests, so the derived key space always satisfies it.
- **Entries are self-describing and verified on read.** `Entry.Key` is persisted inside the JSON, and `Get` fails hard when the decoded key differs from the requested one. This converts a silently wrong hit into an explicit error.
- **Corruption is a hard error, absence is not.** `Get` maps `os.ErrNotExist` to `(Entry{}, false, nil)` — a cache miss — but a JSON decode failure is returned wrapped as an error. Same for `Stats`: one unreadable entry aborts the whole aggregate. Callers that want to recover from a damaged entry must fall back to `Clean`.
- **Writes are atomic by rename.** `Put` creates `.tmp-*` in the same directory so the rename stays within one filesystem, and unlinks the temp file on any failure path, so readers of `<key>.json` observe either the previous or the new document.
- **`HashStrings` is canonical and ambiguity-free.** Each part is written with an 8-byte big-endian length prefix before its bytes, so field boundaries cannot be shifted by concatenation tricks; every derived key additionally starts with a domain-separation literal (`runtime`, `file`, `module`, `arch`, `quickstart`) so keys of different kinds can never collide.
- **Set-valued inputs are hashed order-insensitively; scalars are not.** `hashSorted` clones (`slices.Clone`) before `slices.Sort`, leaving the caller's slice untouched — important when `depNames` or `inputHashes` come from a deterministic-but-order-sensitive report. An empty list hashes as `HashStrings()` with no parts.
- **`RuntimeKey` is the blast-radius knob.** Because it embeds `schemaVersion` and `systemPrompt`, bumping the output schema or editing the system prompt changes every downstream key and effectively empties the cache; `Clean` is the explicit reset path (`Prune(nil)` removes everything).
- **`Prune` counts and stops mid-sweep.** It returns the number of files already removed alongside the error from the first removal failure other than `os.ErrNotExist`, so a partially pruned directory is a legitimate observable state.
- **`Put` preserves caller-supplied timestamps.** `CreatedAt` is stamped with `time.Now().UTC()` only when zero, allowing tests and importers to fix provenance.
- **Permissions are asymmetric:** the directory is `0755` while entries are `0600`, keeping generated content owner-only.

## Component Roles

- `cache.go`: storage engine — defines `Entry` (the on-disk record), `Stats`, and `Store` with `Open`, `Dir`, `Get`, `Put`, `Prune`, `Clean` and `Stats`, plus key validation, atomic publish, and the `.json` file layout under `.code-reducer/cache`.
- `keys.go`: key derivation — `HashStrings` for length-prefixed SHA-256 hashing, the unexported `hashSorted` for order-insensitive inputs, and the typed constructors `RuntimeKey`, `FileBriefKey`, `ModuleKey`, `ArchKey` and `QuickstartKey` that give each artifact class its domain-separated identity.

## Public API

| Symbol | Kind | Signature | Source |
| --- | --- | --- | --- |
| `Entry` | struct | ``type Entry struct { Key string `json:"key"`; Kind string `json:"kind"`; Target string `json:"target"`; Content string `json:"content"`; CreatedAt time.Time `json:"created_at"` }`` | `cache.go:19` |
| `Stats` | struct | `type Stats struct { Entries int; TotalBytes int64; ByKind map[string]int }` | `cache.go:27` |
| `Store` | struct | `type Store struct { ... }` | `cache.go:33` |
| `Open` | func | `func Open(repoRoot string) (*Store, error)` | `cache.go:37` |
| `(*Store).Dir` | method | `func (s *Store) Dir() string` | `cache.go:45` |
| `(*Store).Get` | method | `func (s *Store) Get(key string) (Entry, bool, error)` | `cache.go:49` |
| `(*Store).Put` | method | `func (s *Store) Put(entry Entry) error` | `cache.go:72` |
| `(*Store).Prune` | method | `func (s *Store) Prune(activeKeys map[string]struct{}) (int, error)` | `cache.go:112` |
| `(*Store).Clean` | method | `func (s *Store) Clean() (int, error)` | `cache.go:135` |
| `(*Store).Stats` | method | `func (s *Store) Stats() (Stats, error)` | `cache.go:139` |
| `HashStrings` | func | `func HashStrings(parts ...string) string` | `keys.go:11` |
| `RuntimeKey` | func | `func RuntimeKey(schemaVersion, modelID, samplingCanonical, language string, numCtx int, systemPrompt string) string` | `keys.go:31` |
| `FileBriefKey` | func | `func FileBriefKey(runtimeKey, thinkStr, promptHash, baseName, contentHash, outlineHash string) string` | `keys.go:43` |
| `ModuleKey` | func | `func ModuleKey(runtimeKey, thinkStr, promptHash, modulePath, staticFactsHash string, depNames, inputHashes []string) string` | `keys.go:55` |
| `ArchKey` | func | `func ArchKey(runtimeKey, thinkStr, promptHash, repoMapHash string, moduleDocHashes []string) string` | `keys.go:68` |
| `QuickstartKey` | func | `func QuickstartKey(runtimeKey, thinkStr, promptHash, repoMapHash, manifestsHash string, moduleCapsuleHashes []string) string` | `keys.go:79` |
