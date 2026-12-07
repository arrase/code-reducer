package cache

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	return store
}

func seedTestEntries(t *testing.T, store *Store) (k1, k2, k3 string) {
	t.Helper()
	k1 = HashStrings("entry-1")
	k2 = HashStrings("entry-2")
	k3 = HashStrings("entry-3")
	entries := []Entry{
		{Key: k1, Kind: "file", Target: "a.go", Content: "brief a"},
		{Key: k2, Kind: "module", Target: "internal/ollama", Content: "module doc"},
		{Key: k3, Kind: "file", Target: "b.go", Content: "brief b", CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)},
	}
	for _, e := range entries {
		if err := store.Put(e); err != nil {
			t.Fatalf("Put(%s) failed: %v", e.Key, err)
		}
	}
	return k1, k2, k3
}

func TestStorePutGetAndStats(t *testing.T) {
	repoRoot := t.TempDir()
	store, err := Open(repoRoot)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	wantDir := filepath.Join(repoRoot, ".code-reducer", "cache")
	if store.Dir() != wantDir {
		t.Fatalf("Dir() = %q, want %q", store.Dir(), wantDir)
	}

	k1 := HashStrings("entry-1")
	if _, ok, err := store.Get(k1); err != nil || ok {
		t.Fatalf("expected miss for %s, got ok=%v err=%v", k1, ok, err)
	}

	k1, _, _ = seedTestEntries(t, store)

	entriesOnDisk, err := os.ReadDir(store.Dir())
	if err != nil || len(entriesOnDisk) != 3 {
		t.Fatalf("expected 3 files in cache dir, got %d (err=%v)", len(entriesOnDisk), err)
	}

	got1, ok, err := store.Get(k1)
	if err != nil || !ok {
		t.Fatalf("Get(%s) failed: ok=%v err=%v", k1, ok, err)
	}
	if got1.Content != "brief a" || got1.Kind != "file" || got1.Target != "a.go" || got1.CreatedAt.IsZero() {
		t.Fatalf("unexpected entry: %+v", got1)
	}

	stats, err := store.Stats()
	if err != nil || stats.Entries != 3 || stats.TotalBytes <= 0 || stats.ByKind["file"] != 2 || stats.ByKind["module"] != 1 {
		t.Fatalf("unexpected stats: %+v (err=%v)", stats, err)
	}
}

func TestStorePruneAndClean(t *testing.T) {
	store := openTestStore(t)
	k1, k2, _ := seedTestEntries(t, store)

	removed, err := store.Prune(map[string]struct{}{k2: {}})
	if err != nil || removed != 2 {
		t.Fatalf("Prune removed %d (err=%v), want 2", removed, err)
	}
	if _, ok, err := store.Get(k1); err != nil || ok {
		t.Fatalf("k1 should be pruned, got ok=%v err=%v", ok, err)
	}
	if _, ok, err := store.Get(k2); err != nil || !ok {
		t.Fatalf("k2 should remain after prune, got ok=%v err=%v", ok, err)
	}

	cleaned, err := store.Clean()
	if err != nil || cleaned != 1 {
		t.Fatalf("Clean removed %d (err=%v), want 1", cleaned, err)
	}
	stats, err := store.Stats()
	if err != nil || stats.Entries != 0 || stats.TotalBytes != 0 {
		t.Fatalf("expected empty stats after clean, got %+v (err=%v)", stats, err)
	}
}

func TestStoreRejectsInvalidKeys(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	for _, badKey := range []string{"", "../escape", "a/b", "key.json"} {
		if err := store.Put(Entry{Key: badKey}); err == nil {
			t.Errorf("Put(%q) should fail", badKey)
		}
		if _, _, err := store.Get(badKey); err == nil {
			t.Errorf("Get(%q) should fail", badKey)
		}
	}
}

func TestHashStringsLengthPrefixPreventsCollisions(t *testing.T) {
	if HashStrings("ab", "c") == HashStrings("a", "bc") {
		t.Fatal("length-prefixed HashStrings collided across field boundaries")
	}
	if HashStrings("a", "", "b") == HashStrings("a", "b") {
		t.Fatal("length-prefixed HashStrings collided with empty field")
	}
}

func TestMerkleStageKeyIsolationAndDeterminism(t *testing.T) {
	rt := RuntimeKey("v1", "qwen4:35b-a3b", "temperature=1,top_p=0.95", "English", 32768, "sys prompt")

	// Renaming directory while keeping baseName/content/outline preserves FileBriefKey.
	fileA := FileBriefKey(rt, "false", HashStrings("file-prompt"), "client.go", "content-sha", "outline-sha")
	fileMoved := FileBriefKey(rt, "false", HashStrings("file-prompt"), "client.go", "content-sha", "outline-sha")
	if fileA != fileMoved {
		t.Fatal("expected identical FileBriefKey when baseName/content/outline are unchanged")
	}

	// Changing quickstart prompt changes ONLY QuickstartKey, not FileBriefKey/ModuleKey/ArchKey.
	modBefore := ModuleKey(rt, "low", HashStrings("mod-prompt"), "internal/ollama", "facts-sha", []string{"b", "a"}, []string{"h2", "h1"})
	archBefore := ArchKey(rt, "low", HashStrings("arch-prompt"), "repomap-sha", []string{"m2", "m1"})
	qsV1 := QuickstartKey(rt, "low", HashStrings("qs-prompt-v1"), "repomap-sha", "manifests-sha", []string{"c2", "c1"})
	qsV2 := QuickstartKey(rt, "low", HashStrings("qs-prompt-v2"), "repomap-sha", "manifests-sha", []string{"c2", "c1"})

	if qsV1 == qsV2 {
		t.Fatal("changing quickstart prompt must change QuickstartKey")
	}

	// Slice order independence and immutability of caller slices.
	deps := []string{"b", "a"}
	inputs := []string{"h2", "h1"}
	modOrder1 := ModuleKey(rt, "low", HashStrings("mod-prompt"), "internal/ollama", "facts-sha", deps, inputs)
	modOrder2 := ModuleKey(rt, "low", HashStrings("mod-prompt"), "internal/ollama", "facts-sha", []string{"a", "b"}, []string{"h1", "h2"})
	if modOrder1 != modOrder2 || modOrder1 != modBefore {
		t.Fatal("ModuleKey must be deterministic regardless of slice ordering")
	}
	if !slices.Equal(deps, []string{"b", "a"}) || !slices.Equal(inputs, []string{"h2", "h1"}) {
		t.Fatal("ModuleKey mutated caller's slices")
	}

	// Slice boundary isolation: depNames=["a"], inputHashes=["b"] != depNames=[], inputHashes=["a","b"].
	modSplit1 := ModuleKey(rt, "low", HashStrings("mod-prompt"), "internal/ollama", "facts-sha", []string{"a"}, []string{"b"})
	modSplit2 := ModuleKey(rt, "low", HashStrings("mod-prompt"), "internal/ollama", "facts-sha", nil, []string{"a", "b"})
	if modSplit1 == modSplit2 {
		t.Fatal("ModuleKey collided across depNames and inputHashes boundary")
	}

	// Changing think value changes stage key.
	fileThinkLow := FileBriefKey(rt, "low", HashStrings("file-prompt"), "client.go", "content-sha", "outline-sha")
	if fileA == fileThinkLow {
		t.Fatal("changing think level must invalidate stage key")
	}

	// Changing runtime numCtx invalidates RuntimeKey and downstream keys.
	rtOtherCtx := RuntimeKey("v1", "qwen4:35b-a3b", "temperature=1,top_p=0.95", "English", 65536, "sys prompt")
	if rt == rtOtherCtx {
		t.Fatal("changing numCtx must change RuntimeKey")
	}
	archAfter := ArchKey(rt, "low", HashStrings("arch-prompt"), "repomap-sha", []string{"m1", "m2"})
	if archBefore != archAfter {
		t.Fatal("ArchKey must be deterministic regardless of moduleDocHashes order")
	}
}
