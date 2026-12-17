package workspace

import (
	"slices"
	"strings"
)

// The entity registry's tables in each workspace database: copies of the registry kept in the metadata
// store, rebuilt by the server whenever it changes, so plain SQL and panels can join them. Their names
// are reserved like rebuild leftovers.
const (
	RegistryEntities     = "registry_entities"
	RegistryAliases      = "registry_aliases"
	RegistryGroupMembers = "registry_group_members"
)

// RegistryTables are the registry's tables.
var RegistryTables = []string{RegistryEntities, RegistryAliases, RegistryGroupMembers}

// IsRegistryTable reports whether name is one of the registry's tables (names are case-insensitive).
func IsRegistryTable(name string) bool {
	return slices.Contains(RegistryTables, strings.ToLower(strings.TrimSpace(name)))
}
