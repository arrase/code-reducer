# Module: internal/search

> **Module:** `internal/search` | **Source Files:** `search.go`
> **Depends On:** [`internal/security`](security.md), [`internal/tools`](tools.md) | **Used By:** [`cmd`](../cmd.md)

## Purpose & Responsibilities

`internal/search` is the repository's in-process full-text retrieval layer over the generated Markdown documentation tree. It turns a free-form query into a ranked list of documentation *sections*, and turns a `page.md#anchor` target back into the exact prose the ranking step pointed at.

Two responsibilities, deliberately kept together:

- **Ranking.** `SearchWiki` builds a small corpus in memory, tokenizes every page into heading-bounded sections, and scores them with a BM25 variant (`bm25K1`/`bm25B`) over three separately weighted term-frequency maps: title, provenance-derived source identity, and body.
- **Addressing.** `ReadWikiSection` resolves a target string produced by the ranking step and returns either a whole page or the heading-delimited slice addressed by its anchor.

The module owns *no* policy about what is safe to read: path containment is delegated to `security.SafeResolve`, and every piece of Markdown syntax recognition (fenced code fences, ATX heading levels, anchor slug generation, rune-safe truncation) is delegated to `internal/tools`. What `internal/search` contributes is the ranking model and the section/anchor contract that ties the two entry points together.

## Key Flows & Interactions

```mermaid
flowchart TD
  Q["SearchWiki(query, pathHints)"] --> R["security.SafeResolve + discoverWikiMarkdownFiles"]
  R --> P["parseMarkdownSections: fence-aware split, provenance strip"]
  P --> C["computeCorpusStats + scoreSection: BM25, weights, boosts"]
  C --> O["ranked SearchResult slice, truncated to limit"]
  O --> T["caller passes Target into ReadWikiSection"]
  T --> E["extractSectionByAnchor re-derives anchors"]
```

The write-side flow in `SearchWiki` is: resolve `docsDir` through `security.SafeResolve`, tokenize and deduplicate the query (an empty token set short-circuits to a `nil` result before any filesystem walk), enumerate candidate pages with `discoverWikiMarkdownFiles`, parse each page into `wikiSection` values, compute corpus statistics, score, sort, and truncate to `limit`.

The read-side flow in `ReadWikiSection` is the mirror image: it accepts a target in either `page.md` or `page.md#anchor` form, normalizes it into a path relative to `docsDir`, re-joins it with `docsDir`, resolves the joined path, and then re-verifies with `filepath.Rel` that the resolved file lies inside the already-resolved `docsAbs` before touching the disk. Only after both the relative-containment check and `validateWikiMarkdownPath` succeed is `tools.ReadFileSafely` called.

## Design Decisions, Invariants & Gotchas

**The anchor contract is the module's central invariant.** `SearchWiki` never invents anchors: a section's `Anchor` comes from `tools.NextHeadingAnchor`, and `ReadWikiSection` re-derives the same anchors with the same function while walking the same file. A `SearchResult.Target` is therefore guaranteed to be resolvable, provided the document has not changed between the two calls. This is why anchor generation is not reimplemented here even though it would be a few lines.

**Fence state is threaded through a single function.** `stepFenceState` is the one place that tracks `(inFence, fenceChar, fenceCount)`, and it is reused by `parseMarkdownSections`, `extractProseLines`, and `extractSectionByAnchor`. Any `#` or `> **Module:**` line inside a fenced block is inert for all three. Adding a fourth Markdown-aware pass without reusing that helper would create a divergence in what "a heading" means.

**Section splitting is per-page, not global.** `detectSplitHeadingLevel` decides whether a page splits on level 2 or level 3 by scanning its own unfenced headings. A page structured with only H1 and H3 headings splits on H3; a conventional page splits on H2. The split level is a property of the document, not of the corpus.

**A leading document H1 is absorbed, not indexed.** `isLeadingDocumentH1` suppresses the first H1 when no anchor and no body have accumulated yet, folding it into the page's base heading. Otherwise every page would emit a redundant empty leading section that dilutes `avgDL`.

**Provenance is metadata, not content.** `parseProvenance` reads only the leading block — everything before the first heading of level 2 or greater — and `parseMarkdownSections` drops any line matching `provenancePrefix`/`depsPrefix` from section bodies, so those strings influence scores only through the provenance term map. When a page has no provenance header, `modPath` is inferred from the `modules/<name>.md` path shape, with `root` mapped back to `.`; this keeps pages scored on module identity even before the provenance convention is applied to them.

**Length normalization uses weighted length.** `docLen` is `3.0*title + 2.0*source + 1.0*body`, and `computeCorpusStats` averages *that* value, so the BM25 length penalty is consistent with the same weighted scale used in `scoreSection`. Do not compare `docLen` against a raw token count.

**Corpus statistics are computed over the whole corpus, then results are truncated.** IDF is therefore stable for a given query regardless of `limit`, and `avgDL` reflects every parsed section. Sections scoring `<= 0` are dropped before sorting; a query with no lexical overlap returns `nil` rather than an empty-but-ranked list.

**Boosts are multiplicative and applied last.** The multi-term bonus (`1.0 + 0.25*(matchedTerms-1)`) and `pathHintBoost` both multiply a positive BM25 score, so neither can resurrect a section that scored zero. `hintMatchesCandidate` uses bidirectional substring containment (`Contains(cand, hint) || Contains(hint, cand)`) — intentionally loose, so a hint of `internal/pipeline` matches a source entry of `internal/pipeline/runner.go` and vice versa. The `.` candidate is matched exactly, which is what lets a caller target the root module.

**Tokenization splits camel case but not snake case.** `tokenize` emits the lowercased whole word *and* each camel-case sub-part, so `SearchWiki` is reachable as `searchwiki`, `search`, and `wiki`. Because `unicode.IsLetter || unicode.IsDigit` is the only thing preserved, `_` acts as a separator and `SafeResolve` collapses to the tokens `saferesolve`, `safe`, `resolve`.

**Snippet selection prefers a matching line.** `extractSnippet` walks the body's prose lines — those that are non-empty, not a heading, not a provenance line, not an HTML comment opener, not `---`, and not a table separator per `isTableSeparator` — and returns the first that matches any query token, falling back to the first prose line and then to the heading. Truncation goes through `tools.TruncateRunes`, so multi-byte characters are never cut mid-rune.

**Determinism.** `discoverWikiMarkdownFiles` sorts its output, and `scoreAndRankSections` tie-breaks on `Target` when scores are within `1e-9`. Two identical runs produce identical ordering.

**Two containment checks, on purpose.** `ReadWikiSection` resolves `docsDir`, then resolves the re-joined page path, then independently proves containment via `filepath.Rel` against `docsAbs` and rejects any `..`-leading result. A page path that survives `security.SafeResolve` is not by itself sufficient — it must be shown to be *below the docs root*, not merely below the repository root.

## Component Roles

- `search.go`: the entire package — the exported `SearchResult` shape and the two entry points `SearchWiki` and `ReadWikiSection`; the corpus pipeline (`discoverWikiMarkdownFiles`, `parseMarkdownSections`, `buildWikiSection`, `parseProvenance`, `extractBacktickValues`); the ranking model (`computeCorpusStats`, `scoreSection`, `scoreAndRankSections`, the `bm25K1`/`bm25B` and `titleWeight`/`sourceWeight`/`bodyWeight`/`pathHintBoost`/`defaultLimit`/`maxSnippetRunes` constants); the text pipeline (`tokenize`, `splitCamelCase`, `uniqueTokens`, `termFreqMap`, `extractSnippet`, `isTableSeparator`); and the anchor addressing path (`extractSectionByAnchor`, `missingAnchorError`, `validateWikiMarkdownPath`, `stepFenceState`).

## Public API

| Symbol | Kind | Signature | Source |
| --- | --- | --- | --- |
| `SearchResult` | struct | `type SearchResult struct { Page string; Anchor string; Target string; Heading string; Snippet string; Sources []string; ... (+3 more) }` | `search.go:33` |
| `SearchWiki` | func | `func SearchWiki(repoRoot, docsDir, query string, pathHints []string, limit int) ([]SearchResult, error)` | `search.go:62` |
| `ReadWikiSection` | func | `func ReadWikiSection(repoRoot, docsDir, target string) (string, error)` | `search.go:100` |
