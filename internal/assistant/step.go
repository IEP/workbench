package assistant

import (
	"context"
	"encoding/json"
	"fmt"
)

// ToolSpec is a client-side tool as both wire formats need it: JSON Schema properties plus required
// names.
type ToolSpec struct {
	Name        string
	Description string
	// Property name → JSON Schema, in order.
	Properties []Property
	Required   []string
}

// Property is one named parameter of a ToolSpec with its JSON Schema.
type Property struct {
	Name   string
	Schema map[string]any
}

// schema is the tool's input schema as a JSON object.
func (t ToolSpec) schema() map[string]any {
	props := map[string]any{}
	for _, p := range t.Properties {
		props[p.Name] = p.Schema
	}
	req := t.Required
	if req == nil {
		req = []string{}
	}
	return map[string]any{"type": "object", "properties": props, "required": req}
}

// ToolCall is one tool invocation requested by the model. Input is nil when the arguments weren't a
// JSON object (cut off at the output limit, say).
type ToolCall struct {
	ID    string
	Name  string
	Input map[string]any
}

// ToolOutput is a tool's result as the model sees it.
type ToolOutput struct {
	Call    ToolCall
	Content string
	Error   bool
}

// StepResult is what one model call asked for. Runnable is false when the reply mustn't run tools
// (refused, cut off): the loop then stops.
type StepResult struct {
	Calls    []ToolCall
	Runnable bool
}

// history is a provider-native message list, each message as the provider's own JSON.
type history []json.RawMessage

// providerStep is one model call in a provider's own wire format. A step appends the assistant
// message it received to the history, and appendToolResults the results the loop produced.
type providerStep interface {
	appendUser(h history, text string) history
	appendAssistant(h history, text string) history
	step(ctx context.Context, h history, system string, tools []ToolSpec, sink Sink) (history, StepResult, error)
	appendToolResults(h history, outputs []ToolOutput) history
	// close releases the step's connections.
	close()
}

// Sink is where a reply streams to while it's produced (the caller's stream, and the transcript being
// recorded).
type Sink interface {
	Text(delta string)
	Tool(name string, input map[string]any)
	ToolResult(name string, ok bool, summary string)
	Proposal(p Proposal)
	// Notice is something the user should know that isn't the model's text (a refusal, a cut-off answer).
	Notice(text string)
	// CubeQuery is the cube query the current tool call ran, as JSON with its row limit.
	CubeQuery(query string)
}

// mustJSON marshals a message this package built (maps of strings and JSON values, SDK params).
// Those always marshal, so an error is a programming error.
func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("assistant: marshal %T: %v", v, err))
	}
	return b
}
