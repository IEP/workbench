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

func (a *app) macrosCmd() *cobra.Command {
	list := &cobra.Command{
		Use:   "list",
		Short: "List the workspace's macros: shared functions, their notes and the analyses calling them",
		Args:  cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().catalog.ListMacros(ctx, connect.NewRequest(&v1.ListMacrosRequest{WorkspaceId: ws}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			out := cmd.OutOrStdout()
			if len(res.Msg.Macros) == 0 {
				_, err := fmt.Fprintln(out, "no macros yet: create one with CREATE MACRO name(a, b) AS ...")
				return err
			}
			for _, m := range res.Msg.Macros {
				writeMacro(out, m)
			}
			return nil
		}),
	}

	var noteFile string
	var clearNote bool
	note := &cobra.Command{
		Use:   "note NAME (TEXT | --file PATH | - | --clear)",
		Short: "Set or clear the note on a macro: what it computes and how to call it",
		Example: "  workbench macros note yoy \"Growth over the previous value: yoy(value, lag(value) OVER (...)).\"\n" +
			"  workbench macros note yoy --clear",
		Args: cobra.MinimumNArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			text := ""
			if clearNote {
				if len(args) > 1 || noteFile != "" {
					return usageError("--clear takes no text")
				}
			} else {
				var err error
				if text, err = readText(cmd, args[1:], noteFile); err != nil {
					return err
				}
				if strings.TrimSpace(text) == "" {
					return usageError("the note is empty; use --clear to remove a note")
				}
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().catalog.SetMacroNote(ctx, connect.NewRequest(&v1.SetMacroNoteRequest{
				WorkspaceId: ws, Name: args[0], Description: text,
			}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			verb := "noted "
			if clearNote {
				verb = "cleared the note on "
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), verb+res.Msg.Macro.GetName())
			return err
		}),
	}
	note.Flags().StringVarP(&noteFile, "file", "f", "", "read the note from a file (- for stdin)")
	note.Flags().BoolVar(&clearNote, "clear", false, "remove the note")

	return group("macros", "Macros: shared SQL functions (CREATE MACRO) such as yoy(a, b)", []string{"macro"}, list, note)
}

func writeMacro(w io.Writer, m *v1.Macro) {
	for _, s := range m.Signatures {
		fmt.Fprintf(w, "%s(%s) = %s\n", m.Name, strings.Join(s.Params, ", "), s.Definition)
	}
	if m.Description != "" {
		fmt.Fprintf(w, "  note: %s\n", m.Description)
	}
	if len(m.UsedBy) > 0 {
		fmt.Fprintf(w, "  used by: %s\n", strings.Join(m.UsedBy, ", "))
	}
	if len(m.Notebooks) > 0 {
		fmt.Fprintf(w, "  in notebooks: %s\n", strings.Join(m.Notebooks, ", "))
	}
}
