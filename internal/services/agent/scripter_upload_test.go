// NOTE: 上传只提取开团设置；所有调用由脚本驱动，不访问真实模型。
package agent

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

const minimalSetup = `{"name":"《河边旧站》","public_setting":"请到车站迎接旅客。"}`

func setupTestHandle(role models.AgentRole, fake *sequentialFakeProvider) agentHandle {
	return agentHandle{
		provider: fake,
		config:   &models.AgentConfig{Role: role, IsActive: true},
		enabled:  true,
	}
}

func setupResponse(raw string) llm.ToolChatResult {
	return llm.ToolChatResult{ToolCalls: []llm.ToolCall{fakeToolCall("setup", toolNameSubmitSetup, raw)}}
}

func TestRunCompileStoryWithProgress_MissingDocument(t *testing.T) {
	for _, text := range []string{"", " \n ", strings.Repeat("a", 512<<10+1)} {
		_, err := RunCompileStoryWithProgress(t.Context(), CompileStoryRequest{StoryDocument: text}, nil)
		if err == nil {
			t.Error("空白或过长的故事文档应在加载模型之前被拒绝")
		}
	}
}

func TestSetupUpload(t *testing.T) {
	const document = "  原稿里的私密事实\n返乡：恢复 1D6+2；失约：损失 3；留守：无变化。\n"
	fake := &sequentialFakeProvider{toolResponses: []llm.ToolChatResult{
		setupResponse(`{"name":"旧渡口","public_setting":"港口将举办灯会。","min_players":2,"max_players":3,"difficulty":"hard",
			"recommended_skills":["侦查","图书馆使用"],"game_start_time":"1924-02-29T18:35",
			"ending_san":[{"name":"返乡","expression":"+1d6+2"},{"name":"失约","expression":"-3"},{"name":"留守","expression":"0"}]}`),
	}}
	room := &scripterRoom{compiler: setupTestHandle(models.AgentRoleCompiler, fake), req: ScenarioCreationRequest{Name: "  指定名称  "}}
	var progress []string
	ctx := room.start(t.Context(), func(stage, status, detail string) {
		progress = append(progress, stage+":"+status+":"+detail)
	})
	out, err := room.setupScenario(ctx, StoryOutput{Document: document})
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.recordedKeys) != 1 || !strings.HasSuffix(fake.recordedKeys[0], ":compiler") || len(fake.recordedTools[0]) != 1 || fake.recordedTools[0][0].Name != "submit_setup" {
		t.Fatal("指定名称的上传只能调用一次开团设置工具，不需要故事作者、QA 或律师")
	}
	if !json.Valid(fake.recordedTools[0][0].Parameters) || !strings.Contains(string(fake.recordedTools[0][0].Parameters), `"additionalProperties":false`) {
		t.Error("工具定义应为禁止额外字段的 JSON 对象")
	}
	if out.StoryDocument != document || fake.recordedMessages[0][1].Content != document || out.GeneratedAnchor != "" {
		t.Error("上传必须保留原文且不提取神话锚点")
	}
	if out.Draft.Name != "指定名称" || out.Draft.MinPlayers != 2 || out.Draft.MaxPlayers != 3 || out.Draft.Difficulty != "hard" {
		t.Error("应保留指定名称、原文人数和难度")
	}
	wantContent := models.ScenarioContent{Setting: "港口将举办灯会。", GameStartTime: "1924-02-29T18:35"}
	if out.Draft.Description != wantContent.Setting || !reflect.DeepEqual(out.Draft.Content, wantContent) {
		t.Error("公开内容只能包括简介和开局时间")
	}
	wantSAN := []models.EndingSAN{{Name: "返乡", Sign: 1, Expression: "1D6+2"}, {Name: "失约", Sign: -1, Expression: "3"}, {Name: "留守", Sign: 1, Expression: "0"}}
	if !slices.Equal(out.EndingSAN, wantSAN) || !slices.Equal(out.RecommendedSkills, []string{"侦查", "图书馆使用"}) || out.Reward != nil {
		t.Error("推荐技能或结局理智变化没有按原文提取，或生成了额外奖励")
	}
	logText := strings.Join(progress, "\n") + out.GenerationLog
	if !strings.Contains(logText, "setup:start") || !strings.Contains(logText, "setup:done") || !strings.Contains(out.GenerationLog, "setup_round_1") {
		t.Error("缺少开团设置进度或调用记录")
	}
	for _, forbidden := range []string{"原稿里的私密事实", "返乡", "1D6+2", "anchor_extract", "logic_review", "compile:", "normalize:", "reward_agent", "title:"} {
		if strings.Contains(logText, forbidden) {
			t.Errorf("进度或日志不应包含 %s", forbidden)
		}
	}
}

func TestSetupDefaultsAndFallback(t *testing.T) {
	fake := &sequentialFakeProvider{toolResponses: []llm.ToolChatResult{setupResponse(minimalSetup)}}
	room := &scripterRoom{architect: setupTestHandle(models.AgentRoleArchitect, fake)}
	out, err := room.setupScenario(t.Context(), StoryOutput{Document: "原题：河边旧站。请到车站迎接旅客。"})
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.recordedTools) != 1 || !strings.HasSuffix(fake.recordedKeys[0], ":architect") {
		t.Error("未配置提取角色时应回落到故事作者")
	}
	if out.Draft.Name != "河边旧站" || out.Draft.MinPlayers != 1 || out.Draft.MaxPlayers != 4 || out.Draft.Difficulty != "normal" {
		t.Error("拟题失败时应保留原题；缺省人数和难度应为 1–4 人、普通")
	}
	if out.Draft.Content.GameStartTime != "" || len(out.EndingSAN) != 0 || len(out.RecommendedSkills) != 0 || out.Reward != nil {
		t.Error("不得推测缺失的时间、技能、结局或奖励")
	}
	if _, err := (&scripterRoom{}).setupScenario(t.Context(), StoryOutput{Document: "正文"}); err == nil {
		t.Error("没有可用提取模型时应失败")
	}
}

func TestSetupRejectsInvalidSubmissions(t *testing.T) {
	for _, tc := range []struct{ name, raw string }{
		{"缺少题名", `{"public_setting":"开场"}`},
		{"空题名", `{"name":"《》","public_setting":"开场"}`},
		{"空简介", `{"name":"车站","public_setting":" "}`},
		{"简介过长", `{"name":"车站","public_setting":"` + strings.Repeat("甲", 301) + `"}`},
		{"重名键", `{"name":"甲","name":"乙","public_setting":"开场"}`},
		{"大小写错位", `{"Name":"甲","public_setting":"开场"}`},
		{"尾随对象", minimalSetup + `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := parseSetup(tc.raw); err == nil {
				t.Error("非法提交不应被接收")
			}
		})
	}
	for _, tc := range []struct{ name, field string }{
		{"剧情字段", `"scenes":[]`},
		{"锚点", `"mythos_anchor":"旧神"`},
		{"下限为零", `"min_players":0`},
		{"人数超限", `"max_players":5`},
		{"人数倒置", `"min_players":3,"max_players":2`},
		{"无效难度", `"difficulty":"random"`},
		{"重复技能", `"recommended_skills":["侦查","侦查"]`},
		{"非技能", `"recommended_skills":["侦查（困难）"]`},
		{"超过六项", `"recommended_skills":["侦查","闪避","斗殴","心理学","魅惑","急救","医学"]`},
		{"不存在的日期", `"game_start_time":"1923-02-29T08:00"`},
		{"带秒", `"game_start_time":"1923-05-01T08:00:00"`},
		{"空格分隔", `"game_start_time":"1923-05-01 08:00"`},
		{"带时区", `"game_start_time":"1923-05-01T08:00Z"`},
		{"结局额外字段", `"ending_san":[{"name":"归来","expression":"+1","trigger":"私密条件"}]`},
		{"结局重名", `"ending_san":[{"name":"归来","expression":"+1"},{"name":" 归来 ","expression":"-1"}]`},
		{"缺少结局名", `"ending_san":[{"expression":"+1"}]`},
		{"无符号骰值", `"ending_san":[{"name":"归来","expression":"1D6"}]`},
		{"无符号整数", `"ending_san":[{"name":"归来","expression":"2"}]`},
		{"超限骰值", `"ending_san":[{"name":"归来","expression":"+101D6"}]`},
		{"空值", `"ending_san":null`},
		{"奖励不是简短物品概念", `"reward_concept":"` + strings.Repeat("甲", 201) + `"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := strings.TrimSuffix(minimalSetup, "}") + "," + tc.field + "}"
			if _, _, err := parseSetup(raw); err == nil {
				t.Error("非法字段不应被忽略或替换")
			}
		})
	}
}

func TestSetupCorrectionsBounded(t *testing.T) {
	bad := setupResponse(`{"name":"不合格","public_setting":"开场","clues":["私有线索"]}`)
	fake := &sequentialFakeProvider{}
	for range setupMaxRounds {
		fake.toolResponses = append(fake.toolResponses, bad)
	}
	fake.toolResponses = append(fake.toolResponses, setupResponse(minimalSetup))
	room := &scripterRoom{compiler: setupTestHandle(models.AgentRoleCompiler, fake)}
	out, err := room.setupScenario(t.Context(), StoryOutput{Document: "私有原文"})
	if err == nil || strings.Contains(err.Error(), "私有") || !reflect.DeepEqual(out, ScenarioCreationOutput{}) {
		t.Fatal("修正用尽应拒绝整份提交，不返回草稿或私有信息")
	}
	if len(fake.recordedKeys) != setupMaxRounds {
		t.Error("开团设置修正轮次不符")
	}
}

func TestSetupPDFAndCorrections(t *testing.T) {
	pdf := llm.FileInput{MediaType: "application/pdf", Filename: "原稿.pdf", Data: []byte("%PDF-1.7 fixture")}
	story := StoryOutput{pdf: pdf, Document: "本地存档的文字"}
	architect := &sequentialFakeProvider{jsonResponses: []string{titleJSON("旧站的旅客")}}
	compiler := &sequentialFakeProvider{toolResponses: []llm.ToolChatResult{
		{Content: minimalSetup},
		{ToolCalls: []llm.ToolCall{fakeToolCall("a", toolNameSubmitSetup, minimalSetup), fakeToolCall("b", toolNameAskLawyer, `{}`)}},
		setupResponse(`{"name":"坏稿","public_setting":"开场","extra":true}`),
		setupResponse(minimalSetup),
	}}
	room := &scripterRoom{architect: setupTestHandle(models.AgentRoleArchitect, architect), compiler: setupTestHandle(models.AgentRoleCompiler, compiler)}
	for _, flags := range [][2]bool{{false, false}, {true, false}, {false, true}} {
		room.architect.config.SupportsPDFInput = flags[0]
		room.compiler.config.SupportsPDFInput = flags[1]
		if _, err := room.setupScenario(t.Context(), story); err == nil || len(compiler.recordedKeys)+len(architect.recordedKeys) != 0 {
			t.Fatal("未同时允许 PDF 输入时不得发送附件")
		}
	}
	room.architect.config.SupportsPDFInput = true
	if limit := compileStoryPDFLimit(room.architect, room.compiler); limit != 20<<20 {
		t.Fatalf("PDF 上限不符：%d", limit)
	}
	out, err := room.setupScenario(t.Context(), story)
	if err != nil || out.Draft.Name != "旧站的旅客" || out.Iterations != 3 || len(compiler.recordedMessages) != 4 {
		t.Fatalf("纯文本、混批和多余字段应拒绝，修正后应接收并单独拟题：%v", err)
	}
	if out.StoryDocument != story.Document {
		t.Error("不应使用模型回复替换附件对应的存档文字")
	}
	for i, request := range compiler.recordedMessages {
		count := 0
		for _, msg := range request {
			if strings.Contains(msg.Content, story.Document) {
				t.Error("直传 PDF 时不得再发送存档文字")
			}
			for _, file := range msg.Files {
				count++
				if msg.Role != "user" || !strings.Contains(msg.Content, "PDF 附件") || file.MediaType != pdf.MediaType || file.Filename != pdf.Filename || !bytes.Equal(file.Data, pdf.Data) {
					t.Fatal("附件必须随原始用户消息发送且保持不变")
				}
			}
		}
		if count != 1 || i > 0 && !strings.Contains(request[len(request)-1].Content, "SYSTEM REJECT") {
			t.Fatal("修正时应在原对话给出拒绝回执，附件只出现一次")
		}
	}
	if len(architect.recordedMessages) != 1 || countTitleCalls(architect) != 1 {
		t.Fatal("故事作者只应收到拟题请求")
	}
	for _, msg := range architect.recordedMessages[0] {
		if len(msg.Files) != 0 || strings.Contains(msg.Content, pdf.Filename) {
			t.Fatal("拟题不得收到附件或文件名")
		}
	}
}
