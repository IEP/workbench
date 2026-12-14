package assistant

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestClaudeFeatures(t *testing.T) {
	all := claudeFeatures{effort: true, adaptiveThinking: true, fallbacks: true}
	noFallbacks := claudeFeatures{effort: true, adaptiveThinking: true}
	tests := []struct {
		model string
		want  claudeFeatures
	}{
		{"claude-fable-5-2", all},
		{"claude-fable-5-1", all},
		{"claude-opus-5-5", all},
		{"claude-opus-5", all},
		{"claude-sonnet-5-5", all},
		{"claude-mythos-5-2", noFallbacks},
		{"claude-mythos-5-1", noFallbacks},
		{"claude-fable-5", noFallbacks},
		{"claude-mythos-5", noFallbacks},
		{"claude-sonnet-5", noFallbacks},
		{"claude-haiku-5-5", noFallbacks},
		{"claude-opus-4-8", noFallbacks},
		{"claude-opus-4-7", noFallbacks},
		{"claude-opus-4-6", noFallbacks},
		{"claude-sonnet-4-6", noFallbacks},
		{"claude-mythos-preview", noFallbacks},
		{"claude-opus-4-5", claudeFeatures{effort: true}},
		{"claude-opus-4-5-20251101", claudeFeatures{effort: true}},
		// Thinking only with budget_tokens, no effort.
		{"claude-haiku-4-5", claudeFeatures{}},
		{"claude-haiku-4-5-20251001", claudeFeatures{}},
		{"claude-sonnet-4-5", claudeFeatures{}},
		// Unknown ids get nothing, which every model accepts.
		{"claude-opus-6", claudeFeatures{}},
		{"claude-opus-5-5-20260401", claudeFeatures{}},
		{"anthropic.claude-opus-5-5", claudeFeatures{}},
		{"", claudeFeatures{}},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			if got := claudeFeaturesOf(tt.model); got != tt.want {
				t.Fatalf("claudeFeaturesOf = %+v, want %+v", got, tt.want)
			}
			// The request carries exactly the parameters the table allows.
			s := newAnthropicStep("k", tt.model, "")
			body, err := json.Marshal(s.params(nil, "system", nil))
			if err != nil {
				t.Fatal(err)
			}
			var req map[string]json.RawMessage
			if err := json.Unmarshal(body, &req); err != nil {
				t.Fatal(err)
			}
			_, effort := req["output_config"]
			_, fallbacks := req["fallbacks"]
			got := claudeFeatures{
				effort:           effort && strings.Contains(string(req["output_config"]), `"effort":"medium"`),
				adaptiveThinking: string(req["thinking"]) == `{"type":"adaptive"}`,
				fallbacks:        fallbacks,
			}
			if got != tt.want {
				t.Errorf("request has %+v, want %+v: %s", got, tt.want, body)
			}
			if _, ok := req["thinking"]; ok && !tt.want.adaptiveThinking {
				t.Errorf("thinking sent: %s", req["thinking"])
			}
		})
	}
}
