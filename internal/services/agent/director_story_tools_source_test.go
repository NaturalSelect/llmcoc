package agent

import (
	"encoding/xml"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

const storyTestPrimary = `原文/灯塔&"夜".pdf`

func storyTextFile(path, text string) models.ScenarioSourceFile {
	return models.ScenarioSourceFile{Path: path, Kind: "txt", Text: text, OriginalBytes: []byte(text)}
}

func storySourceFixture(t *testing.T, text string, extra ...models.ScenarioSourceFile) ActionContext {
	t.Helper()
	const sid = 713
	newFloorSession(t, sid)
	scenario := models.Scenario{ID: 17, Name: "灯塔", SourceBacked: true}
	if err := models.DB.Create(&scenario).Error; err != nil {
		t.Fatal(err)
	}
	primary := storyTextFile(storyTestPrimary, text)
	primary.Kind = "pdf"
	primary.PageLines.Data = []int{1, 3}
	header := models.ScenarioSource{ScenarioID: scenario.ID, PrimaryPath: primary.Path}
	if err := models.StoreScenarioSource(models.DB, header, append([]models.ScenarioSourceFile{primary}, extra...)); err != nil {
		t.Fatal(err)
	}
	source, err := models.OpenScenarioSource(models.DB, scenario.ID)
	if err != nil {
		t.Fatal(err)
	}
	g := newDirectorRunGctx(sid, 1, "观察窗边")
	g.Session.Scenario, g.Session.ScenarioID = scenario, scenario.ID
	return ActionContext{GCtx: &g, Sid: sid, source: source, images: &storyImages{enabled: true}}
}

func storyReceipt(t *testing.T, actx ActionContext, call ToolCall) string {
	t.Helper()
	results := actionRegistry[call.Action].Execute(call, actx)
	if len(results) != 1 || results[0].Action != call.Action || len(results[0].Events) != 0 || results[0].keeperStateChanged {
		t.Fatalf("查询不能产生事件或状态变更：%+v", results)
	}
	body := results[0].Result
	assertWellFormedXML(t, string(call.Action), body)
	return body
}

func TestStorySourcePlanNeedsDate(t *testing.T) {
	actx := storySourceFixture(t, "待定")
	room := &actx.GCtx.Session
	room.GameTime, room.GameStartTime = "", ""
	room.KPContinuity.Data = nil
	result := hintAction{}.Execute(ToolCall{HintScope: "day", Hint: "还未定时"}, actx)
	if !isToolRejected(result[0].Result) || currentDayPlan(room) != nil || checkDayPlanBatch(room, []llm.ToolCall{sceneAsk()}) == "" {
		t.Fatal("原文没有开局日期时不能把空日期当成今天")
	}
}

func TestStorySourceQueries(t *testing.T) {
	actx := storySourceFixture(t, "标题\n旧船\n灯火<&>\f\n暗号", storyTextFile("附录.txt", "灯影\r\n底稿"))
	listing := storyReceipt(t, actx, ToolCall{Action: ToolListStoryFiles})
	for _, want := range []string{`path="原文/灯塔&amp;&quot;夜&quot;.pdf"`, `primary="true"`, `pages="2"`, `ocr="false"`, `path="附录.txt"`} {
		if !strings.Contains(listing, want) {
			t.Errorf("文件清单缺少 %s：%s", want, listing)
		}
	}
	if strings.Contains(listing, "底稿") || strings.Contains(listing, "暗号") {
		t.Fatal("清单不应展开正文")
	}
	read := storyReceipt(t, actx, ToolCall{Action: ToolReadStory, StartLine: 2, LineCount: 2, StartColumn: 2})
	for _, want := range []string{`path="原文/灯塔&amp;&quot;夜&quot;.pdf"`, `number="2" page="1">船`, `number="3" page="2">灯火&lt;&amp;&gt;`, `next_start_line="4"`, `next_start_column="1"`} {
		if !strings.Contains(read, want) {
			t.Errorf("主文档读取缺少 %s：%s", want, read)
		}
	}
	all := storyReceipt(t, actx, ToolCall{Action: ToolGrepStory, Pattern: "灯"})
	for _, want := range []string{`matches="2"`, `shown="2"`, `path="附录.txt"`, `1:灯影`, `2-底稿`, `page="2">3:灯火&lt;&amp;&gt;`} {
		if !strings.Contains(all, want) {
			t.Errorf("跨文件检索缺少 %s：%s", want, all)
		}
	}
	zero := 0
	only := storyReceipt(t, actx, ToolCall{Action: ToolGrepStory, Pattern: "灯影$", Path: "附录.txt", ContextLines: &zero})
	if !strings.Contains(only, `matches="1"`) || !strings.Contains(only, "灯影") || strings.Contains(only, "底稿") || strings.Contains(only, "灯火") {
		t.Fatalf("路径与零行上下文没有生效：%s", only)
	}
}

func TestStorySourceBoundedListAndSearch(t *testing.T) {
	var extra []models.ScenarioSourceFile
	for i := 0; i < 12; i++ {
		extra = append(extra, storyTextFile(fmt.Sprintf("%d%s.txt", i, strings.Repeat(`"`, 490)), "未命中"))
	}
	actx := storySourceFixture(t, strings.Repeat(strings.Repeat("&", 500)+"灯\n", 80), extra...)
	for cursor := 0; cursor < len(actx.source.Files); {
		got := storyReceipt(t, actx, ToolCall{Action: ToolListStoryFiles, Cursor: cursor})
		var page struct {
			Next  int `xml:"next_cursor,attr"`
			Files []struct {
				Path string `xml:"path,attr"`
			} `xml:"file"`
		}
		if err := xml.Unmarshal([]byte(got), &page); err != nil || len(page.Files) == 0 || utf8.RuneCountInString(got) > storyListMaxRunes {
			t.Fatalf("清单分页不合法，起点 %d：%v", cursor, err)
		}
		for _, f := range page.Files {
			if f.Path != actx.source.Files[cursor].Path {
				t.Fatalf("清单重复、漏项或乱序：%d", cursor)
			}
			cursor++
		}
		if cursor < len(actx.source.Files) && page.Next != cursor || cursor == len(actx.source.Files) && page.Next != 0 {
			t.Fatalf("游标 %d 与已展示的 %d 项不一致", page.Next, cursor)
		}
	}
	five := 5
	got := storyReceipt(t, actx, ToolCall{Action: ToolGrepStory, Pattern: "&", ContextLines: &five})
	if utf8.RuneCountInString(got) > storyGrepMaxRunes || !strings.Contains(got, `matches="80"`) || !strings.Contains(got, `truncated="true"`) || !strings.Contains(got, "1:&amp;") {
		t.Fatalf("首个相连命中块没有按转义后长度截断：%.200s", got)
	}
	got = storyReceipt(t, actx, ToolCall{Action: ToolGrepStory, Pattern: "灯"})
	if !strings.Contains(got, `column="501"`) || !strings.Contains(got, "1:灯") {
		t.Fatalf("长行尾部的命中应可定位：%.200s", got)
	}
}

func TestStorySourceLongLineCursor(t *testing.T) {
	original := strings.Repeat("字𠮷&<水>", 4000)
	actx := storySourceFixture(t, "首\n次\n"+original+"\n末尾")
	call := ToolCall{Action: ToolReadStory, StartLine: 3, StartColumn: 1}
	var joined strings.Builder
	for call.StartLine != 0 {
		got := storyReceipt(t, actx, call)
		var page struct {
			NextLine   int `xml:"next_start_line,attr"`
			NextColumn int `xml:"next_start_column,attr"`
			Lines      []struct {
				Text string `xml:",chardata"`
				Page int    `xml:"page,attr"`
			} `xml:"line"`
		}
		if err := xml.Unmarshal([]byte(got), &page); err != nil || utf8.RuneCountInString(got) > storyReadMaxRunes || len(page.Lines) == 0 {
			t.Fatalf("长行分页不合法：%v", err)
		}
		for _, line := range page.Lines {
			if line.Page != 2 {
				t.Fatalf("长行分页时丢失原页码：%d", line.Page)
			}
			joined.WriteString(line.Text)
		}
		if page.NextLine != 0 && (page.NextLine < call.StartLine || page.NextLine == call.StartLine && page.NextColumn <= call.StartColumn) {
			t.Fatal("续读游标未推进")
		}
		call.StartLine, call.StartColumn = page.NextLine, page.NextColumn
	}
	if joined.String() != original+"末尾" {
		t.Fatal("多字节字符或 XML 实体在续读时被重复、截断或跳过")
	}
}

func TestStorySourceIsolationAndErrors(t *testing.T) {
	actx := storySourceFixture(t, "甲\n乙\n丙")
	for _, call := range []ToolCall{
		{Action: ToolListStoryFiles, Cursor: -1}, {Action: ToolListStoryFiles, Cursor: 1},
		{Action: ToolReadStory, Path: "../原文"}, {Action: ToolReadStory, StartColumn: 2},
		{Action: ToolGrepStory, Path: "/原文", Pattern: "."}, {Action: ToolGrepStory, Pattern: "(<假标签>"},
		{Action: ToolGrepStory, Pattern: strings.Repeat(".", 513)}, {Action: ToolReadStoryImage, Path: storyTestPrimary},
	} {
		if got := storyReceipt(t, actx, call); !isToolRejected(got) {
			t.Errorf("非法参数未拒绝：%s", got)
		}
	}
	if err := models.DB.Migrator().DropTable(&models.ScenarioSourceFile{}); err != nil {
		t.Fatal(err)
	}
	for _, action := range []ToolCallType{ToolReadStory, ToolGrepStory} {
		got := storyReceipt(t, actx, ToolCall{Action: action, Pattern: "."})
		if got != storyTextUnavailable {
			t.Fatalf("读库失败不应泄露错误或查旧日志：%s", got)
		}
	}
	actx.GCtx.Session.ScenarioID++
	if got := storyReceipt(t, actx, ToolCall{Action: ToolListStoryFiles}); !isToolRejected(got) {
		t.Fatal("不能列出其他模组的清单")
	}
}

func TestStorySourcePolicyAndLegacy(t *testing.T) {
	actx := storyTestActx(t, 7, "旧稿", " ")
	if got := storyReceipt(t, actx, ToolCall{Action: ToolReadStory}); !isToolRejected(got) {
		t.Fatal("最新日志无原文时不应回读旧稿")
	}
	_, names, _ := buildToolState(directorTools())
	for _, action := range []ToolCallType{ToolListStoryFiles, ToolReadStoryImage} {
		if !names[string(action)] || !guardSigWithResult[action] || directorSideEffect(action) || guardCacheable[action] != (action == ToolListStoryFiles) {
			t.Fatalf("工具 %s 的注册、只读或缓存策略错误", action)
		}
		if got := storyReceipt(t, actx, ToolCall{Action: action}); !isToolRejected(got) {
			t.Fatalf("旧模组不应提供 %s", action)
		}
		query := policyCall(string(action), `{}`)
		var g GameContext
		policy := directorBatchPolicy(nil, nil, new(bool), &g, func(string) {})
		if reject := policy([]llm.ToolCall{query}); reject != "" {
			t.Fatalf("无日程也应允许查询：%s", reject)
		}
		for _, name := range []string{"begin_scene", "narrate", "ask_players", "end_game"} {
			if noEncounterBatchPolicy()([]llm.ToolCall{query, policyCall(name, `{"reply":"回应"}`)}) == "" {
				t.Fatalf("%s 不能与 %s 同批", action, name)
			}
		}
		if noEncounterBatchPolicy()([]llm.ToolCall{query, policyCall("ask_players", `{"relay":true}`)}) == "" {
			t.Fatal("查询不能搭配无声交棒")
		}
	}
}
