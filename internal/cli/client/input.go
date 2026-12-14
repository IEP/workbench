package client

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

// readText is the text a command works on: from --file (- for stdin), from a lone - argument
// (stdin), or the arguments themselves joined by spaces.
func readText(cmd *cobra.Command, args []string, file string) (string, error) {
	switch {
	case file != "" && len(args) > 0:
		return "", usageError("give the text either as an argument or with --file, not both")
	case file == "-" || (file == "" && len(args) == 1 && args[0] == "-"):
		b, err := io.ReadAll(cmd.InOrStdin())
		if err != nil {
			return "", fmt.Errorf("reading stdin: %w", err)
		}
		return string(b), nil
	case file != "":
		b, err := os.ReadFile(file)
		if err != nil {
			return "", err
		}
		return string(b), nil
	case len(args) > 0:
		return strings.Join(args, " "), nil
	}
	return "", usageError("no text given: pass it as an argument, with --file PATH, or on stdin with -")
}

// parseParams turns name=value pairs into query parameter values.
func parseParams(pairs []string) (map[string]string, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	m := make(map[string]string, len(pairs))
	for _, p := range pairs {
		name, value, ok := strings.Cut(p, "=")
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			return nil, usageError("bad --param %q: want name=value", p)
		}
		m[name] = value
	}
	return m, nil
}
