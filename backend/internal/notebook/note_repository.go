package notebook

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/jmoiron/sqlx"

	"github.com/at-ishikawa/langner/internal/database"
)

// NoteRepository defines operations for managing notes.
type NoteRepository interface {
	FindAll(ctx context.Context) ([]NoteRecord, error)
	FindByID(ctx context.Context, id int64) (*NoteRecord, error)
	// FindByIDs returns the notes with the given ids (any order, missing ids
	// left out), each with its notebook notes, in one round of queries.
	FindByIDs(ctx context.Context, ids []int64) ([]NoteRecord, error)
	// FindIDsBySenseIDs maps each given sense_id to its DB note id (sense_id is
	// globally unique). Used to stamp quiz cards with their real note id so the
	// submit path can re-resolve them statelessly (no in-memory session store).
	FindIDsBySenseIDs(ctx context.Context, senseIDs []string) (map[string]int64, error)
	BatchCreate(ctx context.Context, notes []*NoteRecord) error
	BatchUpdate(ctx context.Context, notes []*NoteRecord, newNotebookNotes []NotebookNote) error
	Create(ctx context.Context, note *NoteRecord) error
	Delete(ctx context.Context, notebookID string, expression string) error
	// BatchDeleteNotes removes notes whose IDs are in the slice along with
	// every dependent row (notebook_notes, learning_logs, note_origin_parts).
	// Used by the importer's reconcile pass.
	BatchDeleteNotes(ctx context.Context, ids []int64) error
	// BatchDeleteNotebookNotes removes specific notebook_notes rows.
	BatchDeleteNotebookNotes(ctx context.Context, ids []int64) error
}

// Explicit column lists for every user-data read scan, matching each
// struct's db-tagged fields. A plain SELECT * is NOT resilient to real-DB
// schema drift: sqlx is strict, so a column with no destination field (e.g.
// a leftover part_of_speech from the abandoned homograph approach on a user's
// notes table) crashes the scan. Naming the columns means unknown/extra
// columns are simply not fetched — the user's data is untouched. "usage" and
// "group" are reserved words, so they are quoted.
const noteColumns = `id, sense_id, "usage", entry, meaning, level, dictionary_number, concept_key, created_at, updated_at, skipped_at`
const noteImageColumns = `id, note_id, url, sort_order, created_at, updated_at`
const noteReferenceColumns = `id, note_id, link, description, sort_order, created_at, updated_at`
const notebookNoteColumns = `id, note_id, notebook_type, notebook_id, "group", subgroup, created_at, updated_at`

// DBNoteRepository implements NoteRepository using PostgreSQL.
type DBNoteRepository struct {
	db *sqlx.DB
}

// NewDBNoteRepository creates a new DBNoteRepository.
func NewDBNoteRepository(db *sqlx.DB) *DBNoteRepository {
	return &DBNoteRepository{db: db}
}

// FindAll returns all notes with their images, references, and notebook notes.
func (r *DBNoteRepository) FindAll(ctx context.Context) ([]NoteRecord, error) {
	var notes []NoteRecord
	if err := r.db.SelectContext(ctx, &notes, "SELECT "+noteColumns+" FROM notes ORDER BY id"); err != nil {
		return nil, fmt.Errorf("load all notes: %w", err)
	}
	if err := r.loadRelations(ctx, notes, true); err != nil {
		return nil, err
	}
	return notes, nil
}

// CountNotebookNotes returns how many notebook_notes rows link to notebookID.
// It is the cheap "is this notebook synced?" probe the notes-ensure path
// uses to skip the full note load when the DB already has every YAML note (see
// datasync.Importer.EnsureNotesForNotebook). Not part of the NoteRepository
// interface — it's an optional capability the ensure step type-asserts for.
func (r *DBNoteRepository) CountNotebookNotes(ctx context.Context, notebookID string) (int, error) {
	var n int
	if err := r.db.GetContext(ctx, &n, `SELECT count(*) FROM notebook_notes WHERE notebook_id = $1`, notebookID); err != nil {
		return 0, fmt.Errorf("count notebook_notes for %q: %w", notebookID, err)
	}
	return n, nil
}

// FindByNotebooks returns the notes linked to ANY of notebookIDs, each with ALL
// its notebook_notes links (so a note shared across notebooks still attributes
// its logs correctly). It is the scoped counterpart to FindAll used by
// HistoryStore.LoadForNotebooks so a per-notebook read doesn't pull every note.
// It reads only what the history reconstruction uses: a note's id, usage and
// entry, and each link's notebook, type, group and subgroup. Every other field
// is left zero, and note_images / note_references are not loaded. Id-less
// legacy "orphan" notes are NOT included here — the store fetches just the ones
// an origin actually needs via FindOrphanNotesByUsage. Empty notebookIDs
// returns nil.
func (r *DBNoteRepository) FindByNotebooks(ctx context.Context, notebookIDs []string) ([]NoteRecord, error) {
	if len(notebookIDs) == 0 {
		return nil, nil
	}
	const linked = `SELECT note_id FROM notebook_notes WHERE notebook_id = ANY($1)`
	var notes []NoteRecord
	if err := r.db.SelectContext(ctx, &notes,
		`SELECT id, "usage", entry FROM notes WHERE id IN (`+linked+`) ORDER BY id`, notebookIDs); err != nil {
		return nil, fmt.Errorf("load notes by notebooks: %w", err)
	}
	var links []NotebookNote
	if err := r.db.SelectContext(ctx, &links,
		`SELECT note_id, notebook_type, notebook_id, "group", subgroup FROM notebook_notes
		 WHERE note_id IN (`+linked+`) ORDER BY id`, notebookIDs); err != nil {
		return nil, fmt.Errorf("load notebook notes by notebooks: %w", err)
	}
	byID := make(map[int64]*NoteRecord, len(notes))
	for i := range notes {
		byID[notes[i].ID] = &notes[i]
	}
	for _, nn := range links {
		if n := byID[nn.NoteID]; n != nil {
			n.NotebookNotes = append(n.NotebookNotes, nn)
		}
	}
	return notes, nil
}

// FindIDsBySenseIDs returns a sense_id → note id map for the given sense_ids
// (sense_id is globally unique, see notes_sense_id_key). Missing/empty sense_ids
// are simply absent from the result.
func (r *DBNoteRepository) FindIDsBySenseIDs(ctx context.Context, senseIDs []string) (map[string]int64, error) {
	result := make(map[string]int64, len(senseIDs))
	if len(senseIDs) == 0 {
		return result, nil
	}
	query, args, err := sqlx.In(`SELECT id, sense_id FROM notes WHERE sense_id IN (?)`, senseIDs)
	if err != nil {
		return nil, fmt.Errorf("build ids-by-sense_ids query: %w", err)
	}
	rows := []struct {
		ID      int64  `db:"id"`
		SenseID string `db:"sense_id"`
	}{}
	if err := r.db.SelectContext(ctx, &rows, r.db.Rebind(query), args...); err != nil {
		return nil, fmt.Errorf("load ids by sense_ids: %w", err)
	}
	for _, row := range rows {
		result[row.SenseID] = row.ID
	}
	return result, nil
}

// FindOrphanNotesByUsage returns the id-less legacy "orphan" notes (no
// notebook_notes link) whose usage matches one of the given origin names. These
// synthetic notes carry origin logs the old importer stashed under a note keyed
// by the origin NAME; the history reconstruction re-attaches them to the
// matching origin. Scoping by usage means a per-notebook read fetches only the
// orphans its origins need, not every orphan in the DB. Matching is
// case-insensitive and trims whitespace, mirroring mergeOriginHistories. Empty
// usages returns nil. note_images / note_references are not loaded (history
// path).
func (r *DBNoteRepository) FindOrphanNotesByUsage(ctx context.Context, usages []string) ([]NoteRecord, error) {
	if len(usages) == 0 {
		return nil, nil
	}
	norm := make([]string, len(usages))
	for i, u := range usages {
		norm[i] = strings.ToLower(strings.TrimSpace(u))
	}
	query, args, err := sqlx.In(
		`SELECT `+noteColumns+` FROM notes
		 WHERE id NOT IN (SELECT note_id FROM notebook_notes)
		   AND LOWER(TRIM("usage")) IN (?)
		 ORDER BY id`,
		norm,
	)
	if err != nil {
		return nil, fmt.Errorf("build orphan-notes-by-usage query: %w", err)
	}
	var notes []NoteRecord
	if err := r.db.SelectContext(ctx, &notes, r.db.Rebind(query), args...); err != nil {
		return nil, fmt.Errorf("load orphan notes by usage: %w", err)
	}
	if err := r.loadRelations(ctx, notes, false); err != nil {
		return nil, err
	}
	return notes, nil
}

// FindByIDs returns the notes with the given ids, each with its notebook_notes
// links. The scoped counterpart to FindAll used by HistoryStore.LoadForDateRange
// to fetch just the notes referenced by an in-range set of logs. note_images /
// note_references are NOT loaded (the history reconstruction never reads them).
// Empty ids returns nil.
func (r *DBNoteRepository) FindByIDs(ctx context.Context, ids []int64) ([]NoteRecord, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	query, args, err := sqlx.In(`SELECT `+noteColumns+` FROM notes WHERE id IN (?) ORDER BY id`, ids)
	if err != nil {
		return nil, fmt.Errorf("build notes-by-ids query: %w", err)
	}
	var notes []NoteRecord
	if err := r.db.SelectContext(ctx, &notes, r.db.Rebind(query), args...); err != nil {
		return nil, fmt.Errorf("load notes by ids: %w", err)
	}
	if err := r.loadRelations(ctx, notes, false); err != nil {
		return nil, err
	}
	return notes, nil
}

// FindByID returns a single note by ID with its notebook notes.
func (r *DBNoteRepository) FindByID(ctx context.Context, id int64) (*NoteRecord, error) {
	var note NoteRecord
	if err := r.db.GetContext(ctx, &note, `SELECT `+noteColumns+` FROM notes WHERE id = $1`, id); err != nil {
		return nil, fmt.Errorf("find note by id %d: %w", id, err)
	}
	notes := []NoteRecord{note}
	if err := r.loadRelations(ctx, notes, true); err != nil {
		return nil, err
	}
	return &notes[0], nil
}

// BatchCreate inserts multiple notes with their images, references, and notebook notes in a single transaction.
func (r *DBNoteRepository) BatchCreate(ctx context.Context, notes []*NoteRecord) error {
	if len(notes) == 0 {
		return nil
	}

	return database.RunInTx(ctx, r.db, func(ctx context.Context, tx *sqlx.Tx) error {
		// Insert notes one at a time so each auto-generated ID can be captured.
		// insertNoteReturningID is idempotent against the DB's partial uniques
		// (find-or-create), so a sense_id (or id-less spelling) that another
		// import pass already inserted resolves to the EXISTING row's id instead
		// of a duplicate-key crash.
		for _, n := range notes {
			if err := insertNoteReturningID(ctx, tx, n); err != nil {
				return fmt.Errorf("insert note: %w", err)
			}
		}

		// Collect all images
		var imgArgs []interface{}
		var imgCount int
		for _, n := range notes {
			for i := range n.Images {
				n.Images[i].NoteID = n.ID
				imgArgs = append(imgArgs, n.Images[i].NoteID, n.Images[i].URL, n.Images[i].SortOrder)
				imgCount++
			}
		}
		if imgCount > 0 {
			q := database.BuildMultiRowInsert("note_images", []string{"note_id", "url", "sort_order"}, imgCount)
			if _, err := tx.ExecContext(ctx, q, imgArgs...); err != nil {
				return fmt.Errorf("insert note images: %w", err)
			}
		}

		// Collect all references
		var refArgs []interface{}
		var refCount int
		for _, n := range notes {
			for i := range n.References {
				n.References[i].NoteID = n.ID
				refArgs = append(refArgs, n.References[i].NoteID, n.References[i].Link, n.References[i].Description, n.References[i].SortOrder)
				refCount++
			}
		}
		if refCount > 0 {
			q := database.BuildMultiRowInsert("note_references", []string{"note_id", "link", "description", "sort_order"}, refCount)
			if _, err := tx.ExecContext(ctx, q, refArgs...); err != nil {
				return fmt.Errorf("insert note references: %w", err)
			}
		}

		// Collect all notebook_notes
		var nnArgs []interface{}
		var nnCount int
		for _, n := range notes {
			for i := range n.NotebookNotes {
				n.NotebookNotes[i].NoteID = n.ID
				nn := n.NotebookNotes[i]
				nnArgs = append(nnArgs, nn.NoteID, nn.NotebookType, nn.NotebookID, nn.Group, nn.Subgroup)
				nnCount++
			}
		}
		if nnCount > 0 {
			q := database.BuildMultiRowInsert("notebook_notes", []string{"note_id", "notebook_type", "notebook_id", `"group"`, "subgroup"}, nnCount) +
				` ON CONFLICT (note_id, notebook_type, notebook_id, "group", subgroup) DO NOTHING`
			if _, err := tx.ExecContext(ctx, q, nnArgs...); err != nil {
				return fmt.Errorf("insert notebook notes: %w", err)
			}
		}

		return nil
	})
}

// insertNoteReturningID find-or-creates a note keyed by the DB's partial
// uniques and returns its id. An id-bearing note conflicts on sense_id
// (notes_sense_id_key WHERE sense_id <> ”); an id-less note conflicts on
// (usage, entry) (notes_usage_entry_legacy_key WHERE sense_id = ”). The
// conflict predicate repeats the index's WHERE clause so Postgres infers the
// partial index.
//
// It uses ON CONFLICT DO NOTHING (not DO UPDATE): a note-identity insert must
// never mutate an existing note's columns, and -- critically -- DO UPDATE takes
// a row-level WRITE lock even on a no-op self-assignment, which deadlocks
// (40P01) when two transactions touch the notes unique indexes concurrently
// (e.g. cross-package integration tests sharing one Postgres). DO NOTHING takes
// no such lock, and returns no row on conflict, so on sql.ErrNoRows we SELECT
// the pre-existing row's id. Mirrors the intent of ensureNoteExists.
func insertNoteReturningID(ctx context.Context, tx *sqlx.Tx, n *NoteRecord) error {
	if n.SenseID != "" {
		err := tx.GetContext(ctx, &n.ID,
			`INSERT INTO notes ("usage", entry, meaning, level, dictionary_number, concept_key, sense_id)
			 VALUES ($1, $2, $3, $4, $5, $6, $7)
			 ON CONFLICT (sense_id) WHERE sense_id <> '' DO NOTHING
			 RETURNING id`,
			n.Usage, n.Entry, n.Meaning, n.Level, n.DictionaryNumber, n.ConceptKey, n.SenseID)
		if errors.Is(err, sql.ErrNoRows) {
			return tx.GetContext(ctx, &n.ID, `SELECT id FROM notes WHERE sense_id = $1`, n.SenseID)
		}
		return err
	}
	err := tx.GetContext(ctx, &n.ID,
		`INSERT INTO notes ("usage", entry, meaning, level, dictionary_number, concept_key, sense_id)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)
		 ON CONFLICT ("usage", entry) WHERE sense_id = '' DO NOTHING
		 RETURNING id`,
		n.Usage, n.Entry, n.Meaning, n.Level, n.DictionaryNumber, n.ConceptKey, n.SenseID)
	if errors.Is(err, sql.ErrNoRows) {
		return tx.GetContext(ctx, &n.ID,
			`SELECT id FROM notes WHERE "usage" = $1 AND entry = $2 AND sense_id = ''`, n.Usage, n.Entry)
	}
	return err
}

// Create inserts a single note with its notebook_notes in a transaction.
func (r *DBNoteRepository) Create(ctx context.Context, note *NoteRecord) error {
	return database.RunInTx(ctx, r.db, func(ctx context.Context, tx *sqlx.Tx) error {
		if err := insertNoteReturningID(ctx, tx, note); err != nil {
			return fmt.Errorf("insert note: %w", err)
		}

		for _, nn := range note.NotebookNotes {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO notebook_notes (note_id, notebook_type, notebook_id, "group", subgroup) VALUES ($1, $2, $3, $4, $5)
				 ON CONFLICT (note_id, notebook_type, notebook_id, "group", subgroup) DO NOTHING`,
				note.ID, nn.NotebookType, nn.NotebookID, nn.Group, nn.Subgroup); err != nil {
				return fmt.Errorf("insert notebook note: %w", err)
			}
		}
		return nil
	})
}

// Delete removes the notebook_notes link for the given notebook and expression.
// If the note has no remaining notebook_notes links, the note itself and its
// related images, references, and learning_logs are also deleted.
func (r *DBNoteRepository) Delete(ctx context.Context, notebookID string, expression string) error {
	return database.RunInTx(ctx, r.db, func(ctx context.Context, tx *sqlx.Tx) error {
		// Find note IDs linked to this notebook with matching expression
		var noteIDs []int64
		query := `SELECT n.id FROM notes n
			JOIN notebook_notes nn ON n.id = nn.note_id
			WHERE nn.notebook_id = $1 AND LOWER(n."usage") = LOWER($2)`
		if err := tx.SelectContext(ctx, &noteIDs, query, notebookID, expression); err != nil {
			return fmt.Errorf("find notes to delete: %w", err)
		}
		if len(noteIDs) == 0 {
			return nil
		}

		for _, noteID := range noteIDs {
			// Remove the specific notebook_notes link for this notebook
			if _, err := tx.ExecContext(ctx, `DELETE FROM notebook_notes WHERE note_id = $1 AND notebook_id = $2`, noteID, notebookID); err != nil {
				return fmt.Errorf("delete notebook note link: %w", err)
			}

			// Check if the note still has any remaining notebook_notes links
			var remaining int
			if err := tx.GetContext(ctx, &remaining, `SELECT COUNT(*) FROM notebook_notes WHERE note_id = $1`, noteID); err != nil {
				return fmt.Errorf("count remaining notebook notes: %w", err)
			}
			if remaining > 0 {
				continue
			}

			// No remaining links — delete the note and all related data
			if _, err := tx.ExecContext(ctx, `DELETE FROM learning_logs WHERE note_id = $1`, noteID); err != nil {
				return fmt.Errorf("delete learning logs: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM note_images WHERE note_id = $1`, noteID); err != nil {
				return fmt.Errorf("delete note images: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM note_references WHERE note_id = $1`, noteID); err != nil {
				return fmt.Errorf("delete note references: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM notes WHERE id = $1`, noteID); err != nil {
				return fmt.Errorf("delete note: %w", err)
			}
		}
		return nil
	})
}

// BatchUpdate updates note fields and inserts new notebook_note links in a single transaction.
func (r *DBNoteRepository) BatchUpdate(ctx context.Context, notes []*NoteRecord, newNotebookNotes []NotebookNote) error {
	if len(notes) == 0 && len(newNotebookNotes) == 0 {
		return nil
	}

	return database.RunInTx(ctx, r.db, func(ctx context.Context, tx *sqlx.Tx) error {
		for _, n := range notes {
			_, err := tx.ExecContext(ctx,
				`UPDATE notes SET "usage" = $1, entry = $2, meaning = $3, level = $4, dictionary_number = $5, concept_key = $6, sense_id = $7 WHERE id = $8`,
				n.Usage, n.Entry, n.Meaning, n.Level, n.DictionaryNumber, n.ConceptKey, n.SenseID, n.ID)
			if err != nil {
				return fmt.Errorf("update note: %w", err)
			}
		}

		if len(newNotebookNotes) > 0 {
			var nnArgs []interface{}
			for _, nn := range newNotebookNotes {
				nnArgs = append(nnArgs, nn.NoteID, nn.NotebookType, nn.NotebookID, nn.Group, nn.Subgroup)
			}
			q := database.BuildMultiRowInsert("notebook_notes", []string{"note_id", "notebook_type", "notebook_id", `"group"`, "subgroup"}, len(newNotebookNotes))
			if _, err := tx.ExecContext(ctx, q, nnArgs...); err != nil {
				return fmt.Errorf("insert notebook notes: %w", err)
			}
		}

		return nil
	})
}

// loadRelations attaches each note's related rows. notebook_notes links are
// ALWAYS loaded (the history reconstruction buckets logs per notebook/scene by
// them). note_images / note_references are loaded only when includeMedia is
// true: the history read paths (FindByNotebooks / FindByIDs) never read those
// fields, so shipping every image URL and reference blob on a per-notebook quiz
// load or an analytics read was pure egress waste. The full-fidelity callers
// (FindAll for export/import, single-note FindByID) pass true.
func (r *DBNoteRepository) loadRelations(ctx context.Context, notes []NoteRecord, includeMedia bool) error {
	if len(notes) == 0 {
		return nil
	}

	noteIDs := make([]int64, len(notes))
	noteMap := make(map[int64]*NoteRecord, len(notes))
	for i := range notes {
		noteIDs[i] = notes[i].ID
		noteMap[notes[i].ID] = &notes[i]
	}

	if includeMedia {
		query, args, err := sqlx.In("SELECT "+noteImageColumns+" FROM note_images WHERE note_id IN (?) ORDER BY sort_order", noteIDs)
		if err != nil {
			return fmt.Errorf("build note images query: %w", err)
		}
		var images []NoteImage
		if err := r.db.SelectContext(ctx, &images, r.db.Rebind(query), args...); err != nil {
			return fmt.Errorf("load note images: %w", err)
		}
		for _, img := range images {
			n := noteMap[img.NoteID]
			n.Images = append(n.Images, img)
		}

		query, args, err = sqlx.In("SELECT "+noteReferenceColumns+" FROM note_references WHERE note_id IN (?) ORDER BY sort_order", noteIDs)
		if err != nil {
			return fmt.Errorf("build note references query: %w", err)
		}
		var refs []NoteReference
		if err := r.db.SelectContext(ctx, &refs, r.db.Rebind(query), args...); err != nil {
			return fmt.Errorf("load note references: %w", err)
		}
		for _, ref := range refs {
			n := noteMap[ref.NoteID]
			n.References = append(n.References, ref)
		}
	}

	query, args, err := sqlx.In("SELECT "+notebookNoteColumns+" FROM notebook_notes WHERE note_id IN (?) ORDER BY id", noteIDs)
	if err != nil {
		return fmt.Errorf("build notebook notes query: %w", err)
	}
	var nns []NotebookNote
	if err := r.db.SelectContext(ctx, &nns, r.db.Rebind(query), args...); err != nil {
		return fmt.Errorf("load notebook notes: %w", err)
	}
	for _, nn := range nns {
		n := noteMap[nn.NoteID]
		n.NotebookNotes = append(n.NotebookNotes, nn)
	}

	return nil
}

// BatchDeleteNotes removes the given notes along with every dependent row
// in note_origin_parts, learning_logs, note_images, note_references, and
// notebook_notes. Used by the importer's reconcile pass to drop DB-only
// notes that no longer have a counterpart in the YAML source of truth.
func (r *DBNoteRepository) BatchDeleteNotes(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	const chunkSize = 5000
	return database.RunInTx(ctx, r.db, func(ctx context.Context, tx *sqlx.Tx) error {
		for i := 0; i < len(ids); i += chunkSize {
			end := i + chunkSize
			if end > len(ids) {
				end = len(ids)
			}
			chunk := ids[i:end]
			tables := []string{
				"note_origin_parts",
				"learning_logs",
				"note_images",
				"note_references",
				"notebook_notes",
				"notes",
			}
			for _, t := range tables {
				column := "note_id"
				if t == "notes" {
					column = "id"
				}
				query, args, err := sqlx.In("DELETE FROM "+t+" WHERE "+column+" IN (?)", chunk)
				if err != nil {
					return fmt.Errorf("build delete query for %s: %w", t, err)
				}
				if _, err := tx.ExecContext(ctx, tx.Rebind(query), args...); err != nil {
					return fmt.Errorf("delete from %s: %w", t, err)
				}
			}
		}
		return nil
	})
}

// BatchDeleteNotebookNotes removes the specified notebook_notes rows.
// Used by the reconcile pass when a note still exists in YAML but its
// presence in a particular notebook does not.
func (r *DBNoteRepository) BatchDeleteNotebookNotes(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	const chunkSize = 5000
	return database.RunInTx(ctx, r.db, func(ctx context.Context, tx *sqlx.Tx) error {
		for i := 0; i < len(ids); i += chunkSize {
			end := i + chunkSize
			if end > len(ids) {
				end = len(ids)
			}
			chunk := ids[i:end]
			query, args, err := sqlx.In("DELETE FROM notebook_notes WHERE id IN (?)", chunk)
			if err != nil {
				return fmt.Errorf("build delete query: %w", err)
			}
			if _, err := tx.ExecContext(ctx, tx.Rebind(query), args...); err != nil {
				return fmt.Errorf("delete notebook_notes: %w", err)
			}
		}
		return nil
	})
}
