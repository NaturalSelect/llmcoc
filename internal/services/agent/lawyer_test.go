package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
	"github.com/llmcoc/server/internal/services/rulebook"
)

// newLawyerTestHandle 构造一个仅用于 runLawyer 测试的 agentHandle。
func newLawyerTestHandle(prov llm.Provider) agentHandle {
	return agentHandle{
		provider: prov,
		config:   &models.AgentConfig{Role: models.AgentRoleLawyer, IsActive: true},
		enabled:  true,
	}
}

func responseArgsJSON(t *testing.T, ruling string) string {
	t.Helper()
	b, err := json.Marshal(map[string]string{"ruling": ruling})
	if err != nil {
		t.Fatalf("marshal response args: %v", err)
	}
	return string(b)
}

// NOTE: 计数没变就不能重写统计行：每次提交都会往 WAL 追加页，空闲时每 30 秒写一次会让日志一直涨。
func TestPersistLawyerCacheStats_SkipsWhenUnchanged(t *testing.T) {
	initAgentTestDB(t)
	if err := models.DB.AutoMigrate(&models.LawyerCacheStats{}); err != nil {
		t.Fatal(err)
	}
	prevFull, prevPartial, prevMiss := lawyerCache.HitStats()
	lastPersistedLawyerStats.saved = false
	t.Cleanup(func() {
		lawyerCache.SetStats(prevFull, prevPartial, prevMiss)
		lastPersistedLawyerStats.saved = false
	})
	load := func() models.LawyerCacheStats {
		var row models.LawyerCacheStats
		if err := models.DB.First(&row, 1).Error; err != nil {
			t.Fatalf("load stats row: %v", err)
		}
		return row
	}

	lawyerCache.SetStats(1, 2, 3)
	persistLawyerCacheStats()
	first := load()

	persistLawyerCacheStats()
	if got := load(); !got.SavedAt.Equal(first.SavedAt) {
		t.Errorf("row rewritten without any change: saved_at %v -> %v", first.SavedAt, got.SavedAt)
	}

	lawyerCache.SetStats(1, 2, 4)
	persistLawyerCacheStats()
	got := load()
	if got.Misses != 4 || !got.SavedAt.After(first.SavedAt) {
		t.Errorf("changed counters not persisted: misses=%d saved_at %v -> %v", got.Misses, first.SavedAt, got.SavedAt)
	}
}

func mountLawyerTestBooks(t *testing.T, documents map[string]string) rulebook.SourcePaths {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	booksDir := filepath.Join(dir, "rulebooks")
	if err := os.Mkdir(booksDir, 0755); err != nil {
		t.Fatal(err)
	}
	paths := rulebook.SourcePaths{
		Rulebook:    filepath.Join(dir, "rules.local"),
		Spellbook:   filepath.Join(dir, "spells.local"),
		Monsterbook: filepath.Join(dir, "monsters.local"),
	}
	pathsByName := map[string]string{
		rulebook.RulebookPath:    paths.Rulebook,
		rulebook.SpellbookPath:   paths.Spellbook,
		rulebook.MonsterbookPath: paths.Monsterbook,
	}
	for _, source := range rulebook.Catalog() {
		content, ok := documents[source.Path]
		if !ok {
			continue
		}
		path := pathsByName[source.Path]
		if path == "" {
			path = filepath.Join(booksDir, source.Filename)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	books, err := rulebook.LoadFS(paths)
	if len(books.ListFiles()) != len(documents) {
		t.Fatalf("mounting test books: %v", err)
	}
	previous := rulebook.DefaultFS
	rulebook.DefaultFS = books
	t.Cleanup(func() { rulebook.DefaultFS = previous })
	return paths
}

func TestLawyerAttachesFiguresAfterToolResults(t *testing.T) {
	initSiteSettingTestDB(t)
	mountLawyerTestBooks(t, map[string]string{rulebook.RulebookPath: strings.Join([]string{
		"![入口](keeper-art/entry.png)", "![走廊](keeper-art/hall.png)",
		"![出口](keeper-art/exit.png)", "![地图](keeper-art/map.png)", "地图说明",
	}, "\n")})
	directory := filepath.Join("rulebooks", "keeper-art")
	if err := os.Mkdir(directory, 0755); err != nil {
		t.Fatal(err)
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"entry.png", "hall.png", "exit.png", "map.png"} {
		if err := os.WriteFile(filepath.Join(directory, name), encoded.Bytes(), 0644); err != nil {
			t.Fatal(err)
		}
	}

	imageCall := func(id string, line int) llm.ToolCall {
		return fakeToolCall(id, toolNameReadImage, fmt.Sprintf(`{"path":%q,"line":%d}`, rulebook.RulebookPath, line))
	}
	const cacheKey = "#测试图版专用键"
	prov := &sequentialFakeProvider{toolResponses: []llm.ToolChatResult{
		{ToolCalls: []llm.ToolCall{imageCall("early", 1)}},
		{ToolCalls: []llm.ToolCall{fakeToolCall("cache", toolNameSearchCache, `{"keyword":"#测试图版专用键"}`)}},
		{ToolCalls: []llm.ToolCall{imageCall("mixed", 1), fakeToolCall("early-answer", toolNameLawyerResponse, responseArgsJSON(t, "不要发布"))}},
		{ToolCalls: []llm.ToolCall{
			imageCall("entry", 1),
			fakeToolCall("text", toolNameReadLines, `{"path":"COC_kp.md","start":5,"end":5}`),
			imageCall("hall", 2), imageCall("exit", 3), imageCall("duplicate", 1), imageCall("limit", 4),
		}},
		{ToolCalls: []llm.ToolCall{fakeToolCall("save", toolNameSaveCache, `{"cache_key":"#测试图版专用键","ruling":"图版结果"}`)}},
		{ToolCalls: []llm.ToolCall{fakeToolCall("answer", toolNameLawyerResponse, responseArgsJSON(t, "见图版"))}},
	}}
	results := runLawyer(context.Background(), newLawyerTestHandle(prov), "核对图版布局")
	if len(results) != 1 || results[0].RuleText != "见图版" || len(prov.recordedMessages) != 6 {
		t.Fatalf("got %v from %d requests", results, len(prov.recordedMessages))
	}
	for _, earlier := range prov.recordedMessages[:4] {
		for _, msg := range earlier {
			if len(msg.Images) != 0 {
				t.Fatal("rejected image call attached input")
			}
		}
	}
	for id, want := range map[string]string{
		"early": "未知工具", "mixed": "不能与检索类工具", "text": "地图说明",
		"entry": "COC_kp.md:1", "hall": "COC_kp.md:2", "exit": "COC_kp.md:3",
		"duplicate": "已经", "limit": "最多", "save": "不写入文字裁定缓存",
	} {
		if reply := lawyerToolReply(t, prov, id); !strings.Contains(reply, want) {
			t.Errorf("%s reply = %q, want %q", id, reply, want)
		}
	}
	if _, saved := lawyerCache.Get(cacheKey); saved {
		t.Error("image-assisted ruling was saved to the text cache")
	}
	request := prov.recordedMessages[4]
	attachments := request[len(request)-3:]
	if lastTool := request[len(request)-4]; lastTool.Role != "tool" || lastTool.ToolCallID != "limit" {
		t.Error("first image did not follow all tool results")
	}
	for i, msg := range attachments {
		citation := fmt.Sprintf("%s:%d", rulebook.RulebookPath, i+1)
		if msg.Role != "user" || !strings.Contains(msg.Content, citation) || len(msg.Images) != 1 {
			t.Fatalf("unexpected attachment for %s", citation)
		}
		if img := msg.Images[0]; img.MediaType != "image/png" || !bytes.Equal(img.Data, encoded.Bytes()) {
			t.Errorf("wrong image media for %s", citation)
		}
	}
}

func lawyerToolReply(t *testing.T, prov *sequentialFakeProvider, callID string) string {
	t.Helper()
	for _, msg := range prov.recordedMessages[len(prov.recordedMessages)-1] {
		if msg.Role == "tool" && msg.ToolCallID == callID {
			return msg.Content
		}
	}
	t.Fatalf("tool reply for %q was not sent", callID)
	return ""
}

func TestLawyerFileToolSchemas(t *testing.T) {
	want := []struct {
		name     string
		required []string
	}{
		{"search_cache", []string{"keyword"}},
		{"list_files", nil},
		{"grep_all", []string{"keyword"}},
		{"grep", []string{"path", "keyword"}},
		{"read_lines", []string{"path", "start", "end"}},
		{"read_image", []string{"path", "line"}},
		{"save_cache", []string{"cache_key", "ruling"}},
		{"response", []string{"ruling"}},
	}
	tools := lawyerAllTools()
	if len(tools) != len(want) {
		t.Fatalf("expected %d tools, got %d", len(want), len(tools))
	}
	for i, expected := range want {
		var schema struct {
			Type       string                     `json:"type"`
			Properties map[string]json.RawMessage `json:"properties"`
			Required   []string                   `json:"required"`
		}
		tool := tools[i].def
		if err := json.Unmarshal(tool.Parameters, &schema); err != nil {
			t.Fatalf("%s schema: %v", tool.Name, err)
		}
		if tool.Name != expected.name || schema.Type != "object" || !slices.Equal(schema.Required, expected.required) || len(schema.Properties) != len(expected.required) {
			t.Errorf("tool %d: got %s %s, want %s with %v", i, tool.Name, tool.Parameters, expected.name, expected.required)
		}
	}
	for _, retired := range []string{"grep_spell", "grep_monster", "read_spell_lines", "read_monster_lines"} {
		if strings.Contains(lawyerSystemPromptBase+lawyerSystemPromptTail, retired) {
			t.Errorf("prompt mentions retired tool %q", retired)
		}
	}
	for _, source := range rulebook.Catalog() {
		if !strings.Contains(lawyerSystemPromptBase, source.Path+"："+source.Description) {
			t.Errorf("prompt omits source %q", source.Path)
		}
		if source.Filename != source.Path && strings.Contains(lawyerSystemPromptBase, source.Filename) {
			t.Errorf("prompt exposes a disk filename %q", source.Filename)
		}
	}
}

// TestBuildLawyerPromptDefaultRulesContainBannedSpells verifies that the five
// banned spells appear in the balance section when using default rules, and
// that they no longer appear hardcoded in lawyerSystemPromptBase.
func TestBuildLawyerPromptDefaultRulesContainBannedSpells(t *testing.T) {
	section := BuildLawyerPrompt(models.DefaultBalanceRules)

	bannedSpells := []string{"精神转移术", "精神交换术", "内心灵光唤醒术", "完善术", "伊格的尖牙"}
	for _, spell := range bannedSpells {
		if !strings.Contains(section, spell) {
			t.Errorf("balance section should contain banned spell %q", spell)
		}
	}

	// XML section tags must be present.
	if !strings.Contains(section, "<kp_balance_rules>") {
		t.Error("balance section should contain opening tag <kp_balance_rules>")
	}
	if !strings.Contains(section, "</kp_balance_rules>") {
		t.Error("balance section should contain closing tag </kp_balance_rules>")
	}

	// The hardcoded ban must have been removed from the base system prompt.
	for _, spell := range bannedSpells {
		if strings.Contains(lawyerSystemPromptBase, spell) {
			t.Errorf("hardcoded ban should be removed from lawyerSystemPromptBase; found %q", spell)
		}
	}
}

// TestBuildLawyerPromptCustomRulesReplacesDefault verifies that a custom rule
// replaces (not appends to) the default banned-spell list.
func TestBuildLawyerPromptCustomRulesReplacesDefault(t *testing.T) {
	custom := "自定义平衡规则：调查员不得使用大克苏鲁信仰。"
	section := BuildLawyerPrompt(custom)

	if !strings.Contains(section, custom) {
		t.Error("balance section should contain custom balance rule")
	}
	if strings.Contains(section, "精神转移术") {
		t.Error("custom rules should replace default; default banned spells should not appear")
	}
	if !strings.Contains(section, "<kp_balance_rules>") {
		t.Error("balance section opening tag should be present")
	}
}

// TestBuildLawyerPromptEmptyRulesReturnsEmpty verifies that an empty
// balanceRules value returns an empty string, producing no balance section.
func TestBuildLawyerPromptEmptyRulesReturnsEmpty(t *testing.T) {
	section := BuildLawyerPrompt("")

	if section != "" {
		t.Errorf("empty rules should return empty string, got %q", section)
	}
}

// TestLawyerSystemPromptAlwaysHasJSONConstraint verifies that the Lawyer system
// prompt (base + tail) always mandates giving the ruling only via the native
// "response" tool call and forces search_cache as the first tool call.
func TestLawyerSystemPromptAlwaysHasJSONConstraint(t *testing.T) {
	fullPrompt := lawyerSystemPromptBase + lawyerSystemPromptTail

	if !strings.Contains(fullPrompt, "只能通过工具调用") {
		t.Error("Lawyer system prompt must mandate giving the ruling only via tool calls")
	}
	if !strings.Contains(fullPrompt, "search_cache") {
		t.Error("Lawyer system prompt must mention search_cache as the mandatory first tool call")
	}
}

// TestBuildLawyerPromptOpenTagBeforeCloseTag verifies XML open tag appears before close tag.
func TestBuildLawyerPromptOpenTagBeforeCloseTag(t *testing.T) {
	section := BuildLawyerPrompt(models.DefaultBalanceRules)

	openIdx := strings.Index(section, "<kp_balance_rules>")
	closeIdx := strings.Index(section, "</kp_balance_rules>")
	if openIdx < 0 || closeIdx < 0 {
		t.Fatal("both opening and closing tags must be present")
	}
	if closeIdx < openIdx {
		t.Error("closing tag must appear after opening tag")
	}
}

// TestRunLawyerFirstRoundOnlySearchCache 验证第1轮只接受 search_cache：模型在第1轮
// 尝试调用 response 会被驱动器拒绝，循环继续到第2轮改用 search_cache 成功；同时每轮
// 发给模型的工具定义必须是同一份全集，否则 Anthropic 的 prompt cache 前缀会逐轮失效。
func TestRunLawyerFirstRoundOnlySearchCache(t *testing.T) {
	initSiteSettingTestDB(t)

	prov := &sequentialFakeProvider{
		toolResponses: []llm.ToolChatResult{
			// 第1轮：违规尝试直接 response，应被拒绝（此阶段 response 不在合法工具集内）。
			{ToolCalls: []llm.ToolCall{fakeToolCall("c1", toolNameLawyerResponse, responseArgsJSON(t, "违规抢跑"))}},
			// 第2轮：改为合法的 search_cache。
			{ToolCalls: []llm.ToolCall{fakeToolCall("c2", toolNameSearchCache, `{"keyword":"#测试"}`)}},
			// 第3轮：给出裁定。
			{ToolCalls: []llm.ToolCall{fakeToolCall("c3", toolNameLawyerResponse, responseArgsJSON(t, "最终裁定"))}},
		},
	}

	results := runLawyer(context.Background(), newLawyerTestHandle(prov), "某规则问题")

	if len(results) != 1 || results[0].RuleText != "最终裁定" {
		t.Fatalf("expected final ruling, got %+v", results)
	}
	if len(prov.recordedTools) != 3 {
		t.Fatalf("expected 3 rounds, got %d", len(prov.recordedTools))
	}
	for round, tools := range prov.recordedTools {
		if !reflect.DeepEqual(tools, prov.recordedTools[0]) {
			t.Fatalf("round %d changed the tool definitions", round+1)
		}
	}
	if len(prov.recordedMessages) < 2 {
		t.Fatalf("expected at least 2 rounds, got %d", len(prov.recordedMessages))
	}
	// 第2轮发给模型的最后一条消息应是对第1轮违规调用的拒绝回执。
	lastMsgRound2 := prov.recordedMessages[1][len(prov.recordedMessages[1])-1]
	if lastMsgRound2.Role != "tool" || !strings.Contains(lastMsgRound2.Content, "未知工具") {
		t.Fatalf("round 1 illegal response call should be rejected as unknown tool, got %+v", lastMsgRound2)
	}
}

func TestRunLawyerRetrievesByVirtualPath(t *testing.T) {
	initSiteSettingTestDB(t)
	paths := mountLawyerTestBooks(t, map[string]string{
		rulebook.RulebookPath:    "调查规则\n理智 损失 检定\n",
		rulebook.SpellbookPath:   "法术图鉴\n火球术\n消耗 5 MP\n",
		rulebook.MonsterbookPath: "怪物图鉴\n拜亚基\n护甲 2 点\n",
		"Additional Rules.md":    "补充规则\n测试检定\n失败时重掷一次\n",
	})
	prov := &sequentialFakeProvider{
		toolResponses: []llm.ToolChatResult{
			{ToolCalls: []llm.ToolCall{
				fakeToolCall("early-list", toolNameListFiles, `{}`),
				fakeToolCall("early-grep", toolNameGrepAll, `{"keyword":"火球术"}`),
			}},
			{ToolCalls: []llm.ToolCall{fakeToolCall("cache", toolNameSearchCache, `{"keyword":"#测试"}`)}},
			{ToolCalls: []llm.ToolCall{
				fakeToolCall("list", toolNameListFiles, `{}`),
				fakeToolCall("grep-all", toolNameGrepAll, `{"keyword":"测试检定"}`),
			}},
			{ToolCalls: []llm.ToolCall{
				fakeToolCall("grep-rules", toolNameGrep, `{"path":"COC_kp.md","keyword":"理智 .* 检定"}`),
				fakeToolCall("grep-spell", toolNameGrep, `{"path":"COC_spell.md","keyword":"火球术"}`),
				fakeToolCall("no-matches", toolNameGrep, `{"path":"COC_monster.md","keyword":"火球术"}`),
				fakeToolCall("grep-extra", toolNameGrep, `{"path":"Additional Rules.md","keyword":"测试检定"}`),
			}},
			{ToolCalls: []llm.ToolCall{
				fakeToolCall("read-spell", toolNameReadLines, `{"path":"COC_spell.md","start":2,"end":50}`),
				fakeToolCall("read-monster", toolNameReadLines, `{"path":"COC_monster.md","start":2,"end":3}`),
				fakeToolCall("read-extra", toolNameReadLines, `{"path":"Additional Rules.md","start":2,"end":3}`),
			}},
			{ToolCalls: []llm.ToolCall{fakeToolCall("answer", toolNameLawyerResponse, responseArgsJSON(t, "火球术消耗 5 MP，拜亚基护甲 2 点，测试检定失败时重掷一次。"))}},
		},
	}

	results := runLawyer(context.Background(), newLawyerTestHandle(prov), "火球术消耗、拜亚基护甲和测试检定")
	if len(results) != 1 || results[0].RuleText != "火球术消耗 5 MP，拜亚基护甲 2 点，测试检定失败时重掷一次。" {
		t.Fatalf("expected final ruling, got %+v", results)
	}
	for _, id := range []string{"early-list", "early-grep"} {
		if reply := lawyerToolReply(t, prov, id); !strings.Contains(reply, "未知工具") {
			t.Errorf("first round %s was not rejected: %q", id, reply)
		}
	}
	for id, want := range map[string]string{
		"list":         "【list_files】\nAdditional Rules.md：3 行\nCOC_kp.md：2 行\nCOC_monster.md：3 行\nCOC_spell.md：3 行",
		"grep-all":     "【grep_all】\nAdditional Rules.md：1 条命中\n[1] Hit Line: 2 Content: 测试检定\nCOC_kp.md：0 条命中\nCOC_monster.md：0 条命中\nCOC_spell.md：0 条命中",
		"grep-extra":   "【grep Additional Rules.md：1 条命中】\n[1] Hit Line: 2 Content: 测试检定",
		"read-extra":   "【read_lines Additional Rules.md:2-3】\n测试检定\n失败时重掷一次\n",
		"grep-rules":   "【grep COC_kp.md：1 条命中】\n[1] Hit Line: 2 Content: 理智 损失 检定",
		"grep-spell":   "【grep COC_spell.md：1 条命中】\n[1] Hit Line: 2 Content: 火球术",
		"no-matches":   "【grep COC_monster.md：0 条命中】",
		"read-spell":   "【read_lines COC_spell.md:2-3】\n火球术\n消耗 5 MP\n",
		"read-monster": "【read_lines COC_monster.md:2-3】\n拜亚基\n护甲 2 点\n",
	} {
		if reply := lawyerToolReply(t, prov, id); reply != want {
			t.Errorf("%s reply = %q, want %q", id, reply, want)
		}
	}
	for _, round := range prov.recordedMessages {
		for _, msg := range round {
			for _, path := range []string{paths.Rulebook, paths.Spellbook, paths.Monsterbook} {
				if strings.Contains(msg.Content, path) {
					t.Errorf("physical file path leaked in %s message: %q", msg.Role, msg.Content)
				}
			}
		}
	}
}

// TestRunLawyerResponseWithSaveCacheSameRound 验证 response 与 save_cache
// 可以同轮调用且不被 batchPolicy 拒绝，且 save_cache 确实写入了缓存。
func TestRunLawyerResponseWithSaveCacheSameRound(t *testing.T) {
	initSiteSettingTestDB(t)

	const cacheKey = "#测试专用标签-response-savecache"
	const ruling = "response与save_cache同轮的裁定"
	saveCacheArgs, err := json.Marshal(map[string]string{"cache_key": cacheKey, "ruling": ruling})
	if err != nil {
		t.Fatalf("marshal save_cache args: %v", err)
	}

	prov := &sequentialFakeProvider{
		toolResponses: []llm.ToolChatResult{
			{ToolCalls: []llm.ToolCall{fakeToolCall("c1", toolNameSearchCache, `{"keyword":"#测试"}`)}},
			{ToolCalls: []llm.ToolCall{
				fakeToolCall("c2", toolNameLawyerResponse, responseArgsJSON(t, ruling)),
				fakeToolCall("c3", toolNameSaveCache, string(saveCacheArgs)),
			}},
		},
	}

	results := runLawyer(context.Background(), newLawyerTestHandle(prov), "某规则问题")

	if len(results) != 1 || results[0].RuleText != ruling {
		t.Fatalf("expected final ruling, got %+v", results)
	}
	matches := lawyerCache.Search(cacheKey, 1)
	if len(matches) == 0 || matches[0].Ruling != ruling {
		t.Fatalf("save_cache should have written the ruling to lawyerCache, got %+v", matches)
	}
}

func TestRunLawyerOutputToolMixedWithRetrievalRejected(t *testing.T) {
	initSiteSettingTestDB(t)

	prov := &sequentialFakeProvider{
		toolResponses: []llm.ToolChatResult{
			{ToolCalls: []llm.ToolCall{fakeToolCall("c1", toolNameSearchCache, `{"keyword":"#测试"}`)}},
			{ToolCalls: []llm.ToolCall{
				fakeToolCall("c2", toolNameLawyerResponse, responseArgsJSON(t, "过早的裁定")),
				fakeToolCall("c3", toolNameGrepAll, `{"keyword":"手枪"}`),
			}},
			// 修正：只调用 response。
			{ToolCalls: []llm.ToolCall{fakeToolCall("c4", toolNameLawyerResponse, responseArgsJSON(t, "修正后的裁定"))}},
		},
	}

	results := runLawyer(context.Background(), newLawyerTestHandle(prov), "某规则问题")

	if len(results) != 1 || results[0].RuleText != "修正后的裁定" {
		t.Fatalf("expected corrected ruling after batch rejection, got %+v", results)
	}
	for _, id := range []string{"c2", "c3"} {
		if reply := lawyerToolReply(t, prov, id); !strings.HasPrefix(reply, "SYSTEM REJECT:") || !strings.Contains(reply, "不能与检索类工具") {
			t.Errorf("mixed response+grep_all call %s was not rejected: %q", id, reply)
		}
	}
}

// TestRunLawyerInvalidArgsAndEmptyRulingRejected 验证 response 的非法JSON参数
// 和空 ruling 都会被拒绝并要求重试，而不是被当作成功终止。
func TestRunLawyerInvalidArgsAndEmptyRulingRejected(t *testing.T) {
	initSiteSettingTestDB(t)

	prov := &sequentialFakeProvider{
		toolResponses: []llm.ToolChatResult{
			{ToolCalls: []llm.ToolCall{fakeToolCall("c1", toolNameSearchCache, `{"keyword":"#测试"}`)}},
			{ToolCalls: []llm.ToolCall{fakeToolCall("c2", toolNameLawyerResponse, `not-json`)}},
			{ToolCalls: []llm.ToolCall{fakeToolCall("c3", toolNameLawyerResponse, responseArgsJSON(t, ""))}},
			{ToolCalls: []llm.ToolCall{fakeToolCall("c4", toolNameLawyerResponse, responseArgsJSON(t, "终于给出的裁定"))}},
		},
	}

	results := runLawyer(context.Background(), newLawyerTestHandle(prov), "某规则问题")

	if len(results) != 1 || results[0].RuleText != "终于给出的裁定" {
		t.Fatalf("expected final ruling after invalid attempts were rejected, got %+v", results)
	}
}

// TestRunLawyerSearchCacheShowsTagRelevance 验证 search_cache 回执把命中标签数/
// 查询标签数回显给模型（相关度信号），且用"标签"而非"问题"标注 cache key。
func TestRunLawyerSearchCacheShowsTagRelevance(t *testing.T) {
	initSiteSettingTestDB(t)

	lawyerCache.Set("#相关度专用标签 #伤害 #武器", "相关度用例的裁定")

	prov := &sequentialFakeProvider{
		toolResponses: []llm.ToolChatResult{
			{ToolCalls: []llm.ToolCall{fakeToolCall("c1", toolNameSearchCache, `{"keyword":"#相关度专用标签 #伤害 #绝不存在xyz"}`)}},
			{ToolCalls: []llm.ToolCall{fakeToolCall("c2", toolNameLawyerResponse, responseArgsJSON(t, "裁定"))}},
		},
	}

	runLawyer(context.Background(), newLawyerTestHandle(prov), "某规则问题")

	last := prov.recordedMessages[1][len(prov.recordedMessages[1])-1]
	if !strings.Contains(last.Content, "匹配 2/3 标签") {
		t.Errorf("search_cache result should report matched/total tags, got %q", last.Content)
	}
	if !strings.Contains(last.Content, "标签：#相关度专用标签") {
		t.Errorf("search_cache result should label the cache key as 标签, got %q", last.Content)
	}
}

// TestRunLawyerConsecutiveEmptyRoundsFastFail 验证连续多轮不返回任何工具调用
// 时驱动器快速失败（runLawyer 对应返回 nil），而不是耗尽全部 maxRounds。
func TestRunLawyerConsecutiveEmptyRoundsFastFail(t *testing.T) {
	initSiteSettingTestDB(t)

	for _, tc := range []struct {
		setting string
		want    int
	}{
		{"", 3}, {"1", 1}, {"5", 5}, {"0", 3}, {"-1", 3}, {"bad", 3},
	} {
		if tc.setting != "" {
			if err := models.SetSiteSetting("max_consecutive_empty_rounds", tc.setting); err != nil {
				t.Fatal(err)
			}
		}
		prov := &sequentialFakeProvider{}
		results := runLawyer(context.Background(), newLawyerTestHandle(prov), "某规则问题")
		if results != nil {
			t.Fatalf("expected nil result on fast-fail, got %+v", results)
		}
		if got := len(prov.recordedKeys); got != tc.want {
			t.Errorf("setting %q: got %d calls, want %d", tc.setting, got, tc.want)
		}
	}
}

// TestRunLawyerCacheStatsRecorded 验证逐轮缓存命中统计：afterRound 在每轮
// 工具分发完成后都会记录一次（不是每次问答只记一次），这与迁移前"每次循环
// 迭代末尾无条件记录一次"的逐轮记录时机保持一致。
// full hit 用例：2轮（search_cache命中 → response），每轮都满足
// "!searchedRulebook && cacheSearchHadResults"，故 full=2。
// miss 用例：3轮（search_cache未命中 → grep_all → response），第1轮两个条件都不满足
// 不计数，第2/3轮都满足"searchedRulebook && !cacheSearchHadResults"，故 miss=2。
func TestRunLawyerCacheStatsRecorded(t *testing.T) {
	initSiteSettingTestDB(t)

	t.Run("full hit", func(t *testing.T) {
		const key = "#缓存命中专用标签"
		const ruling = "命中缓存的裁定"
		lawyerCache.Set(key, ruling)
		lawyerCache.ResetStats()

		prov := &sequentialFakeProvider{
			toolResponses: []llm.ToolChatResult{
				{ToolCalls: []llm.ToolCall{fakeToolCall("c1", toolNameSearchCache, `{"keyword":"`+key+`"}`)}},
				{ToolCalls: []llm.ToolCall{fakeToolCall("c2", toolNameLawyerResponse, responseArgsJSON(t, ruling))}},
			},
		}
		runLawyer(context.Background(), newLawyerTestHandle(prov), "命中缓存的问题")

		full, partial, miss := lawyerCache.HitStats()
		if full != 2 || partial != 0 || miss != 0 {
			t.Fatalf("expected full=2 partial=0 miss=0, got full=%d partial=%d miss=%d", full, partial, miss)
		}
	})

	t.Run("miss requires rulebook search", func(t *testing.T) {
		mountLawyerTestBooks(t, map[string]string{
			rulebook.RulebookPath: "手枪", rulebook.SpellbookPath: "魔法", rulebook.MonsterbookPath: "手枪",
		})
		lawyerCache.ResetStats()

		prov := &sequentialFakeProvider{
			toolResponses: []llm.ToolChatResult{
				{ToolCalls: []llm.ToolCall{fakeToolCall("c1", toolNameSearchCache, `{"keyword":"#绝不存在的标签xyz"}`)}},
				{ToolCalls: []llm.ToolCall{fakeToolCall("c2", toolNameGrepAll, `{"keyword":"手枪"}`)}},
				{ToolCalls: []llm.ToolCall{fakeToolCall("c3", toolNameLawyerResponse, responseArgsJSON(t, "查规则书得出的裁定"))}},
			},
		}
		runLawyer(context.Background(), newLawyerTestHandle(prov), "未命中缓存的问题")

		full, partial, miss := lawyerCache.HitStats()
		if full != 0 || partial != 0 || miss != 2 {
			t.Fatalf("expected full=0 partial=0 miss=2, got full=%d partial=%d miss=%d", full, partial, miss)
		}
	})

	t.Run("listing and rejected search do not count", func(t *testing.T) {
		mountLawyerTestBooks(t, map[string]string{rulebook.RulebookPath: "手枪"})
		lawyerCache.ResetStats()
		prov := &sequentialFakeProvider{
			toolResponses: []llm.ToolChatResult{
				{ToolCalls: []llm.ToolCall{fakeToolCall("c1", toolNameSearchCache, `{"keyword":"#绝不存在的标签xyz"}`)}},
				{ToolCalls: []llm.ToolCall{
					fakeToolCall("c2", toolNameListFiles, `{}`),
					fakeToolCall("c3", toolNameGrep, `{"path":"COC_spell.md","keyword":"手枪"}`),
				}},
				{ToolCalls: []llm.ToolCall{fakeToolCall("c4", toolNameLawyerResponse, responseArgsJSON(t, "规则未明确规定"))}},
			},
		}
		runLawyer(context.Background(), newLawyerTestHandle(prov), "未命中缓存的问题")
		if full, partial, miss := lawyerCache.HitStats(); full != 0 || partial != 0 || miss != 0 {
			t.Fatalf("listing or rejected search recorded stats: full=%d partial=%d miss=%d", full, partial, miss)
		}
	})
}

func TestRunLawyerInvalidFileCallsAreRetryable(t *testing.T) {
	initSiteSettingTestDB(t)
	paths := mountLawyerTestBooks(t, map[string]string{rulebook.RulebookPath: "规则正文"})
	hostArgs, err := json.Marshal(lawyerGrepArgs{Path: paths.Rulebook, Keyword: "规则"})
	if err != nil {
		t.Fatal(err)
	}
	invalid := []llm.ToolCall{
		fakeToolCall("list-args", toolNameListFiles, `{"path":"COC_kp.md"}`),
		fakeToolCall("malformed", toolNameGrep, `{`),
		fakeToolCall("missing-path", toolNameGrep, `{"keyword":"规则"}`),
		fakeToolCall("host-path", toolNameGrep, string(hostArgs)),
		fakeToolCall("missing-book", toolNameGrep, `{"path":"COC_spell.md","keyword":"规则"}`),
		fakeToolCall("blank-keyword", toolNameGrepAll, `{"keyword":" "}`),
		fakeToolCall("bad-read", toolNameReadLines, `{"path":"COC_kp.md","start":0,"end":0}`),
		fakeToolCall("past-end", toolNameReadLines, `{"path":"COC_kp.md","start":2,"end":3}`),
		fakeToolCall("read-no-path", toolNameReadLines, `{"start":1,"end":1}`),
	}
	prov := &sequentialFakeProvider{
		toolResponses: []llm.ToolChatResult{
			{ToolCalls: []llm.ToolCall{fakeToolCall("cache", toolNameSearchCache, `{"keyword":"#测试"}`)}},
			{ToolCalls: invalid},
			{ToolCalls: []llm.ToolCall{fakeToolCall("read", toolNameReadLines, `{"path":"COC_kp.md","start":1,"end":1}`)}},
			{ToolCalls: []llm.ToolCall{fakeToolCall("answer", toolNameLawyerResponse, responseArgsJSON(t, "修正后的裁定"))}},
		},
	}
	results := runLawyer(context.Background(), newLawyerTestHandle(prov), "某规则问题")
	if len(results) != 1 || results[0].RuleText != "修正后的裁定" {
		t.Fatalf("expected final ruling, got %+v", results)
	}
	for _, call := range invalid {
		reply := lawyerToolReply(t, prov, call.ID)
		if !strings.HasPrefix(reply, "SYSTEM REJECT:") || strings.Contains(reply, paths.Rulebook) {
			t.Errorf("invalid %s call returned %q", call.ID, reply)
		}
	}
	if reply := lawyerToolReply(t, prov, "read"); !strings.Contains(reply, "规则正文") {
		t.Errorf("corrected read did not recover: %q", reply)
	}
}

func TestGrepAllLawyerBooksShowsCountsAndBoundedPreviews(t *testing.T) {
	mountLawyerTestBooks(t, map[string]string{
		rulebook.RulebookPath:    "a[甲\n不匹配\na[乙\na[丙\na[丁\na[戊\n",
		rulebook.MonsterbookPath: "怪物词条",
		rulebook.SpellbookPath:   "标题\na[法术\n",
	})
	outcome := grepAllLawyerBooks(rulebook.DefaultFS, "a[")
	want := "【grep_all】\nCOC_kp.md：5 条命中\n" +
		"[1] Hit Line: 1 Content: a[甲\n[2] Hit Line: 3 Content: a[乙\n[3] Hit Line: 4 Content: a[丙\n" +
		"另有 2 条未显示，请对该路径调用 grep 查看。\n" +
		"COC_monster.md：0 条命中\nCOC_spell.md：1 条命中\n[1] Hit Line: 2 Content: a[法术"
	if outcome.reject != "" || outcome.result != want {
		t.Fatalf("grep_all = %q, rejected %q; want %q", outcome.result, outcome.reject, want)
	}
}

func TestGrepAllLawyerBooksAllowsPartialMounts(t *testing.T) {
	mountLawyerTestBooks(t, map[string]string{rulebook.SpellbookPath: "标题\n红色法术\n"})
	outcome := grepAllLawyerBooks(rulebook.DefaultFS, "红.*术")
	want := "【grep_all】\nCOC_spell.md：1 条命中\n[1] Hit Line: 2 Content: 红色法术"
	if outcome.reject != "" || outcome.result != want {
		t.Fatalf("grep_all with partial mounts = %q, rejected %q; want %q", outcome.result, outcome.reject, want)
	}
	if empty := grepAllLawyerBooks(rulebook.FS{}, "红.*术"); !strings.HasPrefix(empty.reject, "SYSTEM REJECT:") {
		t.Fatalf("grep_all without mounts was not rejected: %+v", empty)
	}
	if listing := listLawyerBooks(rulebook.FS{}); !strings.Contains(listing, "没有已加载的规则资料") {
		t.Fatalf("listing without mounts did not explain empty result: %q", listing)
	}
}
