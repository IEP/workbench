package entities

import (
	"time"

	"github.com/guregu/null/v6"
)

// CheckKind is what a data check asserts about its table.
type CheckKind string

// The kinds of data check.
const (
	// CheckNotNull: the column has no nulls.
	CheckNotNull CheckKind = "not_null"
	// CheckUnique: no two rows share the columns' values (rows with a null among them aren't compared).
	CheckUnique CheckKind = "unique"
	// CheckAcceptedValues: the column holds only the listed values (or null).
	CheckAcceptedValues CheckKind = "accepted_values"
	// CheckRowCount: the table has between MinRows and MaxRows rows.
	CheckRowCount CheckKind = "row_count"
	// CheckFreshness: the table was refreshed (or its timestamp column reaches) within MaxAgeMinutes.
	CheckFreshness CheckKind = "freshness"
	// CheckSQL: a SELECT returning the failing rows returns none.
	CheckSQL CheckKind = "sql"
)

// CheckSeverity is what a failing check does besides reporting.
type CheckSeverity string

// The severities.
const (
	// SeverityError holds back the refreshes of what reads the table while the check fails.
	SeverityError CheckSeverity = "error"
	// SeverityWarn only reports.
	SeverityWarn CheckSeverity = "warn"
)

// CheckStatus is a check's outcome.
type CheckStatus string

// The outcomes; "" is a check that hasn't run.
const (
	CheckPass CheckStatus = "pass"
	CheckFail CheckStatus = "fail"
	// CheckErrored: the check couldn't run (a dropped column, a SQL error), so the table is unverified.
	CheckErrored CheckStatus = "error"
)

// Failing reports whether the outcome counts against the table: a failure, or a check that couldn't run.
func (s CheckStatus) Failing() bool { return s == CheckFail || s == CheckErrored }

// CheckParams are a check's parameters; each kind reads its own.
type CheckParams struct {
	// not_null, accepted_values and freshness: one column; unique: one or more.
	Columns []string `json:"columns,omitempty"`
	// accepted_values.
	Values []string `json:"values,omitempty"`
	// row_count: either bound may be unset.
	MinRows null.Int `json:"min_rows,omitzero"`
	MaxRows null.Int `json:"max_rows,omitzero"`
	// freshness.
	MaxAgeMinutes null.Int `json:"max_age_minutes,omitzero"`
	// sql: a SELECT returning the failing rows.
	SQL string `json:"sql,omitempty"`
}

// CheckResult is one run of a check.
type CheckResult struct {
	Status CheckStatus
	RanAt  time.Time
	// How many rows failed (row-level kinds and sql); unset for the others.
	FailingRows null.Int
	// What was measured, for kinds without failing rows: the row count, the age.
	Observed null.String
	// A few failing rows, each a JSON object.
	Sample   []string
	Error    null.String
	Duration time.Duration
}

// DataCheck is an assertion on a workspace table, with its latest result (Latest.Status "" before the
// first run).
type DataCheck struct {
	ID          int64
	WorkspaceID int64
	Table       string
	Kind        CheckKind
	Params      CheckParams
	Severity    CheckSeverity
	CreatedBy   null.Int
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Latest      CheckResult
}

// CheckTrigger is what started a check run.
type CheckTrigger string

// The triggers.
const (
	TriggerRefresh  CheckTrigger = "refresh"
	TriggerSchedule CheckTrigger = "schedule"
	TriggerManual   CheckTrigger = "manual"
)

// CheckRun is a past result of a check.
type CheckRun struct {
	ID      int64
	CheckID int64
	Trigger CheckTrigger
	CheckResult
}

// CheckWebhook is where a workspace's check alerts are posted, with the outcome of the last delivery.
type CheckWebhook struct {
	WorkspaceID int64
	URL         string
	// Signs each delivery; sealed (auth.SecretBox), "" for none.
	Secret    string
	UpdatedBy null.Int
	UpdatedAt time.Time
	// The last delivery: when, the HTTP status it got, or why it failed.
	DeliveredAt    null.Time
	DeliveryStatus null.Int
	DeliveryError  null.String
}
