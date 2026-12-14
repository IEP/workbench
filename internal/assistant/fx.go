package assistant

import "go.uber.org/fx"

// Module provides provider keys, the assistant's tools and the conversation service.
var Module = fx.Module("assistant", fx.Provide(NewKeys, NewTools, NewService))
