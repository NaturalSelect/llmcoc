// NOTE: Defines AI agent roles and their interactions.
package agent

import "context"

type AgentRunner interface {
	Run(ctx context.Context, gctx GameContext) (RunOutput, error)
	RunPainter(ctx context.Context, gctx GameContext, request ImagePromptRequest) (string, error)
}

// DefaultRunner 使用默认agent编排实现。
type DefaultRunner struct{}

func (DefaultRunner) Run(ctx context.Context, gctx GameContext) (RunOutput, error) {
	return Run(ctx, gctx)
}

func (DefaultRunner) RunPainter(ctx context.Context, gctx GameContext, request ImagePromptRequest) (string, error) {
	return RunPainter(ctx, gctx, request)
}
