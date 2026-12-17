package registry

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/csv"
	"fmt"
	"strconv"
	"strings"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/domain/entities"
)

// The built-in list: ISO 3166 countries (alpha-3 codes, English short names from CLDR) with the
// spellings common in energy and development data (Viet Nam, Türkiye/Turkey, Burma, Korea, Rep.), a
// World aggregate, and the EU and ASEAN with their accession years (GBR left the EU after 2019).
var (
	//go:embed seed/entities.csv
	seedEntities []byte
	//go:embed seed/groups.csv
	seedGroups []byte
)

// Counts says what a seed or an import added, and what it left alone.
type Counts struct {
	Entities, Aliases, Groups, Members int
	// Rows not added because they conflict with what the registry holds (seed only; an import refuses
	// them).
	Skipped []string
}

// Seed adds the built-in countries, aliases and groups the registry lacks. It never changes what is
// there: an entity, alias or membership already in the registry wins over the built-in one.
func (s *Service) Seed(ctx context.Context, access entities.WorkspaceAccess) (Counts, error) {
	var out Counts
	err := s.change(ctx, access, func(ctx context.Context) error {
		out = Counts{}
		reg, err := s.repo.Registry(ctx, access.WorkspaceID())
		if err != nil {
			return err
		}
		ix := newIndex(reg)
		ws := access.WorkspaceID()
		rows, err := csv.NewReader(bytes.NewReader(seedEntities)).ReadAll()
		if err != nil {
			return err
		}
		for _, r := range rows[1:] {
			code, name, kind, aliases := r[0], r[1], entities.EntityKind(r[2]), r[3]
			if _, ok := ix.entities[code]; !ok {
				if err := ix.claimName(name, code); err != nil {
					out.Skipped = append(out.Skipped, fmt.Sprintf("entity %s: %s", code, err.Error()))
					continue
				}
				e := entities.Entity{Code: code, Name: name, Kind: kind}
				if err := s.repo.PutEntity(ctx, ws, e); err != nil {
					return err
				}
				ix.entity(e)
				out.Entities++
			}
			for _, alias := range strings.Split(aliases, "|") {
				if alias == "" {
					continue
				}
				a := entities.EntityAlias{Code: code, Alias: alias}
				added, err := ix.addAlias(a)
				if err != nil {
					out.Skipped = append(out.Skipped, fmt.Sprintf("alias '%s' of %s: %s", alias, code, err.Error()))
					continue
				}
				if added {
					if err := s.repo.AddAlias(ctx, ws, a); err != nil {
						return err
					}
					out.Aliases++
				}
			}
		}
		rows, err = csv.NewReader(bytes.NewReader(seedGroups)).ReadAll()
		if err != nil {
			return err
		}
		for _, r := range rows[1:] {
			name, title, code := r[0], r[1], r[2]
			if !ix.groups[name] {
				if err := s.repo.PutGroup(ctx, ws, entities.EntityGroup{Name: name, Title: title}); err != nil {
					return err
				}
				ix.groups[name] = true
				out.Groups++
			}
			m := entities.GroupMember{Group: name, Code: code, From: year(r[3]), To: year(r[4])}
			added, err := ix.addMember(m)
			if err != nil {
				out.Skipped = append(out.Skipped, fmt.Sprintf("%s in %s: %s", code, name, err.Error()))
				continue
			}
			if added {
				if err := s.repo.AddMember(ctx, ws, m); err != nil {
					return err
				}
				out.Members++
			}
		}
		return nil
	})
	return out, err
}

func year(s string) null.Int {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return null.NewInt(n, err == nil)
}
