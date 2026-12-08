package suite

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"

	"github.com/w512/gridwatch/internal/client"
	"github.com/w512/gridwatch/internal/prompt"
	"github.com/w512/gridwatch/internal/report"
)

// A frozen source file for the edit task. Changing it changes the results.
//
//go:embed edit_sample.txt
var editSample string

const (
	editOld    = `"[api key]"`
	editNew    = `"[redacted]"`
	editAnswer = 4096
	// For the other kinds, when the model reasons although asked not to.
	thinkingAnswer = 4096

	flagBadEdit   = "the answer is not the file with the edit"
	flagEstimated = "answer speed is an estimate: its tokens are counted by its share of the chunks"
	// Fewer answer tokens than this give no meaningful rate.
	minAnswerTokens = 32
)

// Each repetition takes another topic: some speculators remember earlier
// requests, and would learn a repeated answer.
var specKinds = []struct {
	label, instruction string
	topics             []string
}{
	{"prose", "Write a long essay of at least 800 words about %s. Plain paragraphs, no lists or code.", []string{
		"the history of lighthouses", "how cities get their drinking water", "the craft of bookbinding",
		"why people keep gardens", "the first transatlantic telegraph cable"}},
	{"code", "Write a complete Go program of at least 150 lines that implements %s, with comments. Output only code.", []string{
		"a library lending system", "an elevator controller simulation", "a spreadsheet formula evaluator",
		"a chess clock with several time controls", "a train seat reservation system"}},
	{"json", "Output a JSON array of 40 objects describing fictional %s, each with the keys id, name, city, year, tags and active. Output only JSON.", []string{
		"bakeries", "observatories", "ferry companies", "music schools", "botanical gardens"}},
	{label: "edit"},
}

const editKind = 4

// Spec measures generation speed and accepted draft tokens on different kinds
// of output. Speculative decoding gains most when the output repeats the input.
func Spec() Test {
	return Test{
		ID: "spec", Title: "Speculation by kind of output", Points: []int{1, 2, 3, editKind},
		Weight: func(v int) float64 {
			if v == editKind {
				return float64(decodeCost * len(editSample) / 4)
			}
			return float64(decodeCost * longAnswer)
		},
		run: func(ctx context.Context, e *Env, out *report.Test, points []int) {
			// Learned from the first answers and kept for the rest of the test.
			noThinking, thinks := true, false
			e.points(ctx, out, points,
				func(v int) string { return specKinds[v-1].label },
				func(v int) bool {
					if v == editKind {
						// Source code runs to about three characters a token.
						return e.fits(len(editSample)/3, editAnswer)
					}
					return e.fits(0, longAnswer)
				},
				func(ctx context.Context, v, rep int, label string) (report.Sample, error) {
					instruction, answer := specRequest(v, rep)
					ask := func() (*client.Result, error) {
						limit := answer
						if thinks && v != editKind && e.fits(0, thinkingAnswer) {
							limit = thinkingAnswer
						}
						return e.chat(ctx, client.Request{
							User:      prompt.Build(e.Calibration, 0, rand.Uint64(), 0, instruction),
							MaxTokens: limit, NoThinking: noThinking,
						}, e.progress(out.ID, label, rep))
					}
					res, err := ask()
					if noThinking && refusesNoThinking(err) {
						noThinking = false
						res, err = ask()
					}
					// Reasoning used up the limit before the answer began.
					if err == nil && res.Reasoning != "" && !thinks {
						thinks = true
						if v != editKind && res.FinishReason == "length" {
							res, err = ask()
						}
					}
					if err != nil {
						return report.Sample{}, err
					}
					// A model that reasons gets more room than it needs to fill.
					s := Measure(res, answer, v != editKind)
					if res.Reasoning != "" {
						s.Flags = append(s.Flags, "part of the output was reasoning")
					}
					if res.Reasoning == "" {
						s.AnswerTPS = s.DecodeTPS
					} else if s.AnswerTPS = answerRate(res, s.CompletionTokens); s.AnswerTPS > 0 {
						s.Flags = append(s.Flags, flagEstimated)
					}
					if res.Content == "" {
						s.Flags = append(s.Flags, "the token limit ran out before the answer began")
					} else if v == editKind && !edited(res.Content) {
						s.Flags = append(s.Flags, flagBadEdit)
					}
					return s, nil
				})
		},
	}
}

// answerRate is the speed of the answer that follows reasoning. The server
// counts both together, so the answer's tokens are estimated by its share of the
// chunks, which is exact when every chunk holds one token.
func answerRate(res *client.Result, completionTokens int) float64 {
	if len(res.TokenTimes) == 0 {
		return 0
	}
	tokens := float64(completionTokens) * float64(res.ContentChunks) / float64(len(res.TokenTimes))
	span := res.LastToken - res.FirstContent
	if tokens < minAnswerTokens || span <= 0 {
		return 0
	}
	return (tokens - 1) / span.Seconds()
}

// refusesNoThinking recognises a server that rejects unknown request fields.
func refusesNoThinking(err error) bool {
	var he *client.HTTPError
	return errors.As(err, &he) && (he.Status == 400 || he.Status == 422) &&
		strings.Contains(he.Body, "chat_template_kwargs")
}

func specRequest(v, rep int) (instruction string, maxTokens int) {
	if v == editKind {
		return fmt.Sprintf("Below is a source file. Print the whole file again with one change: replace %s with %s. "+
			"Change nothing else. Output only the file.\n\n%s", editOld, editNew, editSample), editAnswer
	}
	k := specKinds[v-1]
	return fmt.Sprintf(k.instruction, k.topics[(rep-1)%len(k.topics)]), longAnswer
}

// edited reports whether answer is the sample with the change: the new text is
// there and nearly all lines of the file are.
func edited(answer string) bool {
	if !strings.Contains(answer, editNew) {
		return false
	}
	have := map[string]int{}
	for _, l := range strings.Split(answer, "\n") {
		have[strings.TrimSpace(l)]++
	}
	total, found := 0, 0
	for _, l := range strings.Split(strings.Replace(editSample, editOld, editNew, 1), "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		total++
		if have[l] > 0 {
			have[l]--
			found++
		}
	}
	return found*100 >= total*95
}
