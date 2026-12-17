package analysis

import (
	"slices"
	"testing"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
)

// Owners certify and deprecate; editors can't. Building on a deprecated analysis warns, by name and
// note, whatever case the SQL spells it in.
func TestAnalysisStatus(t *testing.T) {
	e := setup(t)
	e.paste(t, "orders", "id INTEGER, amount DOUBLE", "(1, 5), (2, 50)")
	old := e.create(t, "old_revenue", "SELECT sum(amount) AS total FROM orders", entities.MaterializeView)

	editor := e.access
	editor.Role = entities.RoleEditor
	_, err := e.analyses.SetStatus(e.ctx, editor, old.ID, entities.StatusDeprecated, "")
	wantKind(t, err, apperr.KindForbidden, "owners")
	_, err = e.analyses.SetStatus(e.ctx, e.access, old.ID, entities.StatusNone, "a note")
	wantKind(t, err, apperr.KindInvalid, "note")

	dep, err := e.analyses.SetStatus(e.ctx, e.access, old.ID, entities.StatusDeprecated, " Use revenue_v2 ")
	if err != nil {
		t.Fatal(err)
	}
	if dep.Trust.Status != entities.StatusDeprecated || dep.Trust.Note != null.StringFrom("Use revenue_v2") ||
		dep.Trust.By != null.IntFrom(e.access.UserID) || !dep.Trust.At.Valid {
		t.Fatalf("trust: %+v", dep.Trust)
	}

	saved, err := e.analyses.Create(e.ctx, editor, NewAnalysis{Name: "report", SQL: "SELECT total * 2 AS t FROM OLD_REVENUE"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"'old_revenue' is deprecated: Use revenue_v2"}; !slices.Equal(saved.Warnings, want) {
		t.Fatalf("create warnings: %q", saved.Warnings)
	}
	upd, err := e.analyses.Update(e.ctx, editor, saved.Analysis.ID, null.StringFrom("SELECT total AS t FROM old_revenue"), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(upd.Warnings) != 1 {
		t.Fatalf("update warnings: %q", upd.Warnings)
	}

	// Clearing the status stops the warning.
	if _, err := e.analyses.SetStatus(e.ctx, e.access, old.ID, entities.StatusNone, ""); err != nil {
		t.Fatal(err)
	}
	upd, err = e.analyses.Update(e.ctx, editor, saved.Analysis.ID, null.StringFrom("SELECT total AS t FROM old_revenue"), "")
	if err != nil || len(upd.Warnings) != 0 {
		t.Fatalf("after clearing: %q %v", upd.Warnings, err)
	}
}

// Certification vouches for the reviewed SQL: a refresh or a materialization change keeps it, new SQL
// clears it. Deprecation stays through edits.
func TestCertificationFollowsSQL(t *testing.T) {
	e := setup(t)
	e.paste(t, "orders", "id INTEGER, amount DOUBLE", "(1, 5), (2, 50)")
	a := e.create(t, "big", "SELECT * FROM orders WHERE amount > 10", entities.MaterializeTable)
	if _, err := e.analyses.SetStatus(e.ctx, e.access, a.ID, entities.StatusCertified, ""); err != nil {
		t.Fatal(err)
	}
	if x, err := e.analyses.Refresh(e.ctx, e.access, a.ID); err != nil || x.Trust.Status != entities.StatusCertified {
		t.Fatalf("after refresh: %+v %v", x.Trust, err)
	}
	if x, err := e.analyses.Update(e.ctx, e.access, a.ID, null.StringFrom("SELECT * FROM orders WHERE amount > 10;"), entities.MaterializeView); err != nil ||
		x.Analysis.Trust.Status != entities.StatusCertified {
		t.Fatalf("same SQL as a view: %+v %v", x.Analysis.Trust, err)
	}
	x, err := e.analyses.Update(e.ctx, e.access, a.ID, null.StringFrom("SELECT * FROM orders WHERE amount > 1"), "")
	if err != nil || x.Analysis.Trust != (entities.Trust{}) {
		t.Fatalf("after new SQL: %+v %v", x.Analysis.Trust, err)
	}

	if _, err := e.analyses.SetStatus(e.ctx, e.access, a.ID, entities.StatusDeprecated, ""); err != nil {
		t.Fatal(err)
	}
	x, err = e.analyses.Update(e.ctx, e.access, a.ID, null.StringFrom("SELECT * FROM orders"), "")
	if err != nil || x.Analysis.Trust.Status != entities.StatusDeprecated {
		t.Fatalf("deprecated after new SQL: %+v %v", x.Analysis.Trust, err)
	}
}
