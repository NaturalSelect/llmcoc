// NOTE: actions_test.go 验证工具执行器落地到共享状态的核心分支逻辑。
package agent

import (
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/models"
)

func TestBeginSceneNSFWFlag(t *testing.T) {
	cases := []struct {
		name       string
		roomNSFW   bool
		callNSFW   bool
		wantMarked bool
	}{
		{"房间开启且call标记nsfw", true, true, true},
		{"房间关闭时即使call标记nsfw也不生效", false, true, false},
		{"房间开启但call未标记nsfw", true, false, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var outbox []Output
			gctx := &GameContext{Session: models.GameSession{EnableNSFW: tc.roomNSFW}}
			actx := ActionContext{GCtx: gctx, Outbox: &outbox}

			results := beginSceneAction{}.Execute(ToolCall{NSFW: tc.callNSFW}, actx)

			if len(outbox) != 0 || gctx.pendingScene == nil || gctx.pendingScene.Kind != OutputScene {
				t.Fatal("开启正文不应向玩家发布指令")
			}
			if gctx.pendingScene.NSFW != tc.wantMarked {
				t.Errorf("NSFW = %v, want %v", gctx.pendingScene.NSFW, tc.wantMarked)
			}
			if len(results) != 1 || strings.HasPrefix(results[0].Result, "SYSTEM REJECT") {
				t.Errorf("results = %+v, want a non-reject confirmation", results)
			}
		})
	}
}

func TestResponseActionPublishesOneKPOutputAndKeepsFloor(t *testing.T) {
	var outbox []Output
	hasEnd := false
	streak := 0
	actx := ActionContext{GCtx: &GameContext{}, Outbox: &outbox, HasEnd: &hasEnd, KPStreak: &streak}

	results := narrateAction{}.Execute(ToolCall{Reply: "门开了。"}, actx)

	if hasEnd {
		t.Error("narrate不应结束周期(HasEnd必须保持false)")
	}
	if len(outbox) != 1 || outbox[0].Kind != OutputKP || outbox[0].Text != "门开了。" || len(outbox[0].Options) != 0 {
		t.Fatalf("outbox = %+v, want one kp output without options", outbox)
	}
	if len(results) != 1 || !strings.Contains(results[0].Result, "仍持有发言权") {
		t.Errorf("results = %+v, want 提示仍持有发言权", results)
	}
	if streak != 1 {
		t.Errorf("KPStreak = %d, want 1", streak)
	}
}

func TestResponseActionRemindsAfterConsecutiveKPMessages(t *testing.T) {
	var outbox []Output
	hasEnd := false
	streak := narrateKPStreakReminder - 1
	actx := ActionContext{GCtx: &GameContext{}, Outbox: &outbox, HasEnd: &hasEnd, KPStreak: &streak}

	results := narrateAction{}.Execute(ToolCall{Reply: "又一条"}, actx)

	if len(results) != 1 || !strings.Contains(results[0].Result, "ask_players") || !strings.Contains(results[0].Result, "提醒") {
		t.Errorf("连续第%d条应附节奏提醒, got %+v", narrateKPStreakReminder, results)
	}
}
