package client

import (
	"strings"
	"testing"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

func id(v int64) *int64 { return &v }

// testFolders is Sales/2026, Sales/2025, Finance/2026/Q1, archive (top level).
var testFolders = []*v1.Folder{
	{Id: 1, Name: "Sales"},
	{Id: 2, Name: "2026", ParentId: id(1)},
	{Id: 3, Name: "2025", ParentId: id(1)},
	{Id: 4, Name: "Finance"},
	{Id: 5, Name: "2026", ParentId: id(4)},
	{Id: 6, Name: "Q1", ParentId: id(5)},
	{Id: 7, Name: "archive", ParentId: id(99)}, // unknown parent: top level
}

func TestFolderTreeResolve(t *testing.T) {
	tree := newFolderTree(testFolders)
	tests := []struct {
		ref     string
		want    int64
		code    int
		errText string
	}{
		{ref: "1", want: 1},
		{ref: "Sales", want: 1},
		{ref: "sales", want: 1},
		{ref: "Q1", want: 6},
		{ref: "Sales/2026", want: 2},
		{ref: "/finance/2026/q1/", want: 6},
		{ref: " Finance / 2026 ", want: 5},
		{ref: "2025", want: 3},
		{ref: "archive", want: 7},
		{ref: "2026", code: ExitInvalid, errText: "5  Finance/2026\n  2  Sales/2026"},
		{ref: "Sales/2024", code: ExitNotFound, errText: `no folder "Sales/2024"`},
		{ref: "2026/Q1", code: ExitNotFound, errText: "no folder"},
		{ref: "Nope", code: ExitNotFound, errText: `no folder "Nope"`},
		{ref: "/", code: ExitInvalid, errText: "bad folder path"},
	}
	for _, tt := range tests {
		got, err := tree.resolve(tt.ref)
		if tt.errText != "" {
			if err == nil || ExitCode(err) != tt.code || !strings.Contains(err.Error(), tt.errText) {
				t.Errorf("%q: err = %v (code %d), want %q (code %d)", tt.ref, err, ExitCode(err), tt.errText, tt.code)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("%q: got %d, %v; want %d", tt.ref, got, err, tt.want)
		}
	}
}

func TestFolderTreeWalkAndPath(t *testing.T) {
	tree := newFolderTree(testFolders)
	var lines []string
	tree.walk(func(f *v1.Folder, depth int) {
		lines = append(lines, strings.Repeat(".", depth)+f.Name+"="+tree.path(f.Id))
	})
	want := "archive=archive|Finance=Finance|.2026=Finance/2026|..Q1=Finance/2026/Q1|Sales=Sales|.2025=Sales/2025|.2026=Sales/2026"
	if got := strings.Join(lines, "|"); got != want {
		t.Errorf("walk:\n%s\nwant:\n%s", got, want)
	}
	if got := placeName(tree, nil); got != "the top level" {
		t.Errorf("placeName(nil) = %q", got)
	}
	if got := placeName(tree, id(6)); got != "Finance/2026/Q1" {
		t.Errorf("placeName(6) = %q", got)
	}
}

func TestFolderTreeSurvivesCycles(t *testing.T) {
	tree := newFolderTree([]*v1.Folder{{Id: 1, Name: "a", ParentId: id(2)}, {Id: 2, Name: "b", ParentId: id(1)}, {Id: 3, Name: "self", ParentId: id(3)}})
	if p := tree.path(1); p != "b/a" {
		t.Errorf("path in a cycle = %q", p)
	}
	n := 0
	tree.walk(func(*v1.Folder, int) { n++ })
	if n != 1 { // only "self" is reachable from the top level
		t.Errorf("walked %d folders", n)
	}
}

func TestNotebookTreeOutput(t *testing.T) {
	var b strings.Builder
	err := writeNotebookTree(&b, &v1.ListNotebooksResponse{
		Folders:   testFolders[:3],
		Notebooks: []*v1.Notebook{{Id: 10, Title: "Pipeline", FolderId: id(2)}, {Id: 11, Title: "Scratch"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "ID  TITLE                UPDATED\n" +
		"    Sales/  (folder 1)   \n" +
		"      2025/  (folder 3)  \n" +
		"      2026/  (folder 2)  \n" +
		"10      Pipeline         -\n" +
		"    (top level)          \n" +
		"11  Scratch              -\n"
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}
}
