// Package notebook keeps notebooks, their cells, folders and each cell's history.
package notebook

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/query"
	"github.com/IEP/workbench/internal/tx"
)

const (
	// A run of UI edits by one person within this window counts as one change (autosave fires per
	// keystroke).
	coalesceWindow = 5 * time.Minute
	// Revisions kept per notebook; older ones are dropped.
	keepRevisions = 500
)

// Service manages a workspace's notebooks, cells, folders and cell history. Every method checks
// that what it touches belongs to the caller's workspace.
type Service struct {
	tx        tx.Runner
	notebooks domain.NotebookRepo
	cells     domain.CellRepo
	revisions domain.RevisionRepo
	folders   domain.FolderRepo
	users     domain.UserRepo
}

// NewService is the notebook service over its repositories.
func NewService(tx tx.Runner, notebooks domain.NotebookRepo, cells domain.CellRepo, revisions domain.RevisionRepo,
	folders domain.FolderRepo, users domain.UserRepo,
) *Service {
	return &Service{tx: tx, notebooks: notebooks, cells: cells, revisions: revisions, folders: folders, users: users}
}

// List is the workspace's notebooks (most recently changed first) and folders (by name).
func (s *Service) List(ctx context.Context, access entities.WorkspaceAccess) ([]entities.Notebook, []entities.Folder, error) {
	nbs, err := s.notebooks.List(ctx, access.WorkspaceID())
	if err != nil {
		return nil, nil, err
	}
	fs, err := s.folders.List(ctx, access.WorkspaceID())
	return nbs, fs, err
}

// Create makes an empty notebook in folderID (unset: at the top level); a blank title becomes
// "Untitled notebook".
func (s *Service) Create(ctx context.Context, access entities.WorkspaceAccess, title string, folderID null.Int) (entities.Notebook, error) {
	if folderID.Valid {
		if _, err := s.Folder(ctx, access, folderID.Int64); err != nil {
			return entities.Notebook{}, err
		}
	}
	t := strings.TrimSpace(title)
	if t == "" {
		t = "Untitled notebook"
	}
	now := entities.Now()
	nb := entities.Notebook{
		WorkspaceID: access.WorkspaceID(), FolderID: folderID, Title: t, Params: map[string]string{},
		CreatedBy: null.IntFrom(access.UserID), CreatedAt: now, UpdatedAt: now,
	}
	id, err := s.notebooks.Create(ctx, nb)
	nb.ID = id
	return nb, err
}

// Get is a notebook of the caller's workspace, or a not-found error.
func (s *Service) Get(ctx context.Context, access entities.WorkspaceAccess, notebookID int64) (entities.Notebook, error) {
	nb, err := s.notebooks.Get(ctx, access.WorkspaceID(), notebookID)
	if errors.Is(err, entities.ErrNotFound) {
		return nb, apperr.NotFound("Notebook not found")
	}
	return nb, err
}

// Cells are the notebook's cells by position.
func (s *Service) Cells(ctx context.Context, access entities.WorkspaceAccess, notebookID int64) ([]entities.Cell, error) {
	if _, err := s.Get(ctx, access, notebookID); err != nil {
		return nil, err
	}
	return s.cells.List(ctx, notebookID)
}

// Update changes the title (when non-blank) and replaces the parameter values (when params is set).
func (s *Service) Update(ctx context.Context, access entities.WorkspaceAccess, notebookID int64, title null.String,
	params map[string]string, setParams bool,
) (entities.Notebook, error) {
	var nb entities.Notebook
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		var err error
		if nb, err = s.Get(ctx, access, notebookID); err != nil {
			return err
		}
		if t := strings.TrimSpace(title.String); t != "" {
			nb.Title = t
		}
		if setParams {
			if err := query.CheckParams(params); err != nil {
				return err
			}
			nb.Params = maps.Clone(params)
			if nb.Params == nil {
				nb.Params = map[string]string{}
			}
		}
		nb.UpdatedAt = entities.Now()
		return s.notebooks.Update(ctx, nb)
	})
	return nb, err
}

// SetParam sets one parameter value; an unset value removes it.
func (s *Service) SetParam(ctx context.Context, access entities.WorkspaceAccess, notebookID int64, name string, value null.String) (entities.Notebook, error) {
	var nb entities.Notebook
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		var err error
		if nb, err = s.Get(ctx, access, notebookID); err != nil {
			return err
		}
		next := maps.Clone(nb.Params)
		if next == nil {
			next = map[string]string{}
		}
		if value.Valid {
			next[name] = value.String
		} else {
			delete(next, name)
		}
		if err := query.CheckParams(next); err != nil {
			return err
		}
		nb.Params = next
		nb.UpdatedAt = entities.Now()
		return s.notebooks.Update(ctx, nb)
	})
	return nb, err
}

// Move puts a notebook in a folder, or at the top level when folderID is unset.
func (s *Service) Move(ctx context.Context, access entities.WorkspaceAccess, notebookID int64, folderID null.Int) (entities.Notebook, error) {
	var nb entities.Notebook
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		var err error
		if nb, err = s.Get(ctx, access, notebookID); err != nil {
			return err
		}
		if folderID.Valid {
			if _, err := s.Folder(ctx, access, folderID.Int64); err != nil {
				return err
			}
		}
		nb.FolderID = folderID
		nb.UpdatedAt = entities.Now()
		return s.notebooks.Update(ctx, nb)
	})
	return nb, err
}

// Delete deletes a notebook of the caller's workspace (its cells go with it).
func (s *Service) Delete(ctx context.Context, access entities.WorkspaceAccess, notebookID int64) error {
	if _, err := s.Get(ctx, access, notebookID); err != nil {
		return err
	}
	return s.notebooks.Delete(ctx, access.WorkspaceID(), notebookID)
}

// Cell is one cell of a notebook of the workspace.
func (s *Service) Cell(ctx context.Context, access entities.WorkspaceAccess, notebookID, cellID int64) (entities.Cell, error) {
	if _, err := s.Get(ctx, access, notebookID); err != nil {
		return entities.Cell{}, err
	}
	c, err := s.cells.Get(ctx, notebookID, cellID)
	if errors.Is(err, entities.ErrNotFound) {
		return c, apperr.NotFound("Cell not found")
	}
	return c, err
}

// NewCell is a cell to add.
type NewCell struct {
	Kind entities.CellKind
	// 0-based; unset appends.
	Position null.Int
	Content  string
	Config   map[string]any
	Name     null.String
	// Unique in the notebook; see checkKey.
	Key null.String
}

// AddCell inserts a cell at its position (or last) and renumbers the rest.
func (s *Service) AddCell(ctx context.Context, access entities.WorkspaceAccess, notebookID int64, in NewCell) (entities.Cell, error) {
	switch in.Kind {
	case entities.CellSQL, entities.CellChart, entities.CellMarkdown, entities.CellAI, entities.CellCube:
	default:
		return entities.Cell{}, apperr.Invalid("kind must be sql, chart, markdown, ai or cube")
	}
	if err := checkContent(in.Kind, in.Content); err != nil {
		return entities.Cell{}, err
	}
	key, err := checkKey(in.Key)
	if err != nil {
		return entities.Cell{}, err
	}
	var c entities.Cell
	err = s.tx.Execute(ctx, func(ctx context.Context) error {
		if _, err := s.Get(ctx, access, notebookID); err != nil {
			return err
		}
		cells, err := s.cells.List(ctx, notebookID)
		if err != nil {
			return err
		}
		if err := keyFree(cells, key, 0); err != nil {
			return err
		}
		at := len(cells)
		if in.Position.Valid {
			at = int(max(0, min(in.Position.Int64, int64(len(cells)))))
		}
		now := entities.Now()
		config := in.Config
		if config == nil {
			config = map[string]any{}
		}
		c = entities.Cell{
			NotebookID: notebookID, Position: at, Kind: in.Kind, Name: in.Name, Key: key, Content: in.Content,
			Config: config, CreatedAt: now, UpdatedAt: now,
		}
		if c.ID, err = s.cells.Create(ctx, c); err != nil {
			return err
		}
		if err := s.renumber(ctx, slices.Insert(cells, at, c)); err != nil {
			return err
		}
		return s.notebooks.Touch(ctx, notebookID, now)
	})
	return c, err
}

// CellPatch changes a cell; unset fields stay as they are.
type CellPatch struct {
	Content null.String
	Config  map[string]any
	// Set to change; blank clears the name.
	Name null.String
	// Set to change; blank clears the key.
	Key null.String
}

// UpdateCell saves the cell's previous state to the history, then applies the patch.
func (s *Service) UpdateCell(ctx context.Context, access entities.WorkspaceAccess, notebookID, cellID int64, p CellPatch) (entities.Cell, error) {
	var c entities.Cell
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		var err error
		if c, err = s.Cell(ctx, access, notebookID, cellID); err != nil {
			return err
		}
		if p.Content.Valid {
			if err := checkContent(c.Kind, p.Content.String); err != nil {
				return err
			}
		}
		var key null.String
		if p.Key.Valid {
			if key, err = checkKey(p.Key); err != nil {
				return err
			}
			cells, err := s.cells.List(ctx, notebookID)
			if err != nil {
				return err
			}
			if err := keyFree(cells, key, c.ID); err != nil {
				return err
			}
		}
		changes := (p.Content.Valid && p.Content.String != c.Content) ||
			(p.Config != nil && !reflect.DeepEqual(normalizeJSON(p.Config), normalizeJSON(c.Config))) ||
			(p.Name.Valid && strings.TrimSpace(p.Name.String) != c.Name.String) ||
			(p.Key.Valid && key != c.Key)
		if changes {
			if err := s.remember(ctx, access, c, entities.RevisionEdit); err != nil {
				return err
			}
		}
		if p.Content.Valid {
			c.Content = p.Content.String
		}
		if p.Config != nil {
			c.Config = p.Config
		}
		if p.Name.Valid {
			n := strings.TrimSpace(p.Name.String)
			c.Name = null.NewString(n, n != "")
		}
		if p.Key.Valid {
			c.Key = key
		}
		if !changes {
			// Nothing to save: an unchanged cell keeps its updated_at, so a re-run push is a no-op.
			return nil
		}
		c.UpdatedAt = entities.Now()
		if err := s.cells.Update(ctx, c); err != nil {
			return err
		}
		return s.notebooks.Touch(ctx, notebookID, c.UpdatedAt)
	})
	return c, err
}

// DeleteCell saves the cell's last state to the history (so it can be restored), then deletes it.
func (s *Service) DeleteCell(ctx context.Context, access entities.WorkspaceAccess, notebookID, cellID int64) error {
	return s.tx.Execute(ctx, func(ctx context.Context) error {
		c, err := s.Cell(ctx, access, notebookID, cellID)
		if err != nil {
			return err
		}
		if err := s.remember(ctx, access, c, entities.RevisionDelete); err != nil {
			return err
		}
		if err := s.cells.Delete(ctx, cellID); err != nil {
			return err
		}
		cells, err := s.cells.List(ctx, notebookID)
		if err != nil {
			return err
		}
		if err := s.renumber(ctx, cells); err != nil {
			return err
		}
		return s.notebooks.Touch(ctx, notebookID, entities.Now())
	})
}

// Reorder puts the cells in the order of orderedIDs, which must be exactly the notebook's cell ids.
func (s *Service) Reorder(ctx context.Context, access entities.WorkspaceAccess, notebookID int64, orderedIDs []int64) ([]entities.Cell, error) {
	var cells []entities.Cell
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		var err error
		if cells, err = s.Cells(ctx, access, notebookID); err != nil {
			return err
		}
		index := make(map[int64]int, len(orderedIDs))
		for i, id := range orderedIDs {
			index[id] = i
		}
		ok := len(orderedIDs) == len(cells) && len(index) == len(cells)
		for _, c := range cells {
			if _, found := index[c.ID]; !found {
				ok = false
			}
		}
		if !ok {
			return apperr.Invalid("orderedIds must list every cell of the notebook exactly once")
		}
		slices.SortFunc(cells, func(a, b entities.Cell) int { return index[a.ID] - index[b.ID] })
		return s.renumber(ctx, cells)
	})
	return cells, err
}

// MoveCell moves one cell to a 0-based position; past the end means last.
func (s *Service) MoveCell(ctx context.Context, access entities.WorkspaceAccess, notebookID, cellID int64, position int) ([]entities.Cell, error) {
	var cells []entities.Cell
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		var err error
		if cells, err = s.Cells(ctx, access, notebookID); err != nil {
			return err
		}
		from := slices.IndexFunc(cells, func(c entities.Cell) bool { return c.ID == cellID })
		if from < 0 {
			return apperr.NotFound("Cell not found")
		}
		c := cells[from]
		cells = slices.Delete(cells, from, from+1)
		cells = slices.Insert(cells, max(0, min(position, len(cells))), c)
		return s.renumber(ctx, cells)
	})
	return cells, err
}

// History is the notebook's saved cell states, newest first.
func (s *Service) History(ctx context.Context, access entities.WorkspaceAccess, notebookID int64, limit int) ([]entities.CellRevision, error) {
	if _, err := s.Get(ctx, access, notebookID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}
	return s.revisions.List(ctx, notebookID, min(limit, keepRevisions))
}

// Username is an author's name for the history, or "" when the account is gone.
func (s *Service) Username(ctx context.Context, userID int64) string {
	u, err := s.users.Get(ctx, userID)
	if err != nil {
		return ""
	}
	return u.Username
}

// Restore puts a saved state back: into the cell if it still exists (saving its current state first,
// so a restore can be undone too), otherwise as a new cell at its old position.
func (s *Service) Restore(ctx context.Context, access entities.WorkspaceAccess, notebookID, revisionID int64) (entities.Cell, error) {
	var out entities.Cell
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		if _, err := s.Get(ctx, access, notebookID); err != nil {
			return err
		}
		r, err := s.revisions.Get(ctx, notebookID, revisionID)
		if errors.Is(err, entities.ErrNotFound) {
			return apperr.NotFound("Revision not found")
		} else if err != nil {
			return err
		}
		c, err := s.cells.Get(ctx, notebookID, r.CellID)
		if errors.Is(err, entities.ErrNotFound) {
			// The key comes back with the cell unless another cell has taken it since.
			key := r.Key
			cells, err := s.cells.List(ctx, notebookID)
			if err != nil {
				return err
			}
			if keyFree(cells, key, 0) != nil {
				key = null.String{}
			}
			out, err = s.AddCell(ctx, access, notebookID, NewCell{
				Kind: r.Kind, Position: null.IntFrom(int64(r.Position)),
				Content: r.Content, Config: maps.Clone(r.Config), Name: r.Name, Key: key,
			})
			return err
		} else if err != nil {
			return err
		}
		if err := s.remember(ctx, access, c, entities.RevisionRestore); err != nil {
			return err
		}
		c.Content, c.Config, c.Name = r.Content, maps.Clone(r.Config), r.Name
		c.UpdatedAt = entities.Now()
		if err := s.cells.Update(ctx, c); err != nil {
			return err
		}
		out = c
		return s.notebooks.Touch(ctx, notebookID, c.UpdatedAt)
	})
	return out, err
}

// remember saves c's current state before it changes. UI edits by the same person within the coalesce
// window of their last saved UI edit keep that one: it's the state before the whole autosave burst.
// CLI changes are always kept, so one between two of a person's edits never hides the state between.
func (s *Service) remember(ctx context.Context, access entities.WorkspaceAccess, c entities.Cell, action entities.RevisionAction) error {
	now := entities.Now()
	via := access.Via
	if via == "" {
		via = entities.ViaUI
	}
	if action == entities.RevisionEdit && via == entities.ViaUI {
		last, err := s.revisions.Latest(ctx, c.ID)
		if err != nil && !errors.Is(err, entities.ErrNotFound) {
			return err
		}
		if err == nil && last.Action == entities.RevisionEdit && last.Via == entities.ViaUI &&
			last.CreatedBy.Valid && last.CreatedBy.Int64 == access.UserID && last.CreatedAt.Add(coalesceWindow).After(now) {
			return nil
		}
	}
	config := maps.Clone(c.Config)
	if config == nil {
		config = map[string]any{}
	}
	if _, err := s.revisions.Create(ctx, entities.CellRevision{
		NotebookID: c.NotebookID, CellID: c.ID, Action: action, Kind: c.Kind, Position: c.Position, Name: c.Name,
		Key: c.Key, Content: c.Content, Config: config, Via: via, CreatedBy: null.IntFrom(access.UserID), CreatedAt: now,
	}); err != nil {
		return err
	}
	return s.revisions.Prune(ctx, c.NotebookID, keepRevisions)
}

func (s *Service) renumber(ctx context.Context, cells []entities.Cell) error {
	for i := range cells {
		if cells[i].Position != i {
			cells[i].Position = i
			if err := s.cells.SetPosition(ctx, cells[i].ID, i); err != nil {
				return err
			}
		}
	}
	return nil
}

// keyPattern is what a cell key may look like: a file name's stem, so a notebook kept as files names
// its cells by their files.
var keyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)

// checkKey validates a cell key; blank means none.
func checkKey(raw null.String) (null.String, error) {
	k := strings.TrimSpace(raw.String)
	if !raw.Valid || k == "" {
		return null.String{}, nil
	}
	if !keyPattern.MatchString(k) {
		return null.String{}, apperr.Invalid("A cell key is 1–100 letters, digits, _, . or -, starting with a letter or digit ('%s' isn't)", k)
	}
	return null.StringFrom(k), nil
}

// keyFree checks no other cell than except has the key.
func keyFree(cells []entities.Cell, key null.String, except int64) error {
	if !key.Valid {
		return nil
	}
	for _, c := range cells {
		if c.ID != except && c.Key == key {
			return apperr.Conflict("Another cell of this notebook has the key '%s'", key.String)
		}
	}
	return nil
}

// checkContent checks the shape of a cell's content: a cube cell holds a cube query as a JSON object
// (or nothing yet). Whether the query works is the cube service's to say when it runs, so a draft can
// be saved.
func checkContent(kind entities.CellKind, content string) error {
	if kind != entities.CellCube || strings.TrimSpace(content) == "" {
		return nil
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(content), &obj); err != nil {
		return apperr.Invalid("A cube cell holds a cube query as a JSON object: %s", err)
	}
	return nil
}
