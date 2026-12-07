package ollama

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	defaultAutoContext   = 32768
	fallbackContext      = 8192
	highContextWarnLimit = 131072
	metadataHTTPTimeout  = 30 * time.Second
	maxErrorBodyBytes    = 4096
)

// ThinkValue represents Ollama's polymorphic "think" field (bool or level string).
// Using *ThinkValue with json:"think,omitempty" omits nil while preserving "think":false.
type ThinkValue struct {
	Bool  *bool
	Level string
}

func ThinkBool(v bool) *ThinkValue {
	return &ThinkValue{Bool: &v}
}

func ThinkLevel(level string) *ThinkValue {
	return &ThinkValue{Level: level}
}

func (t *ThinkValue) IsEnabled() bool {
	if t == nil {
		return false
	}
	if t.Bool != nil {
		return *t.Bool
	}
	return t.Level != ""
}

func (t *ThinkValue) String() string {
	if t == nil {
		return "none"
	}
	if t.Bool != nil {
		return strconv.FormatBool(*t.Bool)
	}
	return t.Level
}

func (t *ThinkValue) clone() *ThinkValue {
	if t == nil {
		return nil
	}
	if t.Bool != nil {
		return ThinkBool(*t.Bool)
	}
	return ThinkLevel(t.Level)
}

func (t ThinkValue) MarshalJSON() ([]byte, error) {
	if t.Bool != nil {
		return json.Marshal(*t.Bool)
	}
	return json.Marshal(t.Level)
}

func (t *ThinkValue) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		t.Bool = nil
		t.Level = ""
		return nil
	}
	var b bool
	if err := json.Unmarshal(trimmed, &b); err == nil {
		t.Bool = &b
		t.Level = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		t.Bool = nil
		t.Level = s
		return nil
	}
	return fmt.Errorf("invalid think value: %s", string(trimmed))
}

// SamplingParams holds optional sampling parameters; nil fields are omitted so Ollama defaults apply.
type SamplingParams struct {
	Temperature     *float64 `json:"temperature,omitempty" yaml:"temperature,omitempty"`
	TopP            *float64 `json:"top_p,omitempty" yaml:"top_p,omitempty"`
	TopK            *int     `json:"top_k,omitempty" yaml:"top_k,omitempty"`
	MinP            *float64 `json:"min_p,omitempty" yaml:"min_p,omitempty"`
	PresencePenalty *float64 `json:"presence_penalty,omitempty" yaml:"presence_penalty,omitempty"`
	RepeatPenalty   *float64 `json:"repeat_penalty,omitempty" yaml:"repeat_penalty,omitempty"`
}

func formatFloat(v float64) string {
	if v == 0 {
		return "0"
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func (s SamplingParams) CanonicalString() string {
	var parts []string
	if s.Temperature != nil {
		parts = append(parts, "temperature="+formatFloat(*s.Temperature))
	}
	if s.TopP != nil {
		parts = append(parts, "top_p="+formatFloat(*s.TopP))
	}
	if s.TopK != nil {
		parts = append(parts, "top_k="+strconv.Itoa(*s.TopK))
	}
	if s.MinP != nil {
		parts = append(parts, "min_p="+formatFloat(*s.MinP))
	}
	if s.PresencePenalty != nil {
		parts = append(parts, "presence_penalty="+formatFloat(*s.PresencePenalty))
	}
	if s.RepeatPenalty != nil {
		parts = append(parts, "repeat_penalty="+formatFloat(*s.RepeatPenalty))
	}
	return strings.Join(parts, ",")
}

type ThinkingConfig struct {
	Values  []ThinkValue `json:"values"`
	Default *ThinkValue  `json:"default"`
}

type ModelDetails struct {
	Family            string `json:"family"`
	ParameterSize     string `json:"parameter_size"`
	QuantizationLevel string `json:"quantization_level"`
	Runner            string `json:"runner"`
}

type ShowResponse struct {
	Capabilities []string        `json:"capabilities"`
	Thinking     *ThinkingConfig `json:"thinking"`
	Parameters   string          `json:"parameters"`
	Modelfile    string          `json:"modelfile"`
	ModelInfo    map[string]any  `json:"model_info"`
	Details      ModelDetails    `json:"details"`
}

type ModelSummary struct {
	Name    string       `json:"name"`
	Size    int64        `json:"size"`
	Digest  string       `json:"digest"`
	Details ModelDetails `json:"details"`
}

type ModelProfile struct {
	Name         string
	Capabilities []string
	Thinking     *ThinkingConfig
	Details      ModelDetails
	MaxContext   int
	NumCtx       int
	Sampling     SamplingParams
	ParamSources map[string]string
	Warnings     []string
}

func (p *ModelProfile) HasCapability(capName string) bool {
	for _, c := range p.Capabilities {
		if strings.EqualFold(c, capName) {
			return true
		}
	}
	return false
}

func (p *ModelProfile) OutputReserve(think *ThinkValue) int {
	if think.IsEnabled() {
		return min(p.NumCtx/2, 8192)
	}
	return min(p.NumCtx/3, 4096)
}

func (p *ModelProfile) ResolveThink(effort string) (*ThinkValue, string) {
	if p.Thinking == nil && !p.HasCapability("thinking") {
		return nil, ""
	}

	token := strings.TrimSpace(strings.ToLower(effort))

	if p.Thinking == nil {
		switch {
		case isDefaultAlias(token), isOnAlias(token):
			return ThinkBool(true), ""
		case isOffAlias(token):
			return ThinkBool(false), ""
		default:
			return ThinkLevel(strings.TrimSpace(effort)), ""
		}
	}

	fallback := p.defaultThink()
	switch {
	case isDefaultAlias(token):
		return fallback, ""
	case isOffAlias(token):
		for i := range p.Thinking.Values {
			if v := &p.Thinking.Values[i]; v.Bool != nil && !*v.Bool {
				return ThinkBool(false), ""
			}
		}
		return fallback, fmt.Sprintf("model %q does not support disabling thinking; falling back to %s", p.Name, fallback.String())
	case isOnAlias(token):
		for i := range p.Thinking.Values {
			if v := &p.Thinking.Values[i]; v.Bool != nil && *v.Bool {
				return ThinkBool(true), ""
			}
		}
		return fallback, ""
	default:
		for i := range p.Thinking.Values {
			if v := &p.Thinking.Values[i]; v.Bool == nil && strings.EqualFold(v.Level, token) {
				return ThinkLevel(v.Level), ""
			}
		}
		return fallback, fmt.Sprintf("model %q does not support thinking effort %q (supported: %s); falling back to %s", p.Name, effort, formatThinkValues(p.Thinking.Values), fallback.String())
	}
}

func (p *ModelProfile) defaultThink() *ThinkValue {
	if p.Thinking.Default != nil {
		return p.Thinking.Default.clone()
	}
	if len(p.Thinking.Values) > 0 {
		return p.Thinking.Values[0].clone()
	}
	return nil
}

func (p *ModelProfile) Summary() string {
	ctxPart := fmt.Sprintf("ctx=%d", p.NumCtx)
	if p.MaxContext > 0 {
		ctxPart = fmt.Sprintf("ctx=%d/%d", p.NumCtx, p.MaxContext)
	}

	var paramParts []string
	appendFloat := func(name string, v *float64) {
		if v == nil {
			return
		}
		paramParts = append(paramParts, fmt.Sprintf("%s=%s(%s)", name, formatFloat(*v), p.ParamSources[name]))
	}
	appendFloat("temperature", p.Sampling.Temperature)
	appendFloat("top_p", p.Sampling.TopP)
	if p.Sampling.TopK != nil {
		paramParts = append(paramParts, fmt.Sprintf("top_k=%d(%s)", *p.Sampling.TopK, p.ParamSources["top_k"]))
	}
	appendFloat("min_p", p.Sampling.MinP)
	appendFloat("presence_penalty", p.Sampling.PresencePenalty)
	appendFloat("repeat_penalty", p.Sampling.RepeatPenalty)

	paramsSummary := "default"
	if len(paramParts) > 0 {
		paramsSummary = strings.Join(paramParts, " ")
	}

	capsSummary := strings.Join(p.Capabilities, ",")
	return fmt.Sprintf("%s | %s | params: %s | caps=[%s]", p.Name, ctxPart, paramsSummary, capsSummary)
}

func Inspect(ctx context.Context, baseURL, modelName, numCtxSpec string, overrides SamplingParams) (*ModelProfile, error) {
	if strings.TrimSpace(modelName) == "" {
		return nil, fmt.Errorf("model name is required")
	}

	show, err := fetchShow(ctx, baseURL, modelName)
	if err != nil {
		return nil, err
	}

	profile := &ModelProfile{
		Name:         modelName,
		Capabilities: show.Capabilities,
		Thinking:     show.Thinking,
		Details:      show.Details,
		ParamSources: make(map[string]string),
	}

	if len(show.Capabilities) > 0 && !profile.HasCapability("completion") {
		return nil, fmt.Errorf("model %q does not support completion (capabilities: %s)", modelName, strings.Join(show.Capabilities, ", "))
	}

	showParams := parseParameterLines(show.Parameters, false)
	modelfileParams := parseParameterLines(show.Modelfile, true)

	modelfileNumCtx := firstPositiveInt(showParams["num_ctx"], modelfileParams["num_ctx"])
	profile.MaxContext = resolveMaxContext(show.ModelInfo, modelfileNumCtx)

	numCtx, warnings, err := resolveNumCtx(numCtxSpec, profile.MaxContext, modelfileNumCtx)
	if err != nil {
		return nil, err
	}
	profile.NumCtx = numCtx
	profile.Warnings = warnings

	resolveSampling(profile, overrides, showParams, modelfileParams, show.ModelInfo)
	return profile, nil
}

func ListModels(ctx context.Context, baseURL string) ([]ModelSummary, error) {
	endpoint := strings.TrimRight(baseURL, "/") + "/api/tags"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create tags request: %w", err)
	}

	httpClient := &http.Client{Timeout: metadataHTTPTimeout}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query ollama /api/tags: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ollama /api/tags returned status %d: %s", resp.StatusCode, readErrorBody(resp.Body))
	}

	var payload struct {
		Models []ModelSummary `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode /api/tags response: %w", err)
	}
	return payload.Models, nil
}

func fetchShow(ctx context.Context, baseURL, modelName string) (*ShowResponse, error) {
	body, err := json.Marshal(struct {
		Model string `json:"model"`
	}{Model: modelName})
	if err != nil {
		return nil, fmt.Errorf("marshal /api/show request: %w", err)
	}

	endpoint := strings.TrimRight(baseURL, "/") + "/api/show"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create /api/show request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	httpClient := &http.Client{Timeout: metadataHTTPTimeout}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query ollama /api/show for %q: %w", modelName, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ollama /api/show for %q returned status %d: %s", modelName, resp.StatusCode, readErrorBody(resp.Body))
	}

	var show ShowResponse
	if err := json.NewDecoder(resp.Body).Decode(&show); err != nil {
		return nil, fmt.Errorf("decode /api/show response for %q: %w", modelName, err)
	}
	return &show, nil
}

func resolveMaxContext(modelInfo map[string]any, modelfileNumCtx int) int {
	maxCtx := 0
	for k, v := range modelInfo {
		if !strings.HasSuffix(k, ".context_length") {
			continue
		}
		if n, ok := anyToInt(v); ok && n > maxCtx {
			maxCtx = n
		}
	}
	if maxCtx > 0 {
		return maxCtx
	}
	return modelfileNumCtx
}

func resolveNumCtx(spec string, maxCtx, modelfileNumCtx int) (int, []string, error) {
	norm := strings.TrimSpace(strings.ToLower(spec))
	var warnings []string

	switch norm {
	case "max":
		if maxCtx == 0 {
			warnings = append(warnings, fmt.Sprintf("model reported no context_length; using fallback num_ctx=%d", fallbackContext))
			return fallbackContext, warnings, nil
		}
		if maxCtx > highContextWarnLimit {
			warnings = append(warnings, fmt.Sprintf("num_ctx=%d exceeds %d; high KV-cache memory usage possible", maxCtx, highContextWarnLimit))
		}
		return maxCtx, warnings, nil

	case "", "auto":
		if modelfileNumCtx > 0 {
			if maxCtx > 0 && modelfileNumCtx > maxCtx {
				warnings = append(warnings, fmt.Sprintf("modelfile num_ctx=%d exceeds model max_context=%d; clamped to %d", modelfileNumCtx, maxCtx, maxCtx))
				return maxCtx, warnings, nil
			}
			return modelfileNumCtx, warnings, nil
		}
		if maxCtx > 0 {
			return min(defaultAutoContext, maxCtx), warnings, nil
		}
		return fallbackContext, warnings, nil

	default:
		n, err := strconv.Atoi(norm)
		if err != nil || n <= 0 {
			return 0, nil, fmt.Errorf("invalid num_ctx %q: must be \"auto\", \"max\", or a positive integer", spec)
		}
		if maxCtx > 0 && n > maxCtx {
			warnings = append(warnings, fmt.Sprintf("requested num_ctx=%d exceeds model max_context=%d; clamped to %d", n, maxCtx, maxCtx))
			return maxCtx, warnings, nil
		}
		return n, warnings, nil
	}
}

func resolveSampling(profile *ModelProfile, overrides SamplingParams, showParams, modelfileParams map[string]string, modelInfo map[string]any) {
	resolveFloat := func(name, ggufKey string, override *float64) *float64 {
		if override != nil {
			v := *override
			profile.ParamSources[name] = "config"
			return &v
		}
		if raw, ok := showParams[name]; ok {
			if v, err := strconv.ParseFloat(raw, 64); err == nil {
				profile.ParamSources[name] = "parameters"
				return &v
			}
		}
		if raw, ok := modelfileParams[name]; ok {
			if v, err := strconv.ParseFloat(raw, 64); err == nil {
				profile.ParamSources[name] = "modelfile"
				return &v
			}
		}
		if v, ok := anyToFloat(modelInfo[ggufKey]); ok {
			profile.ParamSources[name] = "gguf"
			return &v
		}
		return nil
	}

	resolveInt := func(name, ggufKey string, override *int) *int {
		if override != nil {
			v := *override
			profile.ParamSources[name] = "config"
			return &v
		}
		if raw, ok := showParams[name]; ok {
			if v, err := strconv.Atoi(raw); err == nil {
				profile.ParamSources[name] = "parameters"
				return &v
			}
		}
		if raw, ok := modelfileParams[name]; ok {
			if v, err := strconv.Atoi(raw); err == nil {
				profile.ParamSources[name] = "modelfile"
				return &v
			}
		}
		if v, ok := anyToInt(modelInfo[ggufKey]); ok {
			profile.ParamSources[name] = "gguf"
			return &v
		}
		return nil
	}

	profile.Sampling = SamplingParams{
		Temperature:     resolveFloat("temperature", "general.sampling.temp", overrides.Temperature),
		TopP:            resolveFloat("top_p", "general.sampling.top_p", overrides.TopP),
		TopK:            resolveInt("top_k", "general.sampling.top_k", overrides.TopK),
		MinP:            resolveFloat("min_p", "general.sampling.min_p", overrides.MinP),
		PresencePenalty: resolveFloat("presence_penalty", "general.sampling.penalty_present", overrides.PresencePenalty),
		RepeatPenalty:   resolveFloat("repeat_penalty", "general.sampling.penalty_repeat", overrides.RepeatPenalty),
	}
}

func parseParameterLines(text string, requireKeyword bool) map[string]string {
	result := make(map[string]string)
	inTripleQuote := false

	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if requireKeyword {
			if strings.Count(trimmed, `"""`)%2 == 1 {
				inTripleQuote = !inTripleQuote
				continue
			}
			if inTripleQuote {
				continue
			}
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		fields := strings.Fields(trimmed)
		var key, val string
		if requireKeyword {
			if len(fields) < 3 || !strings.EqualFold(fields[0], "PARAMETER") {
				continue
			}
			key = strings.ToLower(fields[1])
			val = fields[2]
		} else {
			if len(fields) < 2 {
				continue
			}
			key = strings.ToLower(fields[0])
			val = fields[1]
		}

		if key == "repetition_penalty" {
			if _, exists := result["repeat_penalty"]; exists {
				continue
			}
			key = "repeat_penalty"
		}
		result[key] = strings.Trim(val, `"'`)
	}
	return result
}

func firstPositiveInt(rawValues ...string) int {
	for _, raw := range rawValues {
		if raw == "" {
			continue
		}
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func anyToFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func anyToInt(v any) (int, bool) {
	f, ok := anyToFloat(v)
	if !ok {
		return 0, false
	}
	return int(f), true
}

func isDefaultAlias(s string) bool {
	return s == "" || s == "default"
}

func isOffAlias(s string) bool {
	switch s {
	case "false", "0", "off", "disabled":
		return true
	default:
		return false
	}
}

func isOnAlias(s string) bool {
	switch s {
	case "true", "1", "on", "enabled":
		return true
	default:
		return false
	}
}

func formatThinkValues(vals []ThinkValue) string {
	parts := make([]string, len(vals))
	for i := range vals {
		parts[i] = vals[i].String()
	}
	return strings.Join(parts, ", ")
}

func readErrorBody(r io.Reader) string {
	data, err := io.ReadAll(io.LimitReader(r, maxErrorBodyBytes))
	if err != nil {
		return err.Error()
	}
	return strings.TrimSpace(string(data))
}
