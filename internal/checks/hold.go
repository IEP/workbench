package checks

import (
	"context"
	"fmt"
	"strings"

	"github.com/IEP/workbench/internal/domain/entities"
)

// HeldBack says why table mustn't be rebuilt now, or "" when it may (refresh.Checks): a check of
// severity error is failing (or couldn't run) on a table it reads, directly or through other tables
// and cubes. The table's own checks never hold it back, since rebuilding it may be the fix, and
// checks that haven't run yet hold nothing back.
func (s *Service) HeldBack(ctx context.Context, access entities.WorkspaceAccess, table string) (string, error) {
	list, err := s.repo.List(ctx, access.WorkspaceID())
	if err != nil {
		return "", err
	}
	failing := map[string]entities.DataCheck{}
	for _, c := range list {
		k := strings.ToLower(c.Table)
		if _, seen := failing[k]; !seen && c.Severity == entities.SeverityError && c.Latest.Status.Failing() {
			failing[k] = c
		}
	}
	if len(failing) == 0 {
		return "", nil
	}
	l, err := s.catalog.Lineage(ctx, access)
	if err != nil {
		return "", err
	}
	reads := map[string][]string{}
	for _, e := range l.Edges {
		to := strings.ToLower(e.To)
		reads[to] = append(reads[to], strings.ToLower(e.From))
	}
	// Breadth first, so the nearest failing table is the one named.
	start := strings.ToLower(table)
	seen := map[string]bool{start: true}
	queue := []string{start}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		for _, up := range reads[n] {
			if seen[up] {
				continue
			}
			seen[up] = true
			if c, ok := failing[up]; ok {
				return heldMessage(c), nil
			}
			queue = append(queue, up)
		}
	}
	return "", nil
}

func heldMessage(c entities.DataCheck) string {
	verb := "is failing"
	if c.Latest.Status == entities.CheckErrored {
		verb = "couldn't run"
	}
	return fmt.Sprintf("Held back by failing check on %s: %q %s", c.Table, Describe(c), verb)
}
