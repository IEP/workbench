package cube

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Query asks for measures by dimensions. Members are written cube.member.
type Query struct {
	Measures       []string        `json:"measures,omitempty"`
	Dimensions     []string        `json:"dimensions,omitempty"`
	TimeDimensions []TimeDimension `json:"time_dimensions,omitempty"`
	Filters        []Filter        `json:"filters,omitempty"`
	Segments       []string        `json:"segments,omitempty"`
	Order          []Order         `json:"order,omitempty"`
	Limit          int64           `json:"limit,omitempty"`
}

// TimeDimension groups by a time dimension at a granularity, filters it to a date range, or both.
type TimeDimension struct {
	Dimension string `json:"dimension"`
	// Unset: only the date range applies.
	Granularity string `json:"granularity,omitempty"`
	// [from, to], both included; dates (2026-01-31) or timestamps.
	DateRange []string `json:"date_range,omitempty"`
}

// Filter restricts a dimension (WHERE) or a measure (HAVING).
type Filter struct {
	Member   string   `json:"member"`
	Operator string   `json:"operator"`
	Values   []string `json:"values,omitempty"`
}

// Order sorts by a selected member (a time dimension with granularity: cube.member.granularity).
type Order struct {
	Member string `json:"member"`
	Desc   bool   `json:"desc,omitempty"`
}

// Granularities are the time granularities, finest first.
var Granularities = []string{"hour", "day", "week", "month", "quarter", "year"}

// The filter operators.
const (
	OpEquals      = "equals"
	OpNotEquals   = "not_equals"
	OpContains    = "contains"
	OpNotContains = "not_contains"
	OpStartsWith  = "starts_with"
	OpGt          = "gt"
	OpGte         = "gte"
	OpLt          = "lt"
	OpLte         = "lte"
	OpSet         = "set"
	OpNotSet      = "not_set"
	OpInDateRange = "in_date_range"
	OpBeforeDate  = "before_date"
	OpAfterDate   = "after_date"
)

// Operators are the filter operators.
var Operators = []string{
	OpEquals, OpNotEquals, OpContains, OpNotContains, OpStartsWith, OpGt, OpGte, OpLt, OpLte, OpSet, OpNotSet,
	OpInDateRange, OpBeforeDate, OpAfterDate,
}

// ParseQuery reads a query from JSON; unknown fields are errors.
func ParseQuery(src string) (Query, error) {
	var q Query
	dec := json.NewDecoder(bytes.NewReader([]byte(src)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil {
		return q, fmt.Errorf("the cube query isn't valid JSON: %w", err)
	}
	return q, nil
}

// JSON is the query as compact JSON.
func (q Query) JSON() string {
	b, _ := json.Marshal(q)
	return string(b)
}

// Empty reports whether the query selects nothing.
func (q Query) Empty() bool {
	return len(q.Measures) == 0 && len(q.Dimensions) == 0 &&
		!slices.ContainsFunc(q.TimeDimensions, func(t TimeDimension) bool { return t.Granularity != "" })
}

// Cubes are the cubes the query names, in order of first use.
func (q Query) Cubes() []string {
	var out []string
	add := func(member string) {
		if c, _, ok := strings.Cut(member, "."); ok && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	for _, m := range q.Measures {
		add(m)
	}
	for _, m := range q.Dimensions {
		add(m)
	}
	for _, t := range q.TimeDimensions {
		add(t.Dimension)
	}
	for _, f := range q.Filters {
		add(f.Member)
	}
	for _, s := range q.Segments {
		add(s)
	}
	return out
}

// TimeKey is the output column of a time dimension at a granularity.
func TimeKey(member, granularity string) string { return member + "." + granularity }
