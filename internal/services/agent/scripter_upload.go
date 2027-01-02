package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

// NOTE: 保留原上传接口，正文与附件只交给开团设置提取，不走故事创作或审查。
type CompileStoryRequest struct {
	StoryDocument string `json:"story_document"`
	Name          string `json:"name"`
	PDF           []byte `json:"-"`
	PDFName       string `json:"-"`
}

// NOTE: 内联附件需用 base64 编码，且首轮与无可复用前缀的请求都会发送整份文件。
const MaxDirectPDFBytes = 20 << 20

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
	return MaxDirectPDFBytes
}

func (h agentHandle) supportsPDFInput() bool {
	return h.config != nil && h.config.SupportsPDFInput && h.isEnabled()
}

func RunCompileStoryWithProgress(ctx context.Context, req CompileStoryRequest, progress ScripterProgressFunc) (ScenarioCreationOutput, error) {
	// NOTE: 直传 PDF 时另附的文字只供原文存档，模型不接收这段文字。
	if len(req.PDF) == 0 {
		if strings.TrimSpace(req.StoryDocument) == "" {
			return ScenarioCreationOutput{}, fmt.Errorf("故事文档不能为空")
		}
		if len(req.StoryDocument) > 512<<10 {
			return ScenarioCreationOutput{}, fmt.Errorf("故事文档不能超过 512 KiB")
		}
	}
	name := strings.TrimSpace(req.Name)
	if name != "" && !validSetupText(name, 200) {
		return ScenarioCreationOutput{}, fmt.Errorf("模组名称须为 1–200 字的单行文本")
	}

	scripterRunMu.Lock()
	defer scripterRunMu.Unlock()

	// NOTE: 上传只接受指定名称，不把生成路径的默认人数、难度当作管理员指定值。
	room := &scripterRoom{req: ScenarioCreationRequest{Name: name}}
	room.architect, _ = loadSingleAgent(models.AgentRoleArchitect)
	room.compiler, _ = loadSingleAgent(models.AgentRoleCompiler)
	room.lawyer, _ = loadSingleAgent(models.AgentRoleLawyer)
	ctx = room.start(ctx, progress)
	if room.req.Name == "" {
		room.titleSamples = loadScenarioTitleSamples(80, room.sessionID)
	}
	story := StoryOutput{Document: req.StoryDocument}
	if len(req.PDF) > 0 {
		story.pdf = llm.FileInput{MediaType: "application/pdf", Filename: req.PDFName, Data: req.PDF}
	}
	return room.setupScenario(ctx, story)
}
