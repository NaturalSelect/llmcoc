// NOTE: 原文和结算资料另存私有表。生成日志和实时进度只记录调用阶段和数量，不保存提示词、工具参数或响应。
package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

type scripterGenerationLogContextKey struct{}

type scripterGenerationLog struct {
	mu sync.Mutex
	sb strings.Builder
}

func newScripterGenerationLog(sessionID string) *scripterGenerationLog {
	logbook := &scripterGenerationLog{}
	fmt.Fprintf(&logbook.sb, "模组生成记录\n生成时间: %s\n生成会话: %s\n", time.Now().Format(time.RFC3339), sessionID)
	return logbook
}

func contextWithScripterGenerationLog(ctx context.Context, logbook *scripterGenerationLog) context.Context {
	return context.WithValue(ctx, scripterGenerationLogContextKey{}, logbook)
}

func (l *scripterGenerationLog) appendExchange(stage, detail string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(&l.sb, "[%s] 阶段: %s，%s\n", time.Now().Format(time.TimeOnly), stage, detail)
}

func (l *scripterGenerationLog) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.TrimSpace(l.sb.String())
}

func (r *scripterRoom) generationLogText() string {
	if r.generationLog == nil {
		return ""
	}
	return r.generationLog.text()
}

func recordScripterLLMExchange(ctx context.Context, stage string, newMessages, toolCalls int) string {
	detail := fmt.Sprintf("新增消息 %d 条，工具调用 %d 次", newMessages, toolCalls)
	if logbook, ok := ctx.Value(scripterGenerationLogContextKey{}).(*scripterGenerationLog); ok {
		logbook.appendExchange(stage, detail)
	}
	return detail
}
