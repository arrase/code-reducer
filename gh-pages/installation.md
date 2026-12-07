# Installation & Building Guide

This guide walks through setting up Code-Reducer, building from source or using pre-compiled binaries, and running your first wiki generation.

---

## System Prerequisites

1. **Go Runtime**: Version **1.26.11** (or compatible Go 1.26+) if building from source.
2. **Ollama**: Running locally or accessible over HTTP with at least one completion-capable model pulled:
   ```bash
   ollama pull qwen4:35b-a3b
   ```
3. **Git**: Installed and available in `PATH` (`code-reducer generate` verifies it is running inside a Git work tree).

---

## Building from Source

```bash
git clone https://github.com/arrase/code-reducer.git
cd code-reducer
go build -o code-reducer main.go
```

Optional global install:

```bash
sudo cp code-reducer /usr/local/bin/
# or
go install github.com/arrase/code-reducer@latest
```

---

## Pre-Compiled Release Binaries

Precompiled binaries are attached to every GitHub Release at [https://github.com/arrase/code-reducer/releases](https://github.com/arrase/code-reducer/releases). Download the archive for your OS and architecture, extract it, and run `chmod +x code-reducer`.

---

## Quick Start Walkthrough

### Step 1: Configure the Repository (`setup`)

Run the interactive setup wizard from the root of your repository:

```bash
code-reducer setup
```

`setup` lists local Ollama models via `/api/tags`, inspects the selected model via `/api/show` to display capabilities, context limits, thinking levels, and sampling parameters, and writes a minimal `.code-reducer.yaml`.

### Step 2: Generate or Incrementally Update (`generate`)

```bash
code-reducer generate
```

`generate` is unified and idempotent. On the first run it writes `wiki/index.md`, `wiki/architecture.md`, `wiki/quickstart.md`, flat module pages under `wiki/modules/<path>.md`, populates `.code-reducer/cache/`, and updates `AGENTS.md`. On subsequent runs it reuses cached artifacts for unchanged modules and only re-synthesizes what actually changed. Pass `--force` to bypass cache reads.

### Step 3: Search, Read & Inspect Cache

```bash
# Search ranked wiki sections with optional source-path boosting
code-reducer search "ollama parameter discovery" -p internal/ollama -n 5

# Read a full page or extract a specific heading section
code-reducer read architecture.md
code-reducer read modules/internal/ollama.md -s "Key Flows & Interactions"
code-reducer read modules/internal/pipeline.md#public-api

# Inspect or clear the content-addressed disk cache
code-reducer cache stats
code-reducer cache clean
```

---

## Upgrading from v2.x to v3.0.0

v3.0.0 replaces the legacy Map-Reduce engine with static analysis, Ollama `/api/show` auto-discovery, and a content-addressed Merkle cache:

- **Commands**: `code-reducer init` and `code-reducer update` are replaced by the unified, idempotent `code-reducer generate` (plus `code-reducer cache stats|clean`).
- **Configuration**: Run `code-reducer setup` to regenerate a minimal `.code-reducer.yaml` using the new keys (`model`, `ollama_url`, `num_ctx`, `keep_alive`, `reasoning_effort`, `extract_reasoning_effort`, `docs_dir`, `language`, `ignore`, and optional `sampling` / `extra_instructions` / `prompts`).
- **Environment Variables & Flags**: Replace legacy `--model-id` / `CODE_REDUCER_MODEL_ID` / `OLLAMA_BASE_URL` / `OLLAMA_NUM_CTX` with `--model` / `CODE_REDUCER_MODEL`, `--ollama-url` / `CODE_REDUCER_OLLAMA_URL` (`OLLAMA_HOST`), and `--num-ctx` / `CODE_REDUCER_NUM_CTX`.
- **Wiki & Runtime State**: Module docs move to flat `<docs_dir>/modules/<path>.md` files, and runtime lock/cache move to `<repoRoot>/.code-reducer/`. The first `code-reducer generate` run automatically prunes legacy `modules/*/README.md`, `<docs_dir>/.metadata.json`, and `<docs_dir>/.lock` files, and adds `.code-reducer/` to `.gitignore`.
