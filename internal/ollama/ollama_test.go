package ollama

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func floatPtr(v float64) *float64 { return &v }
func intPtr(v int) *int           { return &v }

type thinkJSONWrapper struct {
	Think *ThinkValue `json:"think,omitempty"`
}

func assertThinkValueRoundtrip(t *testing.T, in thinkJSONWrapper, want string) {
	t.Helper()
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}
	if string(data) != want {
		t.Fatalf("got %s, want %s", data, want)
	}

	var decoded thinkJSONWrapper
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}
	if decoded.Think.String() != in.Think.String() {
		t.Fatalf("roundtrip mismatch: got %q, want %q", decoded.Think.String(), in.Think.String())
	}
}

func TestThinkValueJSON(t *testing.T) {
	tests := []struct {
		name string
		in   thinkJSONWrapper
		want string
	}{
		{name: "nil omitted", in: thinkJSONWrapper{}, want: `{}`},
		{name: "false preserved", in: thinkJSONWrapper{Think: ThinkBool(false)}, want: `{"think":false}`},
		{name: "true preserved", in: thinkJSONWrapper{Think: ThinkBool(true)}, want: `{"think":true}`},
		{name: "level string", in: thinkJSONWrapper{Think: ThinkLevel("low")}, want: `{"think":"low"}`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertThinkValueRoundtrip(t, tc.in, tc.want)
		})
	}
}

func newQwen4ShowServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/show" || r.Method != http.MethodPost {
			http.Error(w, "unexpected path", http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{
			"capabilities": ["completion", "vision", "tools", "thinking"],
			"thinking": {"values": [false, "low", "medium", "high", "xhigh", "max"], "default": "high"},
			"parameters": "temperature 1\ntop_p 0.95\ntop_k 20\nmin_p 0\npresence_penalty 0\nrepeat_penalty 1\ndraft_num_predict 4\nstop \"<|im_end|>\"",
			"model_info": {
				"qwen4exp.context_length": 1048576,
				"general.sampling.temp": 0.7,
				"general.sampling.top_k": 40
			},
			"details": {"family": "qwen4exp", "parameter_size": "56.4B", "quantization_level": "Q4_K_M", "runner": "llamacpp"}
		}`))
	}))
}

func assertQwen4AutoProfile(t *testing.T, profile *ModelProfile) {
	t.Helper()
	if profile.MaxContext != 1048576 {
		t.Fatalf("MaxContext = %d, want 1048576", profile.MaxContext)
	}
	if profile.NumCtx != 32768 {
		t.Fatalf("NumCtx = %d, want 32768", profile.NumCtx)
	}
	if *profile.Sampling.Temperature != 0.6 || profile.ParamSources["temperature"] != "config" {
		t.Fatalf("temperature override failed: val=%v src=%q", profile.Sampling.Temperature, profile.ParamSources["temperature"])
	}
	if *profile.Sampling.TopP != 0.95 || profile.ParamSources["top_p"] != "parameters" {
		t.Fatalf("top_p = %v (%q), want 0.95 (parameters)", profile.Sampling.TopP, profile.ParamSources["top_p"])
	}
	if *profile.Sampling.TopK != 20 || *profile.Sampling.MinP != 0 || *profile.Sampling.PresencePenalty != 0 || *profile.Sampling.RepeatPenalty != 1 {
		t.Fatalf("unexpected sampling params: %s", profile.Sampling.CanonicalString())
	}

	summary := profile.Summary()
	if !strings.Contains(summary, "qwen4:35b-a3b | ctx=32768/1048576") {
		t.Errorf("unexpected summary: %s", summary)
	}
	if !strings.Contains(summary, "temperature=0.6(config)") || !strings.Contains(summary, "top_p=0.95(parameters)") {
		t.Errorf("summary missing expected param sources: %s", summary)
	}
}

func assertQwen4ThinkResolution(t *testing.T, profile *ModelProfile) {
	t.Helper()
	thinkTests := []struct {
		effort   string
		wantStr  string
		wantWarn bool
	}{
		{"off", "false", false},
		{"disabled", "false", false},
		{"low", "low", false},
		{"HIGH", "high", false},
		{"on", "high", false},
		{"default", "high", false},
		{"", "high", false},
		{"ultra", "high", true},
	}
	for _, tc := range thinkTests {
		got, warn := profile.ResolveThink(tc.effort)
		if got.String() != tc.wantStr {
			t.Errorf("ResolveThink(%q) = %q, want %q", tc.effort, got.String(), tc.wantStr)
		}
		if (warn != "") != tc.wantWarn {
			t.Errorf("ResolveThink(%q) warn=%q, wantWarn=%v", tc.effort, warn, tc.wantWarn)
		}
	}
}

func assertQwen4ContextAndReserve(t *testing.T, baseURL string, profile *ModelProfile) {
	t.Helper()
	if got := profile.OutputReserve(ThinkBool(false)); got != 4096 {
		t.Errorf("OutputReserve(false) = %d, want 4096", got)
	}
	if got := profile.OutputReserve(ThinkLevel("low")); got != 8192 {
		t.Errorf("OutputReserve(low) = %d, want 8192", got)
	}

	// Test "max" emits high-context warning.
	maxProfile, err := Inspect(context.Background(), baseURL, "qwen4:35b-a3b", "max", SamplingParams{})
	if err != nil {
		t.Fatalf("Inspect(max) failed: %v", err)
	}
	if maxProfile.NumCtx != 1048576 || len(maxProfile.Warnings) == 0 {
		t.Fatalf("expected NumCtx=1048576 with warning, got %d warnings=%v", maxProfile.NumCtx, maxProfile.Warnings)
	}

	// Test clamping explicit num_ctx above MaxContext.
	clamped, err := Inspect(context.Background(), baseURL, "qwen4:35b-a3b", "2000000", SamplingParams{})
	if err != nil {
		t.Fatalf("Inspect(clamp) failed: %v", err)
	}
	if clamped.NumCtx != 1048576 || len(clamped.Warnings) == 0 {
		t.Fatalf("expected clamped NumCtx=1048576 with warning, got %d warnings=%v", clamped.NumCtx, clamped.Warnings)
	}
}

func TestInspectQwen4ProfileAndThinkResolution(t *testing.T) {
	srv := newQwen4ShowServer()
	defer srv.Close()

	profile, err := Inspect(context.Background(), srv.URL, "qwen4:35b-a3b", "auto", SamplingParams{
		Temperature: floatPtr(0.6),
	})
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}

	assertQwen4AutoProfile(t, profile)
	assertQwen4ThinkResolution(t, profile)
	assertQwen4ContextAndReserve(t, srv.URL, profile)
}

func TestInspectGemma4BooleanThinkingAndModelfileFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{
			"capabilities": ["completion", "thinking"],
			"thinking": {"values": [false, true], "default": true},
			"modelfile": "FROM base\nSYSTEM \"\"\"\nPARAMETER temperature 99\n\"\"\"\nPARAMETER num_ctx 16384\nPARAMETER repetition_penalty 1.05\nPARAMETER temperature 0.8\n",
			"model_info": {"gemma4.context_length": 131072}
		}`))
	}))
	defer srv.Close()

	profile, err := Inspect(context.Background(), srv.URL, "gemma4:26b", "auto", SamplingParams{})
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if profile.NumCtx != 16384 {
		t.Fatalf("NumCtx = %d, want 16384 from modelfile", profile.NumCtx)
	}
	if *profile.Sampling.Temperature != 0.8 || profile.ParamSources["temperature"] != "modelfile" {
		t.Fatalf("temperature = %v (%q), want 0.8 (modelfile)", profile.Sampling.Temperature, profile.ParamSources["temperature"])
	}
	if *profile.Sampling.RepeatPenalty != 1.05 || profile.ParamSources["repeat_penalty"] != "modelfile" {
		t.Fatalf("repeat_penalty alias failed: %v (%q)", profile.Sampling.RepeatPenalty, profile.ParamSources["repeat_penalty"])
	}

	offVal, warn := profile.ResolveThink("off")
	if offVal.String() != "false" || warn != "" {
		t.Fatalf("ResolveThink(off) = %q warn=%q", offVal.String(), warn)
	}
	lowVal, warn := profile.ResolveThink("low")
	if lowVal.String() != "true" || warn == "" {
		t.Fatalf("ResolveThink(low) on bool model should warn and fallback to true, got %q warn=%q", lowVal.String(), warn)
	}
}

func TestInspectGGUFOnlyAndLegacyThinking(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{
			"capabilities": ["completion", "thinking"],
			"model_info": {
				"qwen3.context_length": 40960,
				"general.sampling.temp": 0.6,
				"general.sampling.top_p": 0.95,
				"general.sampling.top_k": 20,
				"general.sampling.min_p": 0.01,
				"general.sampling.penalty_repeat": 1.1,
				"general.sampling.penalty_present": 0.2
			}
		}`))
	}))
	defer srv.Close()

	profile, err := Inspect(context.Background(), srv.URL, "qwen3-legacy", "auto", SamplingParams{})
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if profile.NumCtx != 32768 {
		t.Fatalf("NumCtx = %d, want 32768", profile.NumCtx)
	}
	for _, k := range []string{"temperature", "top_p", "top_k", "min_p", "repeat_penalty", "presence_penalty"} {
		if profile.ParamSources[k] != "gguf" {
			t.Errorf("ParamSources[%q] = %q, want gguf", k, profile.ParamSources[k])
		}
	}

	gotOn, _ := profile.ResolveThink("default")
	if gotOn.String() != "true" {
		t.Errorf("legacy default think = %q, want true", gotOn.String())
	}
	gotOff, _ := profile.ResolveThink("off")
	if gotOff.String() != "false" {
		t.Errorf("legacy off think = %q, want false", gotOff.String())
	}
	gotCustom, _ := profile.ResolveThink("medium")
	if gotCustom.String() != "medium" {
		t.Errorf("legacy custom think = %q, want medium", gotCustom.String())
	}
}

func TestInspectRejectsNonCompletionAndHandlesNonThinking(t *testing.T) {
	t.Run("non-completion rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"capabilities": ["embedding"]}`))
		}))
		defer srv.Close()

		_, err := Inspect(context.Background(), srv.URL, "embeddinggemma", "auto", SamplingParams{})
		if err == nil || !strings.Contains(err.Error(), "completion") {
			t.Fatalf("expected completion capability error, got %v", err)
		}
	})

	t.Run("non-thinking omits think", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"capabilities": ["completion"], "model_info": {"llama.context_length": 8192}}`))
		}))
		defer srv.Close()

		profile, err := Inspect(context.Background(), srv.URL, "llama3", "auto", SamplingParams{})
		if err != nil {
			t.Fatalf("Inspect failed: %v", err)
		}
		got, warn := profile.ResolveThink("high")
		if got != nil || warn != "" {
			t.Fatalf("non-thinking model should return nil think, got %v warn=%q", got, warn)
		}
	})

	t.Run("thinking-only warns when disabling", func(t *testing.T) {
		profile := &ModelProfile{
			Name:         "think-only",
			Capabilities: []string{"completion", "thinking"},
			Thinking: &ThinkingConfig{
				Values:  []ThinkValue{*ThinkLevel("low"), *ThinkLevel("high")},
				Default: ThinkLevel("low"),
			},
		}
		got, warn := profile.ResolveThink("off")
		if got.String() != "low" || warn == "" {
			t.Fatalf("expected warning + fallback to low, got %q warn=%q", got.String(), warn)
		}
	})
}

func TestListModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" || r.Method != http.MethodGet {
			http.Error(w, "bad path", http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"models":[{"name":"qwen4:35b-a3b","size":36980000000,"digest":"abc123","details":{"family":"qwen4exp","parameter_size":"56.4B"}}]}`))
	}))
	defer srv.Close()

	models, err := ListModels(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("ListModels failed: %v", err)
	}
	if len(models) != 1 || models[0].Name != "qwen4:35b-a3b" || models[0].Details.Family != "qwen4exp" {
		t.Fatalf("unexpected models: %+v", models)
	}
}

func validateStreamingChatCall1(req map[string]any) string {
	v, exists := req["think"]
	if !exists || v != false {
		return fmt.Sprintf("expected think=false, got %v (exists=%v)", v, exists)
	}
	opts, _ := req["options"].(map[string]any)
	if minP, ok := opts["min_p"]; !ok || minP != float64(0) {
		return fmt.Sprintf("expected options.min_p=0, got %v (ok=%v)", minP, ok)
	}
	if _, ok := opts["top_p"]; ok {
		return "expected nil top_p to be omitted"
	}
	return ""
}

func validateStreamingChatCall3(req map[string]any) string {
	if _, exists := req["think"]; exists {
		return "expected nil think to be omitted"
	}
	if req["format"] == nil {
		return "expected format schema to be sent"
	}
	opts, _ := req["options"].(map[string]any)
	if opts["num_predict"] != float64(128) {
		return fmt.Sprintf("expected num_predict=128, got %v", opts["num_predict"])
	}
	return ""
}

func validateStreamingChatRequest(n int32, req map[string]any) string {
	if req["stream"] != true {
		return "expected stream=true"
	}
	if req["keep_alive"] != "15m" {
		return "unexpected keep_alive"
	}
	// Verify think:false and explicit zero sampling params are preserved on call 1,
	// and nil think is omitted on call 3.
	switch n {
	case 1:
		return validateStreamingChatCall1(req)
	case 3:
		return validateStreamingChatCall3(req)
	default:
		return ""
	}
}

func writeStreamingChatResponse(w http.ResponseWriter, n int32) {
	flusher := w.(http.Flusher)
	switch n {
	case 1:
		// Initial load > 500ms should NOT count as a reload (call 1).
		_, _ = fmt.Fprintln(w, `{"message":{"role":"assistant","content":"","thinking":"step 1 "},"done":false}`)
		flusher.Flush()
		_, _ = fmt.Fprintln(w, `{"message":{"role":"assistant","content":"Hello "},"done":false}`)
		flusher.Flush()
		_, _ = fmt.Fprintln(w, `{"message":{"role":"assistant","content":"world","thinking":"step 2"},"done":true,"done_reason":"stop","load_duration":1200000000,"prompt_eval_count":100,"prompt_eval_duration":50000000,"eval_count":20,"eval_duration":500000000}`)
	case 2:
		// Call 2 with leaked <think> tags AND reload (> 500ms).
		_, _ = fmt.Fprintln(w, `{"message":{"role":"assistant","content":"<think>hidden thought</think>\nFinal answer"},"done":true,"done_reason":"stop","load_duration":800000000,"prompt_eval_count":50,"prompt_eval_duration":20000000,"eval_count":10,"eval_duration":250000000}`)
	case 3:
		// Call 3 with fast load (no reload), nil think, and JSON format.
		_, _ = fmt.Fprintln(w, `{"message":{"role":"assistant","content":"{\"ok\":true}"},"done":true,"done_reason":"stop","load_duration":1000000,"prompt_eval_count":25,"prompt_eval_duration":10000000,"eval_count":5,"eval_duration":250000000}`)
	}
}

func newStreamingChatTestServer() *httptest.Server {
	var callNum atomic.Int32
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			http.Error(w, "bad path", http.StatusNotFound)
			return
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		n := callNum.Add(1)
		if errMsg := validateStreamingChatRequest(n, req); errMsg != "" {
			http.Error(w, errMsg, http.StatusBadRequest)
			return
		}
		writeStreamingChatResponse(w, n)
	}))
}

func assertChatCall(t *testing.T, client *Client, label string, req ChatRequest, wantContent, wantThinking string) {
	t.Helper()
	res, err := client.Chat(context.Background(), req)
	if err != nil {
		t.Fatalf("%s failed: %v", label, err)
	}
	if res.Content != wantContent || res.Thinking != wantThinking {
		t.Fatalf("%s unexpected output: content=%q thinking=%q", label, res.Content, res.Thinking)
	}
}

func TestClientChatStreamingLeakStripAndReloadTracking(t *testing.T) {
	srv := newStreamingChatTestServer()
	defer srv.Close()

	profile := &ModelProfile{
		Name:   "qwen4:35b-a3b",
		NumCtx: 32768,
		Sampling: SamplingParams{
			Temperature: floatPtr(1),
			MinP:        floatPtr(0),
			TopK:        intPtr(20),
		},
	}
	client := NewClient(srv.URL, profile, "15m")

	assertChatCall(t, client, "call 1", ChatRequest{
		System: "sys",
		User:   "hello",
		Think:  ThinkBool(false),
	}, "Hello world", "step 1 step 2")

	assertChatCall(t, client, "call 2", ChatRequest{
		System: "sys",
		User:   "second",
		Think:  ThinkLevel("low"),
	}, "Final answer", "hidden thought")

	assertChatCall(t, client, "call 3", ChatRequest{
		User:       "json please",
		NumPredict: 128,
		Format:     json.RawMessage(`{"type":"object"}`),
	}, `{"ok":true}`, "")

	stats := client.Stats()
	if stats.Calls != 3 || stats.PromptTokens != 175 || stats.EvalTokens != 35 || stats.ModelReloads != 1 {
		t.Fatalf("unexpected RunStats: %+v", stats)
	}
	summary := stats.Summary()
	if !strings.Contains(summary, "3 calls | prompt=175 tok (2188 tok/s, 80ms) | gen=35 tok (35.0 tok/s)") || !strings.Contains(summary, "reloads=1") {
		t.Errorf("unexpected stats summary: %s", summary)
	}
}

func TestStripThinkBlocksCodeSafeAndOrphanClose(t *testing.T) {
	tests := []struct {
		name         string
		in           string
		wantContent  string
		wantLeaked   string
		wantStripped bool
	}{
		{
			name: "orphan closing tag after leaked chain of thought with stray backtick and quoted tags in final prose",
			in: "` / `</think>`), empty-content diagnosis.\n" +
				"- metadata.go: uses `/api/show` and `/api/tags`.\n\n" +
				"Drafting notes with `</think>` quoted.\n\n" +
				"Let me write final.</think>## Purpose & Responsibilities\n\n" +
				"Moves any `<think>...</think>` spans and checks `<think>` / `</think>` safely.",
			wantContent: "## Purpose & Responsibilities\n\n" +
				"Moves any `<think>...</think>` spans and checks `<think>` / `</think>` safely.",
			wantLeaked: "` / `\n" +
				"`), empty-content diagnosis.\n" +
				"- metadata.go: uses `/api/show` and `/api/tags`.\n\n" +
				"Drafting notes with `</think>` quoted.\n\n" +
				"Let me write final.",
			wantStripped: true,
		},
		{
			name:         "inline backtick tags only remain untouched",
			in:           "  Use `<think>` and `</think>` or `` `<think>...</think>` `` and ```</think>``` verbatim.  ",
			wantContent:  "  Use `<think>` and `</think>` or `` `<think>...</think>` `` and ```</think>``` verbatim.  ",
			wantLeaked:   "",
			wantStripped: false,
		},
		{
			name: "fenced code blocks protect literal think tags",
			in: "Before\n```go\nconst a = \"<think>\"\nconst b = \"</think>\"\n```\n" +
				"~~~xml\n<think>keep me</think>\n~~~\nAfter",
			wantContent: "Before\n```go\nconst a = \"<think>\"\nconst b = \"</think>\"\n```\n" +
				"~~~xml\n<think>keep me</think>\n~~~\nAfter",
			wantLeaked:   "",
			wantStripped: false,
		},
		{
			name:         "paired think block containing backtick-quoted closing tag",
			in:           "<think>Handle `</think>` carefully.</think>\nFinal prose mentioning `<think>`.",
			wantContent:  "Final prose mentioning `<think>`.",
			wantLeaked:   "Handle `</think>` carefully.",
			wantStripped: true,
		},
		{
			name:         "multiple paired think blocks",
			in:           "<think>first</think>Hello <think>second</think>world",
			wantContent:  "Hello world",
			wantLeaked:   "first\nsecond",
			wantStripped: true,
		},
		{
			name:         "unclosed think block routed to leaked",
			in:           "<think>ran out of budget",
			wantContent:  "",
			wantLeaked:   "ran out of budget",
			wantStripped: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotContent, gotLeaked, gotStripped := stripThinkBlocks(tc.in)
			if gotStripped != tc.wantStripped {
				t.Fatalf("stripped = %v, want %v", gotStripped, tc.wantStripped)
			}
			if gotContent != tc.wantContent {
				t.Fatalf("content mismatch:\ngot:  %q\nwant: %q", gotContent, tc.wantContent)
			}
			if gotLeaked != tc.wantLeaked {
				t.Fatalf("leaked mismatch:\ngot:  %q\nwant: %q", gotLeaked, tc.wantLeaked)
			}
		})
	}
}

func TestClientChatOrphanCloseTagMovesLeakedCoTToThinking(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintln(w, `{"message":{"role":"assistant","content":"","thinking":"part one"},"done":false}`)
		_, _ = fmt.Fprintln(w, `{"message":{"role":"assistant","content":"part two leaked.</think>## Clean Heading\nMentions `+"`<think>`"+` and `+"`</think>`"+`."},"done":true,"done_reason":"stop","prompt_eval_count":100,"prompt_eval_duration":50000000,"eval_count":20,"eval_duration":500000000}`)
	}))
	defer srv.Close()

	client := NewClient(srv.URL, &ModelProfile{Name: "qwen4:35b-a3b", NumCtx: 32768}, "")
	res, err := client.Chat(context.Background(), ChatRequest{User: "doc"})
	if err != nil {
		t.Fatalf("Chat failed: %v", err)
	}
	wantContent := "## Clean Heading\nMentions `<think>` and `</think>`."
	if res.Content != wantContent {
		t.Fatalf("content = %q, want %q", res.Content, wantContent)
	}
	wantThinking := "part one\npart two leaked."
	if res.Thinking != wantThinking {
		t.Fatalf("thinking = %q, want %q", res.Thinking, wantThinking)
	}
}

func TestClientChatLengthExhaustedThinkingError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintln(w, `{"message":{"role":"assistant","content":"","thinking":"long reasoning..."},"done":true,"done_reason":"length","eval_count":4096,"eval_duration":1000000000}`)
	}))
	defer srv.Close()

	client := NewClient(srv.URL, &ModelProfile{Name: "qwen4:35b-a3b", NumCtx: 8192}, "")
	_, err := client.Chat(context.Background(), ChatRequest{User: "hi", Think: ThinkLevel("high")})
	if err == nil || !strings.Contains(err.Error(), "done_reason=length") {
		t.Fatalf("expected length-exhausted error, got %v", err)
	}
}

func TestClientChatIdleTimeoutAndContextCancel(t *testing.T) {
	t.Run("idle timeout between chunks", func(t *testing.T) {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			flusher := w.(http.Flusher)
			_, _ = fmt.Fprintln(w, `{"message":{"role":"assistant","content":"hi"},"done":false}`)
			flusher.Flush()
			<-release
		}))
		defer func() {
			close(release)
			srv.Close()
		}()

		client := NewClient(srv.URL, &ModelProfile{Name: "m", NumCtx: 8192}, "")
		client.idleTimeout = 80 * time.Millisecond

		_, err := client.Chat(context.Background(), ChatRequest{User: "hi"})
		if err == nil || !strings.Contains(err.Error(), "idle timeout") {
			t.Fatalf("expected idle timeout error, got %v", err)
		}
	})

	t.Run("caller ctx cancel aborts promptly", func(t *testing.T) {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			flusher := w.(http.Flusher)
			_, _ = fmt.Fprintln(w, `{"message":{"role":"assistant","content":"hi"},"done":false}`)
			flusher.Flush()
			<-release
		}))
		defer func() {
			close(release)
			srv.Close()
		}()

		client := NewClient(srv.URL, &ModelProfile{Name: "m", NumCtx: 8192}, "")
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		defer cancel()

		_, err := client.Chat(ctx, ChatRequest{User: "hi"})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
	})
}
