package client

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

// entitiesCmd manages the entity registry: the codes, names, aliases and groups registry panels
// resolve entities through.
func (a *app) entitiesCmd() *cobra.Command {
	c := group("entities", "Manage the entity registry: countries, regions, their aliases and groups", []string{"entity"},
		a.entitiesListCmd(), a.entitiesShowCmd(), a.entitiesAddCmd(), a.entitiesRemoveCmd(), a.entitiesSeedCmd(),
		a.entitiesImportCmd(), a.entitiesMatchCmd(), a.entityAliasCmd(), a.entityGroupCmd(),
	)
	c.Long = "The entity registry holds the workspace's countries, regions and aggregates by code (ISO 3166\n" +
		"alpha-3 for countries), the names sources call them (aliases), and groups with year-bounded\n" +
		"memberships. A panel cube with `entities: registry` resolves its entity names through it when it is\n" +
		"queried: entity becomes the code, entity_name and entity_kind come from the registry, and the group\n" +
		"dimension follows memberships by year. Summing over several entities keeps only countries. SQL can\n" +
		"join the copies registry_entities, registry_aliases and registry_group_members.\n\n" +
		"Start with `workbench entities seed` (ISO countries with common aliases, the EU and ASEAN)."
	return c
}

func (a *app) registry(ctx context.Context) (*v1.GetEntityRegistryResponse, error) {
	ws, err := a.workspaceID(ctx)
	if err != nil {
		return nil, err
	}
	res, err := a.clients().entities.GetEntityRegistry(ctx, connect.NewRequest(&v1.GetEntityRegistryRequest{WorkspaceId: ws}))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func (a *app) entitiesListCmd() *cobra.Command {
	var kind string
	c := &cobra.Command{
		Use:     "list [--kind country|region|aggregate]",
		Short:   "List the registry's entities",
		Example: "  workbench entities list --kind region",
		Args:    cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			reg, err := a.registry(ctx)
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), reg)
			}
			t := newTable(cmd.OutOrStdout(), "CODE", "NAME", "KIND", "ALIASES")
			for _, e := range reg.Entities {
				if kind != "" && e.Kind != kind {
					continue
				}
				t.row(e.Code, e.Name, e.Kind, aliasList(e.Aliases))
			}
			return t.flush()
		}),
	}
	c.Flags().StringVar(&kind, "kind", "", "only entities of this kind")
	return c
}

func aliasList(as []*v1.EntityAlias) string {
	out := make([]string, len(as))
	for i, x := range as {
		out[i] = x.Alias
		if x.Source != nil {
			out[i] += " (" + x.GetSource() + ")"
		}
	}
	return strings.Join(out, "; ")
}

func span(m *v1.GroupMember) string {
	if m.FromYear == nil && m.ToYear == nil {
		return "always"
	}
	y := func(p *int32) string {
		if p == nil {
			return ""
		}
		return strconv.Itoa(int(*p))
	}
	return y(m.FromYear) + "–" + y(m.ToYear)
}

func (a *app) entitiesShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "show CODE",
		Short:   "Show an entity: its name, kind, aliases and groups",
		Example: "  workbench entities show VNM",
		Args:    cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			reg, err := a.registry(ctx)
			if err != nil {
				return err
			}
			code := strings.ToUpper(strings.TrimSpace(args[0]))
			for _, e := range reg.Entities {
				if e.Code != code {
					continue
				}
				if a.json {
					return printJSON(cmd.OutOrStdout(), e)
				}
				w := cmd.OutOrStdout()
				fmt.Fprintf(w, "%s  %s  (%s)\n", printable(e.Code), printable(e.Name), e.Kind)
				for _, x := range e.Aliases {
					src := "any source"
					if x.Source != nil {
						src = x.GetSource()
					}
					fmt.Fprintf(w, "  alias  %s  [%s]\n", printable(x.Alias), printable(src))
				}
				for _, g := range reg.Groups {
					for _, m := range g.Members {
						if m.Code == code {
							fmt.Fprintf(w, "  group  %s (%s)  %s\n", printable(g.Name), printable(g.Title), span(m))
						}
					}
				}
				return nil
			}
			return usageError("there is no entity %s (workbench entities list)", code)
		}),
	}
}

func (a *app) entitiesAddCmd() *cobra.Command {
	var kind string
	c := &cobra.Command{
		Use:   "add CODE NAME [--kind country|region|aggregate]",
		Short: "Add an entity, or change an entity's name or kind",
		Example: "  workbench entities add EI_APAC \"Asia Pacific (EI)\" --kind region\n" +
			"  workbench entities add XKX Kosovo",
		Args: cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().entities.PutEntity(ctx, connect.NewRequest(&v1.PutEntityRequest{WorkspaceId: ws, Code: args[0], Name: args[1], Kind: kind}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			e := res.Msg.Entity
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "saved %s  %s  (%s)\n", printable(e.Code), printable(e.Name), e.Kind)
			return err
		}),
	}
	c.Flags().StringVar(&kind, "kind", "", "country (default), region or aggregate")
	return c
}

func (a *app) entitiesRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "remove CODE",
		Short:   "Remove an entity with its aliases and group memberships",
		Example: "  workbench entities remove EI_APAC",
		Args:    cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			if _, err := a.clients().entities.DeleteEntity(ctx, connect.NewRequest(&v1.DeleteEntityRequest{WorkspaceId: ws, Code: args[0]})); err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), "removed "+strings.ToUpper(args[0]))
			return err
		}),
	}
}

func writeCounts(w io.Writer, verb string, c *v1.EntityCounts) error {
	fmt.Fprintf(w, "%s %d entities, %d aliases, %d groups, %d group members\n", verb, c.Entities, c.Aliases, c.Groups, c.Members)
	for _, s := range c.Skipped {
		fmt.Fprintln(w, "  skipped: "+printable(s))
	}
	return nil
}

func (a *app) entitiesSeedCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "seed",
		Short: "Add the built-in ISO 3166 countries, common aliases, the EU and ASEAN",
		Long: "Add the built-in list where the registry lacks it: the 249 ISO 3166 countries (alpha-3 codes) with\n" +
			"the spellings common in energy and development data (Viet Nam, Türkiye/Turkey, Burma, Korea, Rep.),\n" +
			"a World aggregate (Total World), and the EU and ASEAN with their accession years. It never changes\n" +
			"what the registry already holds, so it can run again safely.",
		Example: "  workbench entities seed",
		Args:    cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().entities.SeedEntities(ctx, connect.NewRequest(&v1.SeedEntitiesRequest{WorkspaceId: ws}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			return writeCounts(cmd.OutOrStdout(), "added", res.Msg.Added)
		}),
	}
}

func (a *app) entitiesImportCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "import FILE",
		Short: "Add entities, aliases or group members from a CSV file (- for stdin)",
		Long: "Add the rows of a CSV file to the registry, all or nothing. The header says what they are:\n" +
			"  code,alias[,source]                      aliases (source: a cube or table the alias is for)\n" +
			"  group,code[,from_year,to_year,title]     group members (new groups are created)\n" +
			"  code,name[,kind]                         entities (kind: country, region or aggregate)\n" +
			"Rows already in the registry are skipped; a conflicting row fails the import, naming its line.",
		Example: "  workbench entities import sea6.csv\n" +
			"  printf 'code,alias\\nVNM,Viet Nam\\n' | workbench entities import -",
		Args: cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			var b []byte
			var err error
			if args[0] == "-" {
				b, err = io.ReadAll(cmd.InOrStdin())
			} else {
				b, err = os.ReadFile(args[0])
			}
			if err != nil {
				return err
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().entities.ImportEntities(ctx, connect.NewRequest(&v1.ImportEntitiesRequest{WorkspaceId: ws, Csv: string(b)}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			return writeCounts(cmd.OutOrStdout(), "imported "+res.Msg.Shape+":", res.Msg.Added)
		}),
	}
}

func (a *app) entitiesMatchCmd() *cobra.Command {
	var column string
	var add bool
	c := &cobra.Command{
		Use:   "match TABLE --column COLUMN [--add]",
		Short: "List a column's names the registry doesn't know, with suggestions",
		Long: "List the distinct names in TABLE.COLUMN that no entity code, name or alias matches (case and\n" +
			"surrounding spaces ignored; aliases for any source or for TABLE), most rows first, with near-miss\n" +
			"suggestions: the same letters once case, accents, spaces and punctuation are ignored, or a letter\n" +
			"or two apart. --add makes each name with exactly one suggestion an alias of it.",
		Example: "  workbench entities match ei_series --column country\n" +
			"  workbench entities match ei_series --column country --add",
		Args: cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if column == "" {
				return usageError("give the column: --column NAME")
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().entities.MatchEntities(ctx, connect.NewRequest(&v1.MatchEntitiesRequest{
				WorkspaceId: ws, Table: args[0], Column: column, Add: add,
			}))
			if err != nil {
				return err
			}
			r := res.Msg
			if a.json {
				return printJSON(cmd.OutOrStdout(), r)
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "%s.%s: %d of %d names match the registry\n", printable(r.Table), printable(r.Column), r.Matched, r.Names)
			if r.Truncated {
				fmt.Fprintln(w, "(only the most frequent names were read)")
			}
			if len(r.Unmatched) > 0 {
				t := newTable(w, "NAME", "ROWS", "SUGGESTIONS")
				for _, u := range r.Unmatched {
					var s []string
					for _, sg := range u.Suggestions {
						s = append(s, sg.Code+" "+sg.Name+" ("+sg.By+")")
					}
					t.row(u.Name, strconv.FormatInt(u.Rows, 10), strings.Join(s, "; "))
				}
				if err := t.flush(); err != nil {
					return err
				}
			}
			for _, x := range r.Added {
				fmt.Fprintf(w, "added alias %q of %s\n", x.Alias, x.Code)
			}
			return nil
		}),
	}
	c.Flags().StringVar(&column, "column", "", "the column holding entity names")
	c.Flags().BoolVar(&add, "add", false, "accept single suggestions as aliases")
	return c
}

func (a *app) entityAliasCmd() *cobra.Command {
	var source string
	list := &cobra.Command{
		Use:     "list [CODE]",
		Short:   "List aliases (of one entity, or all)",
		Example: "  workbench entities alias list VNM",
		Args:    cobra.MaximumNArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			reg, err := a.registry(ctx)
			if err != nil {
				return err
			}
			t := newTable(cmd.OutOrStdout(), "CODE", "ALIAS", "SOURCE")
			for _, e := range reg.Entities {
				if len(args) == 1 && !strings.EqualFold(e.Code, args[0]) {
					continue
				}
				for _, x := range e.Aliases {
					t.row(e.Code, x.Alias, x.GetSource())
				}
			}
			return t.flush()
		}),
	}
	add := &cobra.Command{
		Use:   "add CODE ALIAS [--source CUBE_OR_TABLE]",
		Short: "Make ALIAS a name of the entity CODE",
		Example: "  workbench entities alias add VNM \"Viet Nam\"\n" +
			"  workbench entities alias add COD Congo --source wb_pop",
		Args: cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			req := &v1.AddEntityAliasRequest{WorkspaceId: ws, Code: args[0], Alias: args[1]}
			if source != "" {
				req.Source = &source
			}
			if _, err := a.clients().entities.AddEntityAlias(ctx, connect.NewRequest(req)); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%q now names %s\n", args[1], strings.ToUpper(args[0]))
			return err
		}),
	}
	add.Flags().StringVar(&source, "source", "", "only for this cube or table (default: any source)")
	var rmSource string
	remove := &cobra.Command{
		Use:     "remove ALIAS [--source CUBE_OR_TABLE]",
		Short:   "Remove an alias",
		Example: "  workbench entities alias remove \"Viet Nam\"",
		Args:    cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			req := &v1.DeleteEntityAliasRequest{WorkspaceId: ws, Alias: args[0]}
			if rmSource != "" {
				req.Source = &rmSource
			}
			if _, err := a.clients().entities.DeleteEntityAlias(ctx, connect.NewRequest(req)); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "removed alias %q\n", args[0])
			return err
		}),
	}
	remove.Flags().StringVar(&rmSource, "source", "", "the alias's source, if it has one")
	return group("alias", "List, add and remove the names sources give entities", []string{"aliases"}, list, add, remove)
}

func (a *app) entityGroupCmd() *cobra.Command {
	list := &cobra.Command{
		Use:     "list",
		Short:   "List groups with their member counts",
		Example: "  workbench entities group list",
		Args:    cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			reg, err := a.registry(ctx)
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), reg)
			}
			t := newTable(cmd.OutOrStdout(), "GROUP", "TITLE", "MEMBERS")
			for _, g := range reg.Groups {
				t.row(g.Name, g.Title, strconv.Itoa(len(g.Members)))
			}
			return t.flush()
		}),
	}
	show := &cobra.Command{
		Use:     "show GROUP",
		Short:   "Show a group's members and their years",
		Example: "  workbench entities group show eu",
		Args:    cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			return a.showGroup(ctx, cmd, args[0])
		}),
	}
	var title string
	add := &cobra.Command{
		Use:     "add GROUP [--title TITLE]",
		Short:   "Add a group, or change its title",
		Example: "  workbench entities group add sea6 --title SEA-6",
		Args:    cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().entities.PutEntityGroup(ctx, connect.NewRequest(&v1.PutEntityGroupRequest{WorkspaceId: ws, Name: args[0], Title: title}))
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "saved group %s (%s)\n", printable(res.Msg.Group.Name), printable(res.Msg.Group.Title))
			return err
		}),
	}
	add.Flags().StringVar(&title, "title", "", "the group's title (default: its name)")
	remove := &cobra.Command{
		Use:     "remove GROUP",
		Short:   "Remove a group with its memberships",
		Example: "  workbench entities group remove sea6",
		Args:    cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			if _, err := a.clients().entities.DeleteEntityGroup(ctx, connect.NewRequest(&v1.DeleteEntityGroupRequest{WorkspaceId: ws, Name: args[0]})); err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), "removed group "+strings.ToLower(args[0]))
			return err
		}),
	}
	return group("group", "List, show, add and remove groups of entities; join and leave them", []string{"groups"},
		append([]*cobra.Command{list, show, add, remove}, a.groupMemberCmds()...)...)
}

func (a *app) showGroup(ctx context.Context, cmd *cobra.Command, name string) error {
	reg, err := a.registry(ctx)
	if err != nil {
		return err
	}
	names := map[string]string{}
	for _, e := range reg.Entities {
		names[e.Code] = e.Name
	}
	for _, g := range reg.Groups {
		if !strings.EqualFold(g.Name, strings.TrimSpace(name)) {
			continue
		}
		if a.json {
			return printJSON(cmd.OutOrStdout(), g)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s  %s\n", printable(g.Name), printable(g.Title))
		t := newTable(cmd.OutOrStdout(), "CODE", "NAME", "YEARS")
		for _, m := range g.Members {
			t.row(m.Code, names[m.Code], span(m))
		}
		return t.flush()
	}
	return usageError("there is no group %s (workbench entities group list)", name)
}

// groupMemberCmds put entities in groups and take them out.
func (a *app) groupMemberCmds() []*cobra.Command {
	var from, to int32
	join := &cobra.Command{
		Use:   "join GROUP CODE [--from YEAR] [--to YEAR]",
		Short: "Put an entity in a group, for a span of years (both included)",
		Example: "  workbench entities group join sea6 IDN\n" +
			"  workbench entities group join eu GBR --from 1973 --to 2019",
		Args: cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			req := &v1.AddGroupMemberRequest{WorkspaceId: ws, Group: args[0], Code: args[1]}
			if cmd.Flags().Changed("from") {
				y := from
				req.FromYear = &y
			}
			if cmd.Flags().Changed("to") {
				y := to
				req.ToYear = &y
			}
			if _, err := a.clients().entities.AddGroupMember(ctx, connect.NewRequest(req)); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s is in %s %s\n", strings.ToUpper(args[1]), strings.ToLower(args[0]),
				span(&v1.GroupMember{FromYear: req.FromYear, ToYear: req.ToYear}))
			return err
		}),
	}
	join.Flags().Int32Var(&from, "from", 0, "first year of membership (default: always)")
	join.Flags().Int32Var(&to, "to", 0, "last year of membership (default: still a member)")
	leave := &cobra.Command{
		Use:     "leave GROUP CODE",
		Short:   "Take an entity out of a group (every span)",
		Example: "  workbench entities group leave sea6 IDN",
		Args:    cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			if _, err := a.clients().entities.RemoveGroupMember(ctx, connect.NewRequest(&v1.RemoveGroupMemberRequest{WorkspaceId: ws, Group: args[0], Code: args[1]})); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s is no longer in %s\n", strings.ToUpper(args[1]), strings.ToLower(args[0]))
			return err
		}),
	}
	return []*cobra.Command{join, leave}
}
