# Module: internal/ollama

> **Module:** `internal/ollama` | **Source Files:** `client.go`, `metadata.go`
> **Depends On:** none | **Used By:** [`cmd`](../cmd.md), [`internal/config`](config.md), [`internal/pipeline`](pipeline.md)

## Purpose & Responsibilities

`internal/ollama` is the transport and capability-introspection boundary for the Ollama HTTP API. It has two halves that are deliberately kept independent:

- A **profile layer** (`Inspect`, `ListModels`) that turns an Ollama model into a deterministic `ModelProfile` — context window budget, sampling parameters, thinking support, and the *provenance* of every value in it.
- A **call layer** (`Client.Chat`) that issues streaming `/api/chat` requests, reassembles content, and accumulates token/timing telemetry into `RunStats`.

The module owns no configuration parsing and no prompt construction; it receives resolved intent (base URL, model name, `num_ctx` spec, sampling overrides, think effort) and returns normalized results. Consumers are `cmd`, `internal/config`, and `internal/pipeline`.

## Key Flows & Interactions

```mermaid
flowchart TD
  INS["Inspect(baseURL, model, numCtxSpec, overrides)"] --> SHOW["POST /api/show"]
  SHOW --> PLINE["parseParameterLines(parameters, modelfile)"]
  PLINE --> CTX["resolveMaxContext then resolveNumCtx"]
  CTX --> SAMP["resolveSampling precedence chain"]
  SAMP --> PROF["ModelProfile"]
  PROF --> CHAT["Client.Chat POST /api/chat"]
  CHAT --> POST["stripThinkBlocks then recordStats"]
```

**Model resolution.** `Inspect` requires a non-empty model name and hard-fails when a model advertises capabilities but none of them is `completion`. It then scrapes two textual sources — `ShowResponse.Parameters` (key/value lines) and `ShowResponse.Modelfile` (`PARAMETER key value` lines, with triple-quoted blocks skipped) — into two `map[string]string`, and merges them with `model_info` keys such as `general.sampling.temp`. Each resolved sampling value is labelled in `ModelProfile.ParamSources` as `config`, `parameters`, `modelfile`, or `gguf`, which is what makes `ModelProfile.Summary()` able to explain *where* a number came from.

**Context budgeting.** `resolveMaxContext` scans `model_info` for any key ending in `.context_length` and takes the maximum; absent that, it falls back to the modelfile's `num_ctx`. `resolveNumCtx` interprets the user-supplied spec as `max`, `auto`/empty, or a positive integer, clamping over-large requests to the model ceiling and emitting human-readable warnings into `ModelProfile.Warnings` rather than failing.

**Streaming call.** `Client.Chat` builds the message array (system message only when non-empty), sends `stream: true` with `keep_alive`, `think`, optional `format`, and options derived from the profile, then decodes NDJSON chunks with a `json.Decoder`. An idle timer armed with `time.AfterFunc` is reset after every chunk; expiry cancels the request context so the decode error is reclassified as an idle timeout instead of a generic failure. The loop terminates only on a chunk with `done: true`, which is where `CallStats` is harvested.

**Post-processing.** Content is conditionally passed through `stripThinkBlocks` (only when it contains `<think>` or `</think>`), the recovered text is appended to `Thinking`, and an empty result paired with `done_reason=length` is converted into an actionable error naming the eval-token count and thinking size.

## Design Decisions, Invariants & Gotchas

- **`ThinkValue` models a polymorphic JSON field.** Ollama's `think` accepts either `true`/`false` or a level string; `MarshalJSON`/`UnmarshalJSON` and the `Bool *bool` vs `Level string` split preserve the distinction round-trip. A nil `*ThinkValue` is omitted from the payload so the model's own default applies, while `ThinkBool(false)` is transmitted explicitly.
- **Pointer-typed `SamplingParams` is the "unset" encoding.** Nil means "let Ollama decide"; it also keeps config-sourced and model-sourced values distinguishable from server defaults in `CanonicalString()` and `Summary()`.
- **Precedence is ordered and total.** `resolveSampling` checks explicit config overrides first, then `parameters`, then modelfile `PARAMETER` lines, then GGUF `model_info`. The chain always produces a full `profile.Sampling`, so callers never observe partial state. `repetition_penalty` is normalized to the `repeat_penalty` key.
- **`parseParameterLines` has two modes.** `requireKeyword=true` selects `PARAMETER` lines from a Modelfile and toggles on `"""` block boundaries (templates would otherwise leak `key value` pairs); `requireKeyword=false` treats each line as a bare pair.
- **Think resolution degrades, never fails.** `ResolveThink` returns `(value, warning)`; unsupported efforts fall back to the model default plus a message enumerating supported values. Off/on aliases (`off`, `disabled`, `false`, `0`, `on`, `enabled`, `true`, `1`, `default`) are matched case-insensitively and only when the model actually exposes a boolean variant in `Thinking.Values`.
- **`OutputReserve` is a budget heuristic, not a measurement.** It reserves `min(NumCtx/2, 8192)` when thinking is enabled and `min(NumCtx/3, 4096)` otherwise; callers use it to size output budgets, so changing it shifts downstream truncation behaviour.
- **Two distinct HTTP client policies.** `NewClient` clones `http.DefaultTransport` and sets `ResponseHeaderTimeout = 5m`, tuned for long generations; the metadata helpers each build a short-lived client with a 30s timeout (`metadataHTTPTimeout`) suited to fast local introspection.
- **Idle timeout beats caller cancellation in classification.** `timedOut` is an `atomic.Bool` written by the timer and read on decode error, so a stall is reported as an idle-timeout message with the configured duration while genuine caller cancellation propagates as `ctx.Err()`.
- **`stripThinkBlocks` is fence-aware.** It tracks the opening fence character and length, requires 3+ fence markers, and treats inline backtick spans only as fences when a closing run of the same length exists before a blank line (`findClosingBackticks`). Without this guard, reasoning markers appearing inside code samples would be silently deleted. Stripped thinking is *appended* to `Thinking` rather than discarded, so it stays available for diagnostics.
- **Reload detection is thresholded.** `recordStats` counts a `ModelReloads` hit only for calls after the first whose `LoadDuration` exceeds `reloadThreshold` (500ms), which distinguishes cold model loads from warm-cache round trips. `RunStats.Summary()` derives tok/s figures from the accumulated durations, guarding against zero durations.
- **Stats accumulation is mutex-guarded** (`Client.mu` around `RunStats`), so `Stats()` can be read while chat calls proceed. `Stats()` returns a value copy.
- **Error text carries the server's words.** Non-200 responses append up to `maxErrorBodyBytes` (4096) of body via `readErrorBody`, and an in-band chunk `error` field aborts the call immediately.
- **Invariant:** `Client.Chat` dereferences `c.profile` unconditionally for model name, `num_ctx`, and sampling; a profile produced by `Inspect` is a precondition for constructing a `Client`.

## Component Roles

- `client.go`: streaming `/api/chat` transport — request marshalling of `ChatRequest` into `chatPayload`, NDJSON chunk reassembly, idle-timeout and cancellation classification, think-block recovery, and mutex-guarded `RunStats` aggregation exposed via `Stats()` and `RunStats.Summary()`.
- `metadata.go`: Ollama introspection and capability resolution — `/api/show` and `/api/tags` access, the polymorphic `ThinkValue` codec, `SamplingParams` with provenance tracking in `ModelProfile.ParamSources`, `num_ctx` budget resolution against model context limits, and the think-effort alias/fallback logic in `ModelProfile.ResolveThink`.

## Public API

| Symbol | Kind | Signature | Source |
| --- | --- | --- | --- |
| `ChatRequest` | struct | `type ChatRequest struct { System string; User string; Think *ThinkValue; NumPredict int; Format json.RawMessage }` | `client.go:24` |
| `CallStats` | struct | `type CallStats struct { PromptTokens int; EvalTokens int; LoadDuration time.Duration; PromptEvalDuration time.Duration; EvalDuration time.Duration; DoneReason string }` | `client.go:32` |
| `ChatResult` | struct | `type ChatResult struct { Content string; Thinking string; Stats CallStats }` | `client.go:41` |
| `RunStats` | struct | `type RunStats struct { Calls int; PromptTokens int; EvalTokens int; TotalLoadDuration time.Duration; TotalPromptEvalDuration time.Duration; TotalEvalDuration time.Duration; ... (+1 more) }` | `client.go:47` |
| `RunStats.Summary` | method | `func (s RunStats) Summary() string` | `client.go:57` |
| `Client` | struct | `type Client struct { ... }` | `client.go:79` |
| `NewClient` | func | `func NewClient(baseURL string, profile *ModelProfile, keepAlive string) *Client` | `client.go:90` |
| `(*Client).Stats` | method | `func (c *Client) Stats() RunStats` | `client.go:106` |
| `(*Client).Chat` | method | `func (c *Client) Chat(ctx context.Context, req ChatRequest) (ChatResult, error)` | `client.go:151` |
| `ThinkValue` | struct | `type ThinkValue struct { Bool *bool; Level string }` | `metadata.go:25` |
| `ThinkBool` | func | `func ThinkBool(v bool) *ThinkValue` | `metadata.go:30` |
| `ThinkLevel` | func | `func ThinkLevel(level string) *ThinkValue` | `metadata.go:34` |
| `(*ThinkValue).IsEnabled` | method | `func (t *ThinkValue) IsEnabled() bool` | `metadata.go:38` |
| `(*ThinkValue).String` | method | `func (t *ThinkValue) String() string` | `metadata.go:48` |
| `ThinkValue.MarshalJSON` | method | `func (t ThinkValue) MarshalJSON() ([]byte, error)` | `metadata.go:68` |
| `(*ThinkValue).UnmarshalJSON` | method | `func (t *ThinkValue) UnmarshalJSON(data []byte) error` | `metadata.go:75` |
| `SamplingParams` | struct | ``type SamplingParams struct { Temperature *float64 `json:"temperature,omitempty" yaml:"temperature,omitempty"`; TopP *float64 `json:"top_p,omitempty" yaml:"top_p,omitempty"`; TopK *int `json:"top_k,omitempty" yaml:"top_k,omitempty"`; MinP *float64 `json:"min_p,omitempty" yaml:"min_p,omitempty"`; PresencePenalty *float64 `json:"presence_penalty,omitempty" yaml:"presence_penalty,omitempty"`; RepeatPenalty *float64 `json:"repeat_penalty,omitempty" yaml:"repeat_penalty,omitempty"` }`` | `metadata.go:98` |
| `SamplingParams.CanonicalString` | method | `func (s SamplingParams) CanonicalString() string` | `metadata.go:114` |
| `ThinkingConfig` | struct | ``type ThinkingConfig struct { Values []ThinkValue `json:"values"`; Default *ThinkValue `json:"default"` }`` | `metadata.go:137` |
| `ModelDetails` | struct | ``type ModelDetails struct { Family string `json:"family"`; ParameterSize string `json:"parameter_size"`; QuantizationLevel string `json:"quantization_level"`; Runner string `json:"runner"` }`` | `metadata.go:142` |
| `ShowResponse` | struct | ``type ShowResponse struct { Capabilities []string `json:"capabilities"`; Thinking *ThinkingConfig `json:"thinking"`; Parameters string `json:"parameters"`; Modelfile string `json:"modelfile"`; ModelInfo map[string]any `json:"model_info"`; Details ModelDetails `json:"details"` }`` | `metadata.go:149` |
| `ModelSummary` | struct | ``type ModelSummary struct { Name string `json:"name"`; Size int64 `json:"size"`; Digest string `json:"digest"`; Details ModelDetails `json:"details"` }`` | `metadata.go:158` |
| `ModelProfile` | struct | `type ModelProfile struct { Name string; Capabilities []string; Thinking *ThinkingConfig; Details ModelDetails; MaxContext int; NumCtx int; ... (+3 more) }` | `metadata.go:165` |
| `(*ModelProfile).HasCapability` | method | `func (p *ModelProfile) HasCapability(capName string) bool` | `metadata.go:177` |
| `(*ModelProfile).OutputReserve` | method | `func (p *ModelProfile) OutputReserve(think *ThinkValue) int` | `metadata.go:186` |
| `(*ModelProfile).ResolveThink` | method | `func (p *ModelProfile) ResolveThink(effort string) (*ThinkValue, string)` | `metadata.go:193` |
| `(*ModelProfile).Summary` | method | `func (p *ModelProfile) Summary() string` | `metadata.go:249` |
| `Inspect` | func | `func Inspect(ctx context.Context, baseURL, modelName, numCtxSpec string, overrides SamplingParams) (*ModelProfile, error)` | `metadata.go:280` |
| `ListModels` | func | `func ListModels(ctx context.Context, baseURL string) ([]ModelSummary, error)` | `metadata.go:319` |
