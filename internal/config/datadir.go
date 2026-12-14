package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// gitignore keeps a data directory created inside a repository (the default is under the working
// directory) out of commits: it holds the secret key and the metadata database.
const gitignore = "# Created by workbench: server data (secret key, metadata database). Never commit it.\n*\n"

// PrepareDataDir creates the data directory (owner-only) with a .gitignore, or checks an existing one:
// it must be a directory of the current user that nobody else can write. The default is under the
// working directory, which may not be the user's own: a planted directory would hand the server
// someone else's secret key and database.
func PrepareDataDir(dir string) error {
	info, err := os.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create the data directory: %w", err)
		}
	case err != nil:
		return fmt.Errorf("data directory %s: %w", dir, err)
	case !info.IsDir():
		return fmt.Errorf("data directory %s is not a directory", dir)
	default:
		if err := checkOwner(dir, info); err != nil {
			return err
		}
	}
	ignore := filepath.Join(dir, ".gitignore")
	if _, err := os.Lstat(ignore); errors.Is(err, fs.ErrNotExist) {
		if err := os.WriteFile(ignore, []byte(gitignore), 0o600); err != nil {
			return fmt.Errorf("write %s: %w", ignore, err)
		}
	}
	return nil
}
