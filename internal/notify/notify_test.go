package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// service points at one synthetic receiver.
func service() *Service { return New(nil, &http.Client{}) }

func TestCustomWebhookMethodPathAndPayload(t *testing.T) {
	var seenMethod, seenPath, seenType, seenBody string
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenMethod = r.Method
		seenPath = r.URL.Path
		seenType = r.Header.Get("Content-Type")
		raw, _ := io.ReadAll(r.Body)
		seenBody = string(raw)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer peer.Close()

	params := map[string]any{
		"url":         peer.URL + "/hook",
		"method":      "POST",
		"contentType": "application/json",
		"needContent": true,
		"titleName":   "subject",
		"contentName": "text",
	}
	encoded, _ := json.Marshal(params)
	if err := service().Send(context.Background(), map[string]any{"method": 0, "params": string(encoded)},
		"opensync Test", "hello", false); err != nil {
		t.Fatalf("send: %v", err)
	}
	if seenMethod != "POST" || seenPath != "/hook" {
		t.Fatalf("request = %s %s, want POST /hook", seenMethod, seenPath)
	}
	if !strings.HasPrefix(seenType, "application/json") {
		t.Fatalf("content type = %q", seenType)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(seenBody), &body); err != nil {
		t.Fatalf("body %q: %v", seenBody, err)
	}
	if body["subject"] != "opensync Test" || body["text"] != "hello" {
		t.Fatalf("body = %v", body)
	}
}

// TestCustomWebhookDoesNotRetry pins the frozen behaviour: a failing receiver is
// reported, never retried, so a notification cannot be delivered twice.
func TestCustomWebhookDoesNotRetry(t *testing.T) {
	var hits int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer peer.Close()

	params := map[string]any{"url": peer.URL, "method": "GET"}
	encoded, _ := json.Marshal(params)
	err := service().Send(context.Background(), map[string]any{"method": 0, "params": string(encoded)}, "t", "c", false)
	if err == nil {
		t.Fatal("expected a delivery failure")
	}
	if !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("error = %v", err)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("receiver hit %d times, want 1", got)
	}
}

func TestTemplatedRequestReplacesTokensAndHeaders(t *testing.T) {
	var seenPath, seenAuth, seenBody string
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.EscapedPath()
		seenAuth = r.Header.Get("x-token")
		raw, _ := io.ReadAll(r.Body)
		seenBody = string(raw)
		w.WriteHeader(http.StatusOK)
	}))
	defer peer.Close()

	params := map[string]any{
		"url":         peer.URL + "/send/$title",
		"method":      "PUT",
		"contentType": "application/x-www-form-urlencoded",
		"headers":     "X-Token: abc",
		"body":        "title: $title\ncontent: $content",
	}
	encoded, _ := json.Marshal(params)
	if err := service().Send(context.Background(), map[string]any{"method": 5, "params": string(encoded)},
		"opensync Test", "hello world", false); err != nil {
		t.Fatalf("send: %v", err)
	}
	if seenPath != "/send/opensync%20Test" {
		t.Fatalf("path = %q", seenPath)
	}
	if seenAuth != "abc" {
		t.Fatalf("header = %q", seenAuth)
	}
	if !strings.Contains(seenBody, "content=hello+world") && !strings.Contains(seenBody, "content=hello%20world") {
		t.Fatalf("body = %q", seenBody)
	}
}

func TestValidationRejectsUnsafeSettings(t *testing.T) {
	cases := []struct {
		name   string
		params map[string]any
		method int
		want   string
	}{
		{"url", map[string]any{"url": "ftp://x", "method": "POST", "contentType": "application/json"}, 5, "An HTTP(S) URL is required"},
		{"method", map[string]any{"url": "https://x.example", "method": "TRACE", "contentType": "application/json"}, 5, "Unsupported HTTP method"},
		{"type", map[string]any{"url": "https://x.example", "method": "POST", "contentType": "text/xml"}, 5, "Unsupported content type"},
		{"header", map[string]any{"url": "https://x.example", "method": "POST", "contentType": "application/json", "headers": map[string]any{"X": "a\r\nInjected: b"}}, 5, "Invalid request headers"},
		{"bark", map[string]any{"push": ""}, 6, "Bark device key or URL is required"},
		{"pushplus", map[string]any{}, 7, "pushPlus Token is required"},
		{"pushdeer", map[string]any{}, 8, "PushDeer PushKey is required"},
	}
	for _, testCase := range cases {
		encoded, _ := json.Marshal(testCase.params)
		err := service().Send(context.Background(),
			map[string]any{"method": testCase.method, "params": string(encoded)}, "t", "c", false)
		if err == nil || !strings.Contains(err.Error(), testCase.want) {
			t.Errorf("%s: error = %v, want %q", testCase.name, err, testCase.want)
		}
	}
}

func TestProvidersReachTheirOwnEndpoints(t *testing.T) {
	var calls int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		switch {
		case strings.HasSuffix(r.URL.Path, "/message/push"):
			_, _ = w.Write([]byte("{\"code\":0,\"content\":{\"result\":[\"ok\"]}}"))
		case strings.Contains(r.URL.Path, "dingtalk"):
			_, _ = w.Write([]byte("{\"errcode\":0,\"errmsg\":\"ok\"}"))
		case strings.Contains(r.URL.Path, "lark"):
			_, _ = w.Write([]byte("{\"code\":0,\"msg\":\"ok\"}"))
		case strings.Contains(r.URL.Path, "bark"):
			_, _ = w.Write([]byte("{\"code\":200,\"message\":\"ok\"}"))
		default:
			_, _ = w.Write([]byte("{\"code\":200,\"msg\":\"ok\"}"))
		}
	}))
	defer peer.Close()

	cases := []struct {
		method int
		params map[string]any
	}{
		{2, map[string]any{"url": peer.URL + "/dingtalk"}},
		{4, map[string]any{"url": peer.URL + "/lark"}},
		{6, map[string]any{"push": peer.URL + "/bark/key"}},
		{8, map[string]any{"pushkey": "k", "url": peer.URL + "/message/push"}},
	}
	for _, testCase := range cases {
		encoded, _ := json.Marshal(testCase.params)
		if err := service().Send(context.Background(),
			map[string]any{"method": testCase.method, "params": string(encoded)}, "t", "c", false); err != nil {
			t.Errorf("method %d: %v", testCase.method, err)
		}
	}
	if atomic.LoadInt32(&calls) != int32(len(cases)) {
		t.Fatalf("receiver calls = %d, want %d", calls, len(cases))
	}
}

func TestNotSendNullSkipsDelivery(t *testing.T) {
	var calls int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
	}))
	defer peer.Close()
	encoded, _ := json.Marshal(map[string]any{"url": peer.URL, "method": "POST",
		"contentType": "application/json", "notSendNull": true})
	if err := service().Send(context.Background(), map[string]any{"method": 0, "params": string(encoded)},
		"t", "c", true); err != nil {
		t.Fatalf("send: %v", err)
	}
	if atomic.LoadInt32(&calls) != 0 {
		t.Fatal("a needNotSync run must not reach the receiver")
	}
}
