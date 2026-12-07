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
	thinkOpenTag          = "<think>"
	thinkCloseTag         = "</think>"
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
	body, err := c.buildChatBody(req)
	if err != nil {
		return ChatResult{}, err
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

	content, thinking, stats, err := c.readChatStream(ctx, cancel, resp.Body)
	if err != nil {
		return ChatResult{}, err
	}

	c.recordStats(stats)
	content, thinking = mergeLeakedThinking(content, thinking)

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

func (c *Client) buildChatBody(req ChatRequest) ([]byte, error) {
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
		return nil, fmt.Errorf("marshal /api/chat request: %w", err)
	}
	return body, nil
}

func (c *Client) readChatStream(ctx context.Context, cancel context.CancelFunc, body io.Reader) (string, string, CallStats, error) {
	var timedOut atomic.Bool
	idleTimer := time.AfterFunc(c.idleTimeout, func() {
		timedOut.Store(true)
		cancel()
	})
	defer idleTimer.Stop()

	dec := json.NewDecoder(body)
	var contentBuf, thinkingBuf strings.Builder

	for {
		var chunk chatChunk
		if err := dec.Decode(&chunk); err != nil {
			return "", "", CallStats{}, c.classifyStreamError(ctx, &timedOut, err)
		}
		idleTimer.Reset(c.idleTimeout)

		if chunk.Error != "" {
			return "", "", CallStats{}, fmt.Errorf("ollama /api/chat error: %s", chunk.Error)
		}

		contentBuf.WriteString(chunk.Message.Content)
		thinkingBuf.WriteString(chunk.Message.Thinking)

		if chunk.Done {
			return contentBuf.String(), thinkingBuf.String(), chunkCallStats(chunk), nil
		}
	}
}

func (c *Client) classifyStreamError(ctx context.Context, timedOut *atomic.Bool, err error) error {
	if timedOut.Load() {
		return fmt.Errorf("ollama stream idle timeout after %s", c.idleTimeout)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, io.EOF) {
		return fmt.Errorf("ollama /api/chat stream ended unexpectedly without done signal")
	}
	return fmt.Errorf("decode /api/chat stream chunk: %w", err)
}

func chunkCallStats(chunk chatChunk) CallStats {
	return CallStats{
		PromptTokens:       chunk.PromptEvalCount,
		EvalTokens:         chunk.EvalCount,
		LoadDuration:       time.Duration(chunk.LoadDuration),
		PromptEvalDuration: time.Duration(chunk.PromptEvalDuration),
		EvalDuration:       time.Duration(chunk.EvalDuration),
		DoneReason:         chunk.DoneReason,
	}
}

func mergeLeakedThinking(content, thinking string) (string, string) {
	if !strings.Contains(content, thinkOpenTag) && !strings.Contains(content, thinkCloseTag) {
		return content, thinking
	}
	cleaned, leaked, stripped := stripThinkBlocks(content)
	if !stripped {
		return content, thinking
	}
	if leaked == "" {
		return cleaned, thinking
	}
	if thinking == "" {
		return cleaned, leaked
	}
	return cleaned, thinking + "\n" + leaked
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

type thinkScanner struct {
	src         string
	pos         int
	inThink     bool
	inFence     bool
	fenceChar   byte
	fenceLen    int
	atLineStart bool
	stripped    bool
	contentBuf  strings.Builder
	leakedBuf   strings.Builder
	curThink    strings.Builder
}

func stripThinkBlocks(s string) (content, leaked string, stripped bool) {
	sc := thinkScanner{src: s, atLineStart: true}
	for sc.pos < len(sc.src) {
		if sc.atLineStart && sc.consumeFenceLine() {
			continue
		}
		if sc.src[sc.pos] == '`' {
			sc.consumeBackticks()
			continue
		}
		if sc.consumeThinkTag() {
			continue
		}
		sc.consumeByte()
	}

	if sc.inThink {
		sc.appendLeaked(sc.curThink.String())
	}
	if !sc.stripped {
		return s, "", false
	}
	return strings.TrimSpace(sc.contentBuf.String()), strings.TrimSpace(sc.leakedBuf.String()), true
}

func (sc *thinkScanner) appendLeaked(text string) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return
	}
	if sc.leakedBuf.Len() > 0 {
		sc.leakedBuf.WriteByte('\n')
	}
	sc.leakedBuf.WriteString(trimmed)
}

func (sc *thinkScanner) write(chunk string) {
	if sc.inThink {
		sc.curThink.WriteString(chunk)
	} else {
		sc.contentBuf.WriteString(chunk)
	}
}

func (sc *thinkScanner) consumeFenceLine() bool {
	line := currentLine(sc.src[sc.pos:])
	trimmedLine := strings.TrimRight(line, "\r\n")

	if sc.inFence {
		sc.write(line)
		if isFenceClose(trimmedLine, sc.fenceChar, sc.fenceLen) {
			sc.inFence = false
		}
		sc.pos += len(line)
		return true
	}

	if ch, n, ok := matchFenceOpen(trimmedLine); ok {
		sc.inFence = true
		sc.fenceChar = ch
		sc.fenceLen = n
		sc.write(line)
		sc.pos += len(line)
		return true
	}
	return false
}

func (sc *thinkScanner) consumeBackticks() {
	tickLen := countByteRun(sc.src, sc.pos, '`')
	end := sc.pos + tickLen
	if closeIdx := findClosingBackticks(sc.src, end, tickLen); closeIdx != -1 {
		end = closeIdx + tickLen
	}
	sc.write(sc.src[sc.pos:end])
	sc.atLineStart = false
	sc.pos = end
}

func (sc *thinkScanner) consumeThinkTag() bool {
	rest := sc.src[sc.pos:]
	if sc.inThink {
		if !strings.HasPrefix(rest, thinkCloseTag) {
			return false
		}
		sc.inThink = false
		sc.appendLeaked(sc.curThink.String())
		sc.curThink.Reset()
		sc.atLineStart = false
		sc.pos += len(thinkCloseTag)
		return true
	}
	if strings.HasPrefix(rest, thinkOpenTag) {
		sc.inThink = true
		sc.stripped = true
		sc.atLineStart = false
		sc.pos += len(thinkOpenTag)
		return true
	}
	if strings.HasPrefix(rest, thinkCloseTag) {
		sc.stripped = true
		sc.appendLeaked(sc.contentBuf.String())
		sc.contentBuf.Reset()
		sc.atLineStart = false
		sc.pos += len(thinkCloseTag)
		return true
	}
	return false
}

func (sc *thinkScanner) consumeByte() {
	ch := sc.src[sc.pos]
	if sc.inThink {
		sc.curThink.WriteByte(ch)
	} else {
		sc.contentBuf.WriteByte(ch)
	}
	sc.atLineStart = ch == '\n'
	sc.pos++
}

func currentLine(s string) string {
	if idx := strings.IndexByte(s, '\n'); idx != -1 {
		return s[:idx+1]
	}
	return s
}

func countByteRun(s string, pos int, ch byte) int {
	n := 0
	for pos+n < len(s) && s[pos+n] == ch {
		n++
	}
	return n
}

func findClosingBackticks(s string, start, tickLen int) int {
	for j := start; j < len(s); {
		if s[j] == '\n' && isBlankLineAfter(s, j+1) {
			return -1
		}
		if s[j] != '`' {
			j++
			continue
		}
		run := countByteRun(s, j, '`')
		if run == tickLen {
			return j
		}
		j += run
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
	n := countByteRun(line, i, ch)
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
	n := countByteRun(line, i, ch)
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
