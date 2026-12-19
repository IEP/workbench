// Package cube is the workbench's semantic layer: cubes defined in YAML (dimensions, measures, segments,
// joins and pre-aggregations over the workspace's tables) and queries over them, compiled to one DuckDB
// SELECT that runs through the ordinary query path. The compiler itself never touches a database.
package cube

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Model is one cube as written in YAML.
type Model struct {
	Name            string           `yaml:"name"`
	Title           string           `yaml:"title"`
	Description     string           `yaml:"description"`
	SQLTable        string           `yaml:"sql_table"`
	SQL             string           `yaml:"sql"`
	Joins           []Join           `yaml:"joins"`
	Dimensions      []Dimension      `yaml:"dimensions"`
	Measures        []Measure        `yaml:"measures"`
	Segments        []Segment        `yaml:"segments"`
	PreAggregations []PreAggregation `yaml:"pre_aggregations"`
	// Set: the cube is a panel (entity × year × measure, one value per row); see panel.go.
	Panel Panel `yaml:"panel"`
}

// Join links a cube to another; the other cube is on the "one" side.
type Join struct {
	Name         string `yaml:"name"`
	Relationship string `yaml:"relationship"`
	SQL          string `yaml:"sql"`
	Line         int    `yaml:"-"`
}

// Dimension is a value to group or filter by.
type Dimension struct {
	Name        string `yaml:"name"`
	Title       string `yaml:"title"`
	Description string `yaml:"description"`
	SQL         string `yaml:"sql"`
	Type        string `yaml:"type"`
	PrimaryKey  bool   `yaml:"primary_key"`
	Format      string `yaml:"format"`
	Line        int    `yaml:"-"`
	// Derived from the panel block, not written in the YAML.
	Derived bool `yaml:"-"`
}

// Measure is an aggregate, or (type number) a formula over other measures.
type Measure struct {
	Name        string `yaml:"name"`
	Title       string `yaml:"title"`
	Description string `yaml:"description"`
	SQL         string `yaml:"sql"`
	Type        string `yaml:"type"`
	Format      string `yaml:"format"`
	Line        int    `yaml:"-"`
	// Set on a panel's measures, which are derived from its panel block.
	Panel PanelSource `yaml:"-"`
	Unit  string      `yaml:"-"`
}

// Segment is a named filter.
type Segment struct {
	Name        string `yaml:"name"`
	Title       string `yaml:"title"`
	Description string `yaml:"description"`
	SQL         string `yaml:"sql"`
	Line        int    `yaml:"-"`
}

// PreAggregation is a rollup kept as a table: some measures by some dimensions (and optionally a time
// dimension at a granularity), so queries it covers read far fewer rows.
type PreAggregation struct {
	Name          string   `yaml:"name"`
	Measures      []string `yaml:"measures"`
	Dimensions    []string `yaml:"dimensions"`
	TimeDimension string   `yaml:"time_dimension"`
	Granularity   string   `yaml:"granularity"`
	// 5–10080, like analyses; unset: refreshed only by hand.
	RefreshEveryMinutes int `yaml:"refresh_every_minutes"`
	Line                int `yaml:"-"`
}

// The types.
const (
	TypeString  = "string"
	TypeNumber  = "number"
	TypeTime    = "time"
	TypeBoolean = "boolean"

	MeasureCount         = "count"
	MeasureCountDistinct = "count_distinct"
	MeasureSum           = "sum"
	MeasureAvg           = "avg"
	MeasureMin           = "min"
	MeasureMax           = "max"
	MeasureNumber        = "number"

	ManyToOne = "many_to_one"
	OneToOne  = "one_to_one"
)

var (
	dimensionTypes = []string{TypeString, TypeNumber, TypeTime, TypeBoolean}
	measureTypes   = []string{MeasureCount, MeasureCountDistinct, MeasureSum, MeasureAvg, MeasureMin, MeasureMax, MeasureNumber}
	relationships  = []string{ManyToOne, OneToOne}
)

// Problem is one thing wrong with a cube's YAML, at a line (0: the whole document).
type Problem struct {
	Line    int
	Message string
}

func (p Problem) String() string {
	if p.Line > 0 {
		return fmt.Sprintf("line %d: %s", p.Line, p.Message)
	}
	return p.Message
}

// Problems is a list of problems; as an error, the first few.
type Problems []Problem

func (ps Problems) Error() string {
	const shown = 5
	var sb strings.Builder
	for i, p := range ps {
		if i == shown {
			fmt.Fprintf(&sb, "; and %d more", len(ps)-shown)
			break
		}
		if i > 0 {
			sb.WriteString("; ")
		}
		sb.WriteString(p.String())
	}
	return sb.String()
}

// maxYAML bounds a cube's YAML.
const maxYAML = 256 << 10

// Parse reads one cube from YAML. Unknown keys are errors (so a typo isn't silently ignored), and every
// problem carries its line. It checks only the YAML's shape; Check validates the model.
func Parse(src string) (Model, error) {
	if len(src) > maxYAML {
		return Model{}, Problems{{Message: fmt.Sprintf("the YAML is larger than %d KiB", maxYAML>>10)}}
	}
	var doc yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader([]byte(src)))
	if err := dec.Decode(&doc); err != nil {
		return Model{}, yamlProblem(err)
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err == nil {
		return Model{}, Problems{{Line: extra.Line, Message: "one cube per document: remove the second '---' document"}}
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return Model{}, Problems{{Message: "the YAML is empty"}}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return Model{}, Problems{{Line: root.Line, Message: "a cube is a mapping (name: …, sql_table: …, dimensions: …)"}}
	}
	var problems Problems
	checkKeys(root, reflect.TypeFor[Model](), "", &problems)
	if len(problems) > 0 {
		return Model{}, problems
	}
	var m Model
	if err := root.Decode(&m); err != nil {
		return Model{}, yamlProblem(err)
	}
	setLines(root, &m)
	m.derivePanel()
	return m, nil
}

var yamlLineRe = regexp.MustCompile(`^yaml: (?:unmarshal errors:\n\s*)?line (\d+): (.*)$`)

// yamlProblem turns a YAML library error into a Problem with its line.
func yamlProblem(err error) error {
	var te *yaml.TypeError
	if errors.As(err, &te) && len(te.Errors) > 0 {
		var ps Problems
		for _, e := range te.Errors {
			ps = append(ps, lineProblem(e))
		}
		return ps
	}
	return Problems{lineProblem(err.Error())}
}

func lineProblem(msg string) Problem {
	msg = strings.TrimSpace(msg)
	if m := yamlLineRe.FindStringSubmatch(msg); m != nil {
		var line int
		_, _ = fmt.Sscan(m[1], &line)
		return Problem{Line: line, Message: m[2]}
	}
	return Problem{Message: strings.TrimPrefix(msg, "yaml: ")}
}

// checkKeys reports mapping keys that t (a struct, or a slice of structs) has no field for, at any
// depth. yaml.v3's KnownFields applies only to a Decoder, not to Node.Decode.
func checkKeys(n *yaml.Node, t reflect.Type, path string, problems *Problems) {
	if t == reflect.TypeFor[PanelMeasures]() {
		if n.Kind == yaml.MappingNode {
			for i := 1; i < len(n.Content); i += 2 {
				checkKeys(n.Content[i], reflect.TypeFor[PanelMeasure](), "panel measure '"+n.Content[i-1].Value+"'", problems)
			}
		}
		return
	}
	switch t.Kind() {
	case reflect.Slice:
		if n.Kind != yaml.SequenceNode {
			return // Decode reports the type mismatch.
		}
		for _, item := range n.Content {
			checkKeys(item, t.Elem(), path, problems)
		}
	case reflect.Struct:
		if n.Kind != yaml.MappingNode {
			return
		}
		fields := map[string]reflect.Type{}
		var names []string
		for f := range t.Fields() {
			tag, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
			if tag == "" || tag == "-" {
				continue
			}
			fields[tag] = f.Type
			names = append(names, tag)
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			ft, ok := fields[k.Value]
			if !ok {
				where := "a cube"
				if path != "" {
					where = path
				}
				*problems = append(*problems, Problem{Line: k.Line, Message: fmt.Sprintf(
					"unknown key '%s' in %s (known: %s)", k.Value, where, strings.Join(names, ", "))})
				continue
			}
			checkKeys(v, ft, k.Value, problems)
		}
	}
}

// setLines records each list item's line.
func setLines(root *yaml.Node, m *Model) {
	lines := func(key string) []int {
		for i := 0; i+1 < len(root.Content); i += 2 {
			if root.Content[i].Value == key && root.Content[i+1].Kind == yaml.SequenceNode {
				var out []int
				for _, item := range root.Content[i+1].Content {
					out = append(out, item.Line)
				}
				return out
			}
		}
		return nil
	}
	for i, l := range lines("joins") {
		m.Joins[i].Line = l
	}
	for i, l := range lines("dimensions") {
		m.Dimensions[i].Line = l
	}
	for i, l := range lines("measures") {
		m.Measures[i].Line = l
	}
	for i, l := range lines("segments") {
		m.Segments[i].Line = l
	}
	for i, l := range lines("pre_aggregations") {
		m.PreAggregations[i].Line = l
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "panel" {
			m.Panel.Line = root.Content[i].Line
		}
	}
}

// dimension is the dimension called name, if any.
func (m *Model) dimension(name string) (Dimension, bool) {
	i := slices.IndexFunc(m.Dimensions, func(d Dimension) bool { return d.Name == name })
	if i < 0 {
		return Dimension{}, false
	}
	return m.Dimensions[i], true
}

func (m *Model) measure(name string) (Measure, bool) {
	i := slices.IndexFunc(m.Measures, func(x Measure) bool { return x.Name == name })
	if i < 0 {
		return Measure{}, false
	}
	return m.Measures[i], true
}

func (m *Model) hasDimensionOrSegment(name string) bool {
	_, d := m.dimension(name)
	_, s := m.segment(name)
	return d || s
}

func (m *Model) segment(name string) (Segment, bool) {
	i := slices.IndexFunc(m.Segments, func(x Segment) bool { return x.Name == name })
	if i < 0 {
		return Segment{}, false
	}
	return m.Segments[i], true
}

func (m *Model) join(name string) (Join, bool) {
	i := slices.IndexFunc(m.Joins, func(x Join) bool { return x.Name == name })
	if i < 0 {
		return Join{}, false
	}
	return m.Joins[i], true
}

func (m *Model) preAggregation(name string) (PreAggregation, bool) {
	i := slices.IndexFunc(m.PreAggregations, func(x PreAggregation) bool { return x.Name == name })
	if i < 0 {
		return PreAggregation{}, false
	}
	return m.PreAggregations[i], true
}

// TitleOr is title, or name made readable ("order_count" → "Order count").
func TitleOr(title, name string) string {
	if title != "" {
		return title
	}
	s := strings.ReplaceAll(name, "_", " ")
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
