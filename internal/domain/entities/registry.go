package entities

import (
	"strings"

	"github.com/guregu/null/v6"
)

// EntityKind is what a registry entity is. Panels add up only countries across entities: regions and
// aggregates contain them.
type EntityKind string

// The kinds of entity.
const (
	KindCountry   EntityKind = "country"
	KindRegion    EntityKind = "region"
	KindAggregate EntityKind = "aggregate"
)

// EntityKinds are the kinds, in order.
var EntityKinds = []EntityKind{KindCountry, KindRegion, KindAggregate}

// Entity is a country, region or aggregate of a workspace's entity registry, by code (ISO 3166 alpha-3
// for countries).
type Entity struct {
	Code string
	Name string
	Kind EntityKind
}

// EntityAlias is a name a source gives an entity. Source unset: any source; else only the cube or table
// of that name.
type EntityAlias struct {
	Code   string
	Alias  string
	Source null.String
}

// AliasKey is a name as aliases match it: trimmed and lower-cased.
func AliasKey(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// EntityGroup is a named set of entities (sea6, eu).
type EntityGroup struct {
	Name  string
	Title string
}

// GroupMember puts an entity in a group from one year to another, both included; unset is open-ended.
type GroupMember struct {
	Group string
	Code  string
	From  null.Int
	To    null.Int
}

// Holds reports whether the membership holds in year.
func (m GroupMember) Holds(year int64) bool {
	return (!m.From.Valid || m.From.Int64 <= year) && (!m.To.Valid || year <= m.To.Int64)
}

// Overlaps reports whether two spans share a year.
func (m GroupMember) Overlaps(o GroupMember) bool {
	lo := func(x null.Int) int64 {
		if x.Valid {
			return x.Int64
		}
		return -1 << 62
	}
	hi := func(x null.Int) int64 {
		if x.Valid {
			return x.Int64
		}
		return 1 << 62
	}
	return lo(m.From) <= hi(o.To) && lo(o.From) <= hi(m.To)
}

// EntityRegistry is a workspace's whole registry. Revision changes with every change to it.
type EntityRegistry struct {
	Entities []Entity
	Aliases  []EntityAlias
	Groups   []EntityGroup
	Members  []GroupMember
	Revision int64
}
