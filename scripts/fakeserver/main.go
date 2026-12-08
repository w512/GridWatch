// Command fakeserver serves the fake model, to try gridwatch without a GPU:
//
//	go run ./scripts/fakeserver &
//	go run ./cmd/gridwatch bench -url http://127.0.0.1:8099/v1
package main

import (
	"flag"
	"log"
	"net/http"

	"github.com/w512/gridwatch/internal/fake"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8099", "listen address")
	prefill := flag.Float64("prefill", 8000, "prompt tokens per second")
	decode := flag.Float64("decode", 200, "generated tokens per second")
	ctx := flag.Int("ctx", 40000, "context tokens per request")
	slots := flag.Int("slots", 2, "parallel requests")
	flag.Parse()
	s := &fake.Server{PrefillTPS: *prefill, DecodeTPS: *decode, Context: *ctx, Slots: *slots, Cache: true}
	log.Println("fake model on http://" + *addr + "/v1")
	log.Fatal(http.ListenAndServe(*addr, s.Handler()))
}
