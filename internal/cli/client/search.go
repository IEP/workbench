package client

import (
	"context"
	"fmt"
	"io"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

func (a *app) searchCmd() *cobra.Command {
	var limit int32
	cmd := &cobra.Command{
		Use:   "search QUERY...",
		Short: "Find where text appears: notebooks, cells, analyses, cubes, macros, tables, columns and notes",
		Long: "Find where text appears in the workspace: notebook titles, cell SQL, markdown and prompts, analyses,\n" +
			"cube YAML, macro notes, and table and column names and notes. Matching ignores case and finds\n" +
			"substrings; every word must appear, and quoted text is one phrase. Name matches come first.",
		Example: "  workbench search revenue region\n" +
			"  workbench search \"'CO2 from Energy'\"\n" +
			"  workbench search ei_series --json",
		Args: cobra.MinimumNArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			if limit < 0 {
				return usageError("--limit must be positive")
			}
			res, err := a.clients().catalog.SearchWorkspace(ctx, connect.NewRequest(&v1.SearchWorkspaceRequest{
				WorkspaceId: ws, Query: strings.Join(args, " "), Limit: limit,
			}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			return writeSearchHits(cmd.OutOrStdout(), res.Msg.Hits)
		}),
	}
	cmd.Flags().Int32VarP(&limit, "limit", "n", 0, "most hits to show (default 50, at most 200)")
	return cmd
}

// writeSearchHits prints a hit per line (kind and where it is), with its matching line indented below.
func writeSearchHits(w io.Writer, hits []*v1.SearchHit) error {
	if len(hits) == 0 {
		_, err := fmt.Fprintln(w, "no matches")
		return err
	}
	for _, h := range hits {
		if _, err := fmt.Fprintf(w, "%-9s %s\n", searchKindName(h.Kind), searchHitPlace(h)); err != nil {
			return err
		}
		if h.Snippet != "" {
			if _, err := fmt.Fprintf(w, "          %d: %s\n", h.Line, h.Snippet); err != nil {
				return err
			}
		}
	}
	return nil
}

func searchKindName(k v1.SearchHitKind) string {
	return strings.ToLower(strings.TrimPrefix(k.String(), "SEARCH_HIT_KIND_"))
}

// searchHitPlace says where a hit is, with the id the other commands take.
func searchHitPlace(h *v1.SearchHit) string {
	switch h.Kind {
	case v1.SearchHitKind_SEARCH_HIT_KIND_CELL:
		cell := fmt.Sprintf("cell %d", h.Id)
		if h.Title != "" {
			cell += " (" + h.Title + ")"
		}
		return fmt.Sprintf("%s, #%d in notebook %d %q", cell, h.CellPosition+1, h.NotebookId, h.NotebookTitle)
	case v1.SearchHitKind_SEARCH_HIT_KIND_NOTEBOOK, v1.SearchHitKind_SEARCH_HIT_KIND_ANALYSIS, v1.SearchHitKind_SEARCH_HIT_KIND_CUBE:
		return fmt.Sprintf("%s (id %d)", h.Title, h.Id)
	}
	return h.Title
}
