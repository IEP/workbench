package rpc

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/structpb"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/gen/workbench/v1/workbenchv1connect"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/assistant"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/domain/entities"
)

// AssistantHandler serves the assistant: a conversation per notebook (or workspace), user and mode.
// Tools only read (as the workspace's read-only login); proposed cells are returned for the user to add.
// Viewers get cube-only mode whatever they ask for (assistant.ModeFor).
type AssistantHandler struct {
	access    *Access
	assistant *assistant.Service
	log       *slog.Logger
}

// NewAssistantHandler builds the handler; log records reply failures that aren't shown in full.
func NewAssistantHandler(access *Access, a *assistant.Service, log *slog.Logger) *AssistantHandler {
	return &AssistantHandler{access: access, assistant: a, log: log}
}

func (h *AssistantHandler) Mount(opts ...connect.HandlerOption) (string, http.Handler) {
	return workbenchv1connect.NewAssistantServiceHandler(h, opts...)
}

func (h *AssistantHandler) GetThread(ctx context.Context, req *connect.Request[v1.GetThreadRequest]) (*connect.Response[v1.GetThreadResponse], error) {
	access, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	t, err := h.assistant.Thread(ctx, access, nullInt(req.Msg.NotebookId), modeOf(req.Msg.Mode))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.GetThreadResponse{Thread: threadToProto(t)}), nil
}

func (h *AssistantHandler) ResetThread(ctx context.Context, req *connect.Request[v1.ResetThreadRequest]) (*connect.Response[v1.ResetThreadResponse], error) {
	access, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	if err := h.assistant.Reset(ctx, access, nullInt(req.Msg.NotebookId), modeOf(req.Msg.Mode)); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.ResetThreadResponse{}), nil
}

// Ask streams the reply. Everything that can fail up front (membership, key, a reply already running)
// does so as an ordinary error; a failure once the reply has started is its last event.
func (h *AssistantHandler) Ask(ctx context.Context, req *connect.Request[v1.AskRequest], stream *connect.ServerStream[v1.AskResponse]) error {
	m := req.Msg
	if strings.TrimSpace(m.Message) == "" {
		return apperr.Invalid("message is required")
	}
	c, err := auth.RequireCaller(ctx)
	if err != nil {
		return err
	}
	if c.ViaToken && c.RoleCap == entities.RoleViewer {
		return apperr.Forbidden("A read token can't use the assistant: it spends your provider credits")
	}
	access, err := h.access.Viewer(ctx, m.WorkspaceId)
	if err != nil {
		return err
	}
	p, err := h.assistant.Prepare(ctx, access, nullInt(m.NotebookId), modeOf(m.Mode), m.KeyId, m.Message)
	if err != nil {
		return err
	}
	stream.ResponseHeader().Set("Cache-Control", "no-store")

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sink := &askSink{stream: stream, cancel: cancel}
	runErr := h.assistant.Run(ctx, p, sink)
	switch {
	case runErr == nil:
		sink.send(&v1.AskResponse{Event: &v1.AskResponse_Done{Done: true}})
	case ctx.Err() != nil:
		return nil // the caller went away
	default:
		sink.send(&v1.AskResponse{Event: &v1.AskResponse_Error{Error: h.replyError(runErr)}})
	}
	return sink.err
}

// replyError is what the caller sees of a failed reply: provider errors by message only (no request,
// which carries the key).
func (h *AssistantHandler) replyError(err error) string {
	if e, ok := apperr.As(err); ok {
		return e.Msg
	}
	h.log.Warn("assistant reply failed", "err", err)
	msg := err.Error()
	if strings.TrimSpace(msg) == "" {
		return "The assistant failed"
	}
	if r := []rune(msg); len(r) > 400 {
		msg = string(r[:400])
	}
	return msg
}

// askSink sends events to the caller; the first failed send stops the reply.
type askSink struct {
	stream *connect.ServerStream[v1.AskResponse]
	cancel context.CancelFunc
	err    error
}

func (s *askSink) send(e *v1.AskResponse) {
	if s.err != nil {
		return
	}
	if err := s.stream.Send(e); err != nil {
		s.err = err
		s.cancel()
	}
}

func (s *askSink) Text(delta string) {
	s.send(&v1.AskResponse{Event: &v1.AskResponse_Text{Text: delta}})
}

func (s *askSink) Tool(name string, input map[string]any) {
	s.send(&v1.AskResponse{Event: &v1.AskResponse_Tool{Tool: &v1.ToolCall{Name: name, Input: valueOf(input)}}})
}

func (s *askSink) ToolResult(name string, ok bool, summary string) {
	s.send(&v1.AskResponse{Event: &v1.AskResponse_ToolResult{ToolResult: &v1.ToolResult{Name: name, Ok: ok, Summary: summary}}})
}

func (s *askSink) Proposal(p assistant.Proposal) {
	s.send(&v1.AskResponse{Event: &v1.AskResponse_Proposal{Proposal: proposalToProto(p)}})
}

func (s *askSink) Notice(text string) {
	s.send(&v1.AskResponse{Event: &v1.AskResponse_Notice{Notice: text}})
}

func (s *askSink) CubeQuery(query string) {
	s.send(&v1.AskResponse{Event: &v1.AskResponse_CubeQuery{CubeQuery: query}})
}

func modeOf(m v1.AssistantMode) entities.AIMode {
	if m == v1.AssistantMode_ASSISTANT_MODE_CUBES {
		return entities.AIModeCubes
	}
	return entities.AIModeNotebook
}

func modeToProto(m entities.AIMode) v1.AssistantMode {
	if m == entities.AIModeCubes {
		return v1.AssistantMode_ASSISTANT_MODE_CUBES
	}
	return v1.AssistantMode_ASSISTANT_MODE_NOTEBOOK
}

func threadToProto(t assistant.Thread) *v1.Thread {
	out := &v1.Thread{Id: t.ID, NotebookId: t.NotebookID.Ptr(), Mode: modeToProto(t.Mode)}
	for _, e := range t.Messages {
		entry := &v1.AssistantEntry{Role: e.Role, Text: e.Text, Notices: e.Notices}
		for _, u := range e.Tools {
			entry.Tools = append(entry.Tools, &v1.ToolUse{
				Name: u.Name, Input: valueOf(u.Input), Ok: u.OK.Ptr(), Summary: u.Summary.Ptr(), CubeQuery: u.CubeQuery.Ptr(),
			})
		}
		for _, p := range e.Proposals {
			entry.Proposals = append(entry.Proposals, proposalToProto(p))
		}
		out.Messages = append(out.Messages, entry)
	}
	return out
}

func proposalToProto(p assistant.Proposal) *v1.ProposedCell {
	out := &v1.ProposedCell{Kind: p.Kind, Content: p.Content, Title: p.Title.Ptr()}
	if p.Chart.Type != "" {
		out.Chart = &v1.ChartSpec{
			Type: p.Chart.Type, X: p.Chart.X, Y: p.Chart.Y,
			XLabel: p.Chart.XLabel, YLabel: p.Chart.YLabel, Labels: p.Chart.Labels,
		}
	}
	return out
}

// valueOf is a tool input as a protobuf Value (null when the input wasn't an object).
func valueOf(input map[string]any) *structpb.Value {
	if input == nil {
		return structpb.NewNullValue()
	}
	s := structOf(input)
	if s == nil {
		return structpb.NewNullValue()
	}
	return structpb.NewStructValue(s)
}

var _ workbenchv1connect.AssistantServiceHandler = (*AssistantHandler)(nil)
