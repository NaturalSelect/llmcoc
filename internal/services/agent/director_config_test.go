package agent

import (
	"testing"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

func TestSameModelConfig(t *testing.T) {
	one, two := uint(1), uint(2)
	cfg := func(id *uint, model string) *models.AgentConfig {
		return &models.AgentConfig{ProviderConfigID: id, ModelName: model}
	}
	cases := []struct {
		name string
		a, b *models.AgentConfig
		want bool
	}{
		{"same provider and model", cfg(&one, "m"), cfg(&one, "m"), true},
		{"different model", cfg(&one, "m"), cfg(&one, "n"), false},
		{"different provider", cfg(&one, "m"), cfg(&two, "m"), false},
		{"unbound provider", cfg(nil, "m"), cfg(nil, "m"), false},
		{"nil config", nil, cfg(&one, "m"), false},
	}
	for _, tc := range cases {
		if got := sameModelConfig(tc.a, tc.b); got != tc.want {
			t.Errorf("%s: sameModelConfig = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDecodeDirectorToolCall_SetsCallIDFromGatewayOnly(t *testing.T) {
	tc, err := decodeDirectorToolCall(llm.ToolCall{ID: "call_9", Name: "begin_scene", Arguments: `{"CallID":"forged","action":"end_game"}`})
	if err != nil {
		t.Fatalf("decodeDirectorToolCall: %v", err)
	}
	if tc.CallID != "call_9" {
		t.Errorf("CallID = %q, want the gateway call id", tc.CallID)
	}
	if tc.Action != ToolBeginScene {
		t.Errorf("Action = %q, want the tool name", tc.Action)
	}
}

func newDirectorTestHandle(prov llm.Provider) agentHandle {
	return agentHandle{
		provider: prov,
		config:   &models.AgentConfig{Role: models.AgentRoleDirector, IsActive: true},
		enabled:  true,
	}
}
