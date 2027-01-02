package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/llmcoc/server/internal/models"
)

func TestResponsesSettings_HTTPDefaultsAndFast(t *testing.T) {
	base, captured := newResponsesTestProvider(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		writeResponsesText(w, []string{`{"answer":1}`}, 8, 2, 0)
	}, "gpt-4o", "low")
	messages := []ChatMessage{{Role: "user", Content: "hello"}}
	var conversation Conversation
	unchanged, err := conversation.Bind(base)
	checkResponsesError(t, err)
	checkResponsesValue(t, base, unchanged)
	checkResponsesValue(t, false, ResponsesContinuationEnabled(base))

	fast := WithResponsesSettings(base, ResponsesSettings{Fast: true})
	checkResponsesValue(t, false, ResponsesContinuationEnabled(fast))
	ctx := t.Context()
	_, err = base.Chat(ctx, "", messages)
	checkResponsesError(t, err)
	body := decodeBody(t, captured.body)
	checkResponsesFieldAbsent(t, body, "service_tier")
	checkResponsesFieldAbsent(t, body, "previous_response_id")
	checkResponsesValue(t, false, body["store"])

	checkFast := func() {
		t.Helper()
		body := decodeBody(t, captured.body)
		checkResponsesValue(t, "fast", body["service_tier"])
		checkResponsesValue(t, false, body["store"])
		checkResponsesFieldAbsent(t, body, "previous_response_id")
	}
	_, err = fast.Chat(ctx, "", messages)
	checkResponsesError(t, err)
	checkFast()
	_, err = fast.ChatWithTools(ctx, "", messages, nil)
	checkResponsesError(t, err)
	checkFast()
	checkResponsesValue(t, `{"answer":1}`, readResponsesChatStream(t, ctx, fast, "", messages, nil))
	checkFast()
	_, err = fast.(ToolStreamer).ChatStreamTools(ctx, "", messages, nil, nil)
	checkResponsesError(t, err)
	checkFast()
	_, err = fast.JsonChat(ctx, "", messages)
	checkResponsesError(t, err)
	checkFast()
	checkResponsesValue(t, "json_object", jsonPath(decodeBody(t, captured.body), "text.format.type"))
	checkResponsesValue(t, "low", jsonPath(decodeBody(t, captured.body), "reasoning.effort"))

	for _, kind := range []string{"openai", "anthropic"} {
		p := newProviderByType(kind, "test-key", "", "test", 0, 0, false, "", 0, false)
		configured := WithResponsesSettings(p, ResponsesSettings{Fast: true, Continuation: true})
		checkResponsesValue(t, p, configured)
		checkResponsesValue(t, false, ResponsesContinuationEnabled(configured))
	}
}

func TestResponsesConversation_ExactTurnAndHTTPJSON(t *testing.T) {
	server := newResponsesSocketTestServer(t, func(index int) ([]string, bool) {
		return responsesSocketText(fmt.Sprintf("resp_%d", index), "answer"), false
	})
	cfg := models.AgentConfig{
		ProviderConfig: &models.LLMProviderConfig{ID: 12, Provider: "openai-responses", BaseURL: server.URL + "/v1", APIKey: "test-key"},
		ModelName:      "gateway-reasoner", ThinkingLevel: "medium", ResponsesFast: true, ResponsesContinuation: true,
	}
	base := NewAgentProvider(cfg)
	checkResponsesValue(t, true, ResponsesContinuationEnabled(base))
	var c Conversation
	p := bindResponsesTest(t, &c, base)
	_, embeds := p.(Embedder)
	_, generatesImages := p.(ImageGenerator)
	_, streamsTools := p.(ToolStreamer)
	if !embeds || !generatesImages || !streamsTools {
		t.Fatal("bound Responses provider lost an optional capability")
	}
	upgrades, frames, posts := server.snapshot()
	checkResponsesValue(t, 0, len(upgrades))
	checkResponsesValue(t, 0, len(frames))
	checkResponsesValue(t, 0, len(posts))

	ctx := context.WithValue(t.Context(), "session", "session-1")
	first, cancel := context.WithCancel(ctx)
	messages := []ChatMessage{{Role: "system", Content: "instructions"}, {Role: "user", Content: "question"}}
	answer, err := p.ChatWithTools(first, "session-1:director", messages, nil)
	cancel()
	checkResponsesError(t, err)
	checkResponsesValue(t, "answer", answer.Content)

	// NOTE: JSON 有独立的 HTTP 模型，不消耗已完成的 WS 链。
	jsonAnswer, err := p.JsonChat(ctx, "", messages)
	checkResponsesError(t, err)
	checkResponsesValue(t, `{"answer":1}`, jsonAnswer)

	// NOTE: 重新构造同一绑定，只更新本次参数，不丢连接。
	cfg.MaxTokens = 4096
	cfg.ThinkingLevel = "low"
	cfg.ResponsesFast = false
	p = bindResponsesTest(t, &c, NewAgentProvider(cfg))
	messages = append(messages, ChatMessage{Role: "assistant", Content: answer.Content}, ChatMessage{Role: "user", Content: "next"})
	tools := []ToolDefinition{{Name: "test_tool"}}
	checkResponsesValue(t, "answer", readResponsesChatStream(t, ctx, p, "session-1:director", messages, tools))

	upgrades, frames, posts = server.snapshot()
	checkResponsesValue(t, 1, len(posts))
	checkResponsesValue(t, "/v1/responses", posts[0].path)
	checkResponsesValue(t, "json_object", jsonPath(posts[0].body, "text.format.type"))
	checkResponsesValue(t, "fast", posts[0].body["service_tier"])
	checkResponsesValue(t, false, posts[0].body["store"])
	checkResponsesValue(t, 1, len(upgrades))
	checkResponsesValue(t, "/v1/responses", upgrades[0].path)
	checkResponsesValue(t, "Bearer test-key", upgrades[0].authorization)
	if !strings.Contains(strings.ToLower(upgrades[0].userAgent), "fantasy/") {
		t.Errorf("WebSocket User-Agent = %q, want Fantasy user agent", upgrades[0].userAgent)
	}
	checkResponsesValue(t, 2, len(frames))
	firstFrame, nextFrame := frames[0].body, frames[1].body
	checkResponsesValue(t, "response.create", firstFrame["type"])
	checkResponsesValue(t, "gateway-reasoner", firstFrame["model"])
	checkResponsesValue(t, "fast", firstFrame["service_tier"])
	checkResponsesValue(t, "medium", jsonPath(firstFrame, "reasoning.effort"))
	checkResponsesValue(t, float64(1024), firstFrame["max_output_tokens"])
	checkResponsesValue(t, "session-1:director", firstFrame["prompt_cache_key"])
	checkResponsesValue(t, "session-1", firstFrame["user"])
	checkResponsesFieldAbsent(t, firstFrame, "stream")
	checkResponsesFieldAbsent(t, firstFrame, "text")
	checkResponsesSocketInput(t, firstFrame, "", 2)

	checkResponsesSocketInput(t, nextFrame, "resp_0", 1)
	checkResponsesValue(t, "low", jsonPath(nextFrame, "reasoning.effort"))
	checkResponsesValue(t, float64(4096), nextFrame["max_output_tokens"])
	checkResponsesValue(t, "none", nextFrame["tool_choice"])
	checkResponsesFieldAbsent(t, nextFrame, "service_tier")

	// NOTE: 改写上一条 assistant 即使保留前缀，也必须发送完整历史。
	messages[2].Content = "changed answer"
	_, err = p.Chat(ctx, "", messages)
	checkResponsesError(t, err)
	_, frames, _ = server.snapshot()
	checkResponsesValue(t, 3, len(frames))
	checkResponsesSocketInput(t, frames[2].body, "", 4)
}

func TestResponsesConversation_OneShotImage(t *testing.T) {
	server := newResponsesSocketTestServer(t, func(index int) ([]string, bool) {
		return responsesSocketText(fmt.Sprintf("resp_%d", index), "收到"), false
	})
	var conversation Conversation
	p := bindResponsesTest(t, &conversation, responsesSocketTestProvider(server.URL+"/v1", "test", "test-model", 1))
	key := "room:director"
	history := []ChatMessage{{Role: "system", Content: "主持"}, {Role: "user", Content: "第一轮"}}
	answer, err := p.ChatWithTools(t.Context(), key, history, nil)
	checkResponsesError(t, err)
	history = append(history, ChatMessage{Role: "assistant", Content: answer.Content}, ChatMessage{Role: "user", Content: "查阅"})
	image := ChatMessage{Role: "user", Content: "只在本轮附图", Files: []FileInput{{MediaType: "image/png", Filename: "map.png", Data: []byte("image")}}}
	answer, err = p.ChatWithTools(WithSingleToolAttempt(t.Context()), key, append(history, image), nil)
	checkResponsesError(t, err)
	history = append(history, ChatMessage{Role: "assistant", Content: answer.Content}, ChatMessage{Role: "user", Content: "继续"})
	_, err = p.ChatWithTools(t.Context(), key, history, nil)
	checkResponsesError(t, err)
	_, frames, posts := server.snapshot()
	checkResponsesValue(t, 0, len(posts))
	checkResponsesValue(t, 3, len(frames))
	checkResponsesSocketInput(t, frames[1].body, "resp_0", 2)
	checkResponsesSocketInput(t, frames[2].body, "", len(history))
	for i, frame := range frames {
		input := fmt.Sprint(frame.body["input"])
		if strings.Contains(input, "input_image") != (i == 1) || strings.Contains(input, image.Content) != (i == 1) {
			t.Errorf("第 %d 轮的一次性图片或说明不符", i+1)
		}
	}
}

func TestResponsesConversation_RefusalReplaysFullHistoryOnWebSocket(t *testing.T) {
	server := newResponsesSocketTestServer(t, func(index int) ([]string, bool) {
		if index == 1 {
			return []string{`{"type":"error","status":400,"error":{"code":"previous_response_not_found","message":"expired"}}`}, false
		}
		return responsesSocketText(fmt.Sprintf("resp_%d", index), "answer"), false
	})
	var c Conversation
	p := bindResponsesTest(t, &c, responsesSocketTestProvider(server.URL, "test-key", "m", 1))
	messages := []ChatMessage{{Role: "user", Content: "question"}}
	answer, err := p.Chat(t.Context(), "", messages)
	checkResponsesError(t, err)
	messages = append(messages, ChatMessage{Role: "assistant", Content: answer}, ChatMessage{Role: "user", Content: "next"})
	answer, err = p.Chat(t.Context(), "", messages)
	checkResponsesError(t, err)
	checkResponsesValue(t, "answer", answer)
	upgrades, frames, posts := server.snapshot()
	checkResponsesValue(t, 1, len(upgrades))
	checkResponsesValue(t, 0, len(posts))
	checkResponsesValue(t, 3, len(frames))
	checkResponsesSocketInput(t, frames[1].body, "resp_0", 1)
	checkResponsesSocketInput(t, frames[2].body, "", 3)
}

func TestResponsesConversation_UnfinishedResponseCannotBeParent(t *testing.T) {
	for _, outcome := range []string{"torn", "canceled", "incomplete"} {
		t.Run(outcome, func(t *testing.T) {
			server := newResponsesSocketTestServer(t, func(index int) ([]string, bool) {
				if index != 0 {
					return responsesSocketText("resp_next", "answer"), false
				}
				events := responsesSocketText("resp_partial", "partial")
				if outcome == "incomplete" {
					last := len(events) - 1
					incomplete := strings.Replace(events[last], `"response.completed"`, `"response.incomplete"`, 1)
					events[last] = strings.Replace(incomplete, `"status":"completed"`, `"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}`, 1)
					return events, false
				}
				return events[:len(events)-1], outcome == "torn"
			})
			var c Conversation
			p := bindResponsesTest(t, &c, responsesSocketTestProvider(server.URL, "test-key", "m", 1))
			messages := []ChatMessage{{Role: "user", Content: "question"}}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			res, err := p.(ToolStreamer).ChatStreamTools(ctx, "", messages, nil, func(string) {
				if outcome == "canceled" {
					cancel()
				}
			})
			switch outcome {
			case "torn":
				if !IsUnexpectedEOF(err) {
					t.Fatalf("torn stream error = %v, want unexpected EOF", err)
				}
			case "canceled":
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled stream error = %v, want context.Canceled", err)
				}
			case "incomplete":
				checkResponsesError(t, err)
			}
			checkResponsesValue(t, "partial", res.Content)
			messages = append(messages, ChatMessage{Role: "assistant", Content: res.Content}, ChatMessage{Role: "user", Content: "next"})
			_, err = p.ChatWithTools(t.Context(), "", messages, nil)
			checkResponsesError(t, err)
			upgrades, frames, posts := server.snapshot()
			wantUpgrades := 2
			if outcome == "incomplete" {
				wantUpgrades = 1
			}
			checkResponsesValue(t, wantUpgrades, len(upgrades))
			checkResponsesValue(t, 0, len(posts))
			checkResponsesValue(t, 2, len(frames))
			checkResponsesSocketInput(t, frames[1].body, "", 3)
		})
	}
}

func TestResponsesConversation_IsolatedAndRebindsOnIdentityChange(t *testing.T) {
	reply := func(index int) ([]string, bool) {
		return responsesSocketText(fmt.Sprintf("resp_%d", index), "answer"), false
	}
	server := newResponsesSocketTestServer(t, reply)
	otherServer := newResponsesSocketTestServer(t, reply)
	var a, b Conversation
	base := responsesSocketTestProvider(server.URL, "test-key", "m", 1)
	p := bindResponsesTest(t, &a, base)
	messages := []ChatMessage{{Role: "user", Content: "question"}}
	answer, err := p.Chat(t.Context(), "", messages)
	checkResponsesError(t, err)
	messages = append(messages, ChatMessage{Role: "assistant", Content: answer}, ChatMessage{Role: "user", Content: "next"})

	// NOTE: 不同对话即使绑定同一个已绑定的 Provider，也不能沿用它的池。
	second := bindResponsesTest(t, &b, p)
	_, err = second.Chat(t.Context(), "", messages)
	checkResponsesError(t, err)

	for _, change := range []Provider{
		responsesSocketTestProvider(server.URL, "test-key", "m", 2),
		responsesSocketTestProvider(server.URL, "new-key", "m", 2),
		responsesSocketTestProvider(server.URL, "new-key", "new-model", 2),
		responsesSocketTestProvider(otherServer.URL, "new-key", "new-model", 2),
	} {
		p = bindResponsesTest(t, &a, change)
		_, err := p.Chat(t.Context(), "", messages)
		checkResponsesError(t, err)
		messages = append(messages, ChatMessage{Role: "assistant", Content: "answer"}, ChatMessage{Role: "user", Content: "more"})
	}

	upgrades, frames, posts := server.snapshot()
	checkResponsesValue(t, 0, len(posts))
	checkResponsesValue(t, 5, len(upgrades))
	checkResponsesValue(t, 5, len(frames))
	checkResponsesValue(t, "Bearer new-key", upgrades[3].authorization)
	checkResponsesValue(t, "new-model", frames[4].body["model"])
	checkResponsesSocketInput(t, frames[1].body, "", 3)
	checkResponsesSocketInput(t, frames[2].body, "", 3)
	checkResponsesSocketInput(t, frames[3].body, "", 5)
	checkResponsesSocketInput(t, frames[4].body, "", 7)
	upgrades, frames, posts = otherServer.snapshot()
	checkResponsesValue(t, 0, len(posts))
	checkResponsesValue(t, 1, len(upgrades))
	checkResponsesValue(t, 1, len(frames))
	checkResponsesSocketInput(t, frames[0].body, "", 9)
}

func TestResponsesConversation_UpgradeFailureDoesNotFallbackOrRetry(t *testing.T) {
	var upgrades, posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if websocket.IsWebSocketUpgrade(r) {
			upgrades.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"message":"upgrade denied"}}`)
			return
		}
		posts.Add(1)
		writeResponsesText(w, []string{"unexpected HTTP fallback"}, 1, 1, 0)
	}))
	t.Cleanup(server.Close)
	var c Conversation
	p := bindResponsesTest(t, &c, responsesSocketTestProvider(server.URL, "test-key", "m", 1))
	messages := []ChatMessage{{Role: "user", Content: "question"}}
	_, err := p.Chat(t.Context(), "", messages)
	if err == nil || !strings.Contains(err.Error(), "upgrade denied") {
		t.Fatalf("Chat error = %v, want upgrade denied", err)
	}
	checkResponsesValue(t, int32(1), upgrades.Load())
	checkResponsesValue(t, int32(0), posts.Load())
}

func readResponsesChatStream(t *testing.T, ctx context.Context, p Provider, cacheKey string, messages []ChatMessage, tools []ToolDefinition) string {
	t.Helper()
	tokens, errs, err := p.ChatStream(ctx, cacheKey, messages, tools)
	checkResponsesError(t, err)
	var out strings.Builder
	for token := range tokens {
		out.WriteString(token)
	}
	checkResponsesError(t, <-errs)
	return out.String()
}

func responsesSocketTestProvider(endpoint, key, model string, id uint) Provider {
	base := newProviderByType("openai-responses", key, endpoint, model, 0, 0, false, "", 0, false)
	return WithResponsesSettings(base, ResponsesSettings{ProviderID: id, Continuation: true})
}

func bindResponsesTest(t *testing.T, c *Conversation, base Provider) Provider {
	t.Helper()
	p, err := c.Bind(base)
	checkResponsesError(t, err)
	return p
}

func checkResponsesSocketInput(t *testing.T, frame map[string]any, parent string, count int) {
	t.Helper()
	checkResponsesValue(t, false, frame["store"])
	if parent == "" {
		checkResponsesFieldAbsent(t, frame, "previous_response_id")
	} else {
		checkResponsesValue(t, parent, frame["previous_response_id"])
	}
	items, _ := frame["input"].([]any)
	checkResponsesValue(t, count, len(items))
}

func checkResponsesError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func checkResponsesValue(t *testing.T, want, got any) {
	t.Helper()
	if want != got {
		t.Fatalf("got %v (%T), want %v (%T)", got, got, want, want)
	}
}

func checkResponsesFieldAbsent(t *testing.T, body map[string]any, field string) {
	t.Helper()
	if _, present := body[field]; present {
		t.Fatalf("unexpected field %q in %v", field, body)
	}
}

func responsesSocketText(id, text string) []string {
	item := fmt.Sprintf(`{"id":"item_%s","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":%q,"annotations":[]}]}`, id, text)
	return []string{
		fmt.Sprintf(`{"type":"response.created","response":{"id":%q,"status":"in_progress","output":[]}}`, id),
		fmt.Sprintf(`{"type":"response.output_item.added","output_index":0,"item":{"id":"item_%s","type":"message","role":"assistant","status":"in_progress","content":[]}}`, id),
		fmt.Sprintf(`{"type":"response.output_text.delta","output_index":0,"item_id":"item_%s","delta":%q}`, id, text),
		fmt.Sprintf(`{"type":"response.output_item.done","output_index":0,"item":%s}`, item),
		fmt.Sprintf(`{"type":"response.completed","response":{"id":%q,"status":"completed","output":[%s]}}`, id, item),
	}
}

type responsesTestRequest struct {
	path, authorization, userAgent string
	body                           map[string]any
}

type responsesSocketTestServer struct {
	*httptest.Server
	mu                      sync.Mutex
	upgrades, frames, posts []responsesTestRequest
}

func (s *responsesSocketTestServer) snapshot() (upgrades, frames, posts []responsesTestRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.upgrades, s.frames, s.posts
}

func newResponsesSocketTestServer(t *testing.T, reply func(index int) (events []string, drop bool)) *responsesSocketTestServer {
	t.Helper()
	s := &responsesSocketTestServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := responsesTestRequest{path: r.URL.Path, authorization: r.Header.Get("Authorization"), userAgent: r.UserAgent()}
		if r.Method == http.MethodPost {
			if err := json.NewDecoder(r.Body).Decode(&request.body); err != nil {
				t.Error(err)
				return
			}
			s.mu.Lock()
			s.posts = append(s.posts, request)
			s.mu.Unlock()
			writeResponsesText(w, []string{`{"answer":1}`}, 1, 1, 0)
			return
		}
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		stop := context.AfterFunc(t.Context(), func() { _ = conn.Close() })
		defer stop()
		s.mu.Lock()
		s.upgrades = append(s.upgrades, request)
		s.mu.Unlock()
		for {
			var frame responsesTestRequest
			if err := conn.ReadJSON(&frame.body); err != nil {
				return
			}
			s.mu.Lock()
			index := len(s.frames)
			s.frames = append(s.frames, frame)
			s.mu.Unlock()
			events, drop := reply(index)
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			for _, event := range events {
				if err := conn.WriteMessage(websocket.TextMessage, []byte(event)); err != nil {
					return
				}
			}
			if drop {
				return
			}
		}
	}))
	t.Cleanup(s.Close)
	return s
}
