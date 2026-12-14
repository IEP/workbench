package excel

import "github.com/guregu/null/v6"

// isTrue is an option that defaults to false.
func isTrue(b null.Bool) bool { return b.Valid && b.Bool }

// trueUnlessOff is an option that defaults to true.
func trueUnlessOff(b null.Bool) bool { return !b.Valid || b.Bool }

func (o Options) isRaw() bool { return isTrue(o.Raw) }

func (o Options) skipBlank() bool { return trueUnlessOff(o.SkipBlankRows) }

func (o Options) stopAfterBlank() int {
	if !o.StopAfterBlankRows.Valid {
		return 0
	}
	return int(max(0, min(o.StopAfterBlankRows.Int64, 1<<31-1)))
}

func (o Options) skipHidden() bool { return isTrue(o.SkipHiddenRows) }

func (o Options) fill() bool { return trueUnlessOff(o.FillMerged) }

func (o Options) rowNumber() bool {
	if !o.IncludeRowNumber.Valid {
		return o.isRaw()
	}
	return o.IncludeRowNumber.Bool
}

func (o Options) repeatedHeaders() bool {
	return trueUnlessOff(o.SkipRepeatedHeaders) && !o.isRaw()
}

func (o Options) sections() bool { return isTrue(o.SectionRows) && !o.isRaw() }

func (o Options) skipPrefixes() []string {
	if o.isRaw() {
		return nil
	}
	var out []string
	for _, s := range o.SkipRowsStartingWith {
		if isBlank(s) {
			continue
		}
		out = append(out, lower(strip(s)))
		if len(out) == 50 {
			break
		}
	}
	return out
}

func (o Options) headerRowsOr(def int) int {
	if !o.HeaderRows.Valid {
		return def
	}
	return int(max(-1<<31, min(o.HeaderRows.Int64, 1<<31-1)))
}
