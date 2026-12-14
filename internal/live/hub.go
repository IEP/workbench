// Package live tells watchers what changed in a workspace: the server publishes a Change after each
// write, whoever made it (the UI, the CLI, a scheduled refresh), and each open watch stream receives
// the changes of its workspace. Changes say what kind of thing changed, never the data: a watcher
// refetches what it shows. Nothing is kept: a watcher that wasn't listening has missed it.
package live

import (
	"slices"
	"sync"

	"go.uber.org/fx"
)

// Topic is what a change touched, as the views that show it.
type Topic int

const (
	// All means changes were missed: everything is stale.
	All Topic = iota + 1
	// Data is the workspace database's tables and views.
	Data
	// Catalog is imports, analyses, refresh schedules and other catalog metadata.
	Catalog
	// Notebooks is notebooks and folders (Change.NotebookID, when one notebook changed).
	Notebooks
	// Cubes is the workspace's cubes.
	Cubes
	// Connections is the workspace's database and S3 connections.
	Connections
	// Workspace is the workspace itself: its name, its members, or its deletion.
	Workspace
	// Assistant is an assistant thread.
	Assistant
	// Results is a notebook cell's kept result (Change.CellID): the cell was run.
	Results
)

// Change is something that changed in a workspace.
type Change struct {
	WorkspaceID int64
	Topics      []Topic
	// The notebook that changed, when Topics has Notebooks and one notebook did; 0 otherwise.
	NotebookID int64
	// The cell whose result was kept, when Topics has Results.
	CellID int64
	// The client that made the change (its Workbench-Client header), or "" when none did.
	Origin string
}

// buffer is how many changes a watcher may fall behind before it is told to refetch everything.
const buffer = 32

// Hub delivers published changes to the watchers of their workspace. It is safe for concurrent use.
type Hub struct {
	mu     sync.Mutex
	subs   map[int64]map[*Subscription]struct{}
	closed bool
	done   chan struct{}
}

// NewHub returns a hub with no watchers.
func NewHub() *Hub {
	return &Hub{subs: map[int64]map[*Subscription]struct{}{}, done: make(chan struct{})}
}

// Subscription receives one workspace's changes until Close.
type Subscription struct {
	hub *Hub
	ws  int64
	ch  chan Change
}

// C delivers the changes. A Change with the All topic means some were dropped because the watcher fell
// behind.
func (s *Subscription) C() <-chan Change { return s.ch }

// Done is closed when the hub closes (the server is stopping): the watcher should end.
func (s *Subscription) Done() <-chan struct{} { return s.hub.done }

// Close stops delivery. It may be called more than once.
func (s *Subscription) Close() {
	h := s.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if subs, ok := h.subs[s.ws]; ok {
		delete(subs, s)
		if len(subs) == 0 {
			delete(h.subs, s.ws)
		}
	}
}

// Subscribe starts receiving workspaceID's changes.
func (h *Hub) Subscribe(workspaceID int64) *Subscription {
	s := &Subscription{hub: h, ws: workspaceID, ch: make(chan Change, buffer)}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.closed {
		if h.subs[workspaceID] == nil {
			h.subs[workspaceID] = map[*Subscription]struct{}{}
		}
		h.subs[workspaceID][s] = struct{}{}
	}
	return s
}

// Publish delivers c to its workspace's watchers without waiting: a watcher whose buffer is full gets
// an All change instead, in place of the oldest change it hasn't read.
func (h *Hub) Publish(c Change) {
	if c.WorkspaceID == 0 || len(c.Topics) == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs[c.WorkspaceID] {
		select {
		case s.ch <- c:
		default:
			// Fell behind: what it missed is unknown from here, so it refetches everything.
			select {
			case <-s.ch:
			default:
			}
			select {
			case s.ch <- Change{WorkspaceID: c.WorkspaceID, Topics: []Topic{All}}:
			default:
			}
		}
	}
}

// Close ends every watcher (Subscription.Done) and stops delivery. Called as the server shuts down, so
// open watch streams don't hold the shutdown up.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	h.subs = map[int64]map[*Subscription]struct{}{}
	close(h.done)
}

// Has reports whether c has topic t.
func (c Change) Has(t Topic) bool { return slices.Contains(c.Topics, t) }

// Module provides the hub.
var Module = fx.Module("live", fx.Provide(NewHub))
