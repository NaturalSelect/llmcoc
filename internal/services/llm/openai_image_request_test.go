// NOTE: 覆盖 /images/generations 出图请求的公共参数和响应处理：
// response_format 固定 b64_json、quality/size 按模型选取、MIME 取自响应、HTTP 错误带上游信息、
// 只返回 URL 的响应视为失败。流式请求本身见 openai_image_stream_test.go。全部基于内存假 HTTP 端点，禁止真实网络。
package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakePNG 带 PNG 文件签名，响应里没声明格式时 fantasy 靠签名嗅探出 image/png。
var fakePNG = []byte("\x89PNG\r\n\x1a\nfake-image")

var fakePNGBase64 = base64.StdEncoding.EncodeToString(fakePNG)

// newImagesServer 起一个假 /images/generations 端点，记录最后一次请求体并按给定状态码和响应体应答。
func newImagesServer(t *testing.T, status int, respBody string) (*httptest.Server, *map[string]any) {
	t.Helper()
	captured := map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/images/generations" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &captured); err != nil {
			t.Errorf("unmarshal request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(respBody))
	}))
	t.Cleanup(srv.Close)
	return srv, &captured
}

func TestGenerateImage_RequestCarriesCommonParams(t *testing.T) {
	srv, captured := newFakeImageStreamServer(t, []string{completedImageEvent}, "")
	p := newOpenAICompatTestProvider(t, "test-key", srv.URL, "gpt-image-1", false)

	data, mime, err := p.generateImage(context.Background(), "a cat", ImageOptions{Aspect: ImageAspectLandscape})
	if err != nil {
		t.Fatalf("generateImage error: %v", err)
	}
	if data != "ZmluYWw=" || mime != "image/png" {
		t.Errorf("got data=%q mime=%q, want the completed image", data, mime)
	}

	body := *captured
	if body["stream"] != true {
		t.Errorf("stream = %v, want true", body["stream"])
	}
	if body["model"] != "gpt-image-1" || body["prompt"] != "a cat" {
		t.Errorf("model/prompt = %v/%v", body["model"], body["prompt"])
	}
	if body["size"] != "1536x1024" || body["quality"] != "high" {
		t.Errorf("size/quality = %v/%v, want 1536x1024/high", body["size"], body["quality"])
	}
	if body["response_format"] != "b64_json" {
		t.Errorf("response_format = %v, want b64_json", body["response_format"])
	}
	if body["n"] != float64(1) {
		t.Errorf("n = %v, want 1", body["n"])
	}
}

func TestGenerateImage_DallE3UsesHDQuality(t *testing.T) {
	srv, captured := newFakeImagesServer(t)
	p := newOpenAICompatTestProvider(t, "test-key", srv.URL, "dall-e-3", false)

	if _, _, err := p.generateImage(context.Background(), "a cat", ImageOptions{Aspect: ImageAspectPortrait}); err != nil {
		t.Fatalf("generateImage error: %v", err)
	}
	body := *captured
	if body["size"] != "1024x1792" || body["quality"] != "hd" {
		t.Errorf("size/quality = %v/%v, want 1024x1792/hd", body["size"], body["quality"])
	}
	if body["response_format"] != "b64_json" {
		t.Errorf("response_format = %v, want b64_json", body["response_format"])
	}
}

func TestGenerateImage_UnknownModelOmitsQuality(t *testing.T) {
	srv, captured := newFakeImagesServer(t)
	p := newOpenAICompatTestProvider(t, "test-key", srv.URL, "some-third-party-model", false)

	if _, _, err := p.generateImage(context.Background(), "a cat", ImageOptions{}); err != nil {
		t.Fatalf("generateImage error: %v", err)
	}
	if _, ok := (*captured)["quality"]; ok {
		t.Errorf("quality must not be sent for unknown models, got %v", (*captured)["quality"])
	}
}

func TestGenerateImage_MimeFollowsOutputFormat(t *testing.T) {
	srv, _ := newImagesServer(t, http.StatusOK, fmt.Sprintf(`{"output_format":"jpeg","data":[{"b64_json":%q}]}`, fakePNGBase64))
	p := newOpenAICompatTestProvider(t, "test-key", srv.URL, "gpt-image-1", false)

	_, mime, err := p.generateImage(context.Background(), "a cat", ImageOptions{})
	if err != nil {
		t.Fatalf("generateImage error: %v", err)
	}
	if mime != "image/jpeg" {
		t.Errorf("mime = %q, want image/jpeg", mime)
	}
}

func TestGenerateImage_RejectedStatusCarriesUpstreamMessage(t *testing.T) {
	srv, _ := newImagesServer(t, http.StatusBadRequest, `{"error":{"message":"bad size"}}`)
	p := newOpenAICompatTestProvider(t, "test-key", srv.URL, "gpt-image-1", false)

	_, _, err := p.generateImage(context.Background(), "a cat", ImageOptions{})
	if err == nil || !strings.Contains(err.Error(), "bad size") {
		t.Fatalf("err = %v, want HTTP error carrying upstream message", err)
	}
}

func TestGenerateImage_URLOnlyResponseIsAnError(t *testing.T) {
	srv, _ := newImagesServer(t, http.StatusOK, `{"data":[{"url":"https://example.invalid/cat.png"}]}`)
	p := newOpenAICompatTestProvider(t, "test-key", srv.URL, "gpt-image-1", false)

	if _, _, err := p.generateImage(context.Background(), "a cat", ImageOptions{}); err == nil {
		t.Fatal("want error when the gateway returns only a URL, got nil")
	}
}

func TestGenerateImage_RejectsBlankPromptAndModel(t *testing.T) {
	p := newOpenAICompatTestProvider(t, "test-key", "http://127.0.0.1:1", "gpt-image-1", false)
	if _, _, err := p.generateImage(context.Background(), "  ", ImageOptions{}); err == nil {
		t.Error("blank prompt must be rejected before any request")
	}
	noModel := newOpenAICompatTestProvider(t, "test-key", "http://127.0.0.1:1", " ", false)
	if _, _, err := noModel.generateImage(context.Background(), "a cat", ImageOptions{}); err == nil {
		t.Error("blank model must be rejected before any request")
	}
}
