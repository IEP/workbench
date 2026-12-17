package rpc

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/guregu/null/v6"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/workspace"
)

// Access resolves the caller's access to a workspace with at least minimum.
type Access struct {
	workspaces *workspace.Service
}

// NewAccess checks workspace access through workspaces.
func NewAccess(workspaces *workspace.Service) *Access { return &Access{workspaces: workspaces} }

// Require is the caller's access to workspaceID with at least minimum.
func (a *Access) Require(ctx context.Context, workspaceID int64, minimum entities.Role) (entities.WorkspaceAccess, error) {
	c, err := auth.RequireCaller(ctx)
	if err != nil {
		return entities.WorkspaceAccess{}, err
	}
	return a.workspaces.Require(ctx, workspaceID, c, minimum)
}

// Viewer is the caller's access to ws, which must be at least that of a viewer.
func (a *Access) Viewer(ctx context.Context, ws int64) (entities.WorkspaceAccess, error) {
	return a.Require(ctx, ws, entities.RoleViewer)
}

// Editor is the caller's access to ws, which must be at least that of an editor.
func (a *Access) Editor(ctx context.Context, ws int64) (entities.WorkspaceAccess, error) {
	return a.Require(ctx, ws, entities.RoleEditor)
}

// Owner is the caller's access to ws, which must be that of an owner.
func (a *Access) Owner(ctx context.Context, ws int64) (entities.WorkspaceAccess, error) {
	return a.Require(ctx, ws, entities.RoleOwner)
}

// sessionCaller is a caller signed in with a browser session (or single-user mode): account
// management isn't available through tokens.
func sessionCaller(ctx context.Context, what string) (entities.Caller, error) {
	c, err := auth.RequireCaller(ctx)
	if err != nil {
		return c, err
	}
	if c.ViaToken {
		return c, apperr.Forbidden("%s from a signed-in browser, not with a token", what)
	}
	return c, nil
}

// toInt32 is n for an int32 proto field, saturated at the int32 range. The values mapped this way
// (positions, sheet indexes, row counts in a preview, minutes in a schedule) stay far below it.
func toInt32[T ~int | ~int64](n T) int32 {
	switch {
	case n > math.MaxInt32:
		return math.MaxInt32
	case n < math.MinInt32:
		return math.MinInt32
	}
	return int32(n)
}

func ts(t time.Time) *timestamppb.Timestamp { return timestamppb.New(t) }

func tsNull(t null.Time) *timestamppb.Timestamp {
	if !t.Valid {
		return nil
	}
	return timestamppb.New(t.Time)
}

// nullInt reads a proto3 optional int64.
func nullInt(p *int64) null.Int { return null.IntFromPtr(p) }

func nullString(p *string) null.String { return null.StringFromPtr(p) }

// structOf is a JSON object as a protobuf Struct (nil when it can't be represented).
func structOf(m map[string]any) *structpb.Struct {
	if m == nil {
		m = map[string]any{}
	}
	s, err := structpb.NewStruct(m)
	if err != nil {
		// Values from JSON always convert; anything else is normalized through JSON first.
		b, _ := json.Marshal(m)
		var norm map[string]any
		_ = json.Unmarshal(b, &norm)
		s, _ = structpb.NewStruct(norm)
	}
	return s
}

// mapOf is a protobuf Struct as a JSON object; nil stays nil (meaning "unchanged" in patches).
func mapOf(s *structpb.Struct) map[string]any {
	if s == nil {
		return nil
	}
	return s.AsMap()
}

func roleToProto(r entities.Role) v1.Role {
	switch r {
	case entities.RoleViewer:
		return v1.Role_ROLE_VIEWER
	case entities.RoleEditor:
		return v1.Role_ROLE_EDITOR
	case entities.RoleOwner:
		return v1.Role_ROLE_OWNER
	}
	return v1.Role_ROLE_UNSPECIFIED
}

func roleFromProto(r v1.Role) (entities.Role, error) {
	switch r {
	case v1.Role_ROLE_VIEWER:
		return entities.RoleViewer, nil
	case v1.Role_ROLE_EDITOR:
		return entities.RoleEditor, nil
	case v1.Role_ROLE_OWNER:
		return entities.RoleOwner, nil
	}
	return 0, apperr.Invalid("role must be owner, editor or viewer")
}

func workspaceToProto(ws entities.Workspace, role entities.Role) *v1.Workspace {
	return &v1.Workspace{Id: ws.ID, Slug: ws.Slug, Name: ws.Name, Role: roleToProto(role)}
}

func cellKindToProto(k entities.CellKind) v1.CellKind {
	switch k {
	case entities.CellSQL:
		return v1.CellKind_CELL_KIND_SQL
	case entities.CellChart:
		return v1.CellKind_CELL_KIND_CHART
	case entities.CellMarkdown:
		return v1.CellKind_CELL_KIND_MARKDOWN
	case entities.CellAI:
		return v1.CellKind_CELL_KIND_AI
	case entities.CellCube:
		return v1.CellKind_CELL_KIND_CUBE
	}
	return v1.CellKind_CELL_KIND_UNSPECIFIED
}

func cellKindFromProto(k v1.CellKind) (entities.CellKind, error) {
	switch k {
	case v1.CellKind_CELL_KIND_SQL:
		return entities.CellSQL, nil
	case v1.CellKind_CELL_KIND_CHART:
		return entities.CellChart, nil
	case v1.CellKind_CELL_KIND_MARKDOWN:
		return entities.CellMarkdown, nil
	case v1.CellKind_CELL_KIND_AI:
		return entities.CellAI, nil
	case v1.CellKind_CELL_KIND_CUBE:
		return entities.CellCube, nil
	}
	return "", apperr.Invalid("kind is required: sql, chart, markdown, ai or cube")
}

func cellToProto(c entities.Cell) *v1.Cell {
	return &v1.Cell{
		Id: c.ID, Position: toInt32(c.Position), Kind: cellKindToProto(c.Kind), Name: c.Name.Ptr(), Key: c.Key.Ptr(), Content: c.Content,
		Config: structOf(c.Config), AnalysisId: c.AnalysisID.Ptr(), UpdatedAt: ts(c.UpdatedAt),
	}
}

func cellsToProto(cs []entities.Cell) []*v1.Cell {
	out := make([]*v1.Cell, len(cs))
	for i, c := range cs {
		out[i] = cellToProto(c)
	}
	return out
}

func materializationToProto(m entities.Materialization) v1.Materialization {
	switch m {
	case entities.MaterializeView:
		return v1.Materialization_MATERIALIZATION_VIEW
	case entities.MaterializeTable:
		return v1.Materialization_MATERIALIZATION_TABLE
	}
	return v1.Materialization_MATERIALIZATION_UNSPECIFIED
}

func analysisStatusToProto(s entities.AnalysisStatus) v1.AnalysisStatus {
	switch s {
	case entities.StatusCertified:
		return v1.AnalysisStatus_ANALYSIS_STATUS_CERTIFIED
	case entities.StatusDeprecated:
		return v1.AnalysisStatus_ANALYSIS_STATUS_DEPRECATED
	}
	return v1.AnalysisStatus_ANALYSIS_STATUS_UNSPECIFIED
}

func analysisStatusFromProto(s v1.AnalysisStatus) (entities.AnalysisStatus, error) {
	switch s {
	case v1.AnalysisStatus_ANALYSIS_STATUS_UNSPECIFIED:
		return entities.StatusNone, nil
	case v1.AnalysisStatus_ANALYSIS_STATUS_CERTIFIED:
		return entities.StatusCertified, nil
	case v1.AnalysisStatus_ANALYSIS_STATUS_DEPRECATED:
		return entities.StatusDeprecated, nil
	}
	return "", apperr.Invalid("unknown analysis status %d", s)
}

// MaterializationFromProto reads a materialization; unspecified is "" (the caller picks a default).
func MaterializationFromProto(m v1.Materialization) entities.Materialization {
	switch m {
	case v1.Materialization_MATERIALIZATION_VIEW:
		return entities.MaterializeView
	case v1.Materialization_MATERIALIZATION_TABLE:
		return entities.MaterializeTable
	}
	return ""
}

// SourceToProto maps an imported table.
func SourceToProto(d entities.DataSource) *v1.Source {
	return &v1.Source{
		Id: d.ID, Table: d.TableName, Kind: d.Kind, Origin: d.Origin.Ptr(), Format: d.Format.Ptr(),
		Refreshable: d.Definition.Valid, RowCount: d.RowCount.Ptr(), CreatedAt: ts(d.CreatedAt), RefreshedAt: tsNull(d.RefreshedAt),
	}
}

func nullBool(p *bool) null.Bool { return null.BoolFromPtr(p) }
