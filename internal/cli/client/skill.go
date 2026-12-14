package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/IEP/workbench/skills"
)

func (a *app) skillCmd() *cobra.Command {
	show := &cobra.Command{
		Use:   "show",
		Short: "Print the agent skill (SKILL.md)",
		Args:  cobra.NoArgs,
		RunE: a.run(func(_ context.Context, cmd *cobra.Command, _ []string) error {
			_, err := io.WriteString(cmd.OutOrStdout(), skills.Workbench)
			return err
		}),
	}

	var dir string
	var force bool
	install := &cobra.Command{
		Use:   "install [--dir DIR] [--force]",
		Short: "Write the agent skill to DIR/workbench/SKILL.md (default ~/.claude/skills)",
		Args:  cobra.NoArgs,
		RunE: a.run(func(_ context.Context, cmd *cobra.Command, _ []string) error {
			if dir == "" {
				home, err := os.UserHomeDir()
				if err != nil {
					return err
				}
				dir = filepath.Join(home, ".claude", "skills")
			}
			path, err := installSkill(dir, force)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "installed %s\n", path)
			return err
		}),
	}
	install.Flags().StringVar(&dir, "dir", "", "skills directory (default ~/.claude/skills)")
	install.Flags().BoolVar(&force, "force", false, "overwrite a different existing SKILL.md")

	return group("skill", "The agent skill for driving workbench with this CLI", nil, show, install)
}

// installSkill writes the skill to dir/workbench/SKILL.md, refusing to replace a different file
// unless force is set.
func installSkill(dir string, force bool) (string, error) {
	path := filepath.Join(dir, "workbench", "SKILL.md")
	old, err := os.ReadFile(path)
	switch {
	case err == nil && string(old) == skills.Workbench:
		return path, nil
	case err == nil && !force:
		return "", usageError("%s exists and differs; pass --force to overwrite it", path)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return "", err
	}
	// The skill is documentation for agents the user runs, as readable as the rest of their skills.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:gosec // G301: an ordinary user directory
		return "", err
	}
	return path, os.WriteFile(path, []byte(skills.Workbench), 0o644) //nolint:gosec // G306: an ordinary, non-secret user file
}
