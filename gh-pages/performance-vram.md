# Performance, Token Budgeting & Local GPU Usage

Code-Reducer is engineered for local Ollama inference: pure Go orchestration, zero parallel VRAM multiplication, thinking-aware token budgeting, and streaming NDJSON transport with per-chunk idle timeouts.

---

## Thinking-Aware Token Budgeting (`internal/pipeline/budget.go`)

Before calling Ollama, Code-Reducer estimates tokens conservatively for source code and Markdown:

$$\text{EstimateTokens}(s) = \left\lceil \frac{\text{len}(s)}{3} \right\rceil$$

Available input payload budget per stage is computed from the fixed `num_ctx`:

$$\text{InputBudget} = \text{NumCtx} - \text{OutputReserve}(\text{think}) - \text{EstimateTokens}(\text{system}) - \text{EstimateTokens}(\text{prefix}) - 512$$

where `OutputReserve(think)` reserves headroom for both visible output and reasoning tokens:
- **Thinking disabled (`false` or unsupported)**: $\min(\text{NumCtx} / 3,\; 4096)$ tokens.
- **Thinking enabled (`low`, `medium`, `high`, etc.)**: $\min(\text{NumCtx} / 2,\; 8192)$ tokens.

### Fast Path vs. Oversized Modules

- If a module's static facts + raw source files + bounded direct-dependency reserve fit inside `InputBudget`, **Stage 1 is skipped completely** and raw source goes straight to Stage 2.
- Only oversized modules trigger Stage 1 file briefs (splitting oversized single files along blank lines and top-level declaration boundaries via `SplitFileStructurally`).

---

## Local VRAM & Throughput Behavior

![VRAM Usage](screenshots/vram_usage.png)

Key runtime defaults for predictable local GPU performance:

- **Fixed `num_ctx` (`auto` -> `min(32768, max_context)`)**: Prevents accidental 1M-context KV allocations on long-context models (like `qwen4:35b-a3b`) while fitting entire modules in a single pass. Never varies `num_ctx` between calls so Ollama avoids model reloads.
- **Sequential Execution (`concurrency = 1`) & `keep_alive: 10m`**: Keeps a single KV/SSM slot active in VRAM and eliminates mid-run reloads (`reloads=0`).
- **Dual Reasoning Effort (`extract_reasoning_effort: off`, `reasoning_effort: low`)**: Disables reasoning overhead during Stage 1 extraction (when triggered) while keeping lightweight reasoning enabled for architectural synthesis in Stage 2 and Stage 3.
- **Streaming `/api/chat` with Idle Deadline**: Streams NDJSON chunks with a 5-minute response-header timeout and 2-minute per-chunk idle deadline instead of a brittle total request timeout, supporting instant `Ctrl+C` cancellation.

### Choosing `num_ctx` for Your Hardware

| Hardware Tier | Suggested `num_ctx` | Notes |
| :--- | :--- | :--- |
| **8–12 GB VRAM** | `8192` – `16384` | Suitable for 7B–9B quantized models; larger modules automatically fall back to Stage 1 briefs. |
| **16–24 GB VRAM** | `auto` (`32768`) | Enables the raw-source fast path for almost all modules with minimal Stage 1 calls. |
| **32 GB+ VRAM / Hybrid CPU-GPU** | `auto` (`32768`) or `65536` | Comfortably runs larger MoE/thinking models (e.g. `qwen4:35b-a3b`) with high prompt-eval reuse. |
