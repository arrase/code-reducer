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
	paramRepeatPenalty   = "repeat_penalty"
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
		return resolveLegacyThink(effort, token), ""
	}
	return p.resolveConfiguredThink(effort, token)
}

func resolveLegacyThink(effort, token string) *ThinkValue {
	switch {
	case isDefaultAlias(token), isOnAlias(token):
		return ThinkBool(true)
	case isOffAlias(token):
		return ThinkBool(false)
	default:
		return ThinkLevel(strings.TrimSpace(effort))
	}
}

func (p *ModelProfile) resolveConfiguredThink(effort, token string) (*ThinkValue, string) {
	fallback := p.defaultThink()
	switch {
	case isDefaultAlias(token):
		return fallback, ""
	case isOffAlias(token):
		if hasThinkBool(p.Thinking.Values, false) {
			return ThinkBool(false), ""
		}
		return fallback, fmt.Sprintf("model %q does not support disabling thinking; falling back to %s", p.Name, fallback.String())
	case isOnAlias(token):
		if hasThinkBool(p.Thinking.Values, true) {
			return ThinkBool(true), ""
		}
		return fallback, ""
	default:
		if level, ok := findThinkLevel(p.Thinking.Values, token); ok {
			return ThinkLevel(level), ""
		}
		return fallback, fmt.Sprintf("model %q does not support thinking effort %q (supported: %s); falling back to %s", p.Name, effort, formatThinkValues(p.Thinking.Values), fallback.String())
	}
}

func hasThinkBool(vals []ThinkValue, target bool) bool {
	for i := range vals {
		if v := &vals[i]; v.Bool != nil && *v.Bool == target {
			return true
		}
	}
	return false
}

func findThinkLevel(vals []ThinkValue, token string) (string, bool) {
	for i := range vals {
		if v := &vals[i]; v.Bool == nil && strings.EqualFold(v.Level, token) {
			return v.Level, true
		}
	}
	return "", false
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
	appendFloat(paramRepeatPenalty, p.Sampling.RepeatPenalty)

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

	switch norm {
	case "max":
		numCtx, warnings := resolveMaxNumCtx(maxCtx)
		return numCtx, warnings, nil
	case "", "auto":
		numCtx, warnings := resolveAutoNumCtx(maxCtx, modelfileNumCtx)
		return numCtx, warnings, nil
	default:
		return resolveExplicitNumCtx(spec, norm, maxCtx)
	}
}

func resolveMaxNumCtx(maxCtx int) (int, []string) {
	if maxCtx == 0 {
		return fallbackContext, []string{
			fmt.Sprintf("model reported no context_length; using fallback num_ctx=%d", fallbackContext),
		}
	}
	if maxCtx > highContextWarnLimit {
		return maxCtx, []string{
			fmt.Sprintf("num_ctx=%d exceeds %d; high KV-cache memory usage possible", maxCtx, highContextWarnLimit),
		}
	}
	return maxCtx, nil
}

func resolveAutoNumCtx(maxCtx, modelfileNumCtx int) (int, []string) {
	if modelfileNumCtx > 0 {
		if maxCtx > 0 && modelfileNumCtx > maxCtx {
			return maxCtx, []string{
				fmt.Sprintf("modelfile num_ctx=%d exceeds model max_context=%d; clamped to %d", modelfileNumCtx, maxCtx, maxCtx),
			}
		}
		return modelfileNumCtx, nil
	}
	if maxCtx > 0 {
		return min(defaultAutoContext, maxCtx), nil
	}
	return fallbackContext, nil
}

func resolveExplicitNumCtx(spec, norm string, maxCtx int) (int, []string, error) {
	n, err := strconv.Atoi(norm)
	if err != nil || n <= 0 {
		return 0, nil, fmt.Errorf("invalid num_ctx %q: must be \"auto\", \"max\", or a positive integer", spec)
	}
	if maxCtx > 0 && n > maxCtx {
		return maxCtx, []string{
			fmt.Sprintf("requested num_ctx=%d exceeds model max_context=%d; clamped to %d", n, maxCtx, maxCtx),
		}, nil
	}
	return n, nil, nil
}

type samplingSources struct {
	paramSources    map[string]string
	showParams      map[string]string
	modelfileParams map[string]string
	modelInfo       map[string]any
}

func resolveSampling(profile *ModelProfile, overrides SamplingParams, showParams, modelfileParams map[string]string, modelInfo map[string]any) {
	src := &samplingSources{
		paramSources:    profile.ParamSources,
		showParams:      showParams,
		modelfileParams: modelfileParams,
		modelInfo:       modelInfo,
	}

	profile.Sampling = SamplingParams{
		Temperature:     resolveSamplingParam(src, "temperature", "general.sampling.temp", overrides.Temperature, parseFloat64, anyToFloat),
		TopP:            resolveSamplingParam(src, "top_p", "general.sampling.top_p", overrides.TopP, parseFloat64, anyToFloat),
		TopK:            resolveSamplingParam(src, "top_k", "general.sampling.top_k", overrides.TopK, strconv.Atoi, anyToInt),
		MinP:            resolveSamplingParam(src, "min_p", "general.sampling.min_p", overrides.MinP, parseFloat64, anyToFloat),
		PresencePenalty: resolveSamplingParam(src, "presence_penalty", "general.sampling.penalty_present", overrides.PresencePenalty, parseFloat64, anyToFloat),
		RepeatPenalty:   resolveSamplingParam(src, paramRepeatPenalty, "general.sampling.penalty_repeat", overrides.RepeatPenalty, parseFloat64, anyToFloat),
	}
}

func resolveSamplingParam[T any](src *samplingSources, name, ggufKey string, override *T, parse func(string) (T, error), fromAny func(any) (T, bool)) *T {
	if override != nil {
		v := *override
		src.paramSources[name] = "config"
		return &v
	}
	if raw, ok := src.showParams[name]; ok {
		if v, err := parse(raw); err == nil {
			src.paramSources[name] = "parameters"
			return &v
		}
	}
	if raw, ok := src.modelfileParams[name]; ok {
		if v, err := parse(raw); err == nil {
			src.paramSources[name] = "modelfile"
			return &v
		}
	}
	if v, ok := fromAny(src.modelInfo[ggufKey]); ok {
		src.paramSources[name] = "gguf"
		return &v
	}
	return nil
}

func parseFloat64(s string) (float64, error) {
	return strconv.ParseFloat(s, 64)
}

func parseParameterLines(text string, requireKeyword bool) map[string]string {
	result := make(map[string]string)
	inTripleQuote := false

	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if requireKeyword && updateTripleQuoteState(trimmed, &inTripleQuote) {
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, val, ok := parseParameterEntry(trimmed, requireKeyword)
		if !ok {
			continue
		}
		storeParameter(result, key, val)
	}
	return result
}

func updateTripleQuoteState(trimmed string, inTripleQuote *bool) bool {
	if strings.Count(trimmed, `"""`)%2 == 1 {
		*inTripleQuote = !*inTripleQuote
		return true
	}
	return *inTripleQuote
}

func parseParameterEntry(trimmed string, requireKeyword bool) (string, string, bool) {
	fields := strings.Fields(trimmed)
	if requireKeyword {
		if len(fields) < 3 || !strings.EqualFold(fields[0], "PARAMETER") {
			return "", "", false
		}
		return strings.ToLower(fields[1]), fields[2], true
	}
	if len(fields) < 2 {
		return "", "", false
	}
	return strings.ToLower(fields[0]), fields[1], true
}

func storeParameter(result map[string]string, key, val string) {
	if key == "repetition_penalty" {
		if _, exists := result[paramRepeatPenalty]; exists {
			return
		}
		key = paramRepeatPenalty
	}
	result[key] = strings.Trim(val, `"'`)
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
