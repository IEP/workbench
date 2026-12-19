package rpc

import (
	"net/http"

	"connectrpc.com/connect"
	"go.uber.org/fx"

	"github.com/IEP/workbench/gen/workbench/v1/workbenchv1connect"
)

// Service is a Connect service implementation that can mount itself.
type Service interface {
	Mount(opts ...connect.HandlerOption) (string, http.Handler)
}

// AsService registers a handler constructor in the server's group of Connect services.
func AsService(constructor any) any {
	return fx.Annotate(constructor, fx.As(new(Service)), fx.ResultTags(`group:"rpc"`))
}

// Module provides the Connect services. Add a handler here with AsService.
var Module = fx.Module("rpc",
	fx.Provide(
		NewAccess,
		NewAccountHandler,
		NewProviderKeyHandler,
		AsService(NewAuthHandler),
		AsService(NewSessionHandler),
		AsService(newAccountService),
		AsService(NewAdminHandler),
		AsService(NewWorkspaceHandler),
		AsService(NewQueryHandler),
		AsService(NewNotebookHandler),
		AsService(NewAnalysisHandler),
		AsService(NewCubeHandler),
		AsService(NewCatalogHandler),
		AsService(NewAssistantHandler),
		AsService(NewImportHandler),
		AsService(NewConnectionHandler),
		AsService(NewEntityHandler),
		AsService(NewCheckHandler),
	),
	fx.Invoke(publishDataChanges),
)

// accountService assembles AccountService from its handlers: password and tokens here, provider keys
// with the assistant.
type accountService struct {
	*AccountHandler
	*ProviderKeyHandler
}

var _ workbenchv1connect.AccountServiceHandler = (*accountService)(nil)

func newAccountService(h *AccountHandler, keys *ProviderKeyHandler) *accountService {
	return &accountService{AccountHandler: h, ProviderKeyHandler: keys}
}

func (s *accountService) Mount(opts ...connect.HandlerOption) (string, http.Handler) {
	return workbenchv1connect.NewAccountServiceHandler(s, opts...)
}
