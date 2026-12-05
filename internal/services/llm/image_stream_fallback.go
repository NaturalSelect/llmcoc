// NOTE: 部分网关(如接入 NovelAI 的渠道)会忽略 stream=true，直接返回完整 JSON，此时图片已经生成并计费。
// fantasy 的图片流只认 SSE，会把这种响应当成空流报"意外结束"，GenerateImage 外层的 30 次重试再每次重新生成并计费，
// 所以在 HTTP 层把这种 JSON 响应改写成只含 completed 事件的 SSE，图片照常取回，不重发请求。
package llm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// imageHTTPClient 是图片请求用的 HTTP 客户端：底层沿用默认传输(连接池与代理设置)，只加上面的 JSON 兜底。
var imageHTTPClient = &http.Client{Transport: streamFallbackTransport{base: http.DefaultTransport}}

type streamFallbackTransport struct {
	base http.RoundTripper
}

func (t streamFallbackTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	asksStream := requestAsksStream(req)
	resp, err := t.base.RoundTrip(req)
	if err != nil || !asksStream || resp.StatusCode != http.StatusOK || !isJSONResponse(resp) {
		return resp, err
	}

	raw, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("read image response: %w", err)
	}
	events, ok := completedEventsFromJSON(raw)
	if !ok {
		resp.Body = io.NopCloser(bytes.NewReader(raw))
		return resp, nil
	}
	resp.Header.Set("Content-Type", "text/event-stream")
	resp.Header.Del("Content-Length")
	resp.ContentLength = -1
	resp.Body = io.NopCloser(bytes.NewReader(events))
	return resp, nil
}

// requestAsksStream 读请求体里的 stream 字段；dall-e 之类走一次性请求的调用不带它，不能被改写。
func requestAsksStream(req *http.Request) bool {
	if req.GetBody == nil {
		return false
	}
	body, err := req.GetBody()
	if err != nil {
		return false
	}
	defer body.Close()
	var probe struct {
		Stream bool `json:"stream"`
	}
	if err := json.NewDecoder(body).Decode(&probe); err != nil {
		return false
	}
	return probe.Stream
}

func isJSONResponse(resp *http.Response) bool {
	return strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "application/json")
}

// completedEventsFromJSON 把 /images/generations 的普通响应拆成每张图一个 completed 事件；
// 没有任何图片数据时仍返回空事件流(ok=true)，让上层报"没有生成图片"而不是当成解析失败。
func completedEventsFromJSON(raw []byte) ([]byte, bool) {
	var payload struct {
		OutputFormat string `json:"output_format"`
		Data         []struct {
			B64JSON string `json:"b64_json"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, false
	}
	var events bytes.Buffer
	for _, item := range payload.Data {
		if strings.TrimSpace(item.B64JSON) == "" {
			continue
		}
		event, err := json.Marshal(map[string]string{
			"type":          "image_generation.completed",
			"b64_json":      item.B64JSON,
			"output_format": payload.OutputFormat,
		})
		if err != nil {
			return nil, false
		}
		fmt.Fprintf(&events, "data: %s\n\n", event)
	}
	return events.Bytes(), true
}
