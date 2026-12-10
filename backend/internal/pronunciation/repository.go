// Package pronunciation serves the AI-generated pronunciation of an etymology
// root (e.g. Latin "facere", Greek "logos"). The first play anywhere generates
// the audio with the playing learner's own LLM key and stores it; every later
// play, by any user, is served from the store with no key and no model call.
package pronunciation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"golang.org/x/text/unicode/norm"
)

// Audio is one stored pronunciation, keyed by its normalized (Language, Text).
type Audio struct {
	Language  string    `db:"language"`
	Text      string    `db:"text"`
	MimeType  string    `db:"mime_type"`
	Data      []byte    `db:"audio"`
	Provider  string    `db:"provider"`
	Model     string    `db:"model"`
	Voice     string    `db:"voice"`
	CreatedAt time.Time `db:"created_at"`
}

// NormalizeKey is the one canonical form of a pronunciation key: language
// trimmed and lower-cased ("Latin" and "latin" share audio), text trimmed and
// Unicode NFC (a precomposed and a decomposed "λόγος" share audio). Every read
// and write goes through it.
func NormalizeKey(language, text string) (string, string) {
	return strings.ToLower(strings.TrimSpace(language)), norm.NFC.String(strings.TrimSpace(text))
}

// Repository stores the shared pronunciations.
type Repository interface {
	// Find returns the audio stored for the normalized key; found is false when
	// there is none.
	Find(ctx context.Context, language, text string) (audio Audio, found bool, err error)
	// Insert stores audio unless its key is already stored (then it does
	// nothing), so two concurrent first plays store one row.
	Insert(ctx context.Context, audio Audio) error
}

// DBRepository is the Postgres Repository (table pronunciation_audio,
// migration 044).
type DBRepository struct {
	db *sqlx.DB
}

// NewDBRepository constructs the repository.
func NewDBRepository(db *sqlx.DB) *DBRepository {
	return &DBRepository{db: db}
}

// Find implements Repository.
func (r *DBRepository) Find(ctx context.Context, language, text string) (Audio, bool, error) {
	var a Audio
	err := r.db.GetContext(ctx, &a, `SELECT language, text, mime_type, audio, provider, model, voice, created_at
		FROM pronunciation_audio WHERE language = $1 AND text = $2`, language, text)
	if errors.Is(err, sql.ErrNoRows) {
		return Audio{}, false, nil
	}
	if err != nil {
		return Audio{}, false, fmt.Errorf("select pronunciation of %q (%s): %w", text, language, err)
	}
	return a, true, nil
}

// Insert implements Repository.
func (r *DBRepository) Insert(ctx context.Context, a Audio) error {
	if _, err := r.db.ExecContext(ctx, `INSERT INTO pronunciation_audio (language, text, mime_type, audio, provider, model, voice)
		VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (language, text) DO NOTHING`,
		a.Language, a.Text, a.MimeType, a.Data, a.Provider, a.Model, a.Voice); err != nil {
		return fmt.Errorf("insert pronunciation of %q (%s): %w", a.Text, a.Language, err)
	}
	return nil
}
