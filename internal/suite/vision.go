package suite

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"strings"

	"github.com/w512/gridwatch/internal/client"
	"github.com/w512/gridwatch/internal/report"
)

const visionAnswer = 32

// picture draws coloured rectangles on white. The seed makes every picture
// different, so that none can be answered from a cache.
func picture(size int, seed uint64) string {
	r := rand.New(rand.NewPCG(seed, uint64(size)))
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	for range 24 {
		x, y := r.IntN(size), r.IntN(size)
		w, h := size/16+r.IntN(size/4+1), size/16+r.IntN(size/4+1)
		c := color.RGBA{uint8(r.IntN(256)), uint8(r.IntN(256)), uint8(r.IntN(256)), 0xff}
		for py := y; py < min(y+h, size); py++ {
			for px := x; px < min(x+w, size); px++ {
				img.SetRGBA(px, py, c)
			}
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img) // encoding into memory cannot fail
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes())
}

// refusesImages recognises the error of a model without a vision part.
func refusesImages(err error) bool {
	var he *client.HTTPError
	if !errors.As(err, &he) || he.Status == 401 || he.Status == 403 || he.Status == 429 {
		return false
	}
	body := strings.ToLower(he.Body)
	return strings.Contains(body, "image") || strings.Contains(body, "mmproj") || strings.Contains(body, "multimodal")
}

// Vision measures what a picture costs. Size 0 is the same question without one.
func Vision(sizes []int) Test {
	return Test{
		ID: "vision", Title: "Images", Points: sizes,
		Weight: func(n int) float64 { return float64(n + decodeCost*visionAnswer) },
		run: func(ctx context.Context, e *Env, out *report.Test, points []int) {
			textTokens := 0
			e.points(ctx, out, points,
				func(n int) string {
					if n == 0 {
						return "text"
					}
					return fmt.Sprintf("%dpx", n)
				},
				func(int) bool { return true },
				func(ctx context.Context, n, rep int, label string) (report.Sample, error) {
					req := client.Request{
						Preamble:  fmt.Sprintf("[%016x]\n", rand.Uint64()),
						User:      "Describe what you see in one short sentence.",
						MaxTokens: visionAnswer,
					}
					if n > 0 {
						req.Images = []string{picture(n, rand.Uint64())}
					}
					res, err := e.chat(ctx, req, e.progress(out.ID, label, rep))
					if n > 0 && refusesImages(err) {
						return report.Sample{}, unsupported("server does not accept images")
					}
					if err != nil {
						return report.Sample{}, err
					}
					s := Measure(res, visionAnswer, false)
					s.DecodeTPS, s.ServerDecodeTPS = 0, 0
					s.PrefillTPS, s.ServerPrefillTPS = 0, 0 // picture tokens are not text tokens
					if n == 0 {
						textTokens = s.PromptTokens
					} else if textTokens > 0 && s.PromptTokens-textTokens < 32 {
						s.Flags = append(s.Flags, "the picture added almost no tokens: probably ignored")
					}
					return s, nil
				})
		},
	}
}
