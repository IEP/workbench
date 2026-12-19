package rpc

import (
	"context"
	"fmt"
	"net/http"

	"connectrpc.com/connect"
	"github.com/guregu/null/v6"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/gen/workbench/v1/workbenchv1connect"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/cube"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/notebook"
	"github.com/IEP/workbench/internal/query"
)

// NotebookHandler serves NotebookService: notebooks, folders, cells, charts, parameters and the cell
// history.
type NotebookHandler struct {
	access    *Access
	notebooks *notebook.Service
	queries   *query.Service
	cubes     *cube.Service
	chains    *notebook.Chains
}

var _ workbenchv1connect.NotebookServiceHandler = (*NotebookHandler)(nil)

// NewNotebookHandler builds the handler; queries describes a chart's source cell to check its columns
// (cubes compiles a cube cell's query first, chains the cells a SQL cell reads).
func NewNotebookHandler(access *Access, notebooks *notebook.Service, queries *query.Service, cubes *cube.Service, chains *notebook.Chains) *NotebookHandler {
	return &NotebookHandler{access: access, notebooks: notebooks, queries: queries, cubes: cubes, chains: chains}
}

func (h *NotebookHandler) Mount(opts ...connect.HandlerOption) (string, http.Handler) {
	return workbenchv1connect.NewNotebookServiceHandler(h, opts...)
}

func notebookToProto(n entities.Notebook) *v1.Notebook {
	return &v1.Notebook{
		Id: n.ID, Title: n.Title, FolderId: n.FolderID.Ptr(), CreatedAt: ts(n.CreatedAt),
		UpdatedAt: ts(n.UpdatedAt), Params: n.Params,
	}
}

func folderToProto(f entities.Folder) *v1.Folder {
	return &v1.Folder{Id: f.ID, Name: f.Name, ParentId: f.ParentID.Ptr(), CreatedAt: ts(f.CreatedAt), UpdatedAt: ts(f.UpdatedAt)}
}

func (h *NotebookHandler) ListNotebooks(ctx context.Context, req *connect.Request[v1.ListNotebooksRequest]) (*connect.Response[v1.ListNotebooksResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	nbs, fs, err := h.notebooks.List(ctx, a)
	if err != nil {
		return nil, err
	}
	out := &v1.ListNotebooksResponse{}
	for _, n := range nbs {
		out.Notebooks = append(out.Notebooks, notebookToProto(n))
	}
	for _, f := range fs {
		out.Folders = append(out.Folders, folderToProto(f))
	}
	return connect.NewResponse(out), nil
}

func (h *NotebookHandler) CreateNotebook(ctx context.Context, req *connect.Request[v1.CreateNotebookRequest]) (*connect.Response[v1.CreateNotebookResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	n, err := h.notebooks.Create(ctx, a, req.Msg.GetTitle(), nullInt(req.Msg.FolderId))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.CreateNotebookResponse{Notebook: notebookToProto(n)}), nil
}

func (h *NotebookHandler) GetNotebook(ctx context.Context, req *connect.Request[v1.GetNotebookRequest]) (*connect.Response[v1.GetNotebookResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	n, err := h.notebooks.Get(ctx, a, req.Msg.NotebookId)
	if err != nil {
		return nil, err
	}
	cells, err := h.notebooks.Cells(ctx, a, n.ID)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.GetNotebookResponse{Notebook: notebookToProto(n), Cells: cellsToProto(cells)}), nil
}

func (h *NotebookHandler) UpdateNotebook(ctx context.Context, req *connect.Request[v1.UpdateNotebookRequest]) (*connect.Response[v1.UpdateNotebookResponse], error) {
	m := req.Msg
	// Viewers may try parameter values, but saving them needs editor.
	a, err := h.access.Editor(ctx, m.WorkspaceId)
	if err != nil {
		return nil, err
	}
	n, err := h.notebooks.Update(ctx, a, m.NotebookId, nullString(m.Title), m.Params.GetValues(), m.Params != nil)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.UpdateNotebookResponse{Notebook: notebookToProto(n)}), nil
}

func (h *NotebookHandler) SetNotebookParam(ctx context.Context, req *connect.Request[v1.SetNotebookParamRequest]) (*connect.Response[v1.SetNotebookParamResponse], error) {
	m := req.Msg
	a, err := h.access.Editor(ctx, m.WorkspaceId)
	if err != nil {
		return nil, err
	}
	n, err := h.notebooks.SetParam(ctx, a, m.NotebookId, m.Name, nullString(m.Value))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.SetNotebookParamResponse{Notebook: notebookToProto(n)}), nil
}

func (h *NotebookHandler) MoveNotebook(ctx context.Context, req *connect.Request[v1.MoveNotebookRequest]) (*connect.Response[v1.MoveNotebookResponse], error) {
	m := req.Msg
	a, err := h.access.Editor(ctx, m.WorkspaceId)
	if err != nil {
		return nil, err
	}
	n, err := h.notebooks.Move(ctx, a, m.NotebookId, nullInt(m.FolderId))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.MoveNotebookResponse{Notebook: notebookToProto(n)}), nil
}

func (h *NotebookHandler) DeleteNotebook(ctx context.Context, req *connect.Request[v1.DeleteNotebookRequest]) (*connect.Response[v1.DeleteNotebookResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	if err := h.notebooks.Delete(ctx, a, req.Msg.NotebookId); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.DeleteNotebookResponse{}), nil
}

func (h *NotebookHandler) CreateFolder(ctx context.Context, req *connect.Request[v1.CreateFolderRequest]) (*connect.Response[v1.CreateFolderResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	f, err := h.notebooks.CreateFolder(ctx, a, req.Msg.Name, nullInt(req.Msg.ParentId))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.CreateFolderResponse{Folder: folderToProto(f)}), nil
}

func (h *NotebookHandler) RenameFolder(ctx context.Context, req *connect.Request[v1.RenameFolderRequest]) (*connect.Response[v1.RenameFolderResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	f, err := h.notebooks.RenameFolder(ctx, a, req.Msg.FolderId, req.Msg.Name)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.RenameFolderResponse{Folder: folderToProto(f)}), nil
}

func (h *NotebookHandler) MoveFolder(ctx context.Context, req *connect.Request[v1.MoveFolderRequest]) (*connect.Response[v1.MoveFolderResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	f, err := h.notebooks.MoveFolder(ctx, a, req.Msg.FolderId, nullInt(req.Msg.ParentId))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.MoveFolderResponse{Folder: folderToProto(f)}), nil
}

func (h *NotebookHandler) DeleteFolder(ctx context.Context, req *connect.Request[v1.DeleteFolderRequest]) (*connect.Response[v1.DeleteFolderResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	if err := h.notebooks.DeleteFolder(ctx, a, req.Msg.FolderId); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.DeleteFolderResponse{}), nil
}

func (h *NotebookHandler) AddCell(ctx context.Context, req *connect.Request[v1.AddCellRequest]) (*connect.Response[v1.AddCellResponse], error) {
	m := req.Msg
	a, err := h.access.Editor(ctx, m.WorkspaceId)
	if err != nil {
		return nil, err
	}
	kind, err := cellKindFromProto(m.Kind)
	if err != nil {
		return nil, err
	}
	in := notebook.NewCell{Kind: kind, Content: m.GetContent(), Config: mapOf(m.Config), Name: nullString(m.Name), Key: nullString(m.Key)}
	if m.Position != nil {
		in.Position = null.IntFrom(int64(*m.Position))
	}
	c, err := h.notebooks.AddCell(ctx, a, m.NotebookId, in)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.AddCellResponse{Cell: cellToProto(c)}), nil
}

func (h *NotebookHandler) UpdateCell(ctx context.Context, req *connect.Request[v1.UpdateCellRequest]) (*connect.Response[v1.UpdateCellResponse], error) {
	m := req.Msg
	a, err := h.access.Editor(ctx, m.WorkspaceId)
	if err != nil {
		return nil, err
	}
	c, err := h.notebooks.UpdateCell(ctx, a, m.NotebookId, m.CellId, notebook.CellPatch{
		Content: nullString(m.Content), Config: mapOf(m.Config), Name: nullString(m.Name), Key: nullString(m.Key),
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.UpdateCellResponse{Cell: cellToProto(c)}), nil
}

func (h *NotebookHandler) DeleteCell(ctx context.Context, req *connect.Request[v1.DeleteCellRequest]) (*connect.Response[v1.DeleteCellResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	if err := h.notebooks.DeleteCell(ctx, a, req.Msg.NotebookId, req.Msg.CellId); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.DeleteCellResponse{}), nil
}

func (h *NotebookHandler) ReorderCells(ctx context.Context, req *connect.Request[v1.ReorderCellsRequest]) (*connect.Response[v1.ReorderCellsResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	cells, err := h.notebooks.Reorder(ctx, a, req.Msg.NotebookId, req.Msg.OrderedIds)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.ReorderCellsResponse{Cells: cellsToProto(cells)}), nil
}

func (h *NotebookHandler) MoveCell(ctx context.Context, req *connect.Request[v1.MoveCellRequest]) (*connect.Response[v1.MoveCellResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	cells, err := h.notebooks.MoveCell(ctx, a, req.Msg.NotebookId, req.Msg.CellId, int(req.Msg.Position))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.MoveCellResponse{Cells: cellsToProto(cells)}), nil
}

// chart checks a chart against its source cell's result columns (DESCRIBE with the notebook's
// parameter values; nothing runs).
func (h *NotebookHandler) chart(ctx context.Context, a entities.WorkspaceAccess, notebookID, sourceCellID int64, chartType, x string, y []string) (notebook.ChartSpec, error) {
	nb, err := h.notebooks.Get(ctx, a, notebookID)
	if err != nil {
		return notebook.ChartSpec{}, err
	}
	src, err := h.notebooks.Cell(ctx, a, notebookID, sourceCellID)
	if err != nil {
		return notebook.ChartSpec{}, err
	}
	if src.Kind != entities.CellSQL && src.Kind != entities.CellCube {
		return notebook.ChartSpec{}, apperr.Invalid("Cell %d is a %s cell; a chart plots a SQL or cube cell", src.ID, src.Kind)
	}
	label := fmt.Sprintf("Cell %d", src.ID)
	if src.Content == "" {
		return notebook.ChartSpec{}, apperr.Invalid("%s is empty", label)
	}
	sql, params := src.Content, nb.Params
	if src.Kind == entities.CellSQL {
		if sql, err = h.chains.Compile(ctx, a, src.ID, src.Content); err != nil {
			return notebook.ChartSpec{}, err
		}
	}
	if src.Kind == entities.CellCube {
		compiled, err := h.cubes.CompileJSON(ctx, a, src.Content)
		if err != nil {
			return notebook.ChartSpec{}, err
		}
		sql, params = compiled.SQL, compiled.Params
	}
	cols, err := notebook.Columns(ctx, h.queries, a, label, sql, params)
	if err != nil {
		return notebook.ChartSpec{}, err
	}
	return notebook.ResolveChart(label, cols, chartType, x, y)
}

func (h *NotebookHandler) CreateChart(ctx context.Context, req *connect.Request[v1.CreateChartRequest]) (*connect.Response[v1.CreateChartResponse], error) {
	m := req.Msg
	a, err := h.access.Editor(ctx, m.WorkspaceId)
	if err != nil {
		return nil, err
	}
	spec, err := h.chart(ctx, a, m.NotebookId, m.SourceCellId, m.GetType(), m.GetX(), m.Y)
	if err != nil {
		return nil, err
	}
	if spec, err = spec.WithLabels(notebook.ChartLabels{}, labelsPatch(m.XLabel, m.YLabel, m.Labels)); err != nil {
		return nil, err
	}
	in := notebook.NewCell{Kind: entities.CellChart, Config: spec.Config(m.SourceCellId), Name: nullString(m.Name), Key: nullString(m.Key)}
	if m.Position != nil {
		in.Position = null.IntFrom(int64(*m.Position))
	}
	c, err := h.notebooks.AddCell(ctx, a, m.NotebookId, in)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.CreateChartResponse{Cell: cellToProto(c)}), nil
}

func (h *NotebookHandler) UpdateChart(ctx context.Context, req *connect.Request[v1.UpdateChartRequest]) (*connect.Response[v1.UpdateChartResponse], error) {
	m := req.Msg
	a, err := h.access.Editor(ctx, m.WorkspaceId)
	if err != nil {
		return nil, err
	}
	c, err := h.notebooks.Cell(ctx, a, m.NotebookId, m.CellId)
	if err != nil {
		return nil, err
	}
	if c.Kind != entities.CellChart {
		return nil, apperr.Invalid("Cell %d is not a chart", c.ID)
	}
	// Unset fields keep the chart's current values.
	source := notebook.SourceOf(c.Config)
	if m.SourceCellId != nil {
		source = null.IntFrom(*m.SourceCellId)
	}
	if !source.Valid {
		return nil, apperr.Invalid("Give the SQL cell to plot (source_cell_id)")
	}
	chartType, _ := c.Config["type"].(string)
	x, _ := c.Config["x"].(string)
	var y []string
	if list, ok := c.Config["y"].([]any); ok {
		for _, v := range list {
			if s, ok := v.(string); ok {
				y = append(y, s)
			}
		}
	}
	if m.Type != nil {
		chartType = *m.Type
	}
	if m.X != nil {
		x = *m.X
	}
	if len(m.Y) > 0 {
		y = m.Y
	}
	spec, err := h.chart(ctx, a, m.NotebookId, source.Int64, chartType, x, y)
	if err != nil {
		return nil, err
	}
	// Labels set in the app stay unless changed here.
	if spec, err = spec.WithLabels(notebook.LabelsOf(c.Config), labelsPatch(m.XLabel, m.YLabel, m.Labels)); err != nil {
		return nil, err
	}
	// Annotations are set in the app; they stay through changes made here.
	spec.Annotations = notebook.AnnotationsOf(c.Config)
	c, err = h.notebooks.UpdateCell(ctx, a, m.NotebookId, m.CellId, notebook.CellPatch{Config: spec.Config(source.Int64)})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.UpdateChartResponse{Cell: cellToProto(c)}), nil
}

func labelsPatch(x, y *string, series map[string]string) notebook.LabelsPatch {
	return notebook.LabelsPatch{X: null.StringFromPtr(x), Y: null.StringFromPtr(y), Series: series}
}

func (h *NotebookHandler) GetHistory(ctx context.Context, req *connect.Request[v1.GetHistoryRequest]) (*connect.Response[v1.GetHistoryResponse], error) {
	m := req.Msg
	a, err := h.access.Viewer(ctx, m.WorkspaceId)
	if err != nil {
		return nil, err
	}
	revs, err := h.notebooks.History(ctx, a, m.NotebookId, int(m.GetLimit()))
	if err != nil {
		return nil, err
	}
	cells, err := h.notebooks.Cells(ctx, a, m.NotebookId)
	if err != nil {
		return nil, err
	}
	exists := map[int64]bool{}
	for _, c := range cells {
		exists[c.ID] = true
	}
	names := map[int64]string{}
	out := &v1.GetHistoryResponse{}
	for _, r := range revs {
		rev := &v1.Revision{
			Id: r.ID, CellId: r.CellID, Action: string(r.Action), Kind: cellKindToProto(r.Kind), Position: toInt32(r.Position),
			Name: r.Name.Ptr(), Content: r.Content, Config: structOf(r.Config), CreatedAt: ts(r.CreatedAt), CellExists: exists[r.CellID],
		}
		if r.CreatedBy.Valid {
			name, ok := names[r.CreatedBy.Int64]
			if !ok {
				name = h.notebooks.Username(ctx, r.CreatedBy.Int64)
				names[r.CreatedBy.Int64] = name
			}
			if name != "" {
				rev.Author = &name
			}
		}
		out.Revisions = append(out.Revisions, rev)
	}
	return connect.NewResponse(out), nil
}

func (h *NotebookHandler) RestoreRevision(ctx context.Context, req *connect.Request[v1.RestoreRevisionRequest]) (*connect.Response[v1.RestoreRevisionResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	c, err := h.notebooks.Restore(ctx, a, req.Msg.NotebookId, req.Msg.RevisionId)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.RestoreRevisionResponse{Cell: cellToProto(c)}), nil
}

func (h *NotebookHandler) GetCellDependencies(ctx context.Context, req *connect.Request[v1.GetCellDependenciesRequest]) (*connect.Response[v1.GetCellDependenciesResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	deps, err := h.chains.Dependencies(ctx, a, req.Msg.NotebookId)
	if err != nil {
		return nil, err
	}
	out := &v1.GetCellDependenciesResponse{}
	for _, d := range deps {
		cd := &v1.CellDependencies{CellId: d.CellID}
		if d.Error != "" {
			cd.Error = &d.Error
		}
		for _, r := range d.Reads {
			cd.Reads = append(cd.Reads, &v1.CellRead{CellId: r.CellID, Name: r.Name})
		}
		for _, s := range d.Shadowed {
			cd.Warnings = append(cd.Warnings, s.Message)
		}
		for _, c := range d.Conflicts {
			cd.Conflicts = append(cd.Conflicts, &v1.CellNameConflict{Name: c.Name, Kind: c.Kind, ReadBy: c.ReadBy})
		}
		out.Cells = append(out.Cells, cd)
	}
	return connect.NewResponse(out), nil
}
