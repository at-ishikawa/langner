package notebook

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jmoiron/sqlx"

	"github.com/at-ishikawa/langner/internal/database"
)

// NotebookFile is one YAML file of a notebook bundle as pushed or read from
// disk. Path is relative to the family's index.yml (e.g. "index.yml",
// "cards.yml"); Family is the family folder the file belongs under — one
// composite notebook id carries files under several families.
type NotebookFile struct {
	NotebookID string
	Family     string
	Path       string
	Content    []byte
}

// UserNotebook is a row of the notebooks registry: a notebook's owner,
// visibility, provenance and display metadata.
type UserNotebook struct {
	NotebookID  string `db:"notebook_id"`
	OwnerUserID *int64 `db:"owner_user_id"`
	Visibility  string `db:"visibility"`
	// Source is 'user' (CLI push) or 'shipped' (catalog imported id-for-id).
	// PushBundle preserves it on update so re-pushing a shipped notebook
	// doesn't silently reclassify it. Empty defaults to 'user'.
	Source      string `db:"source"`
	Kind        string `db:"kind"`
	DisplayName string `db:"display_name"`
	ContentHash string `db:"content_hash"`
	// ByteSize is the size of the bundle as pushed.
	ByteSize  int   `db:"byte_size"`
	UpdatedAt int64 `db:"updated_at_unix"`
}

// HashBundle returns the sha256 of a bundle's files, order-independent (each
// file's family + path + bytes folded into a sorted digest) so the same bundle
// hashes the same regardless of upload order. Family is part of the key so a
// composite notebook (same path under two families) hashes distinctly. Used for
// content_hash on the notebooks row.
func HashBundle(files []NotebookFile) string {
	type ph struct{ key, hash string }
	phs := make([]ph, 0, len(files))
	for _, f := range files {
		sum := sha256.Sum256(f.Content)
		phs = append(phs, ph{f.Family + "/" + f.Path, hex.EncodeToString(sum[:])})
	}
	sort.Slice(phs, func(i, j int) bool { return phs[i].key < phs[j].key })
	h := sha256.New()
	for _, p := range phs {
		h.Write([]byte(p.key))
		h.Write([]byte{0})
		h.Write([]byte(p.hash))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// contentFormatVersion names what the content builder stores. Bump it when the
// parser starts storing something it used to drop (2: sources and licenses), so
// content built by an older server no longer counts as current: its next push
// or import rebuilds it even when the files are unchanged.
const contentFormatVersion = "2"

// BuiltHash is the content_built_hash of content built from the bundle with
// hash bundleHash at the current contentFormatVersion.
func BuiltHash(bundleHash string) string {
	sum := sha256.Sum256([]byte(bundleHash + "\x00" + contentFormatVersion))
	return hex.EncodeToString(sum[:])
}

// BundleBytes is the total size of a bundle's files.
func BundleBytes(files []NotebookFile) int {
	n := 0
	for _, f := range files {
		n += len(f.Content)
	}
	return n
}

// NotebookStore stores whole notebooks: the notebooks registry row (owner,
// visibility, kind, name, hash) and the notebook's content rows, written in one
// transaction so a notebook is never half-stored.
type NotebookStore struct {
	db      *sqlx.DB
	content *ContentRepository
}

// NewNotebookStore constructs the store.
func NewNotebookStore(db *sqlx.DB) *NotebookStore {
	return &NotebookStore{db: db, content: NewContentRepository(db)}
}

// PushBundle stores a learner's pushed notebook: it upserts the registry row
// (owner + visibility + source + kind + display_name + content_hash + size),
// replaces the notebook's content, and removes the word links the new content
// no longer has (see pruneContentLinks), all in one transaction. It returns
// the words whose links were removed.
func (r *NotebookStore) PushBundle(ctx context.Context, nb UserNotebook, content NotebookContent) ([]string, error) {
	source := strings.TrimSpace(nb.Source)
	if source == "" {
		source = "user"
	}
	var removed []string
	err := database.RunInTx(ctx, r.db, func(ctx context.Context, tx *sqlx.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO notebooks (notebook_id, owner_user_id, visibility, source, kind, display_name, content_hash, content_built_hash, content_bytes)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $9, $8)
			 ON CONFLICT (notebook_id) DO UPDATE SET
			   owner_user_id      = EXCLUDED.owner_user_id,
			   visibility         = EXCLUDED.visibility,
			   source             = EXCLUDED.source,
			   kind               = EXCLUDED.kind,
			   display_name       = EXCLUDED.display_name,
			   content_hash       = EXCLUDED.content_hash,
			   content_built_hash = EXCLUDED.content_built_hash,
			   content_bytes      = EXCLUDED.content_bytes`,
			nb.NotebookID, nb.OwnerUserID, nb.Visibility, source, nb.Kind, nb.DisplayName, nb.ContentHash, nb.ByteSize, BuiltHash(nb.ContentHash),
		); err != nil {
			return fmt.Errorf("upsert notebooks row: %w", err)
		}
		if err := r.content.Store(ctx, tx, content); err != nil {
			return err
		}
		var err error
		removed, err = pruneContentLinks(ctx, tx, content)
		return err
	})
	if err != nil {
		return nil, err
	}
	return removed, nil
}

// PruneContentLinks removes the word links a notebook's content no longer has
// (see pruneContentLinks) without rewriting the content. A push whose bundle
// is already stored runs it, so links left by an earlier push are repaired
// while the content rows stay untouched. Returns the words whose links were
// removed.
func (r *NotebookStore) PruneContentLinks(ctx context.Context, content NotebookContent) ([]string, error) {
	var removed []string
	err := database.RunInTx(ctx, r.db, func(ctx context.Context, tx *sqlx.Tx) error {
		var err error
		removed, err = pruneContentLinks(ctx, tx, content)
		return err
	})
	if err != nil {
		return nil, err
	}
	return removed, nil
}

// pruneContentLinks deletes the notebook_notes links of content.ID that
// content import made for words no longer in the content, and returns those
// words. Content import (datasync.EnsureContentNotes) links every word the
// notebook's content declares, as notebook_type story, book (definitions and
// book scenes) or flashcard, and only ever adds; without this a push that
// drops or swaps words would leave their links behind.
//
// Only links are deleted, never notes or learning_logs, so a word shared with
// another notebook keeps its history there. A word a learner saved from the
// book reader is also linked as notebook_type book; it always has a
// user_notebook_definitions row for the notebook (RegisterDefinition writes
// both), which is how its link is told apart from an import link and kept.
func pruneContentLinks(ctx context.Context, tx *sqlx.Tx, content NotebookContent) ([]string, error) {
	want, err := contentNoteIdentities(ctx, content)
	if err != nil {
		return nil, err
	}
	var links []struct {
		ID      int64  `db:"id"`
		SenseID string `db:"sense_id"`
		Usage   string `db:"usage"`
		Entry   string `db:"entry"`
	}
	if err := tx.SelectContext(ctx, &links,
		`SELECT nn.id, COALESCE(n.sense_id, '') AS sense_id, n."usage", n.entry
		 FROM notebook_notes nn JOIN notes n ON n.id = nn.note_id
		 WHERE nn.notebook_id = $1
		   AND nn.notebook_type IN ('story', 'book', 'flashcard')
		   AND NOT EXISTS (SELECT 1 FROM user_notebook_definitions u
		                   WHERE u.notebook_id = nn.notebook_id AND u.note_id = nn.note_id)
		 ORDER BY nn.id`, content.ID); err != nil {
		return nil, fmt.Errorf("load word links of %s: %w", content.ID, err)
	}
	var stale []int64
	var removed []string
	seen := make(map[string]bool)
	for _, l := range links {
		if want[NewNoteIdentity(l.SenseID, l.Usage, l.Entry)] {
			continue
		}
		stale = append(stale, l.ID)
		if !seen[l.Usage] {
			seen[l.Usage] = true
			removed = append(removed, l.Usage)
		}
	}
	if len(stale) == 0 {
		return nil, nil
	}
	query, args, err := sqlx.In(`DELETE FROM notebook_notes WHERE id IN (?)`, stale)
	if err != nil {
		return nil, fmt.Errorf("build delete of word links: %w", err)
	}
	if _, err := tx.ExecContext(ctx, tx.Rebind(query), args...); err != nil {
		return nil, fmt.Errorf("delete stale word links of %s: %w", content.ID, err)
	}
	return removed, nil
}

// contentNoteIdentities returns the words a notebook's content links, read
// the way content import reads them (YAMLNoteRepository over the content).
func contentNoteIdentities(ctx context.Context, content NotebookContent) (map[NoteIdentity]bool, error) {
	reader, err := NewContentReader(ctx, NewMemoryContent([]NotebookContent{content}), nil)
	if err != nil {
		return nil, fmt.Errorf("read content of %s: %w", content.ID, err)
	}
	records, err := NewYAMLNoteRepository(reader).FindAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("read words of %s: %w", content.ID, err)
	}
	want := make(map[NoteIdentity]bool, len(records))
	for _, rec := range records {
		want[NewNoteIdentity(rec.SenseID, rec.Usage, rec.Entry)] = true
	}
	return want, nil
}

// ImportShippedBundle stores a catalog notebook under its EXISTING id so
// learning histories keyed by that id survive. It upserts the registry row with
// source='shipped' and the given kind/display_name/content_hash, but PRESERVES
// any existing owner_user_id/visibility (a prior `set-owner` is never
// clobbered); a new row is public. The content is replaced wholesale, so the
// caller passes every family of the notebook at once.
func (r *NotebookStore) ImportShippedBundle(ctx context.Context, kind, displayName, contentHash string, contentBytes int, content NotebookContent) error {
	return database.RunInTx(ctx, r.db, func(ctx context.Context, tx *sqlx.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO notebooks (notebook_id, owner_user_id, visibility, source, kind, display_name, content_hash, content_built_hash, content_bytes)
			 VALUES ($1, NULL, 'public', 'shipped', $2, $3, $4, $6, $5)
			 ON CONFLICT (notebook_id) DO UPDATE SET
			   source             = 'shipped',
			   kind               = EXCLUDED.kind,
			   display_name       = EXCLUDED.display_name,
			   content_hash       = EXCLUDED.content_hash,
			   content_built_hash = EXCLUDED.content_built_hash,
			   content_bytes      = EXCLUDED.content_bytes`,
			content.ID, kind, displayName, contentHash, contentBytes, BuiltHash(contentHash),
		); err != nil {
			return fmt.Errorf("upsert shipped notebooks row: %w", err)
		}
		return r.content.Store(ctx, tx, content)
	})
}

// ImportLibraryBook stores a shared book (source='library': one public copy,
// no owner) and adds it to userID's library in the same transaction. The
// content is replaced wholesale.
func (r *NotebookStore) ImportLibraryBook(ctx context.Context, userID int64, displayName, contentHash string, contentBytes int, content NotebookContent) error {
	return database.RunInTx(ctx, r.db, func(ctx context.Context, tx *sqlx.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO notebooks (notebook_id, owner_user_id, visibility, source, kind, display_name, content_hash, content_built_hash, content_bytes)
			 VALUES ($1, NULL, 'public', 'library', 'book', $2, $3, $5, $4)
			 ON CONFLICT (notebook_id) DO UPDATE SET
			   source             = 'library',
			   kind               = EXCLUDED.kind,
			   display_name       = EXCLUDED.display_name,
			   content_hash       = EXCLUDED.content_hash,
			   content_built_hash = EXCLUDED.content_built_hash,
			   content_bytes      = EXCLUDED.content_bytes`,
			content.ID, displayName, contentHash, contentBytes, BuiltHash(contentHash),
		); err != nil {
			return fmt.Errorf("upsert library notebooks row: %w", err)
		}
		if err := r.content.Store(ctx, tx, content); err != nil {
			return err
		}
		return addToLibrary(ctx, tx, userID, content.ID)
	})
}

// AddToLibrary adds an already stored shared book to userID's library. It
// returns false, and adds nothing, when no library book with that id exists.
func (r *NotebookStore) AddToLibrary(ctx context.Context, userID int64, notebookID string) (bool, error) {
	added := false
	err := database.RunInTx(ctx, r.db, func(ctx context.Context, tx *sqlx.Tx) error {
		var n int
		if err := tx.GetContext(ctx, &n,
			`SELECT count(*) FROM notebooks n WHERE n.notebook_id = $1 AND n.source = 'library'
			   AND EXISTS (SELECT 1 FROM content_indexes i WHERE i.notebook_id = n.notebook_id)`, notebookID); err != nil {
			return fmt.Errorf("find library book %s: %w", notebookID, err)
		}
		if n == 0 {
			return nil
		}
		added = true
		return addToLibrary(ctx, tx, userID, notebookID)
	})
	return added, err
}

func addToLibrary(ctx context.Context, tx *sqlx.Tx, userID int64, notebookID string) error {
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO user_library (user_id, notebook_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
		userID, notebookID); err != nil {
		return fmt.Errorf("add %s to library: %w", notebookID, err)
	}
	return nil
}

// ContentCurrent reports whether a notebook is stored at bundle hash `hash`
// with content rows built from that same hash by the current content builder
// (see BuiltHash), i.e. importing the bundle again would change nothing.
func (r *NotebookStore) ContentCurrent(ctx context.Context, notebookID, hash string) (bool, error) {
	var current bool
	err := r.db.GetContext(ctx, &current,
		`SELECT COALESCE(n.content_hash = $2 AND n.content_built_hash = $3, false)
		        AND EXISTS (SELECT 1 FROM content_indexes i WHERE i.notebook_id = n.notebook_id)
		 FROM notebooks n WHERE n.notebook_id = $1`, notebookID, hash, BuiltHash(hash))
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check content of %s: %w", notebookID, err)
	}
	return current, nil
}

// LoadContent returns a notebook's stored content, or ok=false when it has
// none.
func (r *NotebookStore) LoadContent(ctx context.Context, notebookID string) (NotebookContent, bool, error) {
	contents, err := r.content.Load(ctx, []string{notebookID})
	if err != nil {
		return NotebookContent{}, false, err
	}
	if len(contents) == 0 {
		return NotebookContent{}, false, nil
	}
	return contents[0], true, nil
}

// DeleteUserNotebook removes a notebook and its content (DeleteNotebookRows).
// The caller must have authorized the delete.
func (r *NotebookStore) DeleteUserNotebook(ctx context.Context, notebookID string) error {
	return database.RunInTx(ctx, r.db, func(ctx context.Context, tx *sqlx.Tx) error {
		return DeleteNotebookRows(ctx, tx, []string{notebookID})
	})
}

// DeleteNotebookRows removes notebooks inside tx:
//
//   - their membership links (notebook_notes);
//   - their etymology origins and grammar corrections, which have no foreign
//     key to notebooks. With them go the links from words to those origins
//     (note_origin_parts), and by cascade their forms, concept memberships,
//     skips and the learning history on them;
//   - their registry rows, which delete their content.
//
// It does NOT delete `notes` rows: those are shared across notebooks, and an
// unreferenced note is harmless (account deletion removes the ones left
// unused).
func DeleteNotebookRows(ctx context.Context, tx *sqlx.Tx, notebookIDs []string) error {
	if len(notebookIDs) == 0 {
		return nil
	}
	steps := []struct{ what, query string }{
		{"notebook_notes", `DELETE FROM notebook_notes WHERE notebook_id = ANY($1)`},
		{"note_origin_parts", `DELETE FROM note_origin_parts WHERE origin_id IN (SELECT id FROM etymology_origins WHERE notebook_id = ANY($1))`},
		{"etymology_origins", `DELETE FROM etymology_origins WHERE notebook_id = ANY($1)`},
		{"grammar_corrections", `DELETE FROM grammar_corrections WHERE notebook_id = ANY($1)`},
		{"notebooks row", `DELETE FROM notebooks WHERE notebook_id = ANY($1)`},
	}
	for _, step := range steps {
		if _, err := tx.ExecContext(ctx, step.query, notebookIDs); err != nil {
			return fmt.Errorf("delete %s: %w", step.what, err)
		}
	}
	return nil
}

// SetVisibility changes a notebook's visibility, keeping its owner. The caller
// must have checked the notebook exists and is the caller's.
func (r *NotebookStore) SetVisibility(ctx context.Context, notebookID, visibility string) error {
	if visibility != VisibilityPublic && visibility != VisibilityPrivate {
		return fmt.Errorf("invalid visibility %q (want %q or %q)", visibility, VisibilityPublic, VisibilityPrivate)
	}
	if _, err := r.db.ExecContext(ctx, `UPDATE notebooks SET visibility = $2 WHERE notebook_id = $1`, notebookID, visibility); err != nil {
		return fmt.Errorf("set visibility of %s: %w", notebookID, err)
	}
	return nil
}

const userNotebookColumns = `n.notebook_id, n.owner_user_id, n.visibility,
		        COALESCE(n.kind, '')         AS kind,
		        COALESCE(n.display_name, '') AS display_name,
		        COALESCE(n.content_hash, '') AS content_hash,
		        n.content_bytes              AS byte_size,
		        CAST(EXTRACT(EPOCH FROM n.updated_at) AS BIGINT) AS updated_at_unix`

// ListUserNotebooks returns every notebook owned by ownerUserID — regardless of
// source ('user' pushes AND 'shipped' catalog notebooks the owner claimed).
func (r *NotebookStore) ListUserNotebooks(ctx context.Context, ownerUserID int64) ([]UserNotebook, error) {
	var rows []UserNotebook
	if err := r.db.SelectContext(ctx, &rows,
		`SELECT `+userNotebookColumns+`
		 FROM notebooks n
		 WHERE n.owner_user_id = $1
		 ORDER BY n.updated_at DESC`, ownerUserID); err != nil {
		return nil, fmt.Errorf("list user notebooks: %w", err)
	}
	return rows, nil
}

// GetUserNotebook returns a single source='user' row, or ok=false when absent.
func (r *NotebookStore) GetUserNotebook(ctx context.Context, notebookID string) (UserNotebook, bool, error) {
	var rows []UserNotebook
	if err := r.db.SelectContext(ctx, &rows,
		`SELECT `+userNotebookColumns+`
		 FROM notebooks n WHERE n.notebook_id = $1 AND n.source = 'user'`, notebookID); err != nil {
		return UserNotebook{}, false, fmt.Errorf("get user notebook: %w", err)
	}
	if len(rows) == 0 {
		return UserNotebook{}, false, nil
	}
	return rows[0], true, nil
}

// GetNotebookOwnership returns a notebook's owner, source, and visibility
// regardless of source ('shipped' or 'user'), or found=false when the id has no
// registry row. The push create-or-update path uses it to decide whether a
// declared id is an existing notebook the caller owns (→ update in place,
// preserving source) versus absent / someone else's (→ mint a new id).
func (r *NotebookStore) GetNotebookOwnership(ctx context.Context, notebookID string) (owner *int64, source, visibility string, found bool, err error) {
	var row struct {
		OwnerUserID *int64 `db:"owner_user_id"`
		Source      string `db:"source"`
		Visibility  string `db:"visibility"`
	}
	if gerr := r.db.GetContext(ctx, &row,
		`SELECT owner_user_id, COALESCE(source, '') AS source, visibility
		 FROM notebooks WHERE notebook_id = $1`, notebookID); gerr != nil {
		if errors.Is(gerr, sql.ErrNoRows) {
			return nil, "", "", false, nil
		}
		return nil, "", "", false, fmt.Errorf("get notebook ownership: %w", gerr)
	}
	return row.OwnerUserID, row.Source, row.Visibility, true, nil
}

// FamilyForKind maps a notebook `kind:` to its family; an unknown or empty kind
// falls back to flashcards.
func FamilyForKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "story":
		return FamilyStories
	case "journal":
		return FamilyJournals
	case "grammar":
		return FamilyGrammars
	case "book":
		return FamilyBooks
	case "definitions", "definition":
		return FamilyDefinitions
	case "etymology":
		return FamilyEtymology
	default:
		return FamilyFlashcards
	}
}
