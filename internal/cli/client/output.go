package client

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// printJSON writes a response as indented protojson.
func printJSON(w io.Writer, m proto.Message) error {
	b, err := protojson.MarshalOptions{Multiline: true, Indent: "  "}.Marshal(m)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", b)
	return err
}

// table writes aligned columns; rows are added with row and the result shown with flush.
type table struct{ tw *tabwriter.Writer }

func newTable(w io.Writer, header ...string) *table {
	t := &table{tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)}
	if len(header) > 0 {
		t.row(header...)
	}
	return t
}

func (t *table) row(cells ...string) {
	line := make([]string, len(cells))
	for i, c := range cells {
		line[i] = oneLine(c)
	}
	fmt.Fprintln(t.tw, strings.Join(line, "\t"))
}

func (t *table) flush() error { return t.tw.Flush() }

// oneLine keeps a value on one table line, its control characters escaped (printable).
func oneLine(s string) string { return printable(s) }

// printable escapes the control characters (C0, DEL, C1) of a value the server sent, which may come
// from imported data: written raw, an ESC could drive the terminal. Tabs and line breaks are escaped
// too (\t, \n, \r), others as \x1b.
func printable(s string) string {
	if !strings.ContainsFunc(s, unicode.IsControl) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case unicode.IsControl(r):
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// enumName is an enum value without its prefix, in lower case: TABLE_KIND_SOURCE → source.
func enumName(e protoreflect.Enum) string {
	name := string(e.Descriptor().Values().ByNumber(e.Number()).Name())
	parts := strings.Split(strings.ToLower(name), "_")
	for i := range parts {
		// The prefix is the enum's own name, e.g. TABLE_KIND.
		if strings.EqualFold(strings.Join(parts[:i+1], ""), string(e.Descriptor().Name())) {
			return strings.Join(parts[i+1:], "_")
		}
	}
	return strings.ToLower(name)
}

func fmtTime(ts *timestamppb.Timestamp) string {
	if ts == nil || (ts.Seconds == 0 && ts.Nanos == 0) {
		return "-"
	}
	return ts.AsTime().Local().Format("2006-01-02 15:04")
}

func fmtOptInt(v *int64) string {
	if v == nil {
		return "-"
	}
	return strconv.FormatInt(*v, 10)
}

func fmtOptStr(v *string) string {
	if v == nil || *v == "" {
		return "-"
	}
	return *v
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
