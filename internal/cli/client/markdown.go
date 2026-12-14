package client

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/types/known/structpb"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

// renderMarkdown renders a notebook as a markdown document: notes as they are, SQL in ```sql
// blocks, charts as a one-line description.
func renderMarkdown(res *v1.GetNotebookResponse) string {
	var blocks []string
	blocks = append(blocks, "# "+res.Notebook.Title)
	if len(res.Notebook.Params) > 0 {
		var ps []string
		for _, n := range sortedKeys(res.Notebook.Params) {
			ps = append(ps, fmt.Sprintf("`%s` = %s", n, strconv.Quote(res.Notebook.Params[n])))
		}
		blocks = append(blocks, "Parameters: "+strings.Join(ps, ", "))
	}
	for _, c := range res.Cells {
		content := strings.TrimRight(c.Content, "\n")
		switch c.Kind {
		case v1.CellKind_CELL_KIND_MARKDOWN:
			if strings.TrimSpace(content) != "" {
				blocks = append(blocks, content)
			}
		case v1.CellKind_CELL_KIND_SQL:
			fence := codeFence(content)
			block := fence + "sql\n" + content + "\n" + fence
			if c.Name != nil && *c.Name != "" {
				block = "**" + *c.Name + "**\n\n" + block
			}
			blocks = append(blocks, block)
		case v1.CellKind_CELL_KIND_CHART:
			blocks = append(blocks, "*"+describeChart(c, res.Cells)+"*")
		default:
			if strings.TrimSpace(content) != "" {
				blocks = append(blocks, "> "+strings.ReplaceAll(content, "\n", "\n> "))
			}
		}
	}
	return strings.Join(blocks, "\n\n") + "\n"
}

// codeFence is a backtick fence longer than any backtick run inside s.
func codeFence(s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return strings.Repeat("`", max(3, longest+1))
}

// chartSpec is what a chart cell's config says: {sourceCellId, type, x, y}.
type chartSpec struct {
	source         int64
	typ            string
	x              string
	y              []string
	xLabel, yLabel string
	labels         map[string]string
}

func chartFromConfig(cfg *structpb.Struct) chartSpec {
	var s chartSpec
	if cfg == nil {
		return s
	}
	f := cfg.GetFields()
	if v, ok := f["sourceCellId"]; ok {
		switch k := v.GetKind().(type) {
		case *structpb.Value_NumberValue:
			s.source = int64(k.NumberValue)
		case *structpb.Value_StringValue:
			s.source, _ = strconv.ParseInt(k.StringValue, 10, 64)
		}
	}
	s.typ = f["type"].GetStringValue()
	s.x = f["x"].GetStringValue()
	if y, ok := f["y"]; ok {
		if l := y.GetListValue(); l != nil {
			for _, v := range l.GetValues() {
				if v.GetStringValue() != "" {
					s.y = append(s.y, v.GetStringValue())
				}
			}
		} else if y.GetStringValue() != "" {
			s.y = []string{y.GetStringValue()}
		}
	}
	s.xLabel = f["xLabel"].GetStringValue()
	s.yLabel = f["yLabel"].GetStringValue()
	for col, v := range f["labels"].GetStructValue().GetFields() {
		if v.GetStringValue() != "" {
			if s.labels == nil {
				s.labels = map[string]string{}
			}
			s.labels[col] = v.GetStringValue()
		}
	}
	return s
}

// describeChart is a short description of a chart cell, such as
// "Chart (bar): revenue by month, from cell 41 (monthly)".
func describeChart(c *v1.Cell, cells []*v1.Cell) string {
	s := chartFromConfig(c.Config)
	var b strings.Builder
	b.WriteString("Chart (" + orDefault(s.typ, "bar") + ")")
	what := strings.Join(s.y, ", ")
	switch {
	case what != "" && s.x != "":
		b.WriteString(": " + what + " by " + s.x)
	case what != "":
		b.WriteString(": " + what)
	case s.x != "":
		b.WriteString(": by " + s.x)
	}
	if s.source != 0 {
		fmt.Fprintf(&b, ", from cell %d", s.source)
		if i := indexOf(cells, s.source); i >= 0 && cells[i].Name != nil && *cells[i].Name != "" {
			b.WriteString(" (" + *cells[i].Name + ")")
		}
	}
	var labels []string
	if s.xLabel != "" {
		labels = append(labels, fmt.Sprintf("x %q", s.xLabel))
	}
	if s.yLabel != "" {
		labels = append(labels, fmt.Sprintf("y %q", s.yLabel))
	}
	for _, col := range slices.Sorted(maps.Keys(s.labels)) {
		labels = append(labels, fmt.Sprintf("%s %q", col, s.labels[col]))
	}
	if len(labels) > 0 {
		b.WriteString(", labelled " + strings.Join(labels, ", "))
	}
	return b.String()
}
