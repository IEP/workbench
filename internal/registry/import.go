package registry

import (
	"context"
	"encoding/csv"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
)

// MaxImportRows bounds one import.
const MaxImportRows = 50_000

// The import shapes, told apart by the header.
const (
	ShapeEntities = "entities" // code,name[,kind]
	ShapeAliases  = "aliases"  // code,alias[,source]
	ShapeMembers  = "members"  // group,code[,from_year][,to_year][,title]
)

// Import adds the rows of a CSV file to the registry, all or nothing. The header says what the rows
// are: code,alias[,source] adds aliases; group,code[,from_year,to_year,title] adds memberships (and
// groups not there yet); code,name[,kind] adds or updates entities. Rows already in the registry are
// skipped; a row that conflicts with it fails the import, naming its line.
func (s *Service) Import(ctx context.Context, access entities.WorkspaceAccess, r io.Reader) (string, Counts, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true
	header, err := cr.Read()
	if errors.Is(err, io.EOF) {
		return "", Counts{}, apperr.Invalid("The file is empty")
	}
	if err != nil {
		return "", Counts{}, apperr.Invalid("Read the CSV: %s", err)
	}
	col := map[string]int{}
	for i, h := range header {
		col[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))] = i
	}
	has := func(names ...string) bool {
		for _, n := range names {
			if _, ok := col[n]; !ok {
				return false
			}
		}
		return true
	}
	var shape string
	switch {
	case has("code", "alias"):
		shape = ShapeAliases
	case has("group", "code"):
		shape = ShapeMembers
	case has("code", "name"):
		shape = ShapeEntities
	default:
		return "", Counts{}, apperr.Invalid("The header says neither code,alias (aliases), group,code,from_year,to_year (group members) nor code,name,kind (entities)")
	}
	var rows [][]string
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", Counts{}, apperr.Invalid("Read the CSV: %s", err)
		}
		if len(rows) == MaxImportRows {
			return "", Counts{}, apperr.Invalid("An import is at most %d rows", MaxImportRows)
		}
		rows = append(rows, rec)
	}
	field := func(rec []string, name string) string {
		if i, ok := col[name]; ok && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	var out Counts
	err = s.change(ctx, access, func(ctx context.Context) error {
		out = Counts{}
		ws := access.WorkspaceID()
		reg, err := s.repo.Registry(ctx, ws)
		if err != nil {
			return err
		}
		ix := newIndex(reg)
		for i, rec := range rows {
			line := i + 2
			if slices.IndexFunc(rec, func(v string) bool { return strings.TrimSpace(v) != "" }) < 0 {
				continue
			}
			fail := func(err error) error {
				if e, ok := apperr.As(err); ok {
					return &apperr.Error{Kind: e.Kind, Msg: "Line " + strconv.Itoa(line) + ": " + e.Msg}
				}
				return err
			}
			code, err := Code(field(rec, "code"))
			if err != nil {
				return fail(err)
			}
			switch shape {
			case ShapeEntities:
				k, err := kind(field(rec, "kind"))
				if err != nil {
					return fail(err)
				}
				name := field(rec, "name")
				if name == "" {
					return fail(apperr.Invalid("Give the entity a name"))
				}
				if err := ix.claimName(name, code); err != nil {
					return fail(err)
				}
				e := entities.Entity{Code: code, Name: name, Kind: k}
				if old, ok := ix.entities[code]; ok && old == e {
					continue
				}
				if err := s.repo.PutEntity(ctx, ws, e); err != nil {
					return err
				}
				ix.entity(e)
				out.Entities++
			case ShapeAliases:
				src, err := Source(field(rec, "source"))
				if err != nil {
					return fail(err)
				}
				a := entities.EntityAlias{Code: code, Alias: field(rec, "alias"), Source: src}
				added, err := ix.addAlias(a)
				if err != nil {
					return fail(err)
				}
				if added {
					if err := s.repo.AddAlias(ctx, ws, a); err != nil {
						return err
					}
					out.Aliases++
				}
			case ShapeMembers:
				g, err := GroupName(field(rec, "group"))
				if err != nil {
					return fail(err)
				}
				if !ix.groups[g] {
					title := field(rec, "title")
					if title == "" {
						title = g
					}
					if err := s.repo.PutGroup(ctx, ws, entities.EntityGroup{Name: g, Title: title}); err != nil {
						return err
					}
					ix.groups[g] = true
					out.Groups++
				}
				from, err := yearField(field(rec, "from_year"))
				if err != nil {
					return fail(err)
				}
				to, err := yearField(field(rec, "to_year"))
				if err != nil {
					return fail(err)
				}
				m := entities.GroupMember{Group: g, Code: code, From: from, To: to}
				added, err := ix.addMember(m)
				if err != nil {
					return fail(err)
				}
				if added {
					if err := s.repo.AddMember(ctx, ws, m); err != nil {
						return err
					}
					out.Members++
				}
			}
		}
		return nil
	})
	return shape, out, err
}

func yearField(s string) (null.Int, error) {
	if s == "" {
		return null.Int{}, nil
	}
	y := year(s)
	if !y.Valid {
		return y, apperr.Invalid("Year '%s' isn't a whole number", s)
	}
	return y, nil
}
