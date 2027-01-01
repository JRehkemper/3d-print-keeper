// Package search implements model search (roadmap issue 011; ADR 0004):
// the Search interface the web handlers depend on, with a PostgreSQL
// full-text-search implementation behind it. A future semantic-search
// implementation (pgvector/embeddings) slots in behind the same seam
// without touching handlers or schema.
package search

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
)

// Options are the search parameters. Extensible by design: future facets
// (printer, filament, print-time range — issue 014; person — issue 016)
// are new fields here, never a changed interface. Every field is optional;
// an empty field means "no condition", and the conditions combine with
// AND.
type Options struct {
	// Query is the search text, in PostgreSQL's websearch syntax: bare
	// words are ANDed, "quoted phrases" match exactly, "or" unions, and a
	// leading "-" excludes. Empty ⇒ no text condition: every model is a
	// candidate (the documented empty-q behaviour of issue 011).
	Query string
	// Tag narrows to models carrying exactly this tag. Tag names are
	// stored lowercase (issue 009), so this is normalized before the
	// query; empty ⇒ no tag condition.
	Tag string
	// Format narrows to models with at least one file of exactly this
	// format (of any version). Empty ⇒ no format condition.
	Format string
}

// Result is one search hit.
type Result struct {
	// Model is the matched model row, with its version and file counts —
	// the same projection the model pages render.
	Model db.Model
	// Rank is the ts_rank of the model's name+description against the
	// query: higher is a better match, and more matches rank higher (the
	// raw rank counts match positions). It is 0 for models that matched
	// only through version labels/notes or tag names, for facet-only
	// results, and for an empty query — ordering, not display, is the
	// point of v1 (issue 011).
	Rank float64
}

// Search finds models matching Options, ranked best-first. The web
// handlers depend on this interface, not on any particular
// implementation (ADR 0004).
type Search interface {
	// Query returns the matching models, best match first; ties are
	// ordered by name then id. An empty result (not an error) means
	// nothing matched. Errors are wrapped with context; a missing
	// database is an error, "no results" never is.
	Query(ctx context.Context, opts Options) ([]Result, error)
}

// Postgres is the full-text-search implementation of Search (ADR 0004):
// websearch_to_tsquery over the model's name+description, its versions'
// labels/notes, and its tags' names, ranked with ts_rank. The name+
// description surface is served by the expression GIN index of migration
// 0006; the version and tag surfaces are joins walked at query time —
// cheap at personal scale, and the documented upgrade path (a
// trigger-maintained tsvector column) is not built here.
type Postgres struct {
	pool *pgxpool.Pool
}

// NewPostgres returns a *Postgres search implementation backed by pool.
func NewPostgres(pool *pgxpool.Pool) *Postgres {
	return &Postgres{pool: pool}
}

// Postgres implements Search.
var _ Search = (*Postgres)(nil)

// Query implements Search. Every option value reaches PostgreSQL as a
// parameter — never interpolated into the SQL — so a hostile query string
// (issue 011's injection criterion) is inert: websearch_to_tsquery parses
// it as text, and the facets compare against it as text.
func (s *Postgres) Query(ctx context.Context, opts Options) ([]Result, error) {
	q := strings.TrimSpace(opts.Query)
	tag := strings.ToLower(strings.TrimSpace(opts.Tag))
	format := strings.ToLower(strings.TrimSpace(opts.Format))

	// The fragments and their parameters are assembled in a fixed order
	// (query, tag, format), so each placeholder number is known as the
	// fragment is appended. A fragment that is not added means its
	// parameter is never sent — PostgreSQL cannot infer the type of a
	// parameter a statement does not use.
	var conds []string
	args := make([]any, 0, 3)
	rankSelect := ""
	order := "m.name ASC, m.id ASC"

	if q != "" {
		// $1 is the tsquery text; the same parameter serves the three
		// match surfaces below and the rank expression.
		args = append(args, q)
		conds = append(conds, fmt.Sprintf(`(
			to_tsvector('english', m.name || ' ' || coalesce(m.description, ''))
				@@ websearch_to_tsquery('english', $%d)
			OR EXISTS (
				SELECT 1 FROM model_version v
				WHERE v.model_id = m.id
					AND to_tsvector('english', coalesce(v.label, '') || ' ' || coalesce(v.notes, ''))
						@@ websearch_to_tsquery('english', $%d)
			)
			OR EXISTS (
				SELECT 1 FROM model_tag mt JOIN tag t ON t.id = mt.tag_id
				WHERE mt.model_id = m.id
					AND to_tsvector('english', t.name)
						@@ websearch_to_tsquery('english', $%d)
			)
		)`, len(args), len(args), len(args)))
		rankSelect = fmt.Sprintf(`,
	ts_rank(to_tsvector('english', m.name || ' ' || coalesce(m.description, '')),
		websearch_to_tsquery('english', $%d)) AS match_rank`, len(args))
		order = "match_rank DESC, m.name ASC, m.id ASC"
	}
	if tag != "" {
		args = append(args, tag)
		conds = append(conds, fmt.Sprintf(`EXISTS (
			SELECT 1 FROM model_tag mt JOIN tag t ON t.id = mt.tag_id
			WHERE mt.model_id = m.id AND t.name = $%d)`, len(args)))
	}
	if format != "" {
		args = append(args, format)
		conds = append(conds, fmt.Sprintf(`EXISTS (
			SELECT 1 FROM file f JOIN model_version v ON v.id = f.version_id
			WHERE v.model_id = m.id AND f.format = $%d)`, len(args)))
	}

	// The same projection the model pages use (name, description, source,
	// updated_at, version and file counts), plus the rank column when a
	// query was given.
	query := `SELECT m.id, m.name, m.description, m.source_site, m.source_url, m.updated_at,
	(SELECT count(*) FROM model_version mv WHERE mv.model_id = m.id),
	(SELECT count(*) FROM file f JOIN model_version mv ON mv.id = f.version_id WHERE mv.model_id = m.id)` +
		rankSelect + `
	FROM model m`
	if len(conds) > 0 {
		query += `
	WHERE ` + strings.Join(conds, "\nAND ")
	}
	query += `
	ORDER BY ` + order

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("search: query models: %w", err)
	}
	defer rows.Close()

	var results []Result
	for rows.Next() {
		var r Result
		scan := []any{
			&r.Model.ID, &r.Model.Name, &r.Model.Description,
			&r.Model.SourceSite, &r.Model.SourceURL, &r.Model.UpdatedAt,
			&r.Model.VersionCount, &r.Model.FileCount,
		}
		if q != "" {
			scan = append(scan, &r.Rank)
		}
		if err := rows.Scan(scan...); err != nil {
			return nil, fmt.Errorf("search: scan model: %w", err)
		}
		results = append(results, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search: iterate models: %w", err)
	}
	return results, nil
}
