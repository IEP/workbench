package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestReadNotebookDir(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		"notebook.yaml":          "title: Transition\nparams:\n  year: \"2025\"\n",
		"10_chart.chart.yaml":    "title: CO2\nsource: co2\ntype: line\nx: year\ny: [co2]\n",
		"02_co2.sql":             "-- name: CO2 by year\nSELECT year, co2 FROM t\n\n",
		"01_intro.md":            "<!-- name: Intro -->\n# Hello\n",
		"03_xp_07a_events.sql":   "SELECT 1\n",
		"04_by_region.cube.json": `{"measures":["ei.co2"]}` + "\n",
		"README.txt":             "not a cell",
	})
	nf, err := readNotebookDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if nf.manifest.Title != "Transition" || nf.manifest.Params["year"] != "2025" {
		t.Errorf("manifest %+v", nf.manifest)
	}
	var got []string
	for _, c := range nf.cells {
		name := "-"
		if c.name != nil {
			name = *c.name
		}
		got = append(got, c.key+"|"+enumName(c.kind)+"|"+name+"|"+c.content)
	}
	want := []string{
		"intro|markdown|Intro|# Hello",
		"co2|sql|CO2 by year|SELECT year, co2 FROM t",
		"xp_07a_events|sql|-|SELECT 1",
		`by_region|cube|-|{"measures":["ei.co2"]}`,
		"chart|chart|CO2|",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("cells:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if ch := nf.cells[4].chart; ch.Source != "co2" || ch.Type != "line" || ch.Y[0] != "co2" {
		t.Errorf("chart %+v", ch)
	}
}

func TestReadNotebookDirRefuses(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"duplicate key":     {"01_a.sql": "x", "02_a.md": "y"},
		"bad key":           {"01_a b.sql": "x"},
		"unknown source":    {"01_c.chart.yaml": "source: nope\n"},
		"markdown source":   {"01_m.md": "x", "02_c.chart.yaml": "source: m\n"},
		"no source":         {"01_c.chart.yaml": "type: bar\n"},
		"bad chart type":    {"01_s.sql": "x", "02_c.chart.yaml": "source: s\ntype: donut\n"},
		"bad notebook.yaml": {"notebook.yaml": "title: [", "01_s.sql": "x"},
	} {
		if _, err := readNotebookDir(writeFiles(t, files)); ExitCode(err) != ExitInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCellFilesRoundTrip(t *testing.T) {
	name := func(s string) *string { return &s }
	for _, c := range []*v1.Cell{
		{Kind: v1.CellKind_CELL_KIND_SQL, Content: "SELECT 1", Name: name("One")},
		{Kind: v1.CellKind_CELL_KIND_SQL, Content: "-- name: looks like a header\nSELECT 2"},
		{Kind: v1.CellKind_CELL_KIND_MARKDOWN, Content: "# Title\n\nText"},
		{Kind: v1.CellKind_CELL_KIND_MARKDOWN, Content: "<!-- name: x -->\nbody", Name: name("Real")},
	} {
		text, err := cellFileText(c, nil)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parseCellFile("f", "k", c.Kind, text)
		if err != nil {
			t.Fatal(err)
		}
		if f.content != c.Content || (f.name != nil && *f.name != c.GetName()) || (f.name == nil && c.Name != nil) {
			t.Errorf("%q came back as %q (name %v)", c.Content, f.content, f.name)
		}
	}
}

func TestKeysAndFileNames(t *testing.T) {
	taken := map[string]bool{"co2_by_year": true}
	name := "CO2 by year!"
	if k := keyFor(&v1.Cell{Id: 7, Name: &name}, taken); k != "co2_by_year_2" {
		t.Errorf("named: %s", k)
	}
	if k := keyFor(&v1.Cell{Id: 41, Kind: v1.CellKind_CELL_KIND_MARKDOWN}, taken); k != "markdown_41" {
		t.Errorf("unnamed: %s", k)
	}
	if got := cellFileName(2, 41, "01_one", v1.CellKind_CELL_KIND_CHART); got != "03_01_one.chart.yaml" {
		t.Errorf("file name %s", got)
	}
	// Reading strips only the order prefix: the key keeps its own leading digits.
	nf, err := readNotebookDir(writeFiles(t, map[string]string{"03_01_one.sql": "x"}))
	if err != nil || nf.cells[0].key != "01_one" {
		t.Errorf("%+v %v", nf.cells, err)
	}
}
