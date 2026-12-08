package suite

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"

	"github.com/w512/gridwatch/internal/client"
	"github.com/w512/gridwatch/internal/prompt"
	"github.com/w512/gridwatch/internal/report"
)

const (
	cacheAnswer = 64
	// A follow-up question and the chat template around one turn, rounded up.
	cacheTurnTokens = 60
)

var followUps = []string{
	"Name one component mentioned in the notes.",
	"What happens to it, according to the notes?",
	"Name a second component and what it does.",
	"Which of the two would you check first after an outage, and why?",
}

// Cache holds a conversation that starts with a long prompt and continues with
// short turns, to see whether the server reuses the history it has already
// read. A point is a turn; a repetition is a whole conversation.
func Cache(tokens, turns int) Test {
	values := make([]int, turns)
	for i := range values {
		values[i] = i + 1
	}
	return Test{
		ID: "cache", Title: fmt.Sprintf("Conversation cache, %s prompt", tokensLabel(tokens)), Points: values,
		// Later turns are cheap if the cache works.
		Weight: func(turn int) float64 {
			if turn == 1 {
				return float64(tokens + decodeCost*cacheAnswer)
			}
			return float64(cacheTurnTokens + decodeCost*cacheAnswer)
		},
		run: func(ctx context.Context, e *Env, out *report.Test, turns []int) {
			e.conversations(ctx, out, tokens, turns)
		},
	}
}

func (e *Env) conversations(ctx context.Context, out *report.Test, tokens int, turns []int) {
	var history []client.Message
	var previousPrompt int
	var firstTTFT float64
	e.sequences(ctx, out, turns, func(turn int) string { return fmt.Sprintf("turn %d", turn) },
		e.fits(tokens+len(turns)*(cacheAnswer+cacheTurnTokens), 0),
		func(ctx context.Context, i, rep int, label string) (report.Sample, error) {
			user := prompt.Build(e.Calibration, tokens, rand.Uint64(), seed("cache", tokens, rep), prompt.ShortAnswer)
			if i == 0 {
				history = nil
			} else {
				user = followUps[(i-1)%len(followUps)]
			}
			res, err := e.chat(ctx, client.Request{History: history, User: user, MaxTokens: cacheAnswer},
				e.progress(out.ID, label, rep))
			if err != nil {
				return report.Sample{}, err
			}
			history = append(history,
				client.Message{Role: "user", Content: user},
				client.Message{Role: "assistant", Content: res.Content})

			s := Measure(res, cacheAnswer, false)
			s.DecodeTPS, s.ServerDecodeTPS = 0, 0 // too few tokens to mean anything
			if i == 0 {
				firstTTFT = s.TTFTms
			} else {
				judgeReuse(&s, previousPrompt, firstTTFT, "history was read again")
			}
			previousPrompt = s.PromptTokens
			return s, nil
		})
}

// judgeReuse flags a request that should reuse an earlier one by what the server says it took from the cache
// and, because not every server says, by how long the turn took.
func judgeReuse(s *report.Sample, previousPrompt int, firstTTFT float64, miss string) {
	// Reuse is the point here, and a prefill rate over a few new tokens (or
	// over cached ones the server did not mention) would be meaningless.
	s.Flags = slices.DeleteFunc(s.Flags, func(f string) bool { return f == flagCached })
	s.PrefillTPS, s.ServerPrefillTPS = 0, 0
	switch {
	case previousPrompt > 0 && s.CachedTokens >= previousPrompt/2:
	case s.TTFTms < firstTTFT/2:
		s.Flags = append(s.Flags, "server reports no reuse, but the turn was much faster than the first")
	default:
		s.Flags = append(s.Flags, miss)
	}
}
