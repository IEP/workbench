package client

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

// A notebook kept as files is a folder of cell files, in file-name order, and an optional notebook.yaml:
//
//	notebook.yaml           title and parameter values
//	01_intro.md             a markdown cell; an optional first line <!-- name: Intro --> names it
//	02_accounting.sql       a SQL cell; an optional first line -- name: Accounting names it
//	03_accounting.chart.yaml a chart of a SQL or cube cell, named by key
//	04_by_region.cube.json  a cube cell's query
//
// A README.md is not a cell, and other files are ignored.
// A cell's key is its file name without the extension and without a leading number and _ (so 02_accounting
// is accounting): renumbering the files reorders the cells without changing which cell a file is.

const manifestFile = "notebook.yaml"

// The cell file extensions, longest first so .chart.yaml wins over a plain .yaml.
var cellExtensions = []struct {
	ext  string
	kind v1.CellKind
}{
	{".chart.yaml", v1.CellKind_CELL_KIND_CHART},
	{".cube.json", v1.CellKind_CELL_KIND_CUBE},
	{".sql", v1.CellKind_CELL_KIND_SQL},
	{".md", v1.CellKind_CELL_KIND_MARKDOWN},
}

func extensionOf(kind v1.CellKind) string {
	for _, e := range cellExtensions {
		if e.kind == kind {
			return e.ext
		}
	}
	return ""
}

var (
	orderPrefix = regexp.MustCompile(`^\d+_`)
	keyShape    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)
	sqlName     = regexp.MustCompile(`^--\s*name:\s*(.*?)\s*$`)
	mdName      = regexp.MustCompile(`^<!--\s*name:\s*(.*?)\s*-->\s*$`)
)

// manifest is notebook.yaml.
type manifest struct {
	Title  string            `yaml:"title,omitempty"`
	Params map[string]string `yaml:"params,omitempty"`
}

// chartFile is a .chart.yaml.
type chartFile struct {
	Title  string            `yaml:"title,omitempty"`
	Source string            `yaml:"source"`
	Type   string            `yaml:"type,omitempty"`
	X      string            `yaml:"x,omitempty"`
	Y      []string          `yaml:"y,flow,omitempty"`
	XLabel string            `yaml:"x_label,omitempty"`
	YLabel string            `yaml:"y_label,omitempty"`
	Labels map[string]string `yaml:"labels,omitempty"`
}

// fileCell is one cell as its file says.
type fileCell struct {
	file string
	key  string
	kind v1.CellKind
	// nil: the file doesn't name the cell, and push leaves its name alone.
	name    *string
	content string
	chart   *chartFile
}

// notebookFiles is a folder read as a notebook.
type notebookFiles struct {
	manifest manifest
	// Whether notebook.yaml exists.
	hasManifest bool
	cells       []fileCell
}

// readNotebookDir reads a notebook folder, checking that keys are unique and that charts name a SQL or
// cube cell of the folder.
func readNotebookDir(dir string) (notebookFiles, error) {
	var nf notebookFiles
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nf, err
	}
	if b, err := os.ReadFile(filepath.Join(dir, manifestFile)); err == nil {
		if err := yaml.Unmarshal(b, &nf.manifest); err != nil {
			return nf, usageError("%s: %v", manifestFile, err)
		}
		nf.hasManifest = true
	} else if !os.IsNotExist(err) {
		return nf, err
	}
	seen := map[string]string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		kind, stem, ok := cellFileKind(e.Name())
		if !ok {
			continue
		}
		key := orderPrefix.ReplaceAllString(stem, "")
		if !keyShape.MatchString(key) {
			return nf, usageError("%s: the cell key %q must be 1–100 letters, digits, _, . or -, starting with a letter or digit", e.Name(), key)
		}
		if other, dup := seen[key]; dup {
			return nf, usageError("%s and %s both have the cell key %q", other, e.Name(), key)
		}
		seen[key] = e.Name()
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nf, err
		}
		c, err := parseCellFile(e.Name(), key, kind, string(b))
		if err != nil {
			return nf, err
		}
		nf.cells = append(nf.cells, c)
	}
	slices.SortFunc(nf.cells, func(a, b fileCell) int { return strings.Compare(a.file, b.file) })
	for _, c := range nf.cells {
		if c.chart == nil {
			continue
		}
		i := slices.IndexFunc(nf.cells, func(s fileCell) bool { return s.key == c.chart.Source })
		if i < 0 {
			return nf, usageError("%s: source %q is not a cell key in %s", c.file, c.chart.Source, dir)
		}
		if k := nf.cells[i].kind; k != v1.CellKind_CELL_KIND_SQL && k != v1.CellKind_CELL_KIND_CUBE {
			return nf, usageError("%s: source %q must be a SQL or cube cell", c.file, c.chart.Source)
		}
	}
	return nf, nil
}

// cellFileKind is the cell kind of a file name and the name without its extension. A README.md
// describes the folder; it isn't a cell.
func cellFileKind(name string) (v1.CellKind, string, bool) {
	if strings.EqualFold(name, "README.md") {
		return 0, "", false
	}
	for _, e := range cellExtensions {
		if stem, ok := strings.CutSuffix(name, e.ext); ok && stem != "" {
			return e.kind, stem, true
		}
	}
	return 0, "", false
}

func parseCellFile(file, key string, kind v1.CellKind, text string) (fileCell, error) {
	c := fileCell{file: file, key: key, kind: kind}
	switch kind {
	case v1.CellKind_CELL_KIND_CHART:
		var ch chartFile
		if err := yaml.Unmarshal([]byte(text), &ch); err != nil {
			return c, usageError("%s: %v", file, err)
		}
		if ch.Source == "" {
			return c, usageError("%s: source (the key of the cell it plots) is required", file)
		}
		if ch.Type != "" {
			if err := checkChartType(ch.Type); err != nil {
				return c, usageError("%s: %v", file, err)
			}
		}
		c.chart = &ch
		c.name = &ch.Title
	case v1.CellKind_CELL_KIND_SQL, v1.CellKind_CELL_KIND_MARKDOWN:
		first, rest, _ := strings.Cut(text, "\n")
		pattern := sqlName
		if kind == v1.CellKind_CELL_KIND_MARKDOWN {
			pattern = mdName
		}
		if m := pattern.FindStringSubmatch(strings.TrimRight(first, "\r")); m != nil {
			c.name, text = &m[1], rest
		}
		c.content = fileBody(text)
	default:
		c.content = fileBody(text)
	}
	return c, nil
}

// fileBody is a file's text as cell content: without the trailing newlines a file ends with.
func fileBody(s string) string { return strings.TrimRight(s, "\r\n") }

// cellFileText is a cell as the text of its file.
func cellFileText(c *v1.Cell, chart *chartFile) (string, error) {
	name := ""
	if c.Name != nil {
		name = *c.Name
	}
	switch c.Kind {
	case v1.CellKind_CELL_KIND_CHART:
		b, err := yaml.Marshal(chart)
		return string(b), err
	case v1.CellKind_CELL_KIND_SQL, v1.CellKind_CELL_KIND_MARKDOWN:
		header, pattern := "-- name: "+name+"\n", sqlName
		if c.Kind == v1.CellKind_CELL_KIND_MARKDOWN {
			header, pattern = "<!-- name: "+name+" -->\n", mdName
		}
		first, _, _ := strings.Cut(c.Content, "\n")
		// An unnamed cell gets an empty header too when its first line would read as one.
		if name != "" || pattern.MatchString(strings.TrimRight(first, "\r")) {
			return header + fileBody(c.Content) + "\n", nil
		}
	}
	return fileBody(c.Content) + "\n", nil
}

// cellFileName is a cell's file name at a 0-based position of total cells.
func cellFileName(position, total int, key string, kind v1.CellKind) string {
	width := max(2, len(fmt.Sprint(total)))
	return fmt.Sprintf("%0*d_%s%s", width, position+1, key, extensionOf(kind))
}

// keyFor makes a key for a cell that has none: from its name, else its kind and id; unique among taken.
func keyFor(c *v1.Cell, taken map[string]bool) string {
	base := ""
	if c.Name != nil {
		base = slug(*c.Name)
	}
	if base == "" {
		base = strings.ToLower(strings.TrimPrefix(c.Kind.String(), "CELL_KIND_")) + "_" + fmt.Sprint(c.Id)
	}
	key := base
	for i := 2; taken[key]; i++ {
		key = fmt.Sprintf("%s_%d", base, i)
	}
	taken[key] = true
	return key
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// slug is a name as a key: lower case, runs of other characters as one _, at most 60 characters.
func slug(name string) string {
	s := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(name), "_"), "_")
	if len(s) > 60 {
		s = strings.TrimRight(s[:60], "_")
	}
	if s != "" && !keyShape.MatchString(s) {
		return ""
	}
	return s
}
