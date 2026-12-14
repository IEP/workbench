package remote

import (
	"strings"
	"testing"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
)

func TestCheckURL(t *testing.T) {
	for _, tc := range []struct {
		url, err string
	}{
		{url: " https://objstore:8333/public/erp.csv "},
		{url: "http://host/events/*.parquet?x=1"},
		{url: "", err: "url is required"},
		{url: "file:///etc/passwd", err: "Only http and https URLs are supported"},
		{url: "ftp://host/a.csv", err: "Only http and https URLs are supported"},
		{url: "http://user:pass@objstore:8333/public/simple.csv", err: "credentials"},
		{url: "http://user@host/a.csv", err: "credentials"},
		{url: "http:///a.csv", err: "The URL has no host"},
		{url: "http://host/a b.csv", err: "Not a valid URL"},
		{url: "http://host/{a,b}.csv", err: "Not a valid URL"},
	} {
		t.Run(tc.url, func(t *testing.T) {
			got, err := CheckURL(tc.url)
			if tc.err == "" {
				if err != nil || got != strings.TrimSpace(tc.url) {
					t.Fatalf("got %q, %v", got, err)
				}
				return
			}
			if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("got %v, want %q", err, tc.err)
			}
		})
	}
}

func TestFileFormat(t *testing.T) {
	for url, want := range map[string]string{
		"http://h/a.parquet":         "parquet",
		"http://h/a.PARQUET?sig=1":   "parquet",
		"http://h/a.tsv.gz":          "tsv",
		"http://h/a.tab":             "tsv",
		"http://h/a.ndjson":          "jsonl",
		"http://h/a.json.zst":        "jsonl",
		"http://h/a.csv":             "csv",
		"http://h/export":            "csv",
		"http://h/data/*.parquet#x":  "parquet",
		"http://h/a.parquet/details": "csv",
	} {
		if got := FileFormat(null.String{}, url); got != want {
			t.Errorf("%s: got %s, want %s", url, got, want)
		}
	}
	if got := FileFormat(null.StringFrom(" JSONL "), "http://h/a.csv"); got != "jsonl" {
		t.Errorf("given format: got %s", got)
	}
}

func TestSpecLabels(t *testing.T) {
	db := Spec{Kind: "postgresql", Schema: null.StringFrom("crm"), Table: null.StringFrom("customers")}
	if db.Label() != "crm.customers" || db.BaseName() != "customers" || !db.IsDatabase() {
		t.Fatalf("%q %q", db.Label(), db.BaseName())
	}
	u := Spec{Kind: "url", URL: null.StringFrom("http://h/dir/Sales 2024.csv?sig=1#x")}
	if u.Label() != u.URL.String || u.BaseName() != "Sales 2024.csv" || u.IsDatabase() {
		t.Fatalf("%q %q", u.Label(), u.BaseName())
	}
}

func TestCheckS3URL(t *testing.T) {
	for raw, wantErr := range map[string]bool{
		" s3://bucket/data/*.parquet ":                false, //nolint:gocritic // the padding is the point: it's trimmed
		"s3://bucket/a.csv":                           false,
		"https://bucket.s3.amazonaws.com/a.csv":       true,
		"s3://bucket/a.csv?s3_endpoint=10.0.0.1:9000": true,
		"s3://bucket/a.csv#x":                         true,
		"s3://bucket":                                 true,
		"s3:///key":                                   true,
		"s3://b/a'b.csv":                              true,
		"s3://b/a\nb.csv":                             true,
	} {
		got, err := CheckS3URL(raw)
		if wantErr != (err != nil) || (err == nil && got != strings.TrimSpace(raw)) {
			t.Errorf("%q: got %q, %v", raw, got, err)
		}
		if err != nil && apperr.KindOf(err) != apperr.KindInvalid {
			t.Errorf("%q: %v", raw, err)
		}
	}
}
