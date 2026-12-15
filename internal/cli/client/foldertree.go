package client

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"connectrpc.com/connect"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

// folderTree is the workspace's nested folders, built from each folder's parent_id.
type folderTree struct {
	byID     map[int64]*v1.Folder
	children map[int64][]*v1.Folder // by parent id; 0 holds the top level
}

func newFolderTree(folders []*v1.Folder) *folderTree {
	t := &folderTree{byID: map[int64]*v1.Folder{}, children: map[int64][]*v1.Folder{}}
	for _, f := range folders {
		t.byID[f.Id] = f
	}
	for _, f := range folders {
		t.children[t.parent(f)] = append(t.children[t.parent(f)], f)
	}
	for _, kids := range t.children {
		slices.SortStableFunc(kids, func(a, b *v1.Folder) int {
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		})
	}
	return t
}

// parent is the folder's parent id, or 0 at the top level (also when the parent is unknown).
func (t *folderTree) parent(f *v1.Folder) int64 {
	if f.ParentId == nil || t.byID[*f.ParentId] == nil || *f.ParentId == f.Id {
		return 0
	}
	return *f.ParentId
}

// path is the folder's slash path from the top, such as Sales/2026.
func (t *folderTree) path(id int64) string {
	var parts []string
	seen := map[int64]bool{}
	for f := t.byID[id]; f != nil && !seen[f.Id]; f = t.byID[t.parent(f)] {
		seen[f.Id] = true
		parts = append([]string{f.Name}, parts...)
	}
	return strings.Join(parts, "/")
}

// walk visits folders depth first, siblings by name; depth 0 is the top level.
func (t *folderTree) walk(fn func(f *v1.Folder, depth int)) {
	seen := map[int64]bool{}
	var visit func(parent int64, depth int)
	visit = func(parent int64, depth int) {
		for _, f := range t.children[parent] {
			if seen[f.Id] {
				continue
			}
			seen[f.Id] = true
			fn(f, depth)
			visit(f.Id, depth+1)
		}
	}
	visit(0, 0)
}

// resolve finds a folder by id, by slash path from the top (Sales/2026), or by name when only one
// folder has it. Names match case-insensitively, as the server keeps them unique among siblings.
func (t *folderTree) resolve(ref string) (int64, error) {
	ref = strings.TrimSpace(ref)
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil && t.byID[id] != nil {
		return id, nil
	}
	if strings.Contains(ref, "/") {
		trimmed := strings.Trim(ref, "/ ")
		if trimmed == "" {
			return 0, usageError("bad folder path %q", ref)
		}
		var parent int64
		for _, seg := range strings.Split(trimmed, "/") {
			next := int64(-1)
			for _, f := range t.children[parent] {
				if strings.EqualFold(f.Name, strings.TrimSpace(seg)) {
					next = f.Id
					break
				}
			}
			if next < 0 {
				return 0, &Error{Code: ExitNotFound, Message: fmt.Sprintf("no folder %q (see: %s)", ref, cmdLine("folders list"))}
			}
			parent = next
		}
		return parent, nil
	}
	var found []int64
	t.walk(func(f *v1.Folder, _ int) {
		if strings.EqualFold(f.Name, ref) {
			found = append(found, f.Id)
		}
	})
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return 0, &Error{Code: ExitNotFound, Message: fmt.Sprintf("no folder %q (see: %s)", ref, cmdLine("folders list"))}
	}
	var b strings.Builder
	for _, id := range found {
		fmt.Fprintf(&b, "\n  %d  %s", id, t.path(id))
	}
	return 0, usageError("several folders are named %q; use a path or an id:%s", ref, b.String())
}

// folders lists the workspace's notebooks and folder tree.
func (a *app) folders(ctx context.Context, ws int64) (*v1.ListNotebooksResponse, *folderTree, error) {
	res, err := a.clients().notebooks.ListNotebooks(ctx, connect.NewRequest(&v1.ListNotebooksRequest{WorkspaceId: ws}))
	if err != nil {
		return nil, nil, err
	}
	return res.Msg, newFolderTree(res.Msg.Folders), nil
}

// folderID resolves a folder given by id, path or unique name.
func (a *app) folderID(ctx context.Context, ws int64, ref string) (int64, *folderTree, error) {
	_, tree, err := a.folders(ctx, ws)
	if err != nil {
		return 0, nil, err
	}
	id, err := tree.resolve(ref)
	return id, tree, err
}

// placeName says where a folder or notebook sits: a folder path, or the top level.
func placeName(tree *folderTree, parent *int64) string {
	if parent == nil {
		return "the top level"
	}
	if p := tree.path(*parent); p != "" {
		return p
	}
	return "folder " + strconv.FormatInt(*parent, 10)
}
