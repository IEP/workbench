package rpc

import (
	"reflect"
	"strings"
	"testing"

	"github.com/guregu/null/v6"
	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/internal/ingest"
)

func TestImportOptionsRoundTrip(t *testing.T) {
	for _, o := range []ingest.Options{
		{},
		{
			Sheet: null.IntFrom(1), Range: null.StringFrom("A3:D7"), HeaderRows: null.IntFrom(2), SkipRowsStartingWith: []string{},
			SkipRows: null.IntFrom(0), HasHeader: null.BoolFrom(false), Delimiter: null.StringFrom(";"),
		},
		{SkipRowsStartingWith: []string{"Subtotal", "Total"}, FillMerged: null.BoolFrom(true)},
	} {
		back := importOptionsFromProto(importOptionsToProto(o))
		if !back.Valid || !reflect.DeepEqual(back.V, o) {
			t.Errorf("got %+v, want %+v", back.V, o)
		}
	}
	if importOptionsFromProto(nil).Valid {
		t.Error("missing options must be unset")
	}
}

func TestPreviewJSON(t *testing.T) {
	p := ingest.Preview{
		DraftID: "d", Kind: "file", Format: "csv", SizeBytes: 12, Options: ingest.Options{SkipRows: null.IntFrom(2)},
		Columns: []ingest.Column{{Key: "a", Name: "a", Type: "Int64"}},
		Rows:    [][]null.String{{null.StringFrom("1"), {}}}, Partial: true,
	}
	b, err := protojson.Marshal(PreviewToProto(p))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{`"draftId":"d"`, `"sizeBytes":"12"`, `"skipRows":2`, `"cells":[{"value":"1"},{}]`} {
		if !strings.Contains(strings.ReplaceAll(s, " ", ""), want) {
			t.Errorf("%s missing in %s", want, s)
		}
	}
	var back v1.ImportPreview
	if err := protojson.Unmarshal(b, &back); err != nil || back.Rows[0].Cells[1].Value != nil {
		t.Fatal(err)
	}
}
