package ollama

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultKeepAlive      = "10m"
	responseHeaderTimeout = 5 * time.Minute
	defaultIdleTimeout    = 2 * time.Minute
	reloadThreshold       = 500 * time.Millisecond
)

type ChatRequest struct {
	System     string
	User       string
	Think      *ThinkValue
	NumPredict int
	Format     json.RawMessage
}

type CallStats struct {
	PromptTokens       int
	EvalTokens         int
	LoadDuration       time.Duration
	PromptEvalDuration time.Duration
	EvalDuration       time.Duration
	DoneReason         string
}

type ChatResult struct {
	Content  string
	Thinking string
	Stats    CallStats
}

type RunStats struct {
	Calls                   int
	PromptTokens            int
	EvalTokens              int
	TotalLoadDuration       time.Duration
	TotalPromptEvalDuration time.Duration
	TotalEvalDuration       time.Duration
	ModelReloads            int
}

func (s RunStats) Summary() string {
	promptTokPerSec := 0.0
	if s.TotalPromptEvalDuration > 0 {
		promptTokPerSec = float64(s.PromptTokens) / s.TotalPromptEvalDuration.Seconds()
	}
	evalTokPerSec := 0.0
	if s.TotalEvalDuration > 0 {
		evalTokPerSec = float64(s.EvalTokens) / s.TotalEvalDuration.Seconds()
	}
	return fmt.Sprintf(
		"%d calls | prompt=%d tok (%.0f tok/s, %s) | gen=%d tok (%.1f tok/s) | load=%s | reloads=%d",
		s.Calls,
		s.PromptTokens,
		promptTokPerSec,
		s.TotalPromptEvalDuration.Round(time.Millisecond),
		s.EvalTokens,
		evalTokPerSec,
		s.TotalLoadDuration.Round(time.Millisecond),
		s.ModelReloads,
	)
}

type Client struct {
	baseURL     string
	profile     *ModelProfile
	keepAlive   string
	httpClient  *http.Client
	idleTimeout time.Duration

	mu    sync.Mutex
	stats RunStats
}

func NewClient(baseURL string, profile *ModelProfile, keepAlive string) *Client {
	if strings.TrimSpace(keepAlive) == "" {
		keepAlive = defaultKeepAlive
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = responseHeaderTimeout

	return &Client{
		baseURL:     strings.TrimRight(baseURL, "/"),
		profile:     profile,
		keepAlive:   keepAlive,
		httpClient:  &http.Client{Transport: transport},
		idleTimeout: defaultIdleTimeout,
	}
}

func (c *Client) Stats() RunStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

type chatMessage struct {
	Role     string `json:"role"`
	Content  string `json:"content"`
	Thinking string `json:"thinking,omitempty"`
}

type chatOptions struct {
	NumCtx          int      `json:"num_ctx"`
	NumPredict      int      `json:"num_predict,omitempty"`
	Temperature     *float64 `json:"temperature,omitempty"`
	TopP            *float64 `json:"top_p,omitempty"`
	TopK            *int     `json:"top_k,omitempty"`
	MinP            *float64 `json:"min_p,omitempty"`
	PresencePenalty *float64 `json:"presence_penalty,omitempty"`
	RepeatPenalty   *float64 `json:"repeat_penalty,omitempty"`
}

type chatPayload struct {
	Model     string          `json:"model"`
	Messages  []chatMessage   `json:"messages"`
	Stream    bool            `json:"stream"`
	KeepAlive string          `json:"keep_alive,omitempty"`
	Think     *ThinkValue     `json:"think,omitempty"`
	Format    json.RawMessage `json:"format,omitempty"`
	Options   chatOptions     `json:"options"`
}

type chatChunk struct {
	Message            chatMessage `json:"message"`
	Done               bool        `json:"done"`
	DoneReason         string      `json:"done_reason"`
	Error              string      `json:"error"`
	LoadDuration       int64       `json:"load_duration"`
	PromptEvalCount    int         `json:"prompt_eval_count"`
	PromptEvalDuration int64       `json:"prompt_eval_duration"`
	EvalCount          int         `json:"eval_count"`
	EvalDuration       int64       `json:"eval_duration"`
}

func (c *Client) Chat(ctx context.Context, req ChatRequest) (ChatResult, error) {
	messages := make([]chatMessage, 0, 2)
	if req.System != "" {
		messages = append(messages, chatMessage{Role: "system", Content: req.System})
	}
	messages = append(messages, chatMessage{Role: "user", Content: req.User})

	payload := chatPayload{
		Model:     c.profile.Name,
		Messages:  messages,
		Stream:    true,
		KeepAlive: c.keepAlive,
		Think:     req.Think,
		Format:    req.Format,
		Options: chatOptions{
			NumCtx:          c.profile.NumCtx,
			NumPredict:      req.NumPredict,
			Temperature:     c.profile.Sampling.Temperature,
			TopP:            c.profile.Sampling.TopP,
			TopK:            c.profile.Sampling.TopK,
			MinP:            c.profile.Sampling.MinP,
			PresencePenalty: c.profile.Sampling.PresencePenalty,
			RepeatPenalty:   c.profile.Sampling.RepeatPenalty,
		},
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return ChatResult{}, fmt.Errorf("marshal /api/chat request: %w", err)
	}

	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.baseURL+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return ChatResult{}, fmt.Errorf("create /api/chat request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return ChatResult{}, fmt.Errorf("ollama /api/chat request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return ChatResult{}, fmt.Errorf("ollama /api/chat returned status %d: %s", resp.StatusCode, readErrorBody(resp.Body))
	}

	var timedOut atomic.Bool
	idleTimer := time.AfterFunc(c.idleTimeout, func() {
		timedOut.Store(true)
		cancel()
	})
	defer idleTimer.Stop()

	dec := json.NewDecoder(resp.Body)
	var contentBuf, thinkingBuf strings.Builder
	var stats CallStats
	var done bool

	for {
		var chunk chatChunk
		err := dec.Decode(&chunk)
		if err != nil {
			if timedOut.Load() {
				return ChatResult{}, fmt.Errorf("ollama stream idle timeout after %s", c.idleTimeout)
			}
			if ctx.Err() != nil {
				return ChatResult{}, ctx.Err()
			}
			if errors.Is(err, io.EOF) {
				break
			}
			return ChatResult{}, fmt.Errorf("decode /api/chat stream chunk: %w", err)
		}
		idleTimer.Reset(c.idleTimeout)

		if chunk.Error != "" {
			return ChatResult{}, fmt.Errorf("ollama /api/chat error: %s", chunk.Error)
		}

		contentBuf.WriteString(chunk.Message.Content)
		thinkingBuf.WriteString(chunk.Message.Thinking)

		if chunk.Done {
			done = true
			stats = CallStats{
				PromptTokens:       chunk.PromptEvalCount,
				EvalTokens:         chunk.EvalCount,
				LoadDuration:       time.Duration(chunk.LoadDuration),
				PromptEvalDuration: time.Duration(chunk.PromptEvalDuration),
				EvalDuration:       time.Duration(chunk.EvalDuration),
				DoneReason:         chunk.DoneReason,
			}
			break
		}
	}

	if !done {
		return ChatResult{}, fmt.Errorf("ollama /api/chat stream ended unexpectedly without done signal")
	}

	c.recordStats(stats)

	content := contentBuf.String()
	thinking := thinkingBuf.String()
	if strings.Contains(content, "<think>") || strings.Contains(content, "</think>") {
		cleaned, leaked, stripped := stripThinkBlocks(content)
		if stripped {
			content = cleaned
			if leaked != "" {
				if thinking != "" {
					thinking += "\n" + leaked
				} else {
					thinking = leaked
				}
			}
		}
	}

	if strings.TrimSpace(content) == "" && stats.DoneReason == "length" {
		return ChatResult{}, fmt.Errorf(
			"ollama response exhausted context/output budget (done_reason=length, eval_tokens=%d, thinking_chars=%d) with empty content; increase num_ctx or lower reasoning effort",
			stats.EvalTokens,
			len(thinking),
		)
	}

	return ChatResult{
		Content:  content,
		Thinking: thinking,
		Stats:    stats,
	}, nil
}

func (c *Client) recordStats(stats CallStats) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.stats.Calls++
	c.stats.PromptTokens += stats.PromptTokens
	c.stats.EvalTokens += stats.EvalTokens
	c.stats.TotalLoadDuration += stats.LoadDuration
	c.stats.TotalPromptEvalDuration += stats.PromptEvalDuration
	c.stats.TotalEvalDuration += stats.EvalDuration
	if c.stats.Calls > 1 && stats.LoadDuration > reloadThreshold {
		c.stats.ModelReloads++
	}
}

func stripThinkBlocks(s string) (content, leaked string, stripped bool) {
	var contentBuf, leakedBuf, curThink strings.Builder
	inThink := false
	inFence := false
	var fenceChar byte
	fenceLen := 0
	atLineStart := true

	appendLeaked := func(text string) {
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			return
		}
		if leakedBuf.Len() > 0 {
			leakedBuf.WriteByte('\n')
		}
		leakedBuf.WriteString(trimmed)
	}

	writeTo := func(chunk string) {
		if inThink {
			curThink.WriteString(chunk)
		} else {
			contentBuf.WriteString(chunk)
		}
	}

	for i := 0; i < len(s); {
		if atLineStart {
			lineEnd := strings.IndexByte(s[i:], '\n')
			var line string
			if lineEnd == -1 {
				line = s[i:]
			} else {
				line = s[i : i+lineEnd+1]
			}
			trimmedLine := strings.TrimRight(line, "\r\n")

			if inFence {
				writeTo(line)
				if isFenceClose(trimmedLine, fenceChar, fenceLen) {
					inFence = false
				}
				i += len(line)
				continue
			}

			if ch, n, ok := matchFenceOpen(trimmedLine); ok {
				inFence = true
				fenceChar = ch
				fenceLen = n
				writeTo(line)
				i += len(line)
				continue
			}
		}

		if s[i] == '`' {
			tickLen := 0
			for i+tickLen < len(s) && s[i+tickLen] == '`' {
				tickLen++
			}
			if closeIdx := findClosingBackticks(s, i+tickLen, tickLen); closeIdx != -1 {
				spanEnd := closeIdx + tickLen
				writeTo(s[i:spanEnd])
				atLineStart = false
				i = spanEnd
				continue
			}
			writeTo(s[i : i+tickLen])
			atLineStart = false
			i += tickLen
			continue
		}

		if !inThink {
			if strings.HasPrefix(s[i:], "<think>") {
				inThink = true
				stripped = true
				atLineStart = false
				i += len("<think>")
				continue
			}
			if strings.HasPrefix(s[i:], "</think>") {
				stripped = true
				appendLeaked(contentBuf.String())
				contentBuf.Reset()
				atLineStart = false
				i += len("</think>")
				continue
			}
		} else if strings.HasPrefix(s[i:], "</think>") {
			inThink = false
			appendLeaked(curThink.String())
			curThink.Reset()
			atLineStart = false
			i += len("</think>")
			continue
		}

		ch := s[i]
		if inThink {
			curThink.WriteByte(ch)
		} else {
			contentBuf.WriteByte(ch)
		}
		atLineStart = ch == '\n'
		i++
	}

	if inThink {
		appendLeaked(curThink.String())
	}
	if !stripped {
		return s, "", false
	}
	return strings.TrimSpace(contentBuf.String()), strings.TrimSpace(leakedBuf.String()), true
}

func findClosingBackticks(s string, start, tickLen int) int {
	for j := start; j < len(s); {
		if s[j] == '\n' && isBlankLineAfter(s, j+1) {
			return -1
		}
		if s[j] == '`' {
			run := 0
			for j+run < len(s) && s[j+run] == '`' {
				run++
			}
			if run == tickLen {
				return j
			}
			j += run
			continue
		}
		j++
	}
	return -1
}

func isBlankLineAfter(s string, pos int) bool {
	for pos < len(s) {
		switch s[pos] {
		case ' ', '\t', '\r':
			pos++
		case '\n':
			return true
		default:
			return false
		}
	}
	return false
}

func matchFenceOpen(line string) (byte, int, bool) {
	i := skipIndent(line)
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return 0, 0, false
	}
	ch := line[i]
	n := 0
	for i+n < len(line) && line[i+n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.IndexByte(line[i+n:], '`') != -1 {
		return 0, 0, false
	}
	return ch, n, true
}

func isFenceClose(line string, ch byte, minLen int) bool {
	i := skipIndent(line)
	n := 0
	for i+n < len(line) && line[i+n] == ch {
		n++
	}
	if n < minLen {
		return false
	}
	return strings.TrimSpace(line[i+n:]) == ""
}

func skipIndent(line string) int {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	return i
}
