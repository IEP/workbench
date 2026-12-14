package client

import (
	"context"
	"fmt"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

func (a *app) paramsCmd() *cobra.Command {
	show := &cobra.Command{
		Use:   "show NOTEBOOK",
		Short: "Show a notebook's parameter values",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, nb, err := a.notebookArg(ctx, args[0])
			if err != nil {
				return err
			}
			res, err := a.getNotebook(ctx, ws, nb)
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), &v1.NotebookParams{Values: res.Notebook.Params})
			}
			return writeParams(cmd, res.Notebook)
		}),
	}

	set := &cobra.Command{
		Use:     "set NOTEBOOK NAME VALUE",
		Short:   "Set the value of a {NAME:Type} placeholder for the notebook's SQL cells",
		Example: "  workbench params set 12 country DE",
		Args:    cobra.ExactArgs(3),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			return a.setParam(ctx, cmd, args[0], args[1], &args[2])
		}),
	}

	clearCmd := &cobra.Command{
		Use:   "clear NOTEBOOK NAME",
		Short: "Clear one parameter value",
		Args:  cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			return a.setParam(ctx, cmd, args[0], args[1], nil)
		}),
	}

	return group("params", "Notebook parameters: values for {name:Type} placeholders", []string{"param"}, show, set, clearCmd)
}

func (a *app) setParam(ctx context.Context, cmd *cobra.Command, notebook, name string, value *string) error {
	ws, nb, err := a.notebookArg(ctx, notebook)
	if err != nil {
		return err
	}
	res, err := a.clients().notebooks.SetNotebookParam(ctx, connect.NewRequest(&v1.SetNotebookParamRequest{
		WorkspaceId: ws, NotebookId: nb, Name: name, Value: value,
	}))
	if err != nil {
		return err
	}
	if a.json {
		return printJSON(cmd.OutOrStdout(), res.Msg)
	}
	return writeParams(cmd, res.Msg.Notebook)
}

func writeParams(cmd *cobra.Command, nb *v1.Notebook) error {
	if len(nb.Params) == 0 {
		_, err := fmt.Fprintln(cmd.OutOrStdout(), "(no parameter values)")
		return err
	}
	t := newTable(cmd.OutOrStdout(), "NAME", "VALUE")
	for _, n := range sortedKeys(nb.Params) {
		t.row(n, nb.Params[n])
	}
	return t.flush()
}
