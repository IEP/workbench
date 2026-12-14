// Package domain holds the repository contracts services depend on to load and save the entities
// (package entities). It knows nothing about SQL rows, protobuf messages or HTTP.
//
// Lookups of one entity return entities.ErrNotFound when there is none. Every method takes part in
// the transaction carried by its context, if any (package tx).
package domain
