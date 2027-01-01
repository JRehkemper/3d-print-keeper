package db

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jrehkemper/3d-print-keeper/internal/gcode"
)

// This file holds the gcode_profile query layer (issue 013, ADR 0005):
// the metadata a G-code file's header comments expose. Extraction writes
// 'extracted' rows and never touches a 'manual' one — the
// manual-override rule lives in the upsert's ON CONFLICT WHERE clause,
// one statement, not a read-then-write race. Conventions follow
// people.go: context first, wrapped errors, missing rows as wrapped
// pgx.ErrNoRows.

// GcodeProfile is one gcode_profile row: the metadata extracted from (or
// corrected for) a G-code file. A nil pointer marks a NULL column — a
// field the slicer header did not expose and no human has filled in —
// matching gcode.Profile's "zero values mean not exposed". Source is the
// provenance ('extracted' or 'manual'); UpdatedAt is when the row last
// changed.
type GcodeProfile struct {
	FileID           int64
	Slicer           *string
	SlicerVersion    *string
	Printer          *string
	Filament         *string
	NozzleDiameterMM *float64
	LayerHeightMM    *float64
	EstPrintTime     *time.Duration
	FilamentLengthMM *int64
	LayerCount       *int
	Source           string
	UpdatedAt        time.Time
}

// UpsertExtractedProfile stores the profile extracted from fileID's
// G-code (issue 013): it inserts a new row or refreshes the existing
// 'extracted' one, and never touches a 'manual' row (ADR 0005 — once a
// human corrected a field, re-importing must not clobber it). Profile's
// zero values mean "the slicer did not expose this field" and map to
// NULL columns. A missing file is rejected by the foreign key.
func UpsertExtractedProfile(ctx context.Context, pool *pgxpool.Pool, fileID int64, p gcode.Profile) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO gcode_profile (file_id, slicer, slicer_version, printer, filament,
			nozzle_diameter_mm, layer_height_mm, est_print_time, filament_length_mm,
			layer_count, source, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 'extracted', now())
		ON CONFLICT (file_id) DO UPDATE SET
			slicer             = EXCLUDED.slicer,
			slicer_version     = EXCLUDED.slicer_version,
			printer            = EXCLUDED.printer,
			filament           = EXCLUDED.filament,
			nozzle_diameter_mm = EXCLUDED.nozzle_diameter_mm,
			layer_height_mm    = EXCLUDED.layer_height_mm,
			est_print_time     = EXCLUDED.est_print_time,
			filament_length_mm = EXCLUDED.filament_length_mm,
			layer_count        = EXCLUDED.layer_count,
			updated_at         = now()
		WHERE gcode_profile.source = 'extracted'`,
		fileID,
		strOrNull(p.Slicer),
		strOrNull(p.SlicerVersion),
		strOrNull(p.Printer),
		strOrNull(p.Filament),
		floatOrNull(p.NozzleDiameterMM),
		floatOrNull(p.LayerHeightMM),
		durationOrNull(p.EstPrintTime),
		int64OrNull(p.FilamentLengthMM),
		intOrNull(p.LayerCount))
	if err != nil {
		return fmt.Errorf("db: upsert gcode profile for file %d: %w", fileID, err)
	}
	return nil
}

// GetGcodeProfile returns the gcode_profile row of fileID. A file
// without a profile — extraction never ran, or the file is not G-code —
// yields pgx.ErrNoRows (wrapped, as everywhere in this package), which
// callers treat as "nothing to show" rather than a failure.
func GetGcodeProfile(ctx context.Context, pool *pgxpool.Pool, fileID int64) (*GcodeProfile, error) {
	var p GcodeProfile
	err := pool.QueryRow(ctx, `
		SELECT file_id, slicer, slicer_version, printer, filament,
			nozzle_diameter_mm, layer_height_mm, est_print_time,
			filament_length_mm, layer_count, source, updated_at
		FROM gcode_profile WHERE file_id = $1`, fileID).
		Scan(&p.FileID, &p.Slicer, &p.SlicerVersion, &p.Printer, &p.Filament,
			&p.NozzleDiameterMM, &p.LayerHeightMM, &p.EstPrintTime,
			&p.FilamentLengthMM, &p.LayerCount, &p.Source, &p.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("db: get gcode profile for file %d: %w", fileID, err)
	}
	return &p, nil
}

// UpsertManualProfile stores fileID's gcode_profile as a 'manual' row
// (issue 014): it inserts the row when the file has none — the "fill in
// by hand" case — and overwrites every field, and the provenance, when
// one exists. Profile's zero values mean "the form left this field
// empty" and map to NULL columns, like everywhere in this package.
//
// Unlike UpsertExtractedProfile this write always wins: no WHERE clause
// guards the conflict update, because a human's correction is the source
// of truth (ADR 0005) — extraction, meanwhile, never overwrites a manual
// row. A missing file is rejected by the foreign key, as in
// UpsertExtractedProfile.
func UpsertManualProfile(ctx context.Context, pool *pgxpool.Pool, fileID int64, p gcode.Profile) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO gcode_profile (file_id, slicer, slicer_version, printer, filament,
			nozzle_diameter_mm, layer_height_mm, est_print_time, filament_length_mm,
			layer_count, source, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 'manual', now())
		ON CONFLICT (file_id) DO UPDATE SET
			slicer             = EXCLUDED.slicer,
			slicer_version     = EXCLUDED.slicer_version,
			printer            = EXCLUDED.printer,
			filament           = EXCLUDED.filament,
			nozzle_diameter_mm = EXCLUDED.nozzle_diameter_mm,
			layer_height_mm    = EXCLUDED.layer_height_mm,
			est_print_time     = EXCLUDED.est_print_time,
			filament_length_mm = EXCLUDED.filament_length_mm,
			layer_count        = EXCLUDED.layer_count,
			source             = 'manual',
			updated_at         = now()`,
		fileID,
		strOrNull(p.Slicer),
		strOrNull(p.SlicerVersion),
		strOrNull(p.Printer),
		strOrNull(p.Filament),
		floatOrNull(p.NozzleDiameterMM),
		floatOrNull(p.LayerHeightMM),
		durationOrNull(p.EstPrintTime),
		int64OrNull(p.FilamentLengthMM),
		intOrNull(p.LayerCount))
	if err != nil {
		return fmt.Errorf("db: upsert manual gcode profile for file %d: %w", fileID, err)
	}
	return nil
}

// The *OrNull helpers map gcode.Profile's zero values — "the slicer did
// not expose this field" — to NULL columns. Reads go the other way: a
// nil pointer in GcodeProfile is a NULL column.

func strOrNull(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func floatOrNull(f float64) *float64 {
	if f == 0 {
		return nil
	}
	return &f
}

func durationOrNull(d time.Duration) *time.Duration {
	if d == 0 {
		return nil
	}
	return &d
}

func int64OrNull(i int64) *int64 {
	if i == 0 {
		return nil
	}
	return &i
}

func intOrNull(i int) *int {
	if i == 0 {
		return nil
	}
	return &i
}
