// Command backlog manages docs/backlog.yaml: list and show items, add one, mark one done or open again,
// change its priority, remove it, and validate the file.
//
//	go run ./scripts/backlog list [-all|-done] [-priority high] [-category authoring]
//	go run ./scripts/backlog show <name>
//	go run ./scripts/backlog add -name "…" -description "…" -category authoring,output -priority medium
//	go run ./scripts/backlog done <name>      # also: reopen, remove
//	go run ./scripts/backlog priority <name> <high|medium|low>
//	go run ./scripts/backlog validate
//
// <name> is an item's name, any case, or a part of it that matches only one item. Changes are made as
// edits to the item's own lines, so comments and formatting elsewhere stay as they are, and the result is
// validated before it replaces the file.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

var (
	priorities = []string{"high", "medium", "low"}
	categories = []string{
		"sharing", "data-quality", "modeling", "authoring", "ingest", "self-service", "collaboration",
		"governance", "output", "operations",
	}
	fields = []string{"name", "description", "category", "priority", "done"}
)

type item struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description"`
	Category    []string `yaml:"category"`
	Priority    string   `yaml:"priority"`
	Done        bool     `yaml:"done"`

	// The item's lines in the file, 0-based, end exclusive (trailing blank lines included).
	start, end int
}

// backlog is the file's lines and the items parsed from them.
type backlog struct {
	path  string
	lines []string
	items []item
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "backlog:", err)
		os.Exit(1)
	}
}

const usage = `usage: backlog [-file docs/backlog.yaml] <command> [arguments]

commands:
  list [-all|-done] [-priority p] [-category c]   open items, by priority (-all: every item, -done: done ones)
  show <name>                                     one item in full
  add -name n -description d -category a,b -priority p
  done <name>                                     mark built
  reopen <name>                                   mark not built
  priority <name> <high|medium|low>
  remove <name>
  validate                                        check every item`

func run(args []string) error {
	global := flag.NewFlagSet("backlog", flag.ContinueOnError)
	global.Usage = func() { fmt.Fprintln(os.Stderr, usage) }
	file := global.String("file", "docs/backlog.yaml", "the backlog file")
	if err := global.Parse(args); err != nil {
		return err
	}
	if global.NArg() == 0 {
		global.Usage()
		return errors.New("no command")
	}
	cmd, rest := global.Arg(0), global.Args()[1:]

	b, err := load(*file)
	if err != nil {
		return err
	}
	switch cmd {
	case "list":
		return b.list(rest)
	case "show":
		it, err := b.find(oneArg(rest))
		if err != nil {
			return err
		}
		show(it)
		return nil
	case "add":
		return b.add(rest)
	case "done", "reopen":
		return b.setDone(oneArg(rest), cmd == "done")
	case "priority":
		if len(rest) != 2 {
			return errors.New("usage: priority <name> <high|medium|low>")
		}
		return b.setPriority(rest[0], rest[1])
	case "remove":
		return b.remove(oneArg(rest))
	case "validate":
		fmt.Printf("%s: %d items, valid\n", b.path, len(b.items))
		return nil
	}
	global.Usage()
	return fmt.Errorf("unknown command %q", cmd)
}

// oneArg is the single name argument, joined if the shell split it.
func oneArg(args []string) string { return strings.Join(args, " ") }

// load reads and validates the backlog.
func load(path string) (*backlog, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parse(path, string(data))
}

func parse(path, text string) (*backlog, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	b := &backlog{path: path, lines: strings.Split(strings.TrimSuffix(text, "\n"), "\n")}
	if len(doc.Content) == 0 {
		return b, nil // empty file: no items yet
	}
	seq := doc.Content[0]
	if seq.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%s: want a list of items", path)
	}
	seen := map[string]int{}
	for i, n := range seq.Content {
		var it item
		if err := checkNode(n); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, n.Line, err)
		}
		if err := n.Decode(&it); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, n.Line, err)
		}
		if err := it.check(); err != nil {
			return nil, fmt.Errorf("%s:%d: %s: %w", path, n.Line, it.Name, err)
		}
		key := strings.ToLower(it.Name)
		if prev, ok := seen[key]; ok {
			return nil, fmt.Errorf("%s:%d: name %q is already used on line %d", path, n.Line, it.Name, prev)
		}
		seen[key] = n.Line
		it.start = n.Line - 1
		if i+1 < len(seq.Content) {
			it.end = seq.Content[i+1].Line - 1
		} else {
			it.end = len(b.lines)
		}
		b.items = append(b.items, it)
	}
	return b, nil
}

// checkNode requires an item to have exactly the known fields.
func checkNode(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return errors.New("an item must be a mapping")
	}
	var have []string
	for i := 0; i < len(n.Content); i += 2 {
		k := n.Content[i].Value
		if !slices.Contains(fields, k) {
			return fmt.Errorf("unknown field %q (fields: %s)", k, strings.Join(fields, ", "))
		}
		have = append(have, k)
	}
	for _, f := range fields {
		if !slices.Contains(have, f) {
			return fmt.Errorf("missing field %q", f)
		}
	}
	return nil
}

func (it item) check() error {
	switch {
	case strings.TrimSpace(it.Name) == "":
		return errors.New("name is empty")
	case strings.TrimSpace(it.Description) == "":
		return errors.New("description is empty")
	case !slices.Contains(priorities, it.Priority):
		return fmt.Errorf("priority %q is not one of %s", it.Priority, strings.Join(priorities, ", "))
	}
	return checkCategories(it.Category)
}

func checkCategories(cs []string) error {
	if len(cs) == 0 {
		return errors.New("category is empty")
	}
	for i, c := range cs {
		if !slices.Contains(categories, c) {
			return fmt.Errorf("category %q is not one of %s", c, strings.Join(categories, ", "))
		}
		if slices.Contains(cs[:i], c) {
			return fmt.Errorf("category %q is listed twice", c)
		}
	}
	return nil
}

// find is the item named name: exactly (any case), else the only one whose name contains it.
func (b *backlog) find(name string) (*item, error) {
	q := strings.ToLower(strings.TrimSpace(name))
	if q == "" {
		return nil, errors.New("name an item")
	}
	var partial []*item
	for i := range b.items {
		n := strings.ToLower(b.items[i].Name)
		if n == q {
			return &b.items[i], nil
		}
		if strings.Contains(n, q) {
			partial = append(partial, &b.items[i])
		}
	}
	switch len(partial) {
	case 0:
		return nil, fmt.Errorf("no item matches %q", name)
	case 1:
		return partial[0], nil
	}
	names := make([]string, len(partial))
	for i, it := range partial {
		names[i] = "  " + it.Name
	}
	return nil, fmt.Errorf("%q matches several items:\n%s", name, strings.Join(names, "\n"))
}

func (b *backlog) list(args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	all := fs.Bool("all", false, "every item")
	done := fs.Bool("done", false, "done items only")
	priority := fs.String("priority", "", "only this priority")
	category := fs.String("category", "", "only items with this category")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *priority != "" && !slices.Contains(priorities, *priority) {
		return fmt.Errorf("priority %q is not one of %s", *priority, strings.Join(priorities, ", "))
	}
	if *category != "" && !slices.Contains(categories, *category) {
		return fmt.Errorf("category %q is not one of %s", *category, strings.Join(categories, ", "))
	}
	var shown []item
	for _, it := range b.items {
		switch {
		case !*all && it.Done != *done,
			*priority != "" && it.Priority != *priority,
			*category != "" && !slices.Contains(it.Category, *category):
			continue
		}
		shown = append(shown, it)
	}
	// By priority, then in file order.
	slices.SortStableFunc(shown, func(a, c item) int {
		return slices.Index(priorities, a.Priority) - slices.Index(priorities, c.Priority)
	})
	width := 0
	for _, it := range shown {
		width = max(width, len(it.Name))
	}
	for _, it := range shown {
		mark := "[ ]"
		if it.Done {
			mark = "[x]"
		}
		fmt.Printf("%s %-6s  %-*s  %s\n", mark, it.Priority, width, it.Name, strings.Join(it.Category, ", "))
	}
	open := 0
	for _, it := range b.items {
		if !it.Done {
			open++
		}
	}
	fmt.Printf("\n%d shown; %d open, %d done in all\n", len(shown), open, len(b.items)-open)
	return nil
}

func show(it *item) {
	status := "open"
	if it.Done {
		status = "done"
	}
	fmt.Printf("%s\n  priority: %s\n  category: %s\n  status:   %s\n\n%s\n",
		it.Name, it.Priority, strings.Join(it.Category, ", "), status, wrap(it.Description, "  ", 100))
}

func (b *backlog) add(args []string) error {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	name := fs.String("name", "", "the item's name (required)")
	desc := fs.String("description", "", "what it is (required)")
	cats := fs.String("category", "", "comma-separated categories, main one first (required)")
	priority := fs.String("priority", "medium", "high, medium or low")
	if err := fs.Parse(args); err != nil {
		return err
	}
	it := item{
		Name:        strings.TrimSpace(*name),
		Description: strings.Join(strings.Fields(*desc), " "),
		Priority:    *priority,
	}
	for c := range strings.SplitSeq(*cats, ",") {
		if c = strings.TrimSpace(c); c != "" {
			it.Category = append(it.Category, c)
		}
	}
	if err := it.check(); err != nil {
		return err
	}
	if b.exact(it.Name) {
		return fmt.Errorf("an item named %q already exists", it.Name)
	}
	quoted, err := yaml.Marshal(it.Name)
	if err != nil {
		return err
	}
	block := []string{
		"- name: " + strings.TrimSuffix(string(quoted), "\n"),
		"  description: >-",
		wrap(it.Description, "    ", 116),
		"  category: [" + strings.Join(it.Category, ", ") + "]",
		"  priority: " + it.Priority,
		"  done: false",
	}
	lines := trimTrailingBlank(b.lines)
	if len(b.items) > 0 {
		lines = append(lines, "")
	}
	lines = append(lines, block...)
	if err := b.save(lines); err != nil {
		return err
	}
	fmt.Printf("added %q (%s)\n", it.Name, it.Priority)
	return nil
}

func (b *backlog) exact(name string) bool {
	return slices.ContainsFunc(b.items, func(it item) bool { return strings.EqualFold(it.Name, name) })
}

var (
	doneLine     = regexp.MustCompile(`^  done: .*$`)
	priorityLine = regexp.MustCompile(`^  priority: .*$`)
)

func (b *backlog) setDone(name string, done bool) error {
	it, err := b.find(name)
	if err != nil {
		return err
	}
	if it.Done == done {
		fmt.Printf("%q is already %s\n", it.Name, map[bool]string{true: "done", false: "open"}[done])
		return nil
	}
	if err := b.replaceField(it, doneLine, fmt.Sprintf("  done: %t", done)); err != nil {
		return err
	}
	fmt.Printf("%q is now %s\n", it.Name, map[bool]string{true: "done", false: "open"}[done])
	return nil
}

func (b *backlog) setPriority(name, priority string) error {
	if !slices.Contains(priorities, priority) {
		return fmt.Errorf("priority %q is not one of %s", priority, strings.Join(priorities, ", "))
	}
	it, err := b.find(name)
	if err != nil {
		return err
	}
	if it.Priority == priority {
		fmt.Printf("%q is already %s priority\n", it.Name, priority)
		return nil
	}
	if err := b.replaceField(it, priorityLine, "  priority: "+priority); err != nil {
		return err
	}
	fmt.Printf("%q: priority %s → %s\n", it.Name, it.Priority, priority)
	return nil
}

// replaceField replaces the one line of the item's block that re matches.
func (b *backlog) replaceField(it *item, re *regexp.Regexp, line string) error {
	lines := slices.Clone(b.lines)
	at := -1
	for i := it.start; i < it.end; i++ {
		if re.MatchString(lines[i]) {
			if at >= 0 {
				return fmt.Errorf("%s:%d: %q has the field twice", b.path, i+1, it.Name)
			}
			at = i
		}
	}
	if at < 0 {
		// A field written in another style (e.g. on the "- " line) isn't edited by hand here.
		return fmt.Errorf("%s:%d: can't find the line to change in %q; edit it by hand", b.path, it.start+1, it.Name)
	}
	lines[at] = line
	return b.save(lines)
}

func (b *backlog) remove(name string) error {
	it, err := b.find(name)
	if err != nil {
		return err
	}
	lines := append(slices.Clone(b.lines[:it.start]), b.lines[it.end:]...)
	if err := b.save(trimTrailingBlank(lines)); err != nil {
		return err
	}
	fmt.Printf("removed %q\n", it.Name)
	return nil
}

func trimTrailingBlank(lines []string) []string {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// save validates the edited lines as a backlog, then replaces the file with them atomically.
func (b *backlog) save(lines []string) error {
	text := strings.Join(lines, "\n") + "\n"
	if _, err := parse(b.path, text); err != nil {
		return fmt.Errorf("the change would leave an invalid file, nothing written: %w", err)
	}
	info, err := os.Stat(b.path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(b.path), filepath.Base(b.path)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // fails harmlessly once renamed
	if _, err := tmp.WriteString(text); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), b.path)
}

// wrap breaks text into lines of at most width columns, each starting with indent.
func wrap(text, indent string, width int) string {
	var out []string
	line := indent
	for w := range strings.FieldsSeq(text) {
		if line != indent && len(line)+1+len(w) > width {
			out = append(out, line)
			line = indent
		}
		if line != indent {
			line += " "
		}
		line += w
	}
	return strings.Join(append(out, line), "\n")
}
