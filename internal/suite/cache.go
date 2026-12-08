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
	for _, turn := range turns {
		out.Points = append(out.Points, &report.Point{Label: fmt.Sprintf("turn %d", turn), Value: turn})
	}
	reported := make([]bool, len(turns))
	done := func(i int) {
		reported[i] = true
		e.Emit(Event{Kind: PointDone, Test: out.ID, Point: out.Points[i].Label, Result: clone(out.Points[i])})
		e.Changed()
	}
	// stop closes the points that are still open when the test ends early.
	stop := func(reason string) {
		for i, p := range out.Points {
			if len(p.Samples) == 0 && p.Error == "" {
				p.Skipped = reason
			}
			if !reported[i] {
				done(i)
			}
		}
	}
	if !e.fits(tokens+len(turns)*(cacheAnswer+cacheTurnTokens), 0) {
		stop(fmt.Sprintf("does not fit the %d token context", e.Context))
		return
	}

	for rep := 1; rep <= e.Repeat; rep++ {
		var history []client.Message
		var previousPrompt int
		var firstTTFT float64
		for i, p := range out.Points {
			if e.Wait(ctx) != nil {
				stop("stopped before it was measured")
				return
			}
			user := prompt.Build(e.Calibration, tokens, rand.Uint64(), seed("cache", tokens, rep), prompt.ShortAnswer)
			if i > 0 {
				user = followUps[(i-1)%len(followUps)]
			}
			e.Emit(Event{Kind: SampleStarted, Test: out.ID, Point: p.Label, Rep: rep, Reps: e.Repeat})
			res, err := e.chat(ctx, client.Request{History: history, User: user, MaxTokens: cacheAnswer},
				e.progress(out.ID, p.Label, rep))
			if ctx.Err() != nil {
				stop("stopped before it was measured")
				return
			}
			if client.IsContextOverflow(err) {
				stop("server refused the prompt as too long")
				return
			}
			if err != nil {
				p.Error = err.Error()
				e.Emit(Event{Kind: Message, Test: out.ID, Text: p.Label + ": " + p.Error})
				stop("an earlier turn failed")
				return
			}
			history = append(history,
				client.Message{Role: "user", Content: user},
				client.Message{Role: "assistant", Content: res.Content})

			s := Measure(res, cacheAnswer, false)
			s.DecodeTPS, s.ServerDecodeTPS = 0, 0 // too few tokens to mean anything
			if i == 0 {
				firstTTFT = s.TTFTms
			} else {
				judgeReuse(&s, previousPrompt, firstTTFT)
			}
			previousPrompt = s.PromptTokens
			p.Samples = append(p.Samples, s)
			p.Summarise()
			e.Emit(Event{Kind: SampleDone, Test: out.ID, Point: p.Label, Rep: rep, Reps: e.Repeat, Sample: &s})
			e.Changed()
			if rep == e.Repeat {
				done(i)
			}
			sleep(ctx, e.Pause)
		}
	}
}

// judgeReuse flags a later turn by what the server says it took from the cache
// and, because not every server says, by how long the turn took.
func judgeReuse(s *report.Sample, previousPrompt int, firstTTFT float64) {
	// Reuse is the point here, and a prefill rate over a few new tokens (or
	// over cached ones the server did not mention) would be meaningless.
	s.Flags = slices.DeleteFunc(s.Flags, func(f string) bool { return f == flagCached })
	s.PrefillTPS, s.ServerPrefillTPS = 0, 0
	switch {
	case previousPrompt > 0 && s.CachedTokens >= previousPrompt/2:
	case s.TTFTms < firstTTFT/2:
		s.Flags = append(s.Flags, "server reports no reuse, but the turn was much faster than the first")
	default:
		s.Flags = append(s.Flags, "history was read again")
	}
}
