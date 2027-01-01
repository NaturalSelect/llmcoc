package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

// ---------------------------------------------------------------------------
// 管理员上传故事直接编译（跳过 Story Architect 阶段）
// ---------------------------------------------------------------------------

// CompileStoryRequest 是管理员上传故事编译请求：管理员只提供故事全文（及可选名称），
// 系统跳过 Story Architect 生成阶段，先通过 anchor_extract 阶段自动从文档中识别神话锚点
// 与奖励概念，再让 Compiler 编译并经奖励、标题、规范化收尾，不走 QA 逻辑审查，即"模型只做 ETL"。
type CompileStoryRequest struct {
	StoryDocument string `json:"story_document"`
	Name          string `json:"name"`
	PDF           []byte `json:"-"`
	PDFName       string `json:"-"`
}

func CompileStoryPDFLimit() int {
	architect, err := loadSingleAgent(models.AgentRoleArchitect)
	if err != nil || !architect.supportsPDFInput() {
		return 0
	}
	compiler, _ := loadSingleAgent(models.AgentRoleCompiler)
	return compileStoryPDFLimit(architect, selectCompiler(compiler, architect))
}

func compileStoryPDFLimit(architect, compiler agentHandle) int {
	if !architect.supportsPDFInput() || !compiler.supportsPDFInput() {
		return 0
	}
	// NOTE: 内联附件需用 base64 编码，且首轮与无可复用前缀的请求都会发送整份文件。
	return 20 << 20
}

func (h agentHandle) supportsPDFInput() bool {
	return h.config != nil && h.config.SupportsPDFInput && h.isEnabled()
}

// RunCompileStoryWithProgress 校验管理员上传的故事文档后，先执行 anchor_extract 阶段自动
// 识别神话锚点，再执行 compile→reward_agent→title→normalize 流水线，跳过故事生成阶段和
// QA 逻辑审查。与 RunScripterScenarioTeamWithProgress 共享同一把全局锁，两条路径不会
// 并发跑生成任务。
func RunCompileStoryWithProgress(ctx context.Context, req CompileStoryRequest, progress ScripterProgressFunc) (ScenarioCreationOutput, error) {
	if len(req.PDF) == 0 && strings.TrimSpace(req.StoryDocument) == "" {
		return ScenarioCreationOutput{}, fmt.Errorf("故事文档不能为空")
	}

	scripterRunMu.Lock()
	defer scripterRunMu.Unlock()

	room, err := newScripterRoom(scenarioCreationRequestFromCompileStory(req))
	if err != nil {
		return ScenarioCreationOutput{}, err
	}
	if len(req.PDF) > compileStoryPDFLimit(room.architect, selectCompiler(room.compiler, room.architect)) {
		return ScenarioCreationOutput{}, fmt.Errorf("当前 Story Architect 和 Compiler 设置无法接收此 PDF，请检查 PDF 输入设置或重新上传以提取文字")
	}
	story := StoryOutput{Document: req.StoryDocument}
	if len(req.PDF) > 0 {
		story.pdf = llm.FileInput{MediaType: "application/pdf", Filename: req.PDFName, Data: req.PDF}
	}
	room.progressFn = progress
	room.markETL()
	scripterCounterMu.Lock()
	sessionID := fmt.Sprintf("%v", scriptSessionId-int64(scripterCounter))
	scripterCounter++
	scripterCounterMu.Unlock()
	room.sessionID = sessionID
	room.generationLog = newScripterGenerationLog(sessionID, room.req)
	ctx = context.WithValue(ctx, "session", sessionID)
	ctx = contextWithScripterGenerationLog(ctx, room.generationLog)
	room.prepareContext()

	alog.Info("compile story upload start", "session", sessionID, "doc_len", len([]rune(req.StoryDocument)))

	room.emitProgress("anchor_extract", "start", "正在从文档中识别神话锚点…")
	extracted, err := extractAnchorFromDocument(ctx, room, story)
	if err != nil {
		room.emitProgress("anchor_extract", "error", err.Error())
		return ScenarioCreationOutput{}, err
	}
	room.emitProgress("anchor_extract", "done", fmt.Sprintf("锚点提取完成：%s", truncateRunes(extracted.MythosAnchor, 40)))

	story.MythosAnchor = extracted.MythosAnchor
	constraints := ScripterConstraints{
		Era:          room.req.Era,
		Theme:        room.req.Theme,
		TargetLength: room.req.TargetLength,
		Difficulty:   room.req.Difficulty,
	}

	draft, iterations, err := room.compileAndFinalize(ctx, story, constraints)
	if err != nil {
		return ScenarioCreationOutput{}, err
	}
	logScripterArtifact("Final ScenarioDraft", sessionID, draft)

	return ScenarioCreationOutput{
		Draft:         draft,
		IronyCore:     &IronyCore{},
		Iterations:    iterations,
		GenerationLog: room.generationLogText(),
		StoryDocument: story.Document,
	}, nil
}

// markETL 把房间切到上传编译（ETL）模式：只做忠实转换，不走 QA 逻辑审查。
// NOTE: 上传编译没有用户指定的人数和难度，要清掉 normalize 填的默认值，交给 Compiler 从文档提取；
// 留着默认值的话，applyGuardrails 会把提取结果覆盖回 1-4 人 / normal。
func (r *scripterRoom) markETL() {
	r.skipLogicReview = true
	r.req.MinPlayers, r.req.MaxPlayers, r.req.Difficulty = 0, 0, ""
}

// scenarioCreationRequestFromCompileStory 把管理员上传的故事编译请求映射为
// ScenarioCreationRequest，复用 newScripterRoom/normalizeScenarioCreationRequest 的既有校验与默认值逻辑；
// Theme/Era/Difficulty/MinPlayers/MaxPlayers/TargetLength 留空交给该函数填充默认值。
func scenarioCreationRequestFromCompileStory(req CompileStoryRequest) ScenarioCreationRequest {
	return ScenarioCreationRequest{
		Name: req.Name,
	}
}
