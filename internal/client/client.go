// Package client is a small OpenAI-compatible client that timestamps every
// streamed chunk. It is deliberately not an SDK: measurements need the raw
// stream and server-specific fields such as llama.cpp's "timings".
package client

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ClassHeader tells GridCore how urgent a request is.
const ClassHeader = "X-GridCore-Class"

// Options configures a Client.
type Options struct {
	BaseURL  string // e.g. http://host:8080/v1
	APIKey   string
	Model    string            // empty: omit from requests
	Pin      string            // SHA-256 certificate fingerprint
	Insecure bool              // skip TLS verification (recorded in reports)
	Headers  map[string]string // extra request headers
}

// Client talks to one server.
type Client struct {
	opts Options
	base string
	http *http.Client
}

// New validates the options and builds a client.
func New(o Options) (*Client, error) {
	u, err := url.Parse(o.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("base URL must be http(s)://host…, got %q", o.BaseURL)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DisableCompression = true // compression would buffer the stream
	tr.MaxIdleConnsPerHost = 16
	switch {
	case o.Pin != "":
		if u.Scheme != "https" {
			return nil, errors.New("a TLS pin needs an https URL")
		}
		pin, err := ParsePin(o.Pin)
		if err != nil {
			return nil, err
		}
		tr.TLSClientConfig = pinnedTLS(pin)
		tr.Proxy = nil
	case o.Insecure:
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	return &Client{
		opts: o,
		base: strings.TrimRight(o.BaseURL, "/"),
		http: &http.Client{
			Transport:     tr,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// Model returns the configured model id.
func (c *Client) Model() string { return c.opts.Model }

// SafeURL is the base URL without credentials or query, for reports.
func (c *Client) SafeURL() string {
	u, err := url.Parse(c.base)
	if err != nil {
		return ""
	}
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	return u.String()
}

func (c *Client) redact(s string) string {
	if c.opts.APIKey != "" {
		s = strings.ReplaceAll(s, c.opts.APIKey, "[api key]")
	}
	return s
}

// HTTPError is a non-2xx response.
type HTTPError struct {
	Status int
	Body   string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Status, e.Body) }

// IsContextOverflow reports whether the server refused a prompt as too long.
func IsContextOverflow(err error) bool {
	var he *HTTPError
	if !errors.As(err, &he) {
		return false
	}
	if he.Status == http.StatusRequestEntityTooLarge {
		return true
	}
	body := strings.ToLower(he.Body)
	return he.Status == http.StatusBadRequest &&
		(strings.Contains(body, "context") || strings.Contains(body, "too long") || strings.Contains(body, "too many tokens"))
}

func (c *Client) do(ctx context.Context, method, u string, body []byte, class string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		// Servers close idle connections, sometimes just as the next request
		// goes out. This empty entry is not sent; it lets net/http repeat a
		// request on a fresh connection when a reused one answered nothing.
		req.Header["Idempotency-Key"] = nil
	}
	if c.opts.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.opts.APIKey)
	}
	for k, v := range c.opts.Headers {
		req.Header.Set(k, v)
	}
	if class != "" {
		req.Header.Set(ClassHeader, class)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, errors.New(c.redact(err.Error()))
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, &HTTPError{Status: resp.StatusCode, Body: c.redact(strings.TrimSpace(string(b)))}
	}
	return resp, nil
}

func (c *Client) getJSON(ctx context.Context, u string, v any) error {
	resp, err := c.do(ctx, http.MethodGet, u, nil, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(v)
}

// Models lists model ids.
func (c *Client) Models(ctx context.Context) ([]string, error) {
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := c.getJSON(ctx, c.base+"/models", &out); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(out.Data))
	for _, m := range out.Data {
		ids = append(ids, m.ID)
	}
	return ids, nil
}

// Props is the part of llama-server's /props that matters for a run.
type Props struct {
	ContextPerSlot int    `json:"context_per_slot,omitempty"`
	Slots          int    `json:"slots,omitempty"`
	Model          string `json:"model,omitempty"`
	Build          string `json:"build,omitempty"`
}

// Props reads llama-server's /props, which lives next to /v1. Other servers
// answer with an error.
func (c *Client) Props(ctx context.Context) (Props, error) {
	var out struct {
		Default struct {
			NCtx int `json:"n_ctx"`
		} `json:"default_generation_settings"`
		TotalSlots int    `json:"total_slots"`
		ModelPath  string `json:"model_path"`
		BuildInfo  string `json:"build_info"`
	}
	if err := c.getJSON(ctx, strings.TrimSuffix(c.base, "/v1")+"/props", &out); err != nil {
		return Props{}, err
	}
	model := out.ModelPath
	if i := strings.LastIndexAny(model, `/\`); i >= 0 {
		model = model[i+1:]
	}
	return Props{ContextPerSlot: out.Default.NCtx, Slots: out.TotalSlots, Model: model, Build: out.BuildInfo}, nil
}

// Message is an earlier turn of a conversation.
type Message struct {
	Role       string        `json:"role"`
	Content    string        `json:"content"`
	ToolCalls  []HistoryCall `json:"tool_calls,omitempty"`   // of an assistant
	ToolCallID string        `json:"tool_call_id,omitempty"` // of a tool result
}

// HistoryCall is a tool call the assistant made earlier.
type HistoryCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"` // "function"
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// Tool is a function offered to the model.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// ToolCall is a function the model asked for.
type ToolCall struct {
	Name      string
	Arguments string // as sent: possibly not valid JSON
}

// Request is one chat completion.
type Request struct {
	System    string
	History   []Message // between the system prompt and User
	User      string
	MaxTokens int
	Tools     []Tool
	Images    []string // data URLs, shown to the model before User's text
	Preamble  string   // text before the images
	Class     string   // GridCore request class; overrides the client's
	// NoThinking asks a reasoning model to answer right away. It sets a chat
	// template argument that servers and templates are free to ignore.
	NoThinking bool
}

// Usage is the token accounting reported by the server.
type Usage struct {
	PromptTokens     int
	CompletionTokens int
	CachedTokens     int
}

// ServerTimings is llama.cpp's "timings" object.
type ServerTimings struct {
	CacheN             int     `json:"cache_n"`
	PromptN            int     `json:"prompt_n"`
	PromptPerSecond    float64 `json:"prompt_per_second"`
	PredictedN         int     `json:"predicted_n"`
	PredictedPerSecond float64 `json:"predicted_per_second"`
	DraftN             int     `json:"draft_n"`
	DraftAccepted      int     `json:"draft_n_accepted"`
}

// Result is one finished completion with its timeline. Durations are measured
// from the moment the request was sent.
type Result struct {
	Start        time.Time // when the request was sent
	Model        string
	FinishReason string
	Content      string
	Reasoning    string
	ToolCalls    []ToolCall
	LastToolCall time.Duration // last piece of a tool call; zero if none

	FirstToken   time.Duration // first reasoning or content text
	FirstContent time.Duration // first content text; zero if none
	LastToken    time.Duration
	Total        time.Duration
	TokenTimes   []time.Duration // arrival of every chunk that carried text
	// ContentChunks counts the chunks among them that carried content.
	ContentChunks int

	Usage   *Usage
	Timings *ServerTimings
}

// Progress is called for every chunk that carries text, with the number of
// such chunks so far. It must return quickly: it runs on the reading goroutine.
type Progress func(chunks int, elapsed time.Duration)

type chunk struct {
	Model   string `json:"model"`
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			Reasoning        string `json:"reasoning"`
			ReasoningContent string `json:"reasoning_content"`
			ToolCalls        []struct {
				Index    int `json:"index"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens        int `json:"prompt_tokens"`
		CompletionTokens    int `json:"completion_tokens"`
		PromptTokensDetails struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
	Timings *ServerTimings  `json:"timings"`
	Error   json.RawMessage `json:"error"`
}

// Chat streams one completion.
func (c *Client) Chat(ctx context.Context, r Request, progress Progress) (*Result, error) {
	messages := []any{}
	if r.System != "" {
		messages = append(messages, Message{Role: "system", Content: r.System})
	}
	for _, m := range r.History {
		messages = append(messages, m)
	}
	switch {
	case len(r.Images) == 0:
		// Without a user message the history ends the request, as when an
		// agent sends a tool result.
		if text := r.Preamble + r.User; text != "" {
			messages = append(messages, Message{Role: "user", Content: text})
		}
	default:
		var parts []map[string]any
		if r.Preamble != "" {
			parts = append(parts, map[string]any{"type": "text", "text": r.Preamble})
		}
		for _, u := range r.Images {
			parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": u}})
		}
		parts = append(parts, map[string]any{"type": "text", "text": r.User})
		messages = append(messages, map[string]any{"role": "user", "content": parts})
	}
	body := map[string]any{
		"messages":       messages,
		"max_tokens":     r.MaxTokens,
		"temperature":    0,
		"seed":           1,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
	}
	if c.opts.Model != "" {
		body["model"] = c.opts.Model
	}
	if len(r.Tools) > 0 {
		tools := make([]map[string]any, len(r.Tools))
		for i, t := range r.Tools {
			tools[i] = map[string]any{"type": "function", "function": t}
		}
		body["tools"] = tools
	}
	if r.NoThinking {
		body["chat_template_kwargs"] = map[string]any{"enable_thinking": false}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	start := time.Now()
	resp, err := c.do(ctx, http.MethodPost, c.base+"/chat/completions", raw, r.Class)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	res := &Result{Start: start}
	var content, reasoning strings.Builder
	done := false
	br := bufio.NewReader(resp.Body)
	for !done {
		line, readErr := br.ReadBytes('\n')
		at := time.Since(start)
		if data, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:")); ok {
			data = bytes.TrimSpace(data)
			if string(data) == "[DONE]" {
				done = true
			} else {
				var ch chunk
				if err := json.Unmarshal(data, &ch); err != nil {
					return nil, fmt.Errorf("bad stream chunk: %w", err)
				}
				if len(ch.Error) > 0 && string(ch.Error) != "null" {
					return nil, fmt.Errorf("server error in stream: %s", c.redact(string(ch.Error)))
				}
				if ch.Model != "" {
					res.Model = ch.Model
				}
				if ch.Usage != nil {
					res.Usage = &Usage{
						PromptTokens:     ch.Usage.PromptTokens,
						CompletionTokens: ch.Usage.CompletionTokens,
						CachedTokens:     ch.Usage.PromptTokensDetails.CachedTokens,
					}
				}
				if ch.Timings != nil {
					res.Timings = ch.Timings
				}
				for _, choice := range ch.Choices {
					if choice.FinishReason != "" {
						res.FinishReason = choice.FinishReason
					}
					think := choice.Delta.ReasoningContent + choice.Delta.Reasoning
					text := choice.Delta.Content
					calls := choice.Delta.ToolCalls
					if think == "" && text == "" && len(calls) == 0 {
						continue
					}
					for _, call := range calls {
						if call.Index < 0 || call.Index > 255 {
							return nil, fmt.Errorf("bad tool call index %d", call.Index)
						}
						for len(res.ToolCalls) <= call.Index {
							res.ToolCalls = append(res.ToolCalls, ToolCall{})
						}
						res.ToolCalls[call.Index].Name += call.Function.Name
						res.ToolCalls[call.Index].Arguments += call.Function.Arguments
						res.LastToolCall = at
					}
					content.WriteString(text)
					if text != "" {
						res.ContentChunks++
					}
					reasoning.WriteString(think)
					if len(res.TokenTimes) == 0 {
						res.FirstToken = at
					}
					if text != "" && res.FirstContent == 0 {
						res.FirstContent = at
					}
					res.LastToken = at
					res.TokenTimes = append(res.TokenTimes, at)
					if progress != nil {
						progress(len(res.TokenTimes), at)
					}
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, errors.New(c.redact(readErr.Error()))
		}
	}
	if !done && res.FinishReason == "" {
		return nil, errors.New("stream ended before the completion finished")
	}
	res.Total = time.Since(start)
	res.Content, res.Reasoning = content.String(), reasoning.String()
	return res, nil
}
