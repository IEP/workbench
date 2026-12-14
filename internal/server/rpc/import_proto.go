package rpc

import (
	"fmt"

	"github.com/guregu/null/v6"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/ingest"
)

// PreviewToProto maps an import preview (also the answer of the upload endpoint).
func PreviewToProto(p ingest.Preview) *v1.ImportPreview {
	out := &v1.ImportPreview{
		DraftId: p.DraftID, Kind: p.Kind, FileName: p.FileName, Format: p.Format, SizeBytes: p.SizeBytes,
		Options: importOptionsToProto(p.Options), SampledRows: p.SampledRows.Ptr(), Partial: p.Partial, Notes: p.Notes,
		SuggestedTable: p.SuggestedTable, TypeChoices: p.TypeChoices, Error: p.Error.Ptr(),
	}
	for _, s := range p.Sheets {
		out.Sheets = append(out.Sheets, &v1.SheetInfo{Index: toInt32(s.Index), Name: s.Name, Hidden: s.Hidden})
	}
	for _, c := range p.Candidates {
		out.Candidates = append(out.Candidates, &v1.TableCandidate{
			Range: c.Range, HeaderRows: toInt32(c.HeaderRows), DataRows: toInt32(c.DataRows), Notes: c.Notes,
		})
	}
	for _, c := range p.Columns {
		out.Columns = append(out.Columns, &v1.PreviewColumn{
			Key: c.Key, Name: c.Name, Type: c.Type, NonEmpty: c.NonEmpty.Ptr(), Nulls: c.Nulls.Ptr(), Errors: c.Errors.Ptr(),
			Summary: c.Summary.Ptr(), Examples: c.Examples, DetectedType: c.Detected,
		})
	}
	for _, r := range p.Rows {
		cells := make([]*v1.PreviewCell, len(r))
		for i, v := range r {
			cells[i] = &v1.PreviewCell{Value: v.Ptr()}
		}
		out.Rows = append(out.Rows, &v1.PreviewRow{Cells: cells})
	}
	return out
}

func importOptionsToProto(o ingest.Options) *v1.ImportOptions {
	return &v1.ImportOptions{
		Sheet: int32Ptr(o.Sheet), Range: o.Range.Ptr(), HeaderRows: int32Ptr(o.HeaderRows), SkipBlankRows: o.SkipBlankRows.Ptr(),
		StopAfterBlankRows: int32Ptr(o.StopAfterBlankRows), SkipHiddenRows: o.SkipHiddenRows.Ptr(), FillMerged: o.FillMerged.Ptr(),
		Raw: o.Raw.Ptr(), IncludeRowNumber: o.IncludeRowNumber.Ptr(), ExcludeRows: o.ExcludeRows.Ptr(),
		ExcludeCells: o.ExcludeCells.Ptr(), SkipRowsStartingWith: o.SkipRowsStartingWith,
		HasSkipRowsStartingWith: o.SkipRowsStartingWith != nil, SkipRepeatedHeaders: o.SkipRepeatedHeaders.Ptr(),
		SectionRows: o.SectionRows.Ptr(), SkipRows: int32Ptr(o.SkipRows), HasHeader: o.HasHeader.Ptr(), Delimiter: o.Delimiter.Ptr(),
		TypeDetection: o.TypeDetection.Ptr(), Schema: o.Schema.Ptr(),
	}
}

// importOptionsFromProto reads options; a missing message is unset (use the draft's).
func importOptionsFromProto(o *v1.ImportOptions) null.Value[ingest.Options] {
	if o == nil {
		return null.Value[ingest.Options]{}
	}
	out := ingest.Options{
		Sheet: int32Null(o.Sheet), Range: nullString(o.Range), HeaderRows: int32Null(o.HeaderRows),
		SkipBlankRows: nullBool(o.SkipBlankRows), StopAfterBlankRows: int32Null(o.StopAfterBlankRows),
		SkipHiddenRows: nullBool(o.SkipHiddenRows), FillMerged: nullBool(o.FillMerged), Raw: nullBool(o.Raw),
		IncludeRowNumber: nullBool(o.IncludeRowNumber), ExcludeRows: nullString(o.ExcludeRows),
		ExcludeCells: nullString(o.ExcludeCells), SkipRepeatedHeaders: nullBool(o.SkipRepeatedHeaders),
		SectionRows: nullBool(o.SectionRows), SkipRows: int32Null(o.SkipRows), HasHeader: nullBool(o.HasHeader),
		Delimiter: nullString(o.Delimiter), TypeDetection: nullString(o.TypeDetection), Schema: nullString(o.Schema),
	}
	if o.HasSkipRowsStartingWith || len(o.SkipRowsStartingWith) > 0 {
		out.SkipRowsStartingWith = append([]string{}, o.SkipRowsStartingWith...)
	}
	return null.ValueFrom(out)
}

func int32Ptr(n null.Int) *int32 {
	if !n.Valid {
		return nil
	}
	v := toInt32(n.Int64)
	return &v
}

func int32Null(p *int32) null.Int {
	if p == nil {
		return null.Int{}
	}
	return null.IntFrom(int64(*p))
}

// connectionToProto shows a connection's non-secret parameters as text.
func connectionToProto(c entities.Connection) *v1.Connection {
	ps := make(map[string]string, len(c.Params))
	for k, v := range c.Params {
		ps[k] = fmt.Sprint(v)
	}
	return &v1.Connection{Id: c.ID, Name: c.Name, Kind: c.Kind, Params: ps, CreatedAt: ts(c.CreatedAt)}
}
