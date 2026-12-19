package domain

import (
	"context"

	"github.com/IEP/workbench/internal/domain/entities"
)

// SearchIndex finds the metadata of a workspace that contains text: notebook titles, cells, analyses,
// cubes and macro notes. Matching is case-insensitive and by substring.
type SearchIndex interface {
	// Search returns the documents of the workspace that contain every phrase (each of at least three
	// characters) in their title or body, best first, at most limit.
	Search(ctx context.Context, workspaceID int64, phrases []string, limit int) ([]entities.SearchDoc, error)
}
