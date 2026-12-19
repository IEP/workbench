package rpc

import (
	"context"
	"errors"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/IEP/workbench/gen/workbench/v1/workbenchv1connect"
	"github.com/IEP/workbench/internal/checks"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/live"
	"github.com/IEP/workbench/internal/refresh"
)

// ClientHeader names the client a request comes from: the UI sends a random id per page, and the
// changes it makes carry it back to its watch stream as their origin, so it can skip them.
const ClientHeader = "Workbench-Client"

// Topics of the changes each RPC that writes makes, once it succeeds. Every RPC is either here, in
// noChanges or marked NO_SIDE_EFFECTS (TestEveryWriteIsMapped). The workspace is the request's
// workspace_id, and a notebook_id in the request names the notebook.
var changeTopics = map[string][]live.Topic{
	workbenchv1connect.WorkspaceServiceRenameWorkspaceProcedure: {live.Workspace},
	workbenchv1connect.WorkspaceServiceDeleteWorkspaceProcedure: {live.Workspace},
	workbenchv1connect.WorkspaceServiceAddMemberProcedure:       {live.Workspace},
	workbenchv1connect.WorkspaceServiceSetMemberRoleProcedure:   {live.Workspace},
	workbenchv1connect.WorkspaceServiceRemoveMemberProcedure:    {live.Workspace},

	workbenchv1connect.NotebookServiceCreateNotebookProcedure:   {live.Notebooks},
	workbenchv1connect.NotebookServiceUpdateNotebookProcedure:   {live.Notebooks},
	workbenchv1connect.NotebookServiceSetNotebookParamProcedure: {live.Notebooks},
	workbenchv1connect.NotebookServiceMoveNotebookProcedure:     {live.Notebooks},
	workbenchv1connect.NotebookServiceDeleteNotebookProcedure:   {live.Notebooks},
	workbenchv1connect.NotebookServiceCreateFolderProcedure:     {live.Notebooks},
	workbenchv1connect.NotebookServiceRenameFolderProcedure:     {live.Notebooks},
	workbenchv1connect.NotebookServiceMoveFolderProcedure:       {live.Notebooks},
	workbenchv1connect.NotebookServiceDeleteFolderProcedure:     {live.Notebooks},
	workbenchv1connect.NotebookServiceAddCellProcedure:          {live.Notebooks},
	workbenchv1connect.NotebookServiceUpdateCellProcedure:       {live.Notebooks},
	workbenchv1connect.NotebookServiceDeleteCellProcedure:       {live.Notebooks},
	workbenchv1connect.NotebookServiceReorderCellsProcedure:     {live.Notebooks},
	workbenchv1connect.NotebookServiceMoveCellProcedure:         {live.Notebooks},
	workbenchv1connect.NotebookServiceCreateChartProcedure:      {live.Notebooks},
	workbenchv1connect.NotebookServiceUpdateChartProcedure:      {live.Notebooks},
	workbenchv1connect.NotebookServiceRestoreRevisionProcedure:  {live.Notebooks},

	// An analysis made from a cell links the cell to it.
	workbenchv1connect.AnalysisServiceCreateAnalysisProcedure:    {live.Catalog, live.Notebooks},
	workbenchv1connect.AnalysisServiceUpdateAnalysisProcedure:    {live.Catalog, live.Notebooks},
	workbenchv1connect.AnalysisServiceRefreshAnalysisProcedure:   {live.Catalog},
	workbenchv1connect.AnalysisServiceSetAnalysisStatusProcedure: {live.Catalog},
	workbenchv1connect.AnalysisServiceRenameAnalysisProcedure:    {live.Catalog, live.Notebooks},

	workbenchv1connect.CatalogServiceRefreshSourceProcedure: {live.Catalog},
	workbenchv1connect.CatalogServiceRefreshTableProcedure:  {live.Catalog},
	workbenchv1connect.CatalogServiceScheduleTableProcedure: {live.Catalog},
	workbenchv1connect.CatalogServiceDeleteTableProcedure:   {live.Catalog},
	workbenchv1connect.CatalogServiceSetTableNoteProcedure:  {live.Catalog},
	workbenchv1connect.CatalogServiceSetMacroNoteProcedure:  {live.Catalog},
	// Reference tables: the rows change through the engine (live.Data); the history and the table's
	// detail are catalog.
	workbenchv1connect.CatalogServiceSetTableEditableProcedure:     {live.Catalog},
	workbenchv1connect.CatalogServiceCreateReferenceTableProcedure: {live.Catalog},
	workbenchv1connect.CatalogServiceEditReferenceTableProcedure:   {live.Catalog},
	workbenchv1connect.CatalogServiceAddReferenceColumnProcedure:   {live.Catalog},
	workbenchv1connect.CatalogServiceRevertReferenceEditProcedure:  {live.Catalog},

	// Checks and their results show on table pages and lineage; the webhook on the settings page.
	workbenchv1connect.CheckServiceAddCheckProcedure:         {live.Catalog},
	workbenchv1connect.CheckServiceUpdateCheckProcedure:      {live.Catalog},
	workbenchv1connect.CheckServiceRemoveCheckProcedure:      {live.Catalog},
	workbenchv1connect.CheckServiceRunChecksProcedure:        {live.Catalog},
	workbenchv1connect.CheckServiceSetCheckWebhookProcedure:  {live.Workspace},
	workbenchv1connect.CheckServiceTestCheckWebhookProcedure: {live.Workspace},

	workbenchv1connect.CubeServiceCreateCubeProcedure:             {live.Cubes, live.Catalog},
	workbenchv1connect.CubeServiceUpdateCubeProcedure:             {live.Cubes, live.Catalog},
	workbenchv1connect.CubeServiceDeleteCubeProcedure:             {live.Cubes, live.Catalog},
	workbenchv1connect.CubeServiceRefreshPreAggregationProcedure:  {live.Cubes, live.Catalog},
	workbenchv1connect.ImportServiceCommitImportProcedure:         {live.Catalog},
	workbenchv1connect.ImportServicePasteImportProcedure:          {live.Catalog},
	workbenchv1connect.ConnectionServiceCreateConnectionProcedure: {live.Connections},
	workbenchv1connect.ConnectionServiceDeleteConnectionProcedure: {live.Connections},

	workbenchv1connect.AssistantServiceResetThreadProcedure: {live.Assistant},
	workbenchv1connect.AssistantServiceAskProcedure:         {live.Assistant},
}

// RPCs that write but change nothing a workspace page shows: account and site administration, staged
// imports (only their own preview shows them), cancelling. CreateWorkspace has no workspace yet to
// watch. RunQuery's writes are caught where every data write passes (duck.Engine.OnDataChange), and its
// kept cell results are published by its handler.
var noChanges = map[string]bool{
	workbenchv1connect.AuthServiceLoginProcedure:                true,
	workbenchv1connect.AuthServiceLogoutProcedure:               true,
	workbenchv1connect.AccountServiceChangePasswordProcedure:    true,
	workbenchv1connect.AccountServiceCreateTokenProcedure:       true,
	workbenchv1connect.AccountServiceRevokeTokenProcedure:       true,
	workbenchv1connect.AccountServiceAddProviderKeyProcedure:    true,
	workbenchv1connect.AccountServiceDeleteProviderKeyProcedure: true,
	workbenchv1connect.AdminServiceCreateUserProcedure:          true,
	workbenchv1connect.AdminServiceUpdateUserProcedure:          true,
	workbenchv1connect.AdminServiceDeleteUserProcedure:          true,
	workbenchv1connect.WorkspaceServiceCreateWorkspaceProcedure: true,
	workbenchv1connect.ImportServiceCreateRemoteImportProcedure: true,
	workbenchv1connect.ImportServicePreviewImportProcedure:      true,
	workbenchv1connect.ImportServiceDiscardImportProcedure:      true,
	workbenchv1connect.QueryServiceRunQueryProcedure:            true,
	workbenchv1connect.QueryServiceExportQueryProcedure:         true,
	workbenchv1connect.QueryServiceCancelQueryProcedure:         true,
	// Writes only keys for rows added with raw SQL, caught by duck.Engine.OnDataChange.
	workbenchv1connect.CatalogServiceGetReferenceRowsProcedure: true,
}

// ChangeInterceptor publishes a change after each RPC in changeTopics succeeds.
func ChangeInterceptor(hub *live.Hub) connect.Interceptor { return changeInterceptor{hub: hub} }

type changeInterceptor struct{ hub *live.Hub }

func (i changeInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		res, err := next(ctx, req)
		if err == nil {
			i.publish(req.Spec().Procedure, req.Any(), req.Header().Get(ClientHeader))
		}
		return res, err
	}
}

func (i changeInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (i changeInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		procedure := conn.Spec().Procedure
		if _, ok := changeTopics[procedure]; !ok {
			return next(ctx, conn)
		}
		rc := &receivedConn{StreamingHandlerConn: conn}
		err := next(ctx, rc)
		if err == nil && rc.msg != nil {
			i.publish(procedure, rc.msg, conn.RequestHeader().Get(ClientHeader))
		}
		return err
	}
}

// receivedConn keeps the request of a server-streaming call, which it receives once.
type receivedConn struct {
	connect.StreamingHandlerConn
	msg any
}

func (c *receivedConn) Receive(msg any) error {
	err := c.StreamingHandlerConn.Receive(msg)
	if err == nil && c.msg == nil {
		c.msg = msg
	}
	return err
}

func (i changeInterceptor) publish(procedure string, msg any, origin string) {
	topics, ok := changeTopics[procedure]
	if !ok {
		return
	}
	m, ok := msg.(proto.Message)
	if !ok {
		return
	}
	ws := int64Field(m, "workspace_id")
	if ws == 0 {
		return
	}
	c := live.Change{WorkspaceID: ws, Topics: topics, Origin: cleanOrigin(origin)}
	if slices.Contains(topics, live.Notebooks) {
		c.NotebookID = int64Field(m, "notebook_id")
	}
	i.hub.Publish(c)
}

// int64Field is m's int64 field called name, or 0 when it has none.
func int64Field(m proto.Message, name protoreflect.Name) int64 {
	r := m.ProtoReflect()
	f := r.Descriptor().Fields().ByName(name)
	if f == nil || f.Kind() != protoreflect.Int64Kind || f.IsList() {
		return 0
	}
	return r.Get(f).Int()
}

// cleanOrigin bounds a client-chosen id: it is only ever compared, but it is echoed to other watchers.
func cleanOrigin(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 64 {
		return ""
	}
	return s
}

// publishDataChanges reports every write to a workspace's database, from wherever it came (SQL a person
// ran, an import, a refresh, a cube build), each scheduled refresh once its outcome is recorded, and
// checks' results and webhook deliveries, which a refresh or a delivery in the background records.
func publishDataChanges(hub *live.Hub, engine *duck.Engine, refresher *refresh.Refresher, checks *checks.Service) {
	checks.OnChange(func(ws int64) {
		hub.Publish(live.Change{WorkspaceID: ws, Topics: []live.Topic{live.Catalog, live.Workspace}})
	})
	engine.OnDataChange(func(ws int64) {
		hub.Publish(live.Change{WorkspaceID: ws, Topics: []live.Topic{live.Data}})
	})
	refresher.OnScheduledRun(func(ws int64) {
		hub.Publish(live.Change{WorkspaceID: ws, Topics: []live.Topic{live.Catalog}})
	})
}

// errWatchEnded ends a watch stream when the server stops.
var errWatchEnded = errors.New("The server is stopping") //nolint:staticcheck // shown to the user
