package client_test

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/w512/gridwatch/internal/client"
	"github.com/w512/gridwatch/internal/fake"
)

func newClient(t *testing.T, o client.Options) *client.Client {
	t.Helper()
	c, err := client.New(o)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestChatTimeline(t *testing.T) {
	// 400 prompt tokens at 2000/s = 200 ms; 40 tokens in chunks of 4 at 200/s.
	srv := httptest.NewServer((&fake.Server{PrefillTPS: 2000, DecodeTPS: 200, TokensInChunk: 4}).Handler())
	defer srv.Close()
	c := newClient(t, client.Options{BaseURL: srv.URL + "/v1"})
	res, err := c.Chat(context.Background(), client.Request{User: strings.Repeat("x", 1568), MaxTokens: 40}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.FirstToken < 190*time.Millisecond || res.FirstToken > 500*time.Millisecond {
		t.Errorf("first token at %v, want about 200ms", res.FirstToken)
	}
	if span := res.LastToken - res.FirstToken; span < 170*time.Millisecond || span > 450*time.Millisecond {
		t.Errorf("generation span %v, want about 180ms", span)
	}
	if len(res.TokenTimes) != 10 || res.Usage == nil || res.Usage.CompletionTokens != 40 || res.Usage.PromptTokens != 400 {
		t.Errorf("chunks %d, usage %+v", len(res.TokenTimes), res.Usage)
	}
	if res.Timings == nil || res.Timings.PromptPerSecond != 2000 || res.FinishReason != "length" {
		t.Errorf("timings %+v, finish %q", res.Timings, res.FinishReason)
	}
}

func TestAPIKeyNeverInErrors(t *testing.T) {
	srv := httptest.NewServer((&fake.Server{APIKey: "right"}).Handler())
	defer srv.Close()
	c := newClient(t, client.Options{BaseURL: srv.URL + "/v1", APIKey: "sk-secret-wrong"})
	_, err := c.Chat(context.Background(), client.Request{User: "hi", MaxTokens: 1}, nil)
	if err == nil || strings.Contains(err.Error(), "sk-secret") {
		t.Fatalf("error must exist and hide the key: %v", err)
	}
}

func TestContextOverflow(t *testing.T) {
	srv := httptest.NewServer((&fake.Server{Context: 10}).Handler())
	defer srv.Close()
	c := newClient(t, client.Options{BaseURL: srv.URL + "/v1"})
	_, err := c.Chat(context.Background(), client.Request{User: strings.Repeat("x", 400), MaxTokens: 1}, nil)
	if !client.IsContextOverflow(err) {
		t.Fatalf("want context overflow, got %v", err)
	}
}

func TestTruncatedStreamIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n"))
	}))
	defer srv.Close()
	c := newClient(t, client.Options{BaseURL: srv.URL})
	if _, err := c.Chat(context.Background(), client.Request{User: "hi", MaxTokens: 5}, nil); err == nil {
		t.Fatal("a stream cut off before finishing must fail")
	}
}

func TestPinnedTLS(t *testing.T) {
	var requests int
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.Write([]byte(`{"data":[{"id":"m"}]}`))
	}))
	defer srv.Close()
	sum := sha256.Sum256(srv.Certificate().Raw)
	ctx := context.Background()

	cert, err := client.FetchCertificate(ctx, srv.URL)
	if err != nil || cert.Pin != client.FormatPin(sum[:]) {
		t.Fatalf("fetched %q, %v", cert.Pin, err)
	}
	if _, err := newClient(t, client.Options{BaseURL: srv.URL, Pin: cert.Pin}).Models(ctx); err != nil {
		t.Fatalf("right pin: %v", err)
	}
	sum[0] ^= 1
	_, err = newClient(t, client.Options{BaseURL: srv.URL, Pin: client.FormatPin(sum[:]), APIKey: "k"}).Models(ctx)
	if err == nil || !strings.Contains(err.Error(), "does not match the pin") {
		t.Fatalf("wrong pin must fail: %v", err)
	}
	if _, err := newClient(t, client.Options{BaseURL: srv.URL}).Models(ctx); err == nil {
		t.Fatal("self-signed certificate must fail without a pin")
	}
	if requests != 1 {
		t.Errorf("server saw %d requests, want only the pinned one", requests)
	}
}
