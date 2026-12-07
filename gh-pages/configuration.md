# Configuration Reference (`.code-reducer.yaml`)

Code-Reducer stores repository settings in `.code-reducer.yaml` at the repository root (`0600` permissions). Configuration is intentionally minimal: built-in prompts and Ollama model sampling parameters are auto-managed unless you explicitly override them.

---

## Configuration Schema

| Field | Type | Default | Description |
| :--- | :--- | :--- | :--- |
| `model` | `string` | `""` | Ollama model tag (e.g. `qwen4:35b-a3b`). Required for `generate`. |
| `ollama_url` | `string` | `http://localhost:11434` | Local or remote Ollama HTTP endpoint (auto-prefixes `http://` for loopback hosts or `https://` for remote hosts when omitted). |
| `num_ctx` | `string` | `auto` | Context window: `auto` (Modelfile `num_ctx`, else `min(32768, max_context)`, fallback `8192`), `max`, or positive integer. |
| `keep_alive` | `string` | `10m` | Passed on every `/api/chat` call so the model stays resident between stages. |
| `reasoning_effort` | `string` | `low` | Thinking effort for Stage 2 (modules) and Stage 3 (global docs), validated against `/api/show` `thinking.values`. |
| `extract_reasoning_effort` | `string` | `off` | Thinking effort for Stage 1 (oversized file briefs). |
| `docs_dir` | `string` | `wiki` | Output directory relative to repository root. |
| `language` | `string` | `English` | Target language for documentation prose (code identifiers, paths, flags, and env vars stay verbatim). |
| `ignore` | `[]string` | `[]` | Extra gitignore-style patterns merged with `.gitignore`, default ignore directories, and `docs_dir`. |
| `sampling` | `object` | auto (`/api/show`) | Optional overrides: `temperature`, `top_p`, `top_k`, `min_p`, `presence_penalty`, `repeat_penalty`. |
| `extra_instructions` | `string` | `""` | Optional project-specific guidance appended to the shared system prompt. |
| `prompts` | `object` | built-in | Optional per-stage overrides: `file_brief`, `module`, `architecture`, `quickstart`. |

### Minimal Example

```yaml
model: qwen4:35b-a3b
num_ctx: auto
reasoning_effort: low
extract_reasoning_effort: off
docs_dir: wiki
language: English
ignore:
  - examples
  - screenshots
```

---

## Four-Tier Precedence Chain

`config.Resolve` resolves every setting in strict precedence order:

```text
1. CLI Flags  >  2. Environment Variables  >  3. .code-reducer.yaml  >  4. Built-in Defaults
```

- Blank CLI flags or blank environment variables are ignored so lower tiers remain effective.
- `CODE_REDUCER_OLLAMA_URL` takes precedence over `OLLAMA_HOST` when both are set.
- `ignore` entries are trimmed and deduplicated while preserving order.

---

## Ollama Auto-Discovery (`internal/ollama`)

When `generate` starts, `ollama.Inspect` calls `POST /api/show` once and resolves:

1. **Capabilities**: Fails fast if the model does not report `completion` capability.
2. **Context Window (`num_ctx`)**: Inspects `model_info["*.context_length"]` and Modelfile `num_ctx`, clamping requested sizes to `MaxContext` and warning when `max` exceeds `131072`.
3. **Thinking Mode (`ResolveThink`)**: Matches `reasoning_effort` and `extract_reasoning_effort` against the model's declared `thinking.values` (handling heterogeneous booleans and level strings like `[false, "low", "medium", "high", "xhigh", "max"]`), omitting `think` entirely on non-thinking models.
4. **Sampling Parameters**: Precedence per parameter is `config.sampling` > `/api/show` `parameters` > `Modelfile` `PARAMETER` > GGUF `model_info["general.sampling.*"]` > omitted (Ollama backend default). Unset parameters are never forced to arbitrary hardcoded values.

---

## Optional Prompt & Domain Customization

Most repositories only need `extra_instructions` (appended once to the shared `SystemPrompt`) instead of replacing full stage prompts. When deeper customization is needed (such as Terraform / IaC repositories), individual stages can be overridden under `prompts`:

```yaml
extra_instructions: |
  Document Terraform modules as cloud infrastructure components and list IAM/network boundaries strictly as declared.

prompts:
  file_brief: |
    ...
  module: |
    ...
  architecture: |
    ...
  quickstart: |
    ...
```

Because every stage prompt is hashed independently into its Merkle cache key (`FileBriefKey`, `ModuleKey`, `ArchKey`, `QuickstartKey`), editing `prompts.quickstart` only invalidates `quickstart.md` while keeping all cached file briefs, module docs, and `architecture.md` intact.
