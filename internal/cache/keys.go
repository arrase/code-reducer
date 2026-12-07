package cache

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"slices"
	"strconv"
)

func HashStrings(parts ...string) string {
	h := sha256.New()
	var lenBuf [8]byte
	for _, p := range parts {
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(p)))
		_, _ = h.Write(lenBuf[:])
		_, _ = h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func hashSorted(items []string) string {
	if len(items) == 0 {
		return HashStrings()
	}
	sorted := slices.Clone(items)
	slices.Sort(sorted)
	return HashStrings(sorted...)
}

func RuntimeKey(schemaVersion, modelID, samplingCanonical, language string, numCtx int, systemPrompt string) string {
	return HashStrings(
		"runtime",
		schemaVersion,
		modelID,
		samplingCanonical,
		language,
		strconv.Itoa(numCtx),
		systemPrompt,
	)
}

func FileBriefKey(runtimeKey, thinkStr, promptHash, baseName, contentHash, outlineHash string) string {
	return HashStrings(
		"file",
		runtimeKey,
		thinkStr,
		promptHash,
		baseName,
		contentHash,
		outlineHash,
	)
}

func ModuleKey(runtimeKey, thinkStr, promptHash, modulePath, staticFactsHash string, depNames, inputHashes []string) string {
	return HashStrings(
		"module",
		runtimeKey,
		thinkStr,
		promptHash,
		modulePath,
		staticFactsHash,
		hashSorted(depNames),
		hashSorted(inputHashes),
	)
}

func ArchKey(runtimeKey, thinkStr, promptHash, repoMapHash string, moduleDocHashes []string) string {
	return HashStrings(
		"arch",
		runtimeKey,
		thinkStr,
		promptHash,
		repoMapHash,
		hashSorted(moduleDocHashes),
	)
}

func QuickstartKey(runtimeKey, thinkStr, promptHash, repoMapHash, manifestsHash string, moduleCapsuleHashes []string) string {
	return HashStrings(
		"quickstart",
		runtimeKey,
		thinkStr,
		promptHash,
		repoMapHash,
		manifestsHash,
		hashSorted(moduleCapsuleHashes),
	)
}
