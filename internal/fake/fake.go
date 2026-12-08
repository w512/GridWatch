// Package fake is an OpenAI-compatible server with controllable timing, for
// tests and for trying the interface without a model.
package fake

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Server answers like a llama-server whose speed you choose. A token is four
// characters of prompt.
type Server struct {
	APIKey        string
	PrefillTPS    float64 // 0: instant
	DecodeTPS     float64 // 0: instant
	TokensInChunk int     // like speculative decoding; default 1
	Context       int     // 0: unlimited
	Slots         int     // parallel requests; 0: unlimited
	NoUsage       bool
	NoTimings     bool
	Cache         bool // reuse the common prefix with an earlier conversation
	HideCached    bool // do so without saying how much
	Remember      int  // conversations kept for reuse; default 8
	NoVision      bool // refuse images
	Reasoning     int  // tokens of reasoning before the answer
	ObeysNoThink  bool // no reasoning when the request asks for none
	Strict        bool // reject chat_template_kwargs
	BadToolArgs   bool // answer tool requests with broken JSON
	DraftAccept   int  // percent of drafted tokens kept; 0: no drafts reported

	sem chan struct{}

	mu   sync.Mutex
	seen []string // recent conversations, newest last
}

// reuse returns how many leading characters of conversation were seen before
// and remembers it together with the reply.
func (s *Server) reuse(conversation, reply string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	keep := s.Remember
	if keep == 0 {
		keep = 8
	}
	best, from := 0, -1
	for i, old := range s.seen {
		n := 0
		for n < len(old) && n < len(conversation) && old[n] == conversation[n] {
			n++
		}
		if n > best {
			best, from = n, i
		}
	}
	// A continued conversation replaces its older self.
	if from >= 0 && best*2 > len(s.seen[from]) {
		s.seen = slices.Delete(s.seen, from, from+1)
	}
	s.seen = append(s.seen, conversation+reply)
	if len(s.seen) > keep {
		s.seen = s.seen[1:]
	}
	return best
}

// Handler serves /v1/models, /v1/chat/completions and /props.
func (s *Server) Handler() http.Handler {
	if s.Slots > 0 {
		s.sem = make(chan struct{}, s.Slots)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"fake-model"}]}`)
	})
	mux.HandleFunc("GET /props", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"default_generation_settings":{"n_ctx":%d},"total_slots":%d,"model_path":"/models/fake-model.gguf"}`, s.Context, s.Slots)
	})
	mux.HandleFunc("POST /v1/chat/completions", s.chat)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.APIKey != "" && r.Header.Get("Authorization") != "Bearer "+s.APIKey {
			// Echoes the header, as careless servers do.
			http.Error(w, "bad key: "+r.Header.Get("Authorization"), http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Messages  []struct{ Content json.RawMessage }
		MaxTokens int `json:"max_tokens"`
		Tools     []json.RawMessage
		Kwargs    *struct {
			EnableThinking *bool `json:"enable_thinking"`
		} `json:"chat_template_kwargs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.Kwargs != nil && s.Strict {
		http.Error(w, `{"error":{"message":"unknown field chat_template_kwargs"}}`, http.StatusBadRequest)
		return
	}
	thinking := s.Reasoning
	if s.ObeysNoThink && req.Kwargs != nil && req.Kwargs.EnableThinking != nil && !*req.Kwargs.EnableThinking {
		thinking = 0
	}
	chars := 0
	var conversation strings.Builder
	images := 0
	for _, t := range req.Tools { // templates put them before the messages
		chars += len(t)
		conversation.Write(t)
	}
	for _, m := range req.Messages {
		var text string
		if json.Unmarshal(m.Content, &text) != nil {
			var parts []struct{ Type, Text string }
			_ = json.Unmarshal(m.Content, &parts)
			for _, p := range parts {
				text += p.Text
				if p.Type == "image_url" {
					images++
				}
			}
		}
		chars += len(text)
		conversation.WriteString(text)
	}
	if images > 0 && s.NoVision {
		http.Error(w, `{"error":{"message":"image input is not supported"}}`, http.StatusInternalServerError)
		return
	}
	prompt := chars/4 + 8 + 256*images
	if s.Context > 0 && prompt > s.Context {
		http.Error(w, `{"error":{"message":"request exceeds the available context size"}}`, http.StatusBadRequest)
		return
	}
	if s.sem != nil {
		select {
		case s.sem <- struct{}{}:
			defer func() { <-s.sem }()
		case <-r.Context().Done():
			return
		}
	}
	wait := func(tokens int, tps float64) bool {
		if tps <= 0 {
			return r.Context().Err() == nil
		}
		select {
		case <-time.After(time.Duration(float64(tokens) / tps * float64(time.Second))):
			return true
		case <-r.Context().Done():
			return false
		}
	}
	cached := 0
	if s.Cache {
		cached = s.reuse(conversation.String(), strings.Repeat("word ", req.MaxTokens)) / 4
	}
	said := cached
	if s.HideCached {
		said = 0
	}
	w.Header().Set("Content-Type", "text/event-stream")
	flush := w.(http.Flusher)
	send := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", b)
		flush.Flush()
	}
	flush.Flush()
	if !wait(prompt-cached, s.PrefillTPS) {
		return
	}
	step := max(1, s.TokensInChunk)
	text := req.MaxTokens
	if len(req.Tools) > 0 {
		text = 0
		// One call of read_file, its arguments split over two chunks.
		second := `"main.go"}`
		if s.BadToolArgs {
			second = `main.go`
		}
		for _, f := range []map[string]any{{"name": "read_file", "arguments": `{"path":`}, {"arguments": second}} {
			send(map[string]any{"model": "fake-model", "choices": []any{map[string]any{"delta": map[string]any{
				"tool_calls": []any{map[string]any{"index": 0, "function": f}}}}}})
		}
	}
	for range min(thinking, text) {
		send(map[string]any{"model": "fake-model", "choices": []any{map[string]any{"delta": map[string]any{"reasoning_content": "hmm "}}}})
		text--
	}
	for sent := 0; sent < text; {
		n := min(step, text-sent)
		if sent > 0 && !wait(n, s.DecodeTPS) {
			return
		}
		sent += n
		send(map[string]any{"model": "fake-model", "choices": []any{map[string]any{"delta": map[string]any{"content": strings.Repeat("word ", n)}}}})
	}
	send(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{}, "finish_reason": "length"}}})
	last := map[string]any{"choices": []any{}}
	if !s.NoUsage {
		last["usage"] = map[string]any{"prompt_tokens": prompt, "completion_tokens": req.MaxTokens,
			"prompt_tokens_details": map[string]any{"cached_tokens": said}}
	}
	if !s.NoTimings {
		timings := map[string]any{"cache_n": said, "prompt_n": prompt - said, "prompt_per_second": s.PrefillTPS, "predicted_n": req.MaxTokens, "predicted_per_second": s.DecodeTPS}
		if s.DraftAccept > 0 {
			timings["draft_n"], timings["draft_n_accepted"] = req.MaxTokens, req.MaxTokens*s.DraftAccept/100
		}
		last["timings"] = timings
	}
	send(last)
	fmt.Fprint(w, "data: [DONE]\n\n")
	flush.Flush()
}
