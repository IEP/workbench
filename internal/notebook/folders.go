package notebook

import (
	"context"
	"errors"
	"strings"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
)

// Folders group a workspace's notebooks and nest inside each other. Names are unique among siblings.

// Folder is a folder of the caller's workspace, or a not-found error.
func (s *Service) Folder(ctx context.Context, access entities.WorkspaceAccess, folderID int64) (entities.Folder, error) {
	f, err := s.folders.Get(ctx, access.WorkspaceID(), folderID)
	if errors.Is(err, entities.ErrNotFound) {
		return f, apperr.NotFound("Folder not found")
	}
	return f, err
}

// CreateFolder makes a folder inside parentID (unset: at the top level).
func (s *Service) CreateFolder(ctx context.Context, access entities.WorkspaceAccess, name string, parentID null.Int) (entities.Folder, error) {
	var f entities.Folder
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		if parentID.Valid {
			if _, err := s.Folder(ctx, access, parentID.Int64); err != nil {
				return err
			}
		}
		n, err := s.folderName(ctx, access, name, parentID, 0)
		if err != nil {
			return err
		}
		now := entities.Now()
		f = entities.Folder{
			WorkspaceID: access.WorkspaceID(), ParentID: parentID, Name: n, CreatedBy: null.IntFrom(access.UserID),
			CreatedAt: now, UpdatedAt: now,
		}
		f.ID, err = s.folders.Create(ctx, f)
		return err
	})
	return f, err
}

// RenameFolder renames a folder, keeping names unique among its siblings.
func (s *Service) RenameFolder(ctx context.Context, access entities.WorkspaceAccess, folderID int64, name string) (entities.Folder, error) {
	var f entities.Folder
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		var err error
		if f, err = s.Folder(ctx, access, folderID); err != nil {
			return err
		}
		if f.Name, err = s.folderName(ctx, access, name, f.ParentID, folderID); err != nil {
			return err
		}
		f.UpdatedAt = entities.Now()
		return s.folders.Update(ctx, f)
	})
	return f, err
}

// MoveFolder puts a folder (with everything in it) inside parentID, or at the top level when unset.
// A folder can't go inside itself or one of its own subfolders.
func (s *Service) MoveFolder(ctx context.Context, access entities.WorkspaceAccess, folderID int64, parentID null.Int) (entities.Folder, error) {
	var f entities.Folder
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		var err error
		if f, err = s.Folder(ctx, access, folderID); err != nil {
			return err
		}
		// Walk up from the new parent: meeting the folder itself would make a cycle.
		for at := parentID; at.Valid; {
			if at.Int64 == folderID {
				return apperr.Invalid("A folder can't go inside itself or one of its subfolders")
			}
			p, err := s.Folder(ctx, access, at.Int64)
			if err != nil {
				return err
			}
			at = p.ParentID
		}
		if _, err := s.folderName(ctx, access, f.Name, parentID, folderID); err != nil {
			return err
		}
		f.ParentID = parentID
		f.UpdatedAt = entities.Now()
		return s.folders.Update(ctx, f)
	})
	return f, err
}

// DeleteFolder deletes a folder; its notebooks and subfolders move up to its parent.
func (s *Service) DeleteFolder(ctx context.Context, access entities.WorkspaceAccess, folderID int64) error {
	return s.tx.Execute(ctx, func(ctx context.Context) error {
		f, err := s.Folder(ctx, access, folderID)
		if err != nil {
			return err
		}
		children, err := s.folders.List(ctx, access.WorkspaceID())
		if err != nil {
			return err
		}
		// Moving up must not leave two siblings with one name.
		for _, c := range children {
			if c.ParentID.Valid && c.ParentID.Int64 == folderID {
				taken, err := s.folders.SiblingNameExists(ctx, access.WorkspaceID(), f.ParentID, c.Name, folderID)
				if err != nil {
					return err
				}
				if taken {
					return apperr.Conflict("Can't move '%s' up: a folder there already has that name; rename one first", c.Name)
				}
			}
		}
		if err := s.notebooks.Refile(ctx, access.WorkspaceID(), folderID, f.ParentID); err != nil {
			return err
		}
		if err := s.folders.ReparentChildren(ctx, access.WorkspaceID(), folderID, f.ParentID); err != nil {
			return err
		}
		return s.folders.Delete(ctx, access.WorkspaceID(), folderID)
	})
}

// folderName checks a name: 1–80 characters, unique among the folders in parentID regardless of case.
func (s *Service) folderName(ctx context.Context, access entities.WorkspaceAccess, name string, parentID null.Int, excludeID int64) (string, error) {
	n := strings.TrimSpace(name)
	if n == "" || len([]rune(n)) > 80 {
		return "", apperr.Invalid("Give the folder a name (up to 80 characters)")
	}
	taken, err := s.folders.SiblingNameExists(ctx, access.WorkspaceID(), parentID, n, excludeID)
	if err != nil {
		return "", err
	}
	if taken {
		return "", apperr.Conflict("There is already a folder named '%s' here", n)
	}
	return n, nil
}
