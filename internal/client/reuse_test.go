package client_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"

	"github.com/w512/gridwatch/internal/client"
)

// A server may close a kept-alive connection just as the next request is sent.
func TestRetryOnClosedConnection(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	serve := func(conn net.Conn) {
		defer conn.Close()
		br := bufio.NewReader(conn)
		answer := func(body string) bool {
			req, err := http.ReadRequest(br)
			if err != nil {
				return false
			}
			_, _ = io.Copy(io.Discard, req.Body)
			fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
			return true
		}
		body := `{"data":[]}`
		if req, err := br.Peek(4); err == nil && string(req) == "POST" {
			body = "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
		}
		if answer(body) {
			// Read the next request and hang up without a word.
			if req, err := http.ReadRequest(br); err == nil {
				_, _ = io.Copy(io.Discard, req.Body)
			}
		}
	}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go serve(conn)
		}
	}()

	c, err := client.New(client.Options{BaseURL: "http://" + l.Addr().String() + "/v1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	res, err := c.Chat(context.Background(), client.Request{User: "hello", MaxTokens: 1}, nil)
	if err != nil || res.Content != "hi" {
		t.Fatalf("%v %+v", err, res)
	}
}
