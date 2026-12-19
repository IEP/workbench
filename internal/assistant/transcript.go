package assistant

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/domain/entities"
)

// Thread is a conversation as the UI shows it.
type Thread struct {
	ID         int64
	NotebookID null.Int
	Mode       entities.AIMode
	Messages   []Entry
}

// Entry is one turn of the visible transcript (stored as JSON).
type Entry struct {
	// user | assistant
	Role      string     `json:"role"`
	Text      string     `json:"text"`
	Tools     []ToolUse  `json:"tools,omitempty"`
	Proposals []Proposal `json:"proposals,omitempty"`
	Notices   []string   `json:"notices,omitempty"`
}

// ToolUse is a tool the assistant called while answering.
type ToolUse struct {
	Name    string         `json:"name"`
	Input   map[string]any `json:"input"`
	OK      null.Bool      `json:"ok,omitzero"`
	Summary null.String    `json:"summary,omitzero"`
	// The cube query a query_cube call ran, as JSON with its row limit.
	CubeQuery null.String `json:"cubeQuery,omitzero"`
}

// Proposal is a cell the assistant suggests. Kind chart is a query plus a chart of its result; kind
// cube is a cube query, as JSON.
type Proposal struct {
	// sql | markdown | chart | cube
	Kind    string      `json:"kind"`
	Content string      `json:"content"`
	Title   null.String `json:"title,omitzero"`
	Chart   Chart       `json:"chart,omitzero"`
}

// Chart is a checked chart spec (zero for other kinds).
type Chart struct {
	Type   string            `json:"type"`
	X      string            `json:"x"`
	Y      []string          `json:"y"`
	XLabel string            `json:"xLabel,omitempty"`
	YLabel string            `json:"yLabel,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
}

func threadOf(t entities.AIThread) (Thread, error) {
	msgs, err := parseTranscript(t.Transcript)
	return Thread{ID: t.ID, NotebookID: t.NotebookID, Mode: t.Mode, Messages: msgs}, err
}

func parseTranscript(b []byte) ([]Entry, error) {
	if len(strings.TrimSpace(string(b))) == 0 {
		return nil, nil
	}
	var out []Entry
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("read the conversation: %w", err)
	}
	return out, nil
}

// recorder passes events through and remembers them for the transcript.
type recorder struct {
	out   Sink
	entry Entry
}

var _ Sink = (*recorder)(nil)

func (r *recorder) Text(delta string) {
	r.entry.Text += delta
	r.out.Text(delta)
}

func (r *recorder) Tool(name string, input map[string]any) {
	r.entry.Tools = append(r.entry.Tools, ToolUse{Name: name, Input: input})
	r.out.Tool(name, input)
}

func (r *recorder) ToolResult(name string, ok bool, summary string) {
	if n := len(r.entry.Tools); n > 0 {
		r.entry.Tools[n-1].OK = null.BoolFrom(ok)
		r.entry.Tools[n-1].Summary = null.StringFrom(summary)
	}
	r.out.ToolResult(name, ok, summary)
}

func (r *recorder) Proposal(p Proposal) {
	r.entry.Proposals = append(r.entry.Proposals, p)
	r.out.Proposal(p)
}

func (r *recorder) Notice(text string) {
	r.entry.Notices = append(r.entry.Notices, text)
	r.out.Notice(text)
}

func (r *recorder) CubeQuery(query string) {
	if n := len(r.entry.Tools); n > 0 {
		r.entry.Tools[n-1].CubeQuery = null.StringFrom(query)
	}
	r.out.CubeQuery(query)
}

func sortedKeys(m map[string]string) []string { return slices.Sorted(maps.Keys(m)) }
