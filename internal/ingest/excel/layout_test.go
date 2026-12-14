package excel

import (
	"slices"
	"strings"
	"testing"
)

func detectSheet(t *testing.T, build func(s *sheetFixture)) []Candidate {
	t.Helper()
	c, err := DetectLayout(mustGrid(t, oneSheet(t, build), 2000))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func labels(cs []Candidate) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Label())
	}
	return out
}

func TestDetectLayout(t *testing.T) {
	tests := []struct {
		name       string
		build      func(s *sheetFixture)
		label      string
		headerRows int
		dataRows   int // -1: don't check
		check      func(t *testing.T, c []Candidate)
	}{
		{
			name: "header below title and notes, with a gap and a total row",
			build: func(s *sheetFixture) {
				s.row(0, 0, "Quarterly sales report").merge(0, 0, 0, 4).
					row(1, 0, "Generated 2024-04-01").
					row(3, 1, "Region", "Sold on", "Amount", "Rep").
					row(4, 1, "North", xdate{2024, 1, 3}, 12.5, "Ana").
					row(5, 1, "South", xdate{2024, 1, 4}, 7, "Budi").
					row(7, 1, "East", xdate{2024, 2, 11}, 9, "Chen").
					row(8, 1, "Total", nil, 28.5, nil)
			},
			label: "B4:E8", headerRows: 1, dataRows: 3,
			check: func(t *testing.T, c []Candidate) {
				if !slices.ContainsFunc(c[0].Notes, func(n string) bool { return strings.Contains(n, "Total") }) {
					t.Errorf("notes %v should mention Total", c[0].Notes)
				}
			},
		},
		{
			name: "long blank gaps inside data stay one table",
			build: func(s *sheetFixture) {
				s.row(0, 0, "id", "name", "score")
				for i := 1; i <= 5; i++ {
					s.row(i, 0, i, "a"+itoa(i), float64(i)*1.5)
				}
				for i := 10; i <= 14; i++ { // 4 blank rows above
					s.row(i, 0, i, "b"+itoa(i), float64(i)*1.5)
				}
			},
			label: "A1:C15", headerRows: 1, dataRows: 10,
			check: func(t *testing.T, c []Candidate) {
				if len(c) != 1 {
					t.Errorf("candidates = %v", labels(c))
				}
			},
		},
		{
			name: "side-by-side tables are separate candidates",
			build: func(s *sheetFixture) {
				s.row(0, 0, "product", "price").row(0, 3, "city", "population", "country")
				for i := 1; i <= 6; i++ {
					s.row(i, 0, "p"+itoa(i), float64(i)*2).row(i, 3, "c"+itoa(i), i*1000, "X")
				}
			},
			label: "D1:F7", headerRows: 1, dataRows: -1,
			check: func(t *testing.T, c []Candidate) {
				if got := labels(c); !slices.Equal(got, []string{"D1:F7", "A1:B7"}) {
					t.Errorf("candidates = %v", got)
				}
			},
		},
		{
			name: "stacked tables with their own headers",
			build: func(s *sheetFixture) {
				s.row(0, 0, "Sales")
				s.row(1, 0, "month", "amount")
				for i := 2; i <= 4; i++ {
					s.row(i, 0, "m"+itoa(i), i*10)
				}
				s.row(7, 0, "Costs")
				s.row(8, 0, "month", "cost", "kind")
				for i := 9; i <= 13; i++ {
					s.row(i, 0, "m"+itoa(i), i*3, "fixed")
				}
			},
			label: "", dataRows: -1,
			check: func(t *testing.T, c []Candidate) {
				got := labels(c)
				if len(got) != 2 || !slices.Contains(got, "A2:B5") || !slices.Contains(got, "A9:C14") {
					t.Errorf("candidates = %v", got)
				}
			},
		},
		{
			name: "two-row header with merged group names",
			build: func(s *sheetFixture) {
				s.row(0, 1, "2023", nil, "2024", nil).merge(0, 1, 0, 2).merge(0, 3, 0, 4)
				s.row(1, 0, "region", "Q1", "Q2", "Q1", "Q2")
				for i := 2; i <= 5; i++ {
					s.row(i, 0, "r"+itoa(i), i, i+1, i+2, i+3)
				}
			},
			label: "A1:E6", headerRows: 2, dataRows: -1,
		},
		{
			name: "years as headers",
			build: func(s *sheetFixture) {
				s.row(0, 0, "metric", 2021, 2022, 2023)
				s.row(1, 0, "revenue", 10, 12, 15)
				s.row(2, 0, "cost", 7, 8, 9)
				s.row(3, 0, "margin", 3, 4, 6)
			},
			label: "A1:D4", headerRows: 1, dataRows: -1,
		},
		{
			name: "a stray cell far away does not win",
			build: func(s *sheetFixture) {
				s.row(0, 0, "a", "b")
				for i := 1; i <= 10; i++ {
					s.row(i, 0, i, i*2)
				}
				s.row(40, 20, "stray note")
			},
			label: "A1:B11", headerRows: 1, dataRows: -1,
			check: func(t *testing.T, c []Candidate) {
				for _, l := range labels(c) {
					if strings.HasPrefix(l, "U") {
						t.Errorf("a lone cell is not a table: %v", labels(c))
					}
				}
			},
		},
		{
			name: "no header at all",
			build: func(s *sheetFixture) {
				for i := 0; i < 5; i++ {
					s.row(i, 0, i, float64(i)*2.5, i*3)
				}
			},
			label: "A1:C5", headerRows: 0, dataRows: -1,
		},
		{
			// Modelled on the US Census NST-EST2025-POP sheet.
			name: "census-style titles, two-row year header and merged notes",
			build: func(s *sheetFixture) {
				s.row(0, 0, "table with row headers in column A and column headers in rows 3 through 4").merge(0, 0, 0, 4)
				s.row(1, 0, "Annual Estimates of the Resident Population").merge(1, 0, 1, 4)
				s.row(2, 0, "Geographic Area", "April 1, 2020 Estimates Base", "Population Estimate (as of July 1)").
					merge(2, 0, 3, 0).merge(2, 1, 3, 1).merge(2, 2, 2, 4)
				s.row(3, 2, 2020, 2021, 2022)
				areas := []string{"United States", "Northeast", ".Alabama", ".Alaska", ".Arizona"}
				for i, a := range areas {
					s.row(4+i, 0, a, 1_000_000+i, 1_000_100+i, 1_000_200+i, 1_000_300+i)
				}
				s.row(9, 0, "The Census Bureau has reviewed this data product").merge(9, 0, 9, 4)
				s.row(10, 0, "Suggested Citation:").merge(10, 0, 10, 4)
				s.row(11, 0, "Release Date: January 2026").merge(11, 0, 11, 4)
			},
			label: "A3:E9", headerRows: 2, dataRows: 5,
		},
		{
			// Modelled on ONS CSEW worksheets: many one-line notes directly above the header.
			name: "long preamble directly above the header",
			build: func(s *sheetFixture) {
				preamble := []string{
					"Worksheet U1: Uncapped estimates", "England and Wales", "Source: Crime Survey",
					"This worksheet contains two tables", "Some shorthand is used", "Some cells refer to notes",
					"Link to Notes", "Link to table of contents", "Table U1a: Uncapped CSEW incidents",
				}
				for i, p := range preamble {
					s.row(i, 0, p)
				}
				s.row(9, 0, "Offence group", "Jan 1981 to Dec 1981", "Jan 1983 to Dec 1983", "Jan 1987 to Dec 1987")
				s.row(10, 0, "VIOLENCE", 2248, 2191, 2543)
				s.row(11, 0, "Violence with injury", 1374, 1269, 1870)
				s.row(12, 0, "Robbery", 163, 120, 136)
			},
			label: "A10:D13", headerRows: 1, dataRows: -1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := detectSheet(t, tc.build)
			if len(c) == 0 {
				t.Fatal("no candidates")
			}
			best := c[0]
			if tc.label != "" {
				if best.Label() != tc.label {
					t.Errorf("label = %s, want %s (all: %v)", best.Label(), tc.label, labels(c))
				}
				if best.HeaderRows != tc.headerRows {
					t.Errorf("header rows = %d, want %d", best.HeaderRows, tc.headerRows)
				}
			}
			if tc.dataRows >= 0 && best.DataRows != tc.dataRows {
				t.Errorf("data rows = %d, want %d", best.DataRows, tc.dataRows)
			}
			if tc.check != nil {
				tc.check(t, c)
			}
		})
	}
}
