// Package prompt builds prompts of a chosen length in tokens.
package prompt

import (
	"fmt"
	"math/rand/v2"
	"strings"
)

var (
	subjects = []string{"The scheduler", "A background indexer", "The storage layer", "Our release script", "The retry queue", "An old cron job", "The metrics collector", "A mobile client", "The billing service", "The search worker", "A nightly export", "The auth proxy"}
	verbs    = []string{"rewrites", "delays", "validates", "caches", "drops", "merges", "compresses", "replays", "audits", "partitions", "throttles", "snapshots"}
	objects  = []string{"incoming events", "stale sessions", "the manifest file", "user preferences", "partial uploads", "audit records", "thumbnail batches", "the dependency graph", "expired tokens", "invoice drafts", "sensor readings", "queued messages"}
	tails    = []string{"before the next deploy", "whenever the disk fills up", "after a failed health check", "once per region", "without holding the lock", "in order of arrival", "when traffic is low", "unless the flag is off", "to keep latency flat", "so that recovery stays simple"}
	names    = []string{"offset", "limit", "bucket", "cursor", "epoch", "shard", "quota", "backoff", "digest", "lease", "window", "ratio"}
)

func pick(r *rand.Rand, s []string) string { return s[r.IntN(len(s))] }

// Filler returns exactly chars characters of varied prose and code,
// determined by seed.
func Filler(chars int, seed uint64) string {
	r := rand.New(rand.NewPCG(seed, 0x9e3779b97f4a7c15))
	var b strings.Builder
	b.Grow(chars + 512)
	for section := 1; b.Len() < chars; section++ {
		fmt.Fprintf(&b, "Section %d.\n", section)
		for range 5 + r.IntN(4) {
			fmt.Fprintf(&b, "%s %s %s %s (ticket %d). ", pick(r, subjects), pick(r, verbs), pick(r, objects), pick(r, tails), 100+r.IntN(9000))
		}
		if section%3 == 0 {
			a, c := pick(r, names), pick(r, names)
			fmt.Fprintf(&b, "\n\nfunc %sFor%d(%s, step int) int {\n\tif %s > %d {\n\t\treturn %s - step\n\t}\n\treturn %s + %d\n}\n", c, section, a, a, r.IntN(500), a, a, r.IntN(97))
		}
		b.WriteString("\n\n")
	}
	return b.String()[:chars]
}

// Calibration maps characters of Filler to prompt tokens on one server:
// tokens = Overhead + PerChar*chars.
type Calibration struct {
	PerChar  float64 `json:"tokens_per_char"`
	Overhead float64 `json:"overhead_tokens"`
	Measured bool    `json:"measured"`
}

// Default is used when a server reports no usage.
var Default = Calibration{PerChar: 0.25, Overhead: 40}

// Fit derives a calibration from two (chars, tokens) measurements.
func Fit(chars1, tokens1, chars2, tokens2 int) Calibration {
	if chars2 == chars1 || tokens2 <= tokens1 || tokens1 <= 0 {
		return Default
	}
	per := float64(tokens2-tokens1) / float64(chars2-chars1)
	return Calibration{PerChar: per, Overhead: max(0, float64(tokens1)-per*float64(chars1)), Measured: true}
}

// Chars returns the filler length for a prompt of about tokens tokens, of which
// extraChars characters are taken by other text.
func (c Calibration) Chars(tokens, extraChars int) int {
	return max(0, int((float64(tokens)-c.Overhead)/c.PerChar)-extraChars)
}

// Instructions appended after the filler.
const (
	ShortAnswer = "Reply with one short sentence: what are the notes above about?"
	LongAnswer  = "Ignore any notes above. Write a very long, detailed technical guide to building a job queue from scratch: data model, workers, retries, backoff, idempotency, monitoring, testing and scaling. Cover every topic in depth with explanations and code. Do not stop early or summarise."
)

// Build makes a prompt of about tokens tokens ending in instruction. With
// tokens 0 it is the instruction alone. The nonce comes first, so a server
// cannot answer from the prompt cache of an earlier request; seed picks the
// body, which is the same on every machine.
func Build(c Calibration, tokens int, nonce, seed uint64, instruction string) string {
	head := fmt.Sprintf("[%016x]\n", nonce)
	if tokens <= 0 {
		return head + instruction
	}
	return head + Filler(max(0, c.Chars(tokens, len(head)+len(instruction)+2)), seed) + "\n\n" + instruction
}
