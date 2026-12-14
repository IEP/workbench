package live

import (
	"testing"
)

func TestPublishReachesOnlyItsWorkspace(t *testing.T) {
	h := NewHub()
	a, b := h.Subscribe(1), h.Subscribe(2)
	defer a.Close()
	defer b.Close()

	h.Publish(Change{WorkspaceID: 1, Topics: []Topic{Notebooks}, NotebookID: 7, Origin: "tab"})

	got := <-a.C()
	if !got.Has(Notebooks) || got.NotebookID != 7 || got.Origin != "tab" {
		t.Fatalf("got %+v", got)
	}
	select {
	case c := <-b.C():
		t.Fatalf("other workspace got %+v", c)
	default:
	}
}

func TestSlowWatcherIsToldToResync(t *testing.T) {
	h := NewHub()
	s := h.Subscribe(1)
	defer s.Close()
	for range buffer + 5 {
		h.Publish(Change{WorkspaceID: 1, Topics: []Topic{Data}})
	}
	var last Change
	for range buffer {
		last = <-s.C()
	}
	if !last.Has(All) {
		t.Fatalf("last change %+v, want All after overflow", last)
	}
}

func TestCloseEndsWatchersAndStopsDelivery(t *testing.T) {
	h := NewHub()
	s := h.Subscribe(1)
	h.Close()
	select {
	case <-s.Done():
	default:
		t.Fatal("Done not closed")
	}
	h.Publish(Change{WorkspaceID: 1, Topics: []Topic{Data}})
	select {
	case c := <-s.C():
		t.Fatalf("delivered after close: %+v", c)
	default:
	}
	s.Close() // still fine
	h.Close()
}

func TestUnsubscribed(t *testing.T) {
	h := NewHub()
	s := h.Subscribe(1)
	s.Close()
	h.Publish(Change{WorkspaceID: 1, Topics: []Topic{Data}})
	select {
	case c := <-s.C():
		t.Fatalf("delivered after Close: %+v", c)
	default:
	}
}
