package learning

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/at-ishikawa/langner/internal/notebook"
)

// noteNotebook keys a learning log by the note it targets AND the source
// notebook it was recorded under. The DBHistoryStore reconstruction and the
// YAML WriteAll path both bucket vocab logs by this tuple so a note shared
// across several notebooks (one notes row, many notebook_notes links) gets
// each notebook ONLY its own-sourced logs — a miss recorded while studying
// book A must not replay into book B (learning-history invariant L4).
type noteNotebook struct {
	noteID     int64
	notebookID string
}

// HistoryStore returns the LearningHistory shape handlers and quiz code
// expect, but from the database instead of the YAML files in
// learning_notes/. The runtime swap from YAML to DB happens by
// replacing notebook.NewLearningHistories(dir) calls with a HistoryStore
// instance — the result map shape is identical so downstream consumers
// (filters, validators, handlers) don't have to change.
type HistoryStore interface {
	// LoadForNotebooks returns histories for ONLY the given notebooks, keyed
	// by notebook ID. It reconstructs each notebook the same way a whole-dataset
	// load would, but fetches only that subset of rows from the DB — the read
	// that keeps a
	// per-notebook quiz load (and a per-card submit) from shipping the entire
	// dataset over the wire on every request. An empty/nil id list returns an
	// empty map. The reconstruction is shared (see reconstruct), so read/write
	// symmetry (learning-history invariants L2/L4) is preserved.
	//
	// This is the ONLY "everything" read: a caller that needs every notebook
	// enumerates NotebookIDs and passes them here, so every history read carries
	// a notebook (or date) scope — there is no unbounded whole-history primitive.
	//
	// userID scopes the reconstruction to a single user (auth Phase 2): only
	// that user's learning logs and exclude markers are read, so a word carries
	// one series PER (user, note, quiz mode) — the per-user extension of L4. The
	// DB store filters by user_id; the YAML store (single-tenant dev) ignores
	// userID. userID 0 matches the pre-auth NULL rows.
	LoadForNotebooks(ctx context.Context, notebookIDs []string, userID int64) (map[string][]notebook.LearningHistory, error)
	// LoadForDateRange returns histories built from ONLY the logs whose
	// learned_at falls in [from, to) (plus the notes/origins/corrections those
	// logs reference), keyed by notebook ID. Used by the Analytics daily view and
	// the Relearn pool so a bounded window doesn't pull the whole log table. A
	// zero `from`/`to` means unbounded on that end. userID scopes per user (see
	// LoadForNotebooks). Same shared reconstruct().
	LoadForDateRange(ctx context.Context, from, to time.Time, userID int64) (map[string][]notebook.LearningHistory, error)
	// NotebookIDs returns every notebook that has learning history for the given
	// user — the "all notebooks" set. A view that genuinely needs every notebook
	// (the analytics Trends / unfiltered Day Detail) enumerates this cheap
	// indexed-column set and then issues a scoped LoadForNotebooks, instead of an
	// unbounded read. userID scopes per user (auth Phase 2).
	NotebookIDs(ctx context.Context, userID int64) ([]string, error)
}

// Optional capability interfaces: only the DB-backed repositories implement the
// notebook/target-scoped queries LoadForNotebooks needs. When a repo doesn't
// (YAML, mocks), LoadForNotebooks falls back to the whole-table FindAll — still
// correct, just without the egress win. This mirrors the CountNotebookNotes
// capability pattern and avoids forcing every implementation to add methods.
type notebookScopedNotes interface {
	FindByNotebooks(ctx context.Context, notebookIDs []string) ([]notebook.NoteRecord, error)
}
type targetScopedLogs interface {
	FindByTargets(ctx context.Context, noteIDs, originIDs, correctionIDs []int64, userID int64) ([]LearningLog, error)
}
type notebookScopedOrigins interface {
	FindByNotebooks(ctx context.Context, notebookIDs []string) ([]notebook.EtymologyOriginRecord, error)
}
type notebookScopedCorrections interface {
	FindByNotebooks(ctx context.Context, notebookIDs []string) ([]notebook.GrammarCorrectionRecord, error)
}
type dateScopedLogs interface {
	FindByDateRange(ctx context.Context, from, to time.Time, userID int64) ([]LearningLog, error)
}
type idScopedNotes interface {
	FindByIDs(ctx context.Context, ids []int64) ([]notebook.NoteRecord, error)
}
type idScopedOrigins interface {
	FindByIDs(ctx context.Context, ids []int64) ([]notebook.EtymologyOriginRecord, error)
}
type idScopedCorrections interface {
	FindByIDs(ctx context.Context, ids []int64) ([]notebook.GrammarCorrectionRecord, error)
}

// orphanNotesByUsage fetches the id-less legacy "orphan" notes (no notebook_notes
// link) whose usage matches one of the given origin names — the only orphans a
// scoped read needs (mergeOriginHistories re-attaches them by origin name). Lets
// LoadForNotebooks avoid pulling every orphan note in the DB on each read.
type orphanNotesByUsage interface {
	FindOrphanNotesByUsage(ctx context.Context, usages []string) ([]notebook.NoteRecord, error)
}

// DBHistoryStore composes the DB repositories needed to reconstruct the
// learning_notes/*.yml view from rows.
type DBHistoryStore struct {
	noteRepo     notebook.NoteRepository
	learningRepo LearningRepository
	originRepo   notebook.EtymologyOriginRepository
	skipFlagRepo notebook.SkipFlagRepository
	// grammarRepo is optional (nil when grammar data isn't present). When
	// set, grammar corrections are reconstructed from grammar_corrections +
	// correction_id logs into flat `type: grammar` histories — the DB is
	// their store now, exactly like notes for vocab and etymology_origins
	// for origins.
	grammarRepo notebook.GrammarCorrectionRepository
}

// NewDBHistoryStore constructs the store. originRepo and grammarRepo are
// optional — pass nil when that data isn't present; the corresponding
// histories are just omitted.
func NewDBHistoryStore(noteRepo notebook.NoteRepository, learningRepo LearningRepository, originRepo notebook.EtymologyOriginRepository, skipFlagRepo notebook.SkipFlagRepository, grammarRepo notebook.GrammarCorrectionRepository) *DBHistoryStore {
	return &DBHistoryStore{
		noteRepo:     noteRepo,
		learningRepo: learningRepo,
		originRepo:   originRepo,
		skipFlagRepo: skipFlagRepo,
		grammarRepo:  grammarRepo,
	}
}

// NotebookIDs returns every notebook that has at least one learning log. It is
// the enumeration the analytics all-notebooks views use so they can issue a
// scoped LoadForNotebooks instead of a whole-history read. When the learning
// repository doesn't expose the cheap distinct query (test doubles), it falls
// back to deriving the ids from a full load.
func (s *DBHistoryStore) NotebookIDs(ctx context.Context, userID int64) ([]string, error) {
	if src, ok := s.learningRepo.(interface {
		DistinctNotebookIDs(ctx context.Context, userID int64) ([]string, error)
	}); ok {
		return src.DistinctNotebookIDs(ctx, userID)
	}
	histories, err := s.loadAllFallback(ctx, userID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(histories))
	for id := range histories {
		ids = append(ids, id)
	}
	return ids, nil
}

// loadAllFallback rebuilds the per-notebook LearningHistory map from a
// whole-table read. It is NOT part of the HistoryStore interface and is NOT
// reachable from any page-serving path — the production repositories all
// implement the scoped/date/id queries, so the scoped loaders never fall back
// here. It exists only so LoadForDateRange / NotebookIDs still work against test
// doubles that don't implement those capability interfaces. Story notebooks land
// in the .Scenes shape (one LearningScene per notebook_notes.subgroup); flashcard
// notebooks land in the flat .Expressions shape with Metadata.Type = "flashcard".
func (s *DBHistoryStore) loadAllFallback(ctx context.Context, userID int64) (map[string][]notebook.LearningHistory, error) {
	notes, err := s.noteRepo.FindAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("load notes: %w", err)
	}
	allLogs, err := s.learningRepo.FindAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("load learning logs: %w", err)
	}
	// FindAll is the unscoped read (it also feeds import/export/validate CLI);
	// keep only this user's logs (auth Phase 2). userID 0 matches unattributed
	// (pre-auth NULL) rows.
	logs := filterLogsByUser(allLogs, userID)
	var origins []notebook.EtymologyOriginRecord
	if s.originRepo != nil {
		if origins, err = s.originRepo.FindAll(ctx); err != nil {
			return nil, fmt.Errorf("load etymology origins: %w", err)
		}
	}
	var corrections []notebook.GrammarCorrectionRecord
	if s.grammarRepo != nil {
		if corrections, err = s.grammarRepo.FindAll(ctx); err != nil {
			return nil, fmt.Errorf("load grammar corrections: %w", err)
		}
	}
	return s.reconstruct(ctx, notes, logs, origins, corrections, userID)
}

// filterLogsByUser keeps only the logs owned by userID (auth Phase 2). Used on
// the unscoped FindAll fallback path; the DB scoped reads (FindByTargets /
// FindByDateRange) already filter by user_id in SQL. userID 0 matches
// unattributed (pre-auth NULL → COALESCE 0) rows.
func filterLogsByUser(logs []LearningLog, userID int64) []LearningLog {
	out := make([]LearningLog, 0, len(logs))
	for _, l := range logs {
		if l.UserID == userID {
			out = append(out, l)
		}
	}
	return out
}

// LoadForNotebooks reconstructs histories for only notebookIDs. It fetches the
// scoped rows (notes linked to those notebooks — plus id-less orphan notes for
// the legacy origin fallback — their logs, and those notebooks' origins /
// grammar corrections) then runs the SAME reconstruct, so the result
// is identical to a whole-dataset load filtered to these notebooks, but without
// pulling the whole dataset over the wire. Repos that don't implement the
// scoped queries fall back to FindAll (correct, no egress win).
func (s *DBHistoryStore) LoadForNotebooks(ctx context.Context, notebookIDs []string, userID int64) (map[string][]notebook.LearningHistory, error) {
	return s.loadForNotebooks(ctx, notebookIDs, userID, allLogs)
}

// LoadSummaryForNotebooks is LoadForNotebooks with only the logs review
// scheduling reads (see DBLearningRepository.FindSummaryByTargets): the same
// due / unstudied / ever-correct answers, from far fewer rows. Use it only for
// count-only views; anything that shows or writes a word's log series needs
// LoadForNotebooks.
func (s *DBHistoryStore) LoadSummaryForNotebooks(ctx context.Context, notebookIDs []string, userID int64) (map[string][]notebook.LearningHistory, error) {
	return s.loadForNotebooks(ctx, notebookIDs, userID, summaryLogs)
}

// LoadSkipStateForNotebooks is LoadForNotebooks without any learning logs: the
// same expressions with their skip (exclude-from-quiz) state, for callers that
// only ask whether a word is excluded.
func (s *DBHistoryStore) LoadSkipStateForNotebooks(ctx context.Context, notebookIDs []string, userID int64) (map[string][]notebook.LearningHistory, error) {
	return s.loadForNotebooks(ctx, notebookIDs, userID, noLogs)
}

// logScope selects which learning logs loadForNotebooks reads.
type logScope int

const (
	allLogs logScope = iota
	summaryLogs
	noLogs
)

// summaryScopedLogs is the optional repository capability behind summaryLogs.
type summaryScopedLogs interface {
	FindSummaryByTargets(ctx context.Context, noteIDs, originIDs, correctionIDs []int64, userID int64) ([]LearningLog, error)
}

func (s *DBHistoryStore) loadForNotebooks(ctx context.Context, notebookIDs []string, userID int64, scope logScope) (map[string][]notebook.LearningHistory, error) {
	if len(notebookIDs) == 0 {
		return map[string][]notebook.LearningHistory{}, nil
	}

	var notes []notebook.NoteRecord
	var err error
	scopedNotes := false
	if sr, ok := s.noteRepo.(notebookScopedNotes); ok {
		notes, err = sr.FindByNotebooks(ctx, notebookIDs)
		scopedNotes = true
	} else {
		notes, err = s.noteRepo.FindAll(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("load scoped notes: %w", err)
	}

	var origins []notebook.EtymologyOriginRecord
	if s.originRepo != nil {
		if sr, ok := s.originRepo.(notebookScopedOrigins); ok {
			origins, err = sr.FindByNotebooks(ctx, notebookIDs)
		} else {
			origins, err = s.originRepo.FindAll(ctx)
		}
		if err != nil {
			return nil, fmt.Errorf("load scoped etymology origins: %w", err)
		}
	}

	// Legacy synthetic "orphan" notes (no notebook_notes link) hold origin logs
	// the old importer stashed under a note keyed by the origin NAME;
	// reconstruct's mergeOriginHistories re-attaches them — but ONLY to origins we
	// loaded. FindByNotebooks (scoped) deliberately omits orphans, so fetch just
	// the ones whose usage matches one of these notebooks' origin names, rather
	// than every orphan in the DB. (The FindAll fallback path already has them.)
	if on, ok := s.noteRepo.(orphanNotesByUsage); ok && scopedNotes && len(origins) > 0 {
		usages := make([]string, 0, len(origins))
		for _, o := range origins {
			usages = append(usages, o.Origin)
		}
		orphans, oerr := on.FindOrphanNotesByUsage(ctx, usages)
		if oerr != nil {
			return nil, fmt.Errorf("load scoped orphan notes: %w", oerr)
		}
		notes = append(notes, orphans...)
	}

	var corrections []notebook.GrammarCorrectionRecord
	if s.grammarRepo != nil {
		if sr, ok := s.grammarRepo.(notebookScopedCorrections); ok {
			corrections, err = sr.FindByNotebooks(ctx, notebookIDs)
		} else {
			corrections, err = s.grammarRepo.FindAll(ctx)
		}
		if err != nil {
			return nil, fmt.Errorf("load scoped grammar corrections: %w", err)
		}
	}

	var logs []LearningLog
	summaryRepo, hasSummary := s.learningRepo.(summaryScopedLogs)
	lr, hasTargets := s.learningRepo.(targetScopedLogs)
	switch {
	case scope == noLogs:
	case hasTargets:
		noteIDs := make([]int64, 0, len(notes))
		for _, n := range notes {
			noteIDs = append(noteIDs, n.ID)
		}
		originIDs := make([]int64, 0, len(origins))
		for _, o := range origins {
			originIDs = append(originIDs, o.ID)
		}
		correctionIDs := make([]int64, 0, len(corrections))
		for _, c := range corrections {
			correctionIDs = append(correctionIDs, c.ID)
		}
		if scope == summaryLogs && hasSummary {
			logs, err = summaryRepo.FindSummaryByTargets(ctx, noteIDs, originIDs, correctionIDs, userID)
		} else {
			logs, err = lr.FindByTargets(ctx, noteIDs, originIDs, correctionIDs, userID)
		}
	default:
		var all []LearningLog
		all, err = s.learningRepo.FindAll(ctx)
		logs = filterLogsByUser(all, userID)
	}
	if err != nil {
		return nil, fmt.Errorf("load scoped learning logs: %w", err)
	}

	histories, err := s.reconstruct(ctx, notes, logs, origins, corrections, userID)
	if err != nil {
		return nil, err
	}
	// A note shared with a notebook we didn't ask for carries that notebook's
	// link too, so reconstruct may emit a partial entry for it. Drop anything
	// outside the requested set so the result equals a whole-dataset load filtered to
	// notebookIDs.
	want := make(map[string]bool, len(notebookIDs))
	for _, id := range notebookIDs {
		want[id] = true
	}
	for k := range histories {
		if !want[k] {
			delete(histories, k)
		}
	}
	return histories, nil
}

// LoadForDateRange reconstructs histories from only the logs in [from, to) and
// the notes/origins/corrections those logs reference. Falls back to LoadAll if
// the repos don't implement the scoped queries. See LoadForDateRange on the
// interface for why this exists (Analytics daily view egress).
func (s *DBHistoryStore) LoadForDateRange(ctx context.Context, from, to time.Time, userID int64) (map[string][]notebook.LearningHistory, error) {
	lr, okLogs := s.learningRepo.(dateScopedLogs)
	nr, okNotes := s.noteRepo.(idScopedNotes)
	if !okLogs || !okNotes {
		return s.loadAllFallback(ctx, userID)
	}

	logs, err := lr.FindByDateRange(ctx, from, to, userID)
	if err != nil {
		return nil, fmt.Errorf("load logs by date range: %w", err)
	}

	noteIDSet := make(map[int64]struct{})
	originIDSet := make(map[int64]struct{})
	corrIDSet := make(map[int64]struct{})
	for _, l := range logs {
		switch {
		case l.NoteID != 0:
			noteIDSet[l.NoteID] = struct{}{}
		case l.OriginID != 0:
			originIDSet[l.OriginID] = struct{}{}
		case l.CorrectionID != 0:
			corrIDSet[l.CorrectionID] = struct{}{}
		}
	}

	notes, err := nr.FindByIDs(ctx, keysOf(noteIDSet))
	if err != nil {
		return nil, fmt.Errorf("load notes for date range: %w", err)
	}

	var origins []notebook.EtymologyOriginRecord
	if s.originRepo != nil && len(originIDSet) > 0 {
		if or, ok := s.originRepo.(idScopedOrigins); ok {
			origins, err = or.FindByIDs(ctx, keysOf(originIDSet))
		} else {
			origins, err = s.originRepo.FindAll(ctx)
		}
		if err != nil {
			return nil, fmt.Errorf("load origins for date range: %w", err)
		}
	}

	var corrections []notebook.GrammarCorrectionRecord
	if s.grammarRepo != nil && len(corrIDSet) > 0 {
		if cr, ok := s.grammarRepo.(idScopedCorrections); ok {
			corrections, err = cr.FindByIDs(ctx, keysOf(corrIDSet))
		} else {
			corrections, err = s.grammarRepo.FindAll(ctx)
		}
		if err != nil {
			return nil, fmt.Errorf("load corrections for date range: %w", err)
		}
	}

	return s.reconstruct(ctx, notes, logs, origins, corrections, userID)
}

// keysOf returns the map's int64 keys as a slice.
func keysOf(m map[int64]struct{}) []int64 {
	out := make([]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// reconstruct builds the per-notebook LearningHistory map from already-fetched
// rows. Shared by loadAllFallback (whole dataset) and LoadForNotebooks (a scoped
// subset) so both produce identical histories for any notebook they cover.
// userID scopes the exclude markers (skip flags) to their owner (auth Phase 2):
// only this user's note/origin skip flags are applied. The logs passed in are
// already user-scoped by the caller (SQL filter on the scoped reads, Go filter
// on the FindAll fallback). userID 0 matches unattributed (pre-auth) markers.
func (s *DBHistoryStore) reconstruct(
	ctx context.Context,
	notes []notebook.NoteRecord,
	logs []LearningLog,
	origins []notebook.EtymologyOriginRecord,
	corrections []notebook.GrammarCorrectionRecord,
	userID int64,
) (map[string][]notebook.LearningHistory, error) {
	noteByID := make(map[int64]*notebook.NoteRecord, len(notes))
	for i := range notes {
		noteByID[notes[i].ID] = &notes[i]
	}

	// Bucket logs by their target. Vocab logs key on (note_id,
	// source_notebook_id) — mirroring YAMLLearningRepository.WriteAll — so a
	// note shared across notebooks reconstructs each notebook's OWN history and
	// a miss recorded under book A never bleeds into book B (invariant L4).
	// Etymology logs key on origin_id, grammar logs on correction_id.
	// logsByNote (whole-note, source-agnostic) is kept ONLY to feed the
	// orphan-origin fallback below: ImportLearningLogs (legacy path) routed some
	// origin logs through a synthetic note with no notebook_notes link, and
	// mergeOriginHistories re-attaches those to the matching origin.
	logsByNote := make(map[int64][]LearningLog, len(logs))
	logsByNoteNotebook := make(map[noteNotebook][]LearningLog)
	logsByOrigin := make(map[int64][]LearningLog)
	logsByCorrection := make(map[int64][]LearningLog)
	for _, l := range logs {
		if l.NoteID != 0 {
			logsByNote[l.NoteID] = append(logsByNote[l.NoteID], l)
			if nbID := attributeLogNotebook(noteByID[l.NoteID], l.SourceNotebookID); nbID != "" {
				key := noteNotebook{l.NoteID, nbID}
				logsByNoteNotebook[key] = append(logsByNoteNotebook[key], l)
			}
			continue
		}
		if l.OriginID != 0 {
			logsByOrigin[l.OriginID] = append(logsByOrigin[l.OriginID], l)
			continue
		}
		if l.CorrectionID != 0 {
			logsByCorrection[l.CorrectionID] = append(logsByCorrection[l.CorrectionID], l)
		}
	}

	// orphanNoteLogsByName lets mergeOriginHistories find logs the
	// legacy importer stashed on synthetic notes (Usage = origin name,
	// no notebook_notes link). Keyed by lower(Usage).
	orphanNoteLogsByName := make(map[string][]LearningLog)
	for _, n := range notes {
		if len(n.NotebookNotes) > 0 {
			continue
		}
		ls := logsByNote[n.ID]
		if len(ls) == 0 {
			continue
		}
		orphanNoteLogsByName[strings.ToLower(strings.TrimSpace(n.Usage))] = append(
			orphanNoteLogsByName[strings.ToLower(strings.TrimSpace(n.Usage))], ls...,
		)
	}

	noteIDs := make([]int64, 0, len(notes))
	for _, n := range notes {
		noteIDs = append(noteIDs, n.ID)
	}
	noteSkipFlags, err := s.skipFlagRepo.FindNoteFlags(ctx, noteIDs)
	if err != nil {
		return nil, fmt.Errorf("load note skip flags: %w", err)
	}
	skipFlagsByNote := make(map[int64]notebook.SkippedAtMap, len(noteSkipFlags))
	for _, f := range noteSkipFlags {
		// Apply only this user's exclude markers (auth Phase 2).
		if f.UserID != userID {
			continue
		}
		m := skipFlagsByNote[f.NoteID]
		if m == nil {
			m = make(notebook.SkippedAtMap)
		}
		m[f.QuizType] = f.SkippedAt.UTC().Format(time.RFC3339)
		skipFlagsByNote[f.NoteID] = m
	}

	histories := make(map[string][]notebook.LearningHistory)
	buildVocabHistories(notes, logsByNoteNotebook, skipFlagsByNote, histories)

	if s.originRepo != nil {
		originIDs := make([]int64, 0, len(origins))
		for _, o := range origins {
			originIDs = append(originIDs, o.ID)
		}
		originSkipFlags, oferr := s.skipFlagRepo.FindOriginFlags(ctx, originIDs)
		if oferr != nil {
			return nil, fmt.Errorf("load origin skip flags: %w", oferr)
		}
		skipFlagsByOrigin := make(map[int64]notebook.SkippedAtMap, len(originSkipFlags))
		for _, f := range originSkipFlags {
			// Apply only this user's exclude markers (auth Phase 2).
			if f.UserID != userID {
				continue
			}
			m := skipFlagsByOrigin[f.OriginID]
			if m == nil {
				m = make(notebook.SkippedAtMap)
			}
			m[f.QuizType] = f.SkippedAt.UTC().Format(time.RFC3339)
			skipFlagsByOrigin[f.OriginID] = m
		}
		mergeOriginHistories(origins, logsByOrigin, orphanNoteLogsByName, skipFlagsByOrigin, histories)
	}

	if s.grammarRepo != nil {
		buildGrammarHistories(corrections, logsByCorrection, histories)
	}

	return histories, nil
}

// buildGrammarHistories reconstructs one flat `type: grammar` LearningHistory
// per grammar/journal notebook from grammar_corrections + their correction_id
// logs — the DB-only-state replacement for the old YAML merge. Each correction
// becomes one expression keyed by its sense_id (the correction's stable id,
// which every consumer — the grammar quiz's due filter, grammar Relearn,
// Analytics — reads). A grammar log lives in the LearnedLogs slot carrying
// quiz_type=grammar, matching GetLogsForQuizType(grammar).
func buildGrammarHistories(
	corrections []notebook.GrammarCorrectionRecord,
	logsByCorrection map[int64][]LearningLog,
	out map[string][]notebook.LearningHistory,
) {
	// Group corrections by notebook so each notebook gets ONE grammar history
	// carrying all its corrections; preserve first-seen order per notebook and
	// sort notebooks for a deterministic map.
	type nbGrammar struct {
		exprs []notebook.LearningHistoryExpression
	}
	byNotebook := make(map[string]*nbGrammar)
	var nbOrder []string
	for _, c := range corrections {
		exp := buildGrammarExpression(c.SenseID, logsByCorrection[c.ID])
		g, ok := byNotebook[c.NotebookID]
		if !ok {
			g = &nbGrammar{}
			byNotebook[c.NotebookID] = g
			nbOrder = append(nbOrder, c.NotebookID)
		}
		g.exprs = append(g.exprs, exp)
	}
	sort.Strings(nbOrder)
	for _, nbID := range nbOrder {
		out[nbID] = append(out[nbID], notebook.LearningHistory{
			Metadata: notebook.LearningHistoryMetadata{
				NotebookID: nbID,
				Type:       "grammar",
			},
			Expressions: byNotebook[nbID].exprs,
		})
	}
}

// buildGrammarExpression builds one grammar correction's expression. Its logs
// are ordered NEWEST-FIRST by LearnedAt so GetLatestStatus / NeedsForwardReview
// (which read LearnedLogs[0] as the latest attempt) decide a correction's
// current status correctly — a runtime miss written with the highest DB id
// must not be shadowed by an older log (the DB-log-ordering rule applied
// everywhere in DB-only-state). id and expression are both the sense_id, the
// correction's canonical key.
func buildGrammarExpression(senseID string, logs []LearningLog) notebook.LearningHistoryExpression {
	sorted := append([]LearningLog{}, logs...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].LearnedAt.After(sorted[j].LearnedAt)
	})
	learnedLogs := make([]notebook.LearningRecord, 0, len(sorted))
	for _, l := range sorted {
		learnedLogs = append(learnedLogs, notebook.LearningRecord{
			Status:         notebook.LearnedStatus(l.Status),
			LearnedAt:      notebook.NewDate(l.LearnedAt),
			Quality:        l.Quality,
			ResponseTimeMs: int64(l.ResponseTimeMs),
			QuizType:       l.QuizType,
			IntervalDays:   l.IntervalDays,
		})
	}
	return notebook.LearningHistoryExpression{
		ID:          senseID,
		Expression:  senseID,
		LearnedLogs: learnedLogs,
	}
}

// attributeLogNotebook decides which of a note's linked notebooks a vocab log
// belongs to. A log carrying a concrete source_notebook_id that matches one of
// the note's notebook_notes links lands ONLY in that notebook (the invariant:
// own-sourced logs never bleed across books). Source-less or unmatched-source
// logs are legacy — the state seeder always stamps a concrete source, so these
// come only from pre-source imports. To avoid silently dropping their learning
// history: attribute them to the note's sole notebook when it has exactly one
// link, otherwise to its first-declared notebook (with a warning). Returns ""
// when the note has no links (a synthetic orphan note), so the caller routes
// those through the orphan-origin fallback instead.
func attributeLogNotebook(n *notebook.NoteRecord, source string) string {
	if n == nil || len(n.NotebookNotes) == 0 {
		return ""
	}
	var first string
	var distinct int
	seen := make(map[string]bool, len(n.NotebookNotes))
	for _, nn := range n.NotebookNotes {
		if seen[nn.NotebookID] {
			continue
		}
		seen[nn.NotebookID] = true
		if distinct == 0 {
			first = nn.NotebookID
		}
		distinct++
		if source != "" && nn.NotebookID == source {
			return source
		}
	}
	if distinct == 1 {
		return first
	}
	if source == "" {
		log.Printf("learning: note %d spans %d notebooks but a source-less log; attributing to first-declared notebook %q", n.ID, distinct, first)
	} else {
		log.Printf("learning: note %d spans %d notebooks and a log's source_notebook_id %q matches none; attributing to first-declared notebook %q", n.ID, distinct, source, first)
	}
	return first
}

// buildVocabHistories walks notes + their notebook_notes links and
// materialises a LearningHistory per (notebook, event) — scenes hang off
// notebook_notes.subgroup. Flashcard notebooks collapse all expressions
// into the flat .Expressions slice with Metadata.Type = "flashcard". Each
// linked notebook's expression is built from ONLY that notebook's own-sourced
// logs (logsByNoteNotebook), so a word shared across notebooks still APPEARS in
// every notebook it belongs to but carries per-notebook due/missed state.
func buildVocabHistories(
	notes []notebook.NoteRecord,
	logsByNoteNotebook map[noteNotebook][]LearningLog,
	skipFlagsByNote map[int64]notebook.SkippedAtMap,
	out map[string][]notebook.LearningHistory,
) {
	type historyKey struct {
		notebookID string
		title      string
	}
	type sceneKey struct {
		notebookID string
		title      string
		scene      string
	}

	// Preserve the order notes were inserted under each (notebookID,
	// title, scene) bucket so the output is deterministic.
	titleOrder := make(map[string][]historyKey)
	sceneOrder := make(map[historyKey][]sceneKey)
	seenTitles := make(map[historyKey]bool)
	seenScenes := make(map[sceneKey]bool)

	titleType := make(map[historyKey]string)
	exprByScene := make(map[sceneKey][]notebook.LearningHistoryExpression)
	flashcardExprByTitle := make(map[historyKey][]notebook.LearningHistoryExpression)

	for _, n := range notes {
		// One expression per linked notebook, built from that notebook's
		// own-sourced logs and reused across its scenes.
		exprByNotebook := make(map[string]notebook.LearningHistoryExpression)
		for _, nn := range n.NotebookNotes {
			expr, ok := exprByNotebook[nn.NotebookID]
			if !ok {
				expr = newExpressionFromNote(n, logsByNoteNotebook[noteNotebook{n.ID, nn.NotebookID}], skipFlagsByNote[n.ID])
				exprByNotebook[nn.NotebookID] = expr
			}
			hk := historyKey{nn.NotebookID, nn.Group}
			if !seenTitles[hk] {
				seenTitles[hk] = true
				titleOrder[nn.NotebookID] = append(titleOrder[nn.NotebookID], hk)
			}
			titleType[hk] = nn.NotebookType
			if nn.NotebookType == "flashcard" {
				flashcardExprByTitle[hk] = append(flashcardExprByTitle[hk], expr)
				continue
			}
			sk := sceneKey{nn.NotebookID, nn.Group, nn.Subgroup}
			if !seenScenes[sk] {
				seenScenes[sk] = true
				sceneOrder[hk] = append(sceneOrder[hk], sk)
			}
			exprByScene[sk] = append(exprByScene[sk], expr)
		}
	}

	notebookIDs := make([]string, 0, len(titleOrder))
	for id := range titleOrder {
		notebookIDs = append(notebookIDs, id)
	}
	sort.Strings(notebookIDs)

	for _, nbID := range notebookIDs {
		for _, hk := range titleOrder[nbID] {
			nbType := titleType[hk]
			if nbType == "flashcard" {
				out[nbID] = append(out[nbID], notebook.LearningHistory{
					Metadata: notebook.LearningHistoryMetadata{
						NotebookID: nbID,
						Title:      hk.title,
						Type:       "flashcard",
					},
					Expressions: flashcardExprByTitle[hk],
				})
				continue
			}
			var scenes []notebook.LearningScene
			for _, sk := range sceneOrder[hk] {
				scenes = append(scenes, notebook.LearningScene{
					Metadata:    notebook.LearningSceneMetadata{Title: sk.scene},
					Expressions: exprByScene[sk],
				})
			}
			out[nbID] = append(out[nbID], notebook.LearningHistory{
				Metadata: notebook.LearningHistoryMetadata{
					NotebookID: nbID,
					Title:      hk.title,
				},
				Scenes: scenes,
			})
		}
	}
}

// mergeOriginHistories adds origin-typed LearningHistoryExpression rows
// into the existing per-notebook histories. Origins land in the scene
// matching their (notebook_id, session_title) tuple — same convention
// the YAML reader used.
func mergeOriginHistories(
	origins []notebook.EtymologyOriginRecord,
	logsByOrigin map[int64][]LearningLog,
	orphanLogsByName map[string][]LearningLog,
	skipFlagsByOrigin map[int64]notebook.SkippedAtMap,
	out map[string][]notebook.LearningHistory,
) {
	for _, o := range origins {
		// Combine logs the importer wrote with origin_id (forward-only
		// path) and those it stashed on a synthetic note keyed by name
		// (legacy path). Same origin may have both kinds during the
		// transition window.
		logs := append([]LearningLog{}, logsByOrigin[o.ID]...)
		if orphan := orphanLogsByName[strings.ToLower(strings.TrimSpace(o.Origin))]; len(orphan) > 0 {
			logs = append(logs, orphan...)
		}
		expr := newExpressionFromOrigin(o, logs, skipFlagsByOrigin[o.ID])
		histories := out[o.NotebookID]
		matched := false
		for i := range histories {
			if !sessionMatches(histories[i], o.SessionTitle) {
				continue
			}
			matched = true
			for j := range histories[i].Scenes {
				if histories[i].Scenes[j].Metadata.Title == o.SessionTitle {
					histories[i].Scenes[j].Expressions = append(histories[i].Scenes[j].Expressions, expr)
					goto next
				}
			}
			histories[i].Scenes = append(histories[i].Scenes, notebook.LearningScene{
				Metadata:    notebook.LearningSceneMetadata{Title: o.SessionTitle},
				Expressions: []notebook.LearningHistoryExpression{expr},
			})
		next:
		}
		if !matched {
			histories = append(histories, notebook.LearningHistory{
				Metadata: notebook.LearningHistoryMetadata{NotebookID: o.NotebookID, Title: o.SessionTitle},
				Scenes: []notebook.LearningScene{{
					Metadata:    notebook.LearningSceneMetadata{Title: o.SessionTitle},
					Expressions: []notebook.LearningHistoryExpression{expr},
				}},
			})
		}
		out[o.NotebookID] = histories
	}
}

func sessionMatches(h notebook.LearningHistory, sessionTitle string) bool {
	if strings.EqualFold(h.Metadata.Title, sessionTitle) {
		return true
	}
	for _, sc := range h.Scenes {
		if strings.EqualFold(sc.Metadata.Title, sessionTitle) {
			return true
		}
	}
	return false
}

func newExpressionFromNote(n notebook.NoteRecord, logs []LearningLog, skipFlags notebook.SkippedAtMap) notebook.LearningHistoryExpression {
	entry := n.Entry
	if entry == "" {
		entry = n.Usage
	}
	exp := buildExpressionFromDBOrder(entry, logs)
	exp.Type = notebook.LearningExpressionTypeVocabulary
	exp.SkippedAt = skipFlags
	return exp
}

func newExpressionFromOrigin(o notebook.EtymologyOriginRecord, logs []LearningLog, skipFlags notebook.SkippedAtMap) notebook.LearningHistoryExpression {
	exp := buildExpressionFromDBOrder(o.Origin, logs)
	exp.Type = notebook.LearningExpressionTypeOrigin
	exp.SkippedAt = skipFlags
	return exp
}

// buildExpressionFromDBOrder is the DB-side companion to
// learning.buildExpression. Every consumer reads the "latest" attempt as slot
// [0] (GetLatestStatus / NeedsForwardReview / NeedsReverseReview), and the YAML
// reader surfaces newest-first. Each per-quiz-type bucket is therefore sorted
// NEWEST-FIRST by LearnedAt.
//
// Why an explicit sort (not id order): imported logs land in YAML order so
// ORDER BY id ASC happens to be newest-first, but a RUNTIME attempt is INSERTed
// after import and gets the HIGHEST id, so id order would push it to the END and
// [0] would keep surfacing the stale imported log — a correct answer would then
// never advance the word's due date (it stayed due forever in DB mode). Sorting
// by LearnedAt makes the just-written attempt the latest regardless of insert
// order, exactly like buildGrammarExpression already does.
func buildExpressionFromDBOrder(expression string, logs []LearningLog) notebook.LearningHistoryExpression {
	var learnedLogs, reverseLogs, originLogs, sentenceLogs []notebook.LearningRecord
	// Route each log to the SAME slot GetLogsForQuizType /
	// SetLogsForQuizType use so the DB-reconstructed expression is
	// symmetric with the writer (learning-history invariant L2):
	// reverse → ReverseLogs, etymology_origin → EtymologyOriginLogs,
	// sentence → SentenceLogs, everything else (notebook, freeform, grammar, legacy empty) →
	// LearnedLogs. Freeform records stay in LearnedLogs carrying their
	// own QuizType, exactly as the YAML reader surfaced them.
	for _, l := range logs {
		rec := ToLearningRecord(l)
		switch notebook.LogSlot(notebook.QuizType(l.QuizType)) {
		case notebook.QuizTypeReverse:
			reverseLogs = append(reverseLogs, rec)
		case notebook.QuizTypeEtymologyOrigin:
			originLogs = append(originLogs, rec)
		case notebook.QuizTypeSentence:
			sentenceLogs = append(sentenceLogs, rec)
		default:
			learnedLogs = append(learnedLogs, rec)
		}
	}
	sortRecordsNewestFirst(learnedLogs)
	sortRecordsNewestFirst(reverseLogs)
	sortRecordsNewestFirst(originLogs)
	sortRecordsNewestFirst(sentenceLogs)
	return notebook.LearningHistoryExpression{
		Expression:          expression,
		LearnedLogs:         learnedLogs,
		ReverseLogs:         reverseLogs,
		EtymologyOriginLogs: originLogs,
		SentenceLogs:        sentenceLogs,
	}
}

// ToLearningRecord converts a learning_logs row to the record the history
// and the interval calculators read.
func ToLearningRecord(l LearningLog) notebook.LearningRecord {
	return notebook.LearningRecord{
		Status:         notebook.LearnedStatus(l.Status),
		LearnedAt:      notebook.NewDate(l.LearnedAt),
		Quality:        l.Quality,
		ResponseTimeMs: int64(l.ResponseTimeMs),
		QuizType:       l.QuizType,
		IntervalDays:   l.IntervalDays,
	}
}

// sortRecordsNewestFirst orders learning records by LearnedAt descending
// (newest first) with a stable sort, so records sharing a timestamp keep their
// DB id order. Every "latest attempt is [0]" consumer depends on this.
func sortRecordsNewestFirst(records []notebook.LearningRecord) {
	sort.SliceStable(records, func(i, j int) bool {
		return records[i].LearnedAt.After(records[j].LearnedAt.Time)
	})
}
