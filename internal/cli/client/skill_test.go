package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/IEP/workbench/skills"
)

// skillExamples are the workbench command lines in the skill's code blocks.
func skillExamples(t *testing.T) []string {
	t.Helper()
	var examples []string
	inCode := false
	pending := ""
	for _, line := range strings.Split(skills.Workbench, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inCode = !inCode
			continue
		}
		if !inCode {
			continue
		}
		if pending != "" {
			trimmed = pending + " " + trimmed
			pending = ""
		}
		if strings.HasSuffix(trimmed, `\`) {
			pending = strings.TrimSuffix(trimmed, `\`)
			continue
		}
		if i := strings.Index(trimmed, "workbench "); i >= 0 && (i == 0 || strings.HasSuffix(trimmed[:i], "| ")) {
			examples = append(examples, trimmed[i:])
		}
	}
	if len(examples) < 30 {
		t.Fatalf("found only %d examples in SKILL.md", len(examples))
	}
	return examples
}

// shellWords splits a command line the way a shell would for these examples: quotes group words,
// and a # outside quotes starts a comment.
func shellWords(t *testing.T, line string) []string {
	t.Helper()
	var words []string
	var cur strings.Builder
	var quote rune
	inWord := false
	for _, r := range line {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			cur.WriteRune(r)
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case r == '#' && !inWord:
			return words
		case r == ' ' || r == '\t':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 {
		t.Fatalf("unbalanced quote in %q", line)
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words
}

func TestSkillExamplesMatchCommands(t *testing.T) {
	for _, ex := range skillExamples(t) {
		root := &cobra.Command{Use: "workbench"}
		Register(root)
		args := shellWords(t, ex)[1:]
		cmd, rest, err := root.Find(args)
		if err != nil || cmd == root || cmd.RunE == nil {
			t.Errorf("%q: no such command (%v)", ex, err)
			continue
		}
		if err := cmd.ParseFlags(rest); err != nil {
			t.Errorf("%q: %v", ex, err)
			continue
		}
		if err := cmd.ValidateArgs(cmd.Flags().Args()); err != nil {
			t.Errorf("%q: %v", ex, err)
		}
	}
}

func TestDeliberatelyMissingCommands(t *testing.T) {
	root := &cobra.Command{Use: "workbench"}
	Register(root)
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		path := c.CommandPath()
		for _, banned := range []string{
			"connections create", "connections delete", "tables delete", "tables drop",
			"analyses delete", "analyses drop", "token", "member", "user", "login",
		} {
			if strings.Contains(path, banned) {
				t.Errorf("command %q should not exist", path)
			}
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
}

func TestSkillFrontmatter(t *testing.T) {
	s := skills.Workbench
	if !strings.HasPrefix(s, "---\nname: workbench\ndescription: ") || !strings.Contains(s[4:], "\n---\n") {
		t.Errorf("SKILL.md lacks the expected frontmatter")
	}
}

func TestSkillInstall(t *testing.T) {
	dir := t.TempDir()
	path, err := installSkill(dir, false)
	if err != nil || path != filepath.Join(dir, "workbench", "SKILL.md") {
		t.Fatalf("install: %q %v", path, err)
	}
	if b, _ := os.ReadFile(path); string(b) != skills.Workbench {
		t.Fatal("installed content differs")
	}
	if _, err := installSkill(dir, false); err != nil {
		t.Errorf("reinstalling the same file: %v", err)
	}
	if err := os.WriteFile(path, []byte("edited"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := installSkill(dir, false); ExitCode(err) != ExitInvalid {
		t.Errorf("overwrote a different file without --force: %v", err)
	}
	if _, err := installSkill(dir, true); err != nil {
		t.Errorf("--force: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != skills.Workbench {
		t.Error("--force did not overwrite")
	}
}
