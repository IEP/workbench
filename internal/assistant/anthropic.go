package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/anthropics/anthropic-sdk-go/packages/param"
)

// anthropicStep calls Anthropic through the official SDK (beta Messages endpoint). History holds the
// SDK's own message params as JSON, so assistant turns (thinking blocks included) are replayed
// exactly as received.
type anthropicStep struct {
	client anthropic.Client
	model  string
}

var _ providerStep = (*anthropicStep)(nil)

func newAnthropicStep(apiKey, model, baseURL string) *anthropicStep {
	opts := []option.RequestOption{
		// A user's own key only: nothing from the server's environment (ANTHROPIC_API_KEY and the like).
		option.WithoutEnvironmentDefaults(),
		option.WithAPIKey(apiKey),
		option.WithMaxRetries(2),
	}
	if baseURL != "" {
		opts = append(opts, option.WithBaseURL(baseURL))
	}
	return &anthropicStep{client: anthropic.NewClient(opts...), model: model}
}

func (s *anthropicStep) close() {}

func (s *anthropicStep) appendUser(h history, text string) history {
	return append(h, mustJSON(anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(text))))
}

func (s *anthropicStep) appendAssistant(h history, text string) history {
	return append(h, mustJSON(anthropic.BetaMessageParam{
		Role: anthropic.BetaMessageParamRoleAssistant, Content: []anthropic.BetaContentBlockParamUnion{anthropic.NewBetaTextBlock(text)},
	}))
}

func (s *anthropicStep) appendToolResults(h history, outputs []ToolOutput) history {
	blocks := make([]anthropic.BetaContentBlockParamUnion, 0, len(outputs))
	for _, o := range outputs {
		blocks = append(blocks, anthropic.NewBetaToolResultBlock(o.Call.ID, o.Content, o.Error))
	}
	// All results of one turn go back in a single user message.
	return append(h, mustJSON(anthropic.NewBetaUserMessage(blocks...)))
}

func (s *anthropicStep) params(h history, system string, tools []ToolSpec) anthropic.BetaMessageNewParams {
	messages := make([]anthropic.BetaMessageParam, len(h))
	for i, m := range h {
		// Replayed byte for byte, whatever block types it holds.
		messages[i] = param.Override[anthropic.BetaMessageParam](m)
	}
	p := anthropic.BetaMessageNewParams{
		Model:     s.model,
		MaxTokens: 32000,
		System:    []anthropic.BetaTextBlockParam{{Text: system}},
		Messages:  messages,
	}
	features := claudeFeaturesOf(s.model)
	if features.effort {
		p.OutputConfig = anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffortMedium}
	}
	if features.adaptiveThinking {
		p.Thinking = anthropic.BetaThinkingConfigParamUnion{OfAdaptive: &anthropic.BetaThinkingConfigAdaptiveParam{}}
	}
	if features.fallbacks {
		// If the model declines, the server retries on a suitable model instead of returning a refusal.
		p.Betas = append(p.Betas, anthropic.AnthropicBetaServerSideFallback2026_07_01)
		p.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
	}
	for _, t := range tools {
		props := make(map[string]any, len(t.Properties))
		for _, pr := range t.Properties {
			props[pr.Name] = pr.Schema
		}
		p.Tools = append(p.Tools, anthropic.BetaToolUnionParam{OfTool: &anthropic.BetaToolParam{
			Name:        t.Name,
			Description: anthropic.String(t.Description),
			InputSchema: anthropic.BetaToolInputSchemaParam{Properties: props, Required: t.Required},
			// Stream large inputs (SQL) as generated; the loop validates them before running anything.
			EagerInputStreaming: anthropic.Bool(true),
		}})
	}
	return p
}

func (s *anthropicStep) step(ctx context.Context, h history, system string, tools []ToolSpec, sink Sink) (history, StepResult, error) {
	stream := s.client.Beta.Messages.NewStreaming(ctx, s.params(h, system, tools))
	defer func() { _ = stream.Close() }() // read side; the stream's error is checked below
	var message anthropic.BetaMessage
	for stream.Next() {
		event := stream.Current()
		if err := message.Accumulate(event); err != nil {
			return h, StepResult{}, fmt.Errorf("read the provider's stream: %w", err)
		}
		if event.Type == "content_block_delta" && event.Delta.Type == "text_delta" && event.Delta.Text != "" {
			sink.Text(event.Delta.Text)
		}
	}
	if err := stream.Err(); err != nil {
		return h, StepResult{}, anthropicError(err)
	}

	// After a server-side fallback the reply continues on the same stream behind a fallback block.
	// Model-internal blocks before the last boundary belong to the declined attempt: don't replay them,
	// and don't run its tools.
	boundary := -1
	for i, b := range message.Content {
		if b.Type == "fallback" {
			boundary = i
		}
	}
	echoed := message.ToParam()
	if boundary >= 0 {
		kept := make([]anthropic.BetaContentBlockParamUnion, 0, len(echoed.Content))
		for i, b := range message.Content {
			switch b.Type {
			case "thinking", "redacted_thinking", "tool_use", "server_tool_use":
				if i < boundary {
					continue
				}
			}
			kept = append(kept, echoed.Content[i])
		}
		echoed.Content = kept
		to := message.Content[boundary].To.Model
		if to == "" {
			to = "another model"
		}
		sink.Notice("The requested model declined; " + to + " answered instead.")
	}
	raw, err := json.Marshal(echoed)
	if err != nil {
		return h, StepResult{}, fmt.Errorf("record the provider's reply: %w", err)
	}
	h = append(h, raw)

	var calls []ToolCall
	for _, b := range message.Content[boundary+1:] {
		if b.Type == "tool_use" {
			calls = append(calls, ToolCall{ID: b.ID, Name: b.Name, Input: objectOrNil(string(b.Input))})
		}
	}
	switch message.StopReason {
	case anthropic.BetaStopReasonRefusal:
		sink.Notice("The model declined to continue with this request.")
		return h, StepResult{Calls: calls}, nil
	case anthropic.BetaStopReasonMaxTokens:
		sink.Notice("The answer was cut off (output limit reached).")
		return h, StepResult{Calls: calls}, nil
	}
	return h, StepResult{Calls: calls, Runnable: true}, nil
}

// anthropicError is the API's own message ("The provider answered 401: …") rather than the SDK's,
// which quotes the request.
func anthropicError(err error) error {
	var ae *anthropic.Error
	if !errors.As(err, &ae) {
		return err
	}
	msg := fmt.Sprintf("The provider answered %d", ae.StatusCode)
	if m := errorMessage([]byte(ae.RawJSON())); m != "" {
		msg += ": " + m
	}
	return errors.New(msg)
}
