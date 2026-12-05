// NOTE: 覆盖 image_stream_fallback.go：网关忽略 stream 返回 JSON 时只发一次请求(重发会重复生成并计费)，
// 以及 JSON 到 completed 事件的改写规则。全部基于内存假 HTTP 端点，禁止真实网络。
package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGenerateImage_JSONResponseToStreamRequestIsNotResent(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"output_format":"webp","data":[{"b64_json":"` + fakePNGBase64 + `"}]}`))
	}))
	t.Cleanup(srv.Close)
	p := newOpenAICompatTestProvider(t, "test-key", srv.URL, "nai-diffusion-4-5-full", false)

	data, mime, err := p.generateImage(context.Background(), "1girl", ImageOptions{Diffusion: true})
	if err != nil {
		t.Fatalf("generateImage error: %v", err)
	}
	if data != fakePNGBase64 {
		t.Errorf("data = %q, want the image from the JSON response", data)
	}
	if mime != "image/webp" {
		t.Errorf("mime = %q, want the JSON response's output_format", mime)
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("requests = %d, want 1: the image is already generated and billed, it must not be requested again", got)
	}
}

func TestGenerateImage_JSONResponseWithoutImageFailsAfterOneRequest(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	t.Cleanup(srv.Close)
	p := newOpenAICompatTestProvider(t, "test-key", srv.URL, "gpt-image-1", false)

	if _, _, err := p.generateImage(context.Background(), "a cat", ImageOptions{}); err == nil {
		t.Fatal("want error when the JSON response has no image data")
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("requests = %d, want 1 from a single generateImage attempt", got)
	}
}

func TestCompletedEventsFromJSON(t *testing.T) {
	events, ok := completedEventsFromJSON([]byte(`{"output_format":"jpeg","data":[{"b64_json":"QQ=="},{"b64_json":" "},{"b64_json":"Qg=="}]}`))
	if !ok {
		t.Fatal("a well-formed images response must be converted")
	}
	got := string(events)
	if strings.Count(got, "data: ") != 2 {
		t.Errorf("events = %q, want one event per image that has data", got)
	}
	for _, want := range []string{`"type":"image_generation.completed"`, `"b64_json":"QQ=="`, `"b64_json":"Qg=="`, `"output_format":"jpeg"`} {
		if !strings.Contains(got, want) {
			t.Errorf("events = %q, missing %s", got, want)
		}
	}

	empty, ok := completedEventsFromJSON([]byte(`{"data":[]}`))
	if !ok || len(empty) != 0 {
		t.Errorf("no images: got ok=%v events=%q, want ok with an empty stream", ok, empty)
	}

	if _, ok := completedEventsFromJSON([]byte(`not json`)); ok {
		t.Error("an unparsable body must be left for the caller to report")
	}
}
