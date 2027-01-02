package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

func storyTestImage(t *testing.T, path, kind string) models.ScenarioSourceFile {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var err error
	if kind == "png" {
		err = png.Encode(&buf, img)
	} else {
		err = jpeg.Encode(&buf, img, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return models.ScenarioSourceFile{Path: path, Kind: kind, OriginalBytes: buf.Bytes(), Origin: storyTestPrimary, Page: 2}
}

func storyImageCall(id, path string) llm.ToolCall {
	return floorCall(id, "read_story_image", map[string]any{"path": path})
}

func storyAskCall() llm.ToolCall {
	return fakeToolCall("ask", "ask_players", `{"targets":["甲"],"question":"接下来呢？"}`)
}

func storyCallReceipt(t *testing.T, msgs []llm.ChatMessage, id string) string {
	t.Helper()
	for _, m := range msgs {
		if m.Role == "tool" && m.ToolCallID == id {
			assertWellFormedXML(t, id, m.Content)
			return m.Content
		}
	}
	t.Fatalf("未收到工具 %s 的回执", id)
	return ""
}

func checkStoryAttachments(t *testing.T, msgs []llm.ChatMessage, want ...models.ScenarioSourceFile) {
	t.Helper()
	for i, m := range msgs {
		if i != len(msgs)-1 || len(want) == 0 {
			if len(m.Files) != 0 || strings.Contains(m.Content, "附件按本批") {
				t.Fatalf("一次性附件或说明进入了第 %d 条历史", i)
			}
			continue
		}
		if m.Role != "user" || i == 0 || msgs[i-1].Role != "tool" || len(m.Files) != len(want) {
			t.Fatalf("应在全部工具回执后收到独立用户附件，实际 %d 张", len(m.Files))
		}
		for j, file := range m.Files {
			if file.Filename != want[j].Path || file.MediaType != "image/"+want[j].Kind || !bytes.Equal(file.Data, want[j].OriginalBytes) {
				t.Fatalf("第 %d 张附件的顺序、格式或内容不符", j+1)
			}
		}
	}
}

func TestStorySourceFloorPrivateImages(t *testing.T) {
	mapFile := storyTestImage(t, "私密/海图.png", "png")
	letter := storyTestImage(t, "私密/信.jpg", "jpeg")
	actx := storySourceFixture(t, "# 灯塔\n栈桥\n暗门", mapFile, letter)
	g := actx.GCtx
	g.Session.EnableNSFW = true
	g.PendingActions = []PlayerAction{{UserID: 1, PlayerName: "甲", Content: "观察窗边"}}
	var progress []string
	g.Progress = func(msg string) { progress = append(progress, msg) }
	var published []RoundOutputs
	g.Publish = func(ro RoundOutputs) error {
		published = append(published, ro)
		return nil
	}
	provider := &scriptedDirectorProvider{script: func(n int, msgs []llm.ChatMessage) (llm.ToolChatResult, error) {
		switch n {
		case 1:
			checkStoryAttachments(t, msgs)
			if !strings.Contains(msgs[2].Content, "<source_guide ") || !strings.Contains(msgs[2].Content, "暗门") {
				t.Fatal("来源版开场未使用房间绑定的原文导览")
			}
			return toolRound(storyImageCall("map", mapFile.Path), storyImageCall("dup", mapFile.Path), storyImageCall("letter", letter.Path),
				fakeToolCall("read", "read_story", `{"start_line":3,"start_column":2}`)), nil
		case 2:
			checkStoryAttachments(t, msgs, mapFile, letter)
			if !isToolRejected(storyCallReceipt(t, msgs, "dup")) || !strings.Contains(storyCallReceipt(t, msgs, "read"), `page="2">门`) {
				t.Fatal("同批重复图片未拒绝，或原文工具参数未正确解码")
			}
			return toolRound(storyImageCall("again", mapFile.Path)), nil
		case 3:
			checkStoryAttachments(t, msgs, mapFile)
			if strings.Contains(storyCallReceipt(t, msgs, "again"), `cached="true"`) {
				t.Fatal("再次查看同一张图片不应命中文字缓存")
			}
			return toolRound(storyImageCall("over", letter.Path)), nil
		case 4:
			checkStoryAttachments(t, msgs)
			if got := storyCallReceipt(t, msgs, "over"); !isToolRejected(got) || !strings.Contains(got, "上限") {
				t.Fatal("超过周期配额的图片未拒绝")
			}
			return toolRound(fakeToolCall("scene", "begin_scene", `{"nsfw":false}`)), nil
		case 5:
			checkStoryAttachments(t, msgs)
			return sceneRound("港口起雾了。", storyAskCall()), nil
		default:
			t.Fatal("不应重复执行主持请求")
			return llm.ToolChatResult{}, nil
		}
	}}
	other := &scriptedDirectorProvider{script: func(int, []llm.ChatMessage) (llm.ToolChatResult, error) {
		t.Fatal("不应向另一个模型发出请求")
		return llm.ToolChatResult{}, nil
	}}
	setRouteHandles(t, actx.Sid, other, provider, false)
	useFakeClassifier(t, nsfwRouteNSFW)
	handles, err := getCachedAgents(actx.Sid)
	if err != nil {
		t.Fatal(err)
	}
	handles[models.AgentRoleDirectorNSFW].config.SupportsImageInput = true
	out, err := run(context.Background(), *g)
	if err != nil || out.Stop != StopNone || out.DirectorSteps != 5 || len(published) != 2 || other.callCount() != 0 {
		t.Fatalf("私有查询不能增加公开消息或切换模型：%+v，%v", out, err)
	}
	for _, msg := range progress {
		if strings.Contains(msg, "私密") || strings.Contains(msg, "story") || strings.Contains(msg, "暗门") {
			t.Fatalf("进度泄露原件：%s", msg)
		}
	}
	for _, ro := range published {
		if ro.Snapshot.pendingScene != nil || len(ro.Events) != 0 || len(ro.Items) != 1 || len(ro.Items[0].Illustrations) != 0 || strings.Contains(ro.Items[0].Text, "私密") {
			t.Fatal("私有附件不能进入配图或玩家消息")
		}
	}
	saved, err := json.Marshal(loadTranscript(t, actx.Sid, "director"))
	if err != nil || bytes.Contains(saved, []byte("附件按本批")) || bytes.Contains(saved, []byte(base64.StdEncoding.EncodeToString(mapFile.OriginalBytes))) {
		t.Fatal("附件或一次性说明被写入转录")
	}
}

func TestStorySourceFloorFailClosed(t *testing.T) {
	actx := storyTestActx(t, 7, "不应回读的故事")
	actx.GCtx.Session.Scenario.SourceBacked = true
	provider := &scriptedDirectorProvider{script: func(int, []llm.ChatMessage) (llm.ToolChatResult, error) {
		return toolRound(storyAskCall()), nil
	}}
	setFloorHandles(t, actx.GCtx.Session.ID, provider)
	out, err := run(context.Background(), *actx.GCtx)
	if err == nil || out.Stop != StopError || provider.callCount() != 0 || strings.Contains(err.Error(), "record not found") {
		t.Fatalf("原件缺失应在请求前停止，不泄露数据库细节：%+v，%v", out, err)
	}
}

func TestStoryImageUnavailable(t *testing.T) {
	linked := storyTestImage(t, "海图.png", "png")
	unlinked := storyTestImage(t, "海图2.png", "png")
	unlinked.Origin = ""
	actx := storySourceFixture(t, "门厅\n楼梯\n暗门", linked, unlinked, storyTextFile("海图2.txt", "同名不等于关联"))
	actx.images.enabled = false
	call := ToolCall{Action: ToolReadStoryImage, Path: linked.Path}
	got := storyReceipt(t, actx, call)
	if !isToolRejected(got) || !strings.Contains(got, `linked_text path="原文/灯塔&amp;&quot;夜&quot;.pdf" page="2" start_line="3"`) {
		t.Fatalf("无视觉能力时仅可引用已关联的原文：%s", got)
	}
	if !strings.Contains(got, "同页原文节选，不是图像描述：暗门") || strings.Contains(got, "楼梯") {
		t.Fatal("只应附上与图片页码一致的原文")
	}
	for _, path := range []string{unlinked.Path, "不存在.png", "../海图.png", ""} {
		got := storyReceipt(t, actx, ToolCall{Action: ToolReadStoryImage, Path: path})
		if !isToolRejected(got) || strings.Contains(got, "linked_text") || strings.Contains(got, "海图2.txt") {
			t.Fatalf("没有关联原文的图片不能猜测资料：%s", got)
		}
	}
	actx.images.enabled = true
	if err := models.DB.Model(&models.ScenarioSourceFile{}).Where("path = ?", linked.Path).Update("original_bytes", []byte("损坏")).Error; err != nil {
		t.Fatal(err)
	}
	got = storyReceipt(t, actx, call)
	if !isToolRejected(got) || !strings.Contains(got, "linked_text") || actx.images.count != 0 || len(actx.images.pending) != 0 {
		t.Fatalf("损坏图片不能附送或占用名额：%s", got)
	}
}

func TestStoryImageUnsupportedRetry(t *testing.T) {
	file := storyTestImage(t, "海图.png", "png")
	actx := storySourceFixture(t, "门厅\n楼梯\n暗门", file)
	provider := &scriptedDirectorProvider{script: func(n int, msgs []llm.ChatMessage) (llm.ToolChatResult, error) {
		switch n {
		case 1:
			return toolRound(storyImageCall("first", file.Path)), nil
		case 2:
			checkStoryAttachments(t, msgs, file)
			return llm.ToolChatResult{}, errors.New("HTTP 400: this model does not support image inputs")
		case 3:
			checkStoryAttachments(t, msgs)
			if m := msgs[len(msgs)-1]; m.Role != "user" || !strings.Contains(m.Content, "本次没有收到附件") {
				t.Fatal("纯文字重试没有说明图片不可用")
			}
			return toolRound(storyImageCall("second", file.Path)), nil
		case 4:
			checkStoryAttachments(t, msgs)
			if got := storyCallReceipt(t, msgs, "second"); !isToolRejected(got) || !strings.Contains(got, "linked_text") {
				t.Fatal("已确认不支持图片的周期不能再次附图")
			}
			return toolRound(storyAskCall()), nil
		default:
			t.Fatal("不应多次重试")
			return llm.ToolChatResult{}, nil
		}
	}}
	setFloorHandles(t, actx.Sid, provider)
	handles, err := getCachedAgents(actx.Sid)
	if err != nil {
		t.Fatal(err)
	}
	cfg := handles[models.AgentRoleDirector].config
	cfg.SupportsImageInput = true
	out, err := run(context.Background(), *actx.GCtx)
	if err != nil || out.Stop != StopNone || out.Messages != 1 || out.DirectorSteps != 3 || provider.callCount() != 4 || !cfg.SupportsImageInput {
		t.Fatalf("重试应只影响本周期的单个请求，不改变配置或多次结算：%+v，%v", out, err)
	}
	saved, err := json.Marshal(loadTranscript(t, actx.Sid, "director"))
	if err != nil || bytes.Contains(saved, []byte("本次没有收到附件")) {
		t.Fatal("重试说明不应进入长期历史")
	}
}

func TestStoryImageProviderAttempts(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		partial, unsupported, retryFails bool
	}{
		{name: "明确不支持图片时只补发一次纯文本", unsupported: true},
		{name: "补发失败不再重试", unsupported: true, retryFails: true},
		{name: "普通错误不降级"},
		{name: "已输出时不能重发", partial: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := storyTestImage(t, "私下查阅.png", "png")
			actx := storySourceFixture(t, "原文", file)
			fr := floorRun{ctx: t.Context(), gctx: actx.GCtx, images: storyImages{enabled: true}}
			actx.images = &fr.images
			call := storyImageCall("map", file.Path)
			body := storyReceipt(t, actx, ToolCall{Action: ToolReadStoryImage, Path: file.Path, CallID: call.ID})
			msgs := []llm.ChatMessage{ckAssistant(call), ckTool(call.ID, renderDirectorToolResult(call, toolOutcome{result: body}))}
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := requests.Add(1)
				data, err := io.ReadAll(r.Body)
				if err != nil || bytes.Contains(data, []byte(base64.StdEncoding.EncodeToString(file.OriginalBytes))) != (n == 1) ||
					bytes.Contains(data, []byte("本次没有收到附件")) != (n == 2) {
					t.Errorf("第 %d 次请求的附件或重试说明不符", n)
				}
				if tc.partial || n == 2 && !tc.retryFails {
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, `data: {"id":"x","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"收到"}}]}`+"\n\n")
					if tc.partial {
						io.WriteString(w, `data: {"error":{"message":"This model does not support image inputs."}}`+"\n\n")
						return
					}
					io.WriteString(w, `data: {"id":"x","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				if tc.unsupported {
					io.WriteString(w, `{"error":{"message":"This model does not support image inputs.","type":"invalid_request_error"}}`)
				} else {
					io.WriteString(w, `{"error":{"message":"Bad request","type":"invalid_request_error"}}`)
				}
			}))
			defer server.Close()
			p := llm.NewProviderFromConfig(&models.LLMProviderConfig{Provider: "openai", BaseURL: server.URL, APIKey: "test"}, "test-model", 100, 0, false, "", 0, false)
			result, err := fr.callWithStoryImages(p, "test:director", msgs, nil)
			want := int32(1)
			if tc.unsupported {
				want++
			}
			success := tc.unsupported && !tc.retryFails
			if requests.Load() != want || fr.images.enabled == tc.unsupported || (err == nil) != success || success && result.Content != "收到" || errors.Is(err, llm.ErrPartialToolResponse) != tc.partial {
				t.Fatalf("请求次数 %d，图片开关 %t，错误 %v", requests.Load(), fr.images.enabled, err)
			}
		})
	}
}

func TestStoryImageRequiresMatchingReceipt(t *testing.T) {
	file := storyTestImage(t, "海图.png", "png")
	actx := storySourceFixture(t, "门厅\n楼梯\n暗门", file)
	fr := floorRun{ctx: context.Background(), gctx: actx.GCtx, images: storyImages{enabled: true}}
	actx.images = &fr.images
	call := storyImageCall("图", file.Path)
	body := storyReceipt(t, actx, ToolCall{Action: ToolReadStoryImage, Path: file.Path, CallID: call.ID})
	msgs := []llm.ChatMessage{
		ckAssistant(call), ckTool(call.ID, renderDirectorToolResult(call, toolOutcome{result: body})),
		ckAssistant(call), ckTool(call.ID, renderDirectorToolResult(call, toolOutcome{reject: "未执行"})),
	}
	provider := &scriptedDirectorProvider{script: func(int, []llm.ChatMessage) (llm.ToolChatResult, error) {
		t.Fatal("本批次没有成功回执，不应发送任何文件")
		return llm.ToolChatResult{}, nil
	}}
	if _, _, err := fr.callRound(1, provider, "测试", msgs, nil); err == nil || len(fr.images.pending) != 0 {
		t.Fatal("不应以旧批次的同编号回执发送本批次附件")
	}
}

func TestStoryImageUnsupportedMessages(t *testing.T) {
	for _, message := range []string{
		`HTTP 400: Invalid content type. 'image_url' is only supported by certain models.`,
		`image input is not supported by this model`,
		`Unsupported image input`,
		`当前模型不支持图片输入。`,
	} {
		if !unsupportedStoryImage(errors.New(message), llm.ToolChatResult{}) {
			t.Errorf("未识别明确的图片输入能力错误：%s", message)
		}
	}
}

func TestStoryImageNoRetryAfterOutputOrOtherErrors(t *testing.T) {
	for _, tc := range []struct {
		name, failure string
		partial       llm.ToolChatResult
	}{
		{"普通请求错误", "HTTP 400: bad request", llm.ToolChatResult{}},
		{"格式错误", "HTTP 400: unsupported image format", llm.ToolChatResult{}},
		{"分辨率不符", "image input is not supported at this resolution", llm.ToolChatResult{}},
		{"生成了文字", "image input is not supported", llm.ToolChatResult{Content: "正文"}},
		{"已调用工具", "image input is not supported", toolRound(storyAskCall())},
		{"已开始推理", "image input is not supported", llm.ToolChatResult{Reasoning: "判断"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := storyTestImage(t, "海图.png", "png")
			actx := storySourceFixture(t, "门厅\n楼梯\n暗门", file)
			fr := floorRun{ctx: context.Background(), gctx: actx.GCtx, images: storyImages{enabled: true}}
			actx.images = &fr.images
			body := storyReceipt(t, actx, ToolCall{Action: ToolReadStoryImage, Path: file.Path, CallID: "图"})
			msgs := []llm.ChatMessage{{Role: "tool", ToolCallID: "图", Content: body}}
			failure := errors.New(tc.failure)
			provider := &scriptedDirectorProvider{script: func(int, []llm.ChatMessage) (llm.ToolChatResult, error) { return tc.partial, failure }}
			_, _, err := fr.callRound(1, provider, "测试", msgs, nil)
			if !errors.Is(err, failure) || provider.callCount() != 1 || !fr.images.enabled || len(fr.images.pending) != 0 {
				t.Fatalf("不能吞掉模型错误、重放请求或遗留附件：%v", err)
			}
		})
	}
}
