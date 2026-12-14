package rpc

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/emptypb"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/internal/live"
)

// heartbeatEvery is how long a watch stream stays quiet before a heartbeat: under the idle timeouts of
// common proxies, and how soon a watcher whose membership ended is found out (the caller itself, as
// signed in when the stream began, isn't checked again).
const heartbeatEvery = 25 * time.Second

func (h *WorkspaceHandler) WatchWorkspace(ctx context.Context, req *connect.Request[v1.WatchWorkspaceRequest], stream *connect.ServerStream[v1.WatchWorkspaceResponse]) error {
	ws := req.Msg.WorkspaceId
	if _, err := h.access.Viewer(ctx, ws); err != nil {
		return err
	}
	sub := h.hub.Subscribe(ws)
	defer sub.Close()
	heartbeat := &v1.WatchWorkspaceResponse{Event: &v1.WatchWorkspaceResponse_Heartbeat{Heartbeat: &emptypb.Empty{}}}
	// At once: the response headers go out, and the watcher knows it's connected.
	if err := stream.Send(heartbeat); err != nil {
		return err
	}
	ticker := time.NewTicker(h.heartbeat)
	defer ticker.Stop()
	// Membership may end while the stream is open (removed, workspace deleted). It's checked again at
	// least every heartbeat interval, counted from the last check: changes postpone heartbeats, never
	// the check, so a busy workspace can't keep a former member's stream going.
	checked := time.Now()
	recheck := func() error {
		if time.Since(checked) < h.heartbeat {
			return nil
		}
		if _, err := h.access.Viewer(ctx, ws); err != nil {
			return err
		}
		checked = time.Now()
		return nil
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-sub.Done():
			return connect.NewError(connect.CodeUnavailable, errWatchEnded)
		case c := <-sub.C():
			if err := recheck(); err != nil {
				return err
			}
			if err := stream.Send(&v1.WatchWorkspaceResponse{Event: &v1.WatchWorkspaceResponse_Change{Change: changeToProto(c)}}); err != nil {
				return err
			}
			ticker.Reset(h.heartbeat)
		case <-ticker.C:
			if err := recheck(); err != nil {
				return err
			}
			if err := stream.Send(heartbeat); err != nil {
				return err
			}
		}
	}
}

func changeToProto(c live.Change) *v1.WorkspaceChange {
	out := &v1.WorkspaceChange{Origin: c.Origin}
	for _, t := range c.Topics {
		out.Topics = append(out.Topics, topicToProto(t))
	}
	if c.NotebookID != 0 {
		out.NotebookId = &c.NotebookID
	}
	if c.CellID != 0 {
		out.CellId = &c.CellID
	}
	return out
}

func topicToProto(t live.Topic) v1.WorkspaceTopic {
	switch t {
	case live.All:
		return v1.WorkspaceTopic_WORKSPACE_TOPIC_ALL
	case live.Data:
		return v1.WorkspaceTopic_WORKSPACE_TOPIC_DATA
	case live.Catalog:
		return v1.WorkspaceTopic_WORKSPACE_TOPIC_CATALOG
	case live.Notebooks:
		return v1.WorkspaceTopic_WORKSPACE_TOPIC_NOTEBOOKS
	case live.Cubes:
		return v1.WorkspaceTopic_WORKSPACE_TOPIC_CUBES
	case live.Connections:
		return v1.WorkspaceTopic_WORKSPACE_TOPIC_CONNECTIONS
	case live.Workspace:
		return v1.WorkspaceTopic_WORKSPACE_TOPIC_WORKSPACE
	case live.Assistant:
		return v1.WorkspaceTopic_WORKSPACE_TOPIC_ASSISTANT
	case live.Results:
		return v1.WorkspaceTopic_WORKSPACE_TOPIC_RESULTS
	}
	return v1.WorkspaceTopic_WORKSPACE_TOPIC_ALL
}
