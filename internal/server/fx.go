package server

import "go.uber.org/fx"

// Module provides the HTTP handler and runs the server.
var Module = fx.Module("server",
	fx.Provide(
		NewGuard,
		NewHandler,
		AsRoute(NewOIDCRoute),
		AsRoute(NewLLMsRoute),
		AsRoute(NewNoMCPRoute),
		AsRoute(NewUploadRoute),
	),
	fx.Invoke(Start),
)
