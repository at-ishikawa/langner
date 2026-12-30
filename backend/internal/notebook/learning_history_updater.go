package notebook

import (
	"fmt"
	"strings"
	"time"
)

// quoteReplacer maps smart quotes to their ASCII equivalents. It is built once:
// normalizeQuotes runs for every word of every notebook a quiz screen counts,
// and building a Replacer is far more costly than using one.
var quoteReplacer = strings.NewReplacer(
	"\u2018", "'", "\u2019", "'", // smart single quotes
	"\u201C", "\"", "\u201D", "\"", // smart double quotes
)

// normalizeQuotes replaces smart quotes with ASCII equivalents for comparison.
func normalizeQuotes(s string) string {
	// Every smart quote is encoded starting with byte 0xE2; a string without
	// one has nothing to replace, so it is returned without copying.
	if strings.IndexByte(s, 0xE2) < 0 {
		return s
	}
	return quoteReplacer.Replace(s)
}

// LearningHistoryUpdater provides methods to update learning history
type LearningHistoryUpdater struct {
	history    []LearningHistory
	calculator IntervalCalculator
}

// NewLearningHistoryUpdater creates a new updater with the given history and calculator.
func NewLearningHistoryUpdater(history []LearningHistory, calculator IntervalCalculator) *LearningHistoryUpdater {
	if calculator == nil {
		calculator = &SM2Calculator{}
	}
	return &LearningHistoryUpdater{
		history:    history,
		calculator: calculator,
	}
}

// findOrCreateStory finds an existing story or creates a new one.
// flatType is a non-empty string (e.g. "flashcard", "etymology") when the
// history should use top-level Expressions instead of nested Scenes.
func (u *LearningHistoryUpdater) findOrCreateStory(notebookID, storyTitle, flatType string) int {
	normalizedTitle := normalizeQuotes(storyTitle)
	for i, h := range u.history {
		if normalizeQuotes(h.Metadata.Title) == normalizedTitle {
			return i
		}
	}

	newStory := LearningHistory{
		Metadata: LearningHistoryMetadata{
			NotebookID: notebookID,
			Title:      storyTitle,
		},
	}

	if flatType != "" {
		newStory.Metadata.Type = flatType
		newStory.Expressions = []LearningHistoryExpression{}
	} else {
		newStory.Scenes = []LearningScene{}
	}

	u.history = append(u.history, newStory)
	return len(u.history) - 1
}

// findOrCreateScene finds an existing scene or creates a new one.
// Uses normalizeQuotes so that titles with smart quotes (e.g. from book
// imports) match titles with ASCII apostrophes (from user input).
func (u *LearningHistoryUpdater) findOrCreateScene(storyIndex int, sceneTitle string) int {
	normalizedTitle := normalizeQuotes(sceneTitle)
	for i, s := range u.history[storyIndex].Scenes {
		if normalizeQuotes(s.Metadata.Title) == normalizedTitle {
			return i
		}
	}

	newScene := LearningScene{
		Metadata: LearningSceneMetadata{
			Title: sceneTitle,
		},
		Expressions: []LearningHistoryExpression{},
	}
	u.history[storyIndex].Scenes = append(u.history[storyIndex].Scenes, newScene)
	return len(u.history[storyIndex].Scenes) - 1
}

// GetHistory returns the updated history
func (u *LearningHistoryUpdater) GetHistory() []LearningHistory {
	return u.history
}

// UpdateOrCreateExpressionWithQuality updates or creates an expression with SM-2 quality assessment.
// originalExpression is the original expression form (e.g., Note.Expression) which may differ from
// expression (e.g., Note.Definition) when a definition is used as the lookup key. If originalExpression
// is non-empty, both forms are checked when matching existing entries to avoid duplicates.
func (u *LearningHistoryUpdater) UpdateOrCreateExpressionWithQuality(
	notebookID, storyTitle, sceneTitle, expression, originalExpression, id string,
	isCorrect, isKnownWord bool,
	quality int,
	responseTimeMs int64,
	quizType QuizType,
) bool {
	flatType := flatTypeForStory(storyTitle, sceneTitle)
	normalizedSceneTitle := normalizeQuotes(sceneTitle)

	for hi, h := range u.history {
		if !h.CoversTitle(storyTitle) {
			continue
		}

		if flatType != "" || isFlatMetadataType(h.Metadata.Type) {
			for ei, exp := range h.Expressions {
				if !MatchesEntry(&exp, id, expression, originalExpression) {
					continue
				}
				// Upgrade a matched legacy (id-less) entry in place so a
				// single-sense word never forks; a duplicate's commingled
				// legacy history attaches to the first-answered sense.
				if exp.ID == "" && id != "" {
					exp.ID = id
				}
				exp.AddRecordWithQuality(u.calculator, isCorrect, isKnownWord, quality, responseTimeMs, quizType)
				u.history[hi].Expressions[ei] = exp
				return true
			}
			continue
		}

		for si, s := range h.Scenes {
			if normalizeQuotes(s.Metadata.Title) != normalizedSceneTitle {
				continue
			}

			for ei, exp := range s.Expressions {
				if !MatchesEntry(&exp, id, expression, originalExpression) {
					continue
				}
				if exp.ID == "" && id != "" {
					exp.ID = id
				}
				exp.AddRecordWithQuality(u.calculator, isCorrect, isKnownWord, quality, responseTimeMs, quizType)
				u.history[hi].Scenes[si].Expressions[ei] = exp
				return true
			}
		}
	}

	u.createNewExpressionWithQuality(notebookID, storyTitle, sceneTitle, expression, id, isCorrect, isKnownWord, quality, responseTimeMs, quizType)
	return false
}

// UpdateOrCreateExpressionWithQualityForReverse updates or creates an expression with SM-2 quality assessment for reverse quiz.
// originalExpression is the original expression form (e.g., Note.Expression) which may differ from
// expression (e.g., Note.Definition) when a definition is used as the lookup key. If originalExpression
// is non-empty, both forms are checked when matching existing entries to avoid duplicates.
func (u *LearningHistoryUpdater) UpdateOrCreateExpressionWithQualityForReverse(
	notebookID, storyTitle, sceneTitle, expression, originalExpression, id string,
	isCorrect, isKnownWord bool,
	quality int,
	responseTimeMs int64,
	quizType QuizType,
) bool {
	flatType := flatTypeForStory(storyTitle, sceneTitle)
	normalizedSceneTitle := normalizeQuotes(sceneTitle)

	for hi, h := range u.history {
		if !h.CoversTitle(storyTitle) {
			continue
		}

		if flatType != "" || isFlatMetadataType(h.Metadata.Type) {
			for ei, exp := range h.Expressions {
				if !MatchesEntry(&exp, id, expression, originalExpression) {
					continue
				}
				if exp.ID == "" && id != "" {
					exp.ID = id
				}
				exp.AddRecordWithQualityForReverse(u.calculator, isCorrect, isKnownWord, quality, responseTimeMs, quizType)
				u.history[hi].Expressions[ei] = exp
				return true
			}
			continue
		}

		for si, s := range h.Scenes {
			if normalizeQuotes(s.Metadata.Title) != normalizedSceneTitle {
				continue
			}

			for ei, exp := range s.Expressions {
				if !MatchesEntry(&exp, id, expression, originalExpression) {
					continue
				}
				if exp.ID == "" && id != "" {
					exp.ID = id
				}
				exp.AddRecordWithQualityForReverse(u.calculator, isCorrect, isKnownWord, quality, responseTimeMs, quizType)
				u.history[hi].Scenes[si].Expressions[ei] = exp
				return true
			}
		}
	}

	u.createNewExpressionWithQualityForReverse(notebookID, storyTitle, sceneTitle, expression, id, isCorrect, isKnownWord, quality, responseTimeMs, quizType)
	return false
}

// createNewExpressionWithQualityForReverse creates a new expression entry with quality data for reverse quiz
func (u *LearningHistoryUpdater) createNewExpressionWithQualityForReverse(
	notebookID, storyTitle, sceneTitle, expression, id string,
	isCorrect, isKnownWord bool,
	quality int,
	responseTimeMs int64,
	quizType QuizType,
) {
	flatType := flatTypeForStory(storyTitle, sceneTitle)
	storyIndex := u.findOrCreateStory(notebookID, storyTitle, flatType)

	newExpression := LearningHistoryExpression{
		Expression:  expression,
		ID:          id,
		LearnedLogs: []LearningRecord{},
		ReverseLogs: []LearningRecord{},
	}
	newExpression.AddRecordWithQualityForReverse(u.calculator, isCorrect, isKnownWord, quality, responseTimeMs, quizType)

	if len(newExpression.ReverseLogs) == 0 {
		return
	}

	if flatType != "" || isFlatMetadataType(u.history[storyIndex].Metadata.Type) {
		u.history[storyIndex].Expressions = append(
			u.history[storyIndex].Expressions,
			newExpression,
		)
		return
	}

	sceneIndex := u.findOrCreateScene(storyIndex, sceneTitle)
	u.history[storyIndex].Scenes[sceneIndex].Expressions = append(
		u.history[storyIndex].Scenes[sceneIndex].Expressions,
		newExpression,
	)
}

// createNewExpressionWithQuality creates a new expression entry with quality data
func (u *LearningHistoryUpdater) createNewExpressionWithQuality(
	notebookID, storyTitle, sceneTitle, expression, id string,
	isCorrect, isKnownWord bool,
	quality int,
	responseTimeMs int64,
	quizType QuizType,
) {
	flatType := flatTypeForStory(storyTitle, sceneTitle)
	storyIndex := u.findOrCreateStory(notebookID, storyTitle, flatType)

	newExpression := LearningHistoryExpression{
		Expression:  expression,
		ID:          id,
		LearnedLogs: []LearningRecord{},
	}
	newExpression.AddRecordWithQuality(u.calculator, isCorrect, isKnownWord, quality, responseTimeMs, quizType)

	if len(newExpression.GetLogsForQuizType(quizType)) == 0 {
		return
	}

	if flatType != "" || isFlatMetadataType(u.history[storyIndex].Metadata.Type) {
		u.history[storyIndex].Expressions = append(
			u.history[storyIndex].Expressions,
			newExpression,
		)
		return
	}

	sceneIndex := u.findOrCreateScene(storyIndex, sceneTitle)
	u.history[storyIndex].Scenes[sceneIndex].Expressions = append(
		u.history[storyIndex].Scenes[sceneIndex].Expressions,
		newExpression,
	)
}

// FindExpressionByName searches for an expression across all histories, returning
// a pointer to the expression. Returns nil if not found.
func (u *LearningHistoryUpdater) FindExpressionByName(expression string) *LearningHistoryExpression {
	return u.FindExpressionByAnyName(expression)
}

// FindExpressionByAnyName tries every candidate name in order and returns
// the first matching expression across all histories. Used for the
// definitions-style case where a card's Expression is the Definition
// form but the YAML stores the entry under the original Note.Expression
// — callers pass both forms so the fallback succeeds.
func (u *LearningHistoryUpdater) FindExpressionByAnyName(names ...string) *LearningHistoryExpression {
	return FindExpressionInHistories(u.history, "", names...)
}

// FindExpressionByID resolves an expression preferring the stable id.
// When id is non-empty it first looks for an entry whose ID matches
// exactly; if none is found (e.g. a legacy id-less entry that predates
// the migration) it falls back to matching by name, so pre-migration
// data still resolves symmetrically with the write path.
func (u *LearningHistoryUpdater) FindExpressionByID(id string, names ...string) *LearningHistoryExpression {
	return FindExpressionInHistories(u.history, id, names...)
}

// FindExpressionInHistories locates the learning-history entry for an item by
// stable id (exact, preferred) then by any name (case-insensitive), searching
// top-level Expressions and every scene. It is the SINGLE lookup shared by the
// skip write path (SetSkippedAt / ClearSkippedAt via FindExpressionByID) and
// the skip read path (IsExpressionExcludedForQuizType), so an exclusion is read
// back under the exact key it was written (learning-history invariant L2).
func FindExpressionInHistories(histories []LearningHistory, id string, names ...string) *LearningHistoryExpression {
	if id != "" {
		for hi := range histories {
			h := &histories[hi]
			for ei := range h.Expressions {
				if h.Expressions[ei].ID == id {
					return &h.Expressions[ei]
				}
			}
			for si := range h.Scenes {
				for ei := range h.Scenes[si].Expressions {
					if h.Scenes[si].Expressions[ei].ID == id {
						return &h.Scenes[si].Expressions[ei]
					}
				}
			}
		}
	}
	for _, name := range names {
		if name == "" {
			continue
		}
		for hi := range histories {
			h := &histories[hi]
			for ei := range h.Expressions {
				if strings.EqualFold(h.Expressions[ei].Expression, name) {
					return &h.Expressions[ei]
				}
			}
			for si := range h.Scenes {
				for ei := range h.Scenes[si].Expressions {
					if strings.EqualFold(h.Scenes[si].Expressions[ei].Expression, name) {
						return &h.Scenes[si].Expressions[ei]
					}
				}
			}
		}
	}
	return nil
}

// ExpressionIndex looks learning-history entries up exactly like
// FindExpressionInHistories — by stable id first, then by each name in turn,
// case-insensitively, the first entry in history order winning — but in
// constant time. Build it once to look up many entries (e.g. every word of a
// notebook).
type ExpressionIndex struct {
	byID   map[string]*LearningHistoryExpression
	byName map[string]*LearningHistoryExpression
}

// NewExpressionIndex indexes the entries of histories (pointers into them).
func NewExpressionIndex(histories []LearningHistory) ExpressionIndex {
	idx := ExpressionIndex{byID: map[string]*LearningHistoryExpression{}, byName: map[string]*LearningHistoryExpression{}}
	add := func(e *LearningHistoryExpression) {
		if _, ok := idx.byID[e.ID]; e.ID != "" && !ok {
			idx.byID[e.ID] = e
		}
		name := strings.ToLower(e.Expression)
		if _, ok := idx.byName[name]; !ok {
			idx.byName[name] = e
		}
	}
	for hi := range histories {
		h := &histories[hi]
		for ei := range h.Expressions {
			add(&h.Expressions[ei])
		}
		for si := range h.Scenes {
			for ei := range h.Scenes[si].Expressions {
				add(&h.Scenes[si].Expressions[ei])
			}
		}
	}
	return idx
}

// Find returns the entry for id (preferred) or the first of names, or nil.
func (idx ExpressionIndex) Find(id string, names ...string) *LearningHistoryExpression {
	if e, ok := idx.byID[id]; id != "" && ok {
		return e
	}
	for _, name := range names {
		if name == "" {
			continue
		}
		if e, ok := idx.byName[strings.ToLower(name)]; ok {
			return e
		}
	}
	return nil
}

// IsExpressionExcludedForQuizType reports whether the entry identified by id
// (preferred) or any name is excluded — its skipped_at is set — for quizType.
// It is the read twin of the SkipWord write path: both resolve the entry via
// FindExpressionInHistories, so read and write can never drift on which entry
// carries the exclusion (learning-history invariant L2).
func IsExpressionExcludedForQuizType(histories []LearningHistory, id string, quizType QuizType, names ...string) bool {
	expr := FindExpressionInHistories(histories, id, names...)
	return expr != nil && expr.SkippedAt.IsSkipped(quizType)
}

// SetLogValuesInput identifies a single learning log entry and the
// status/quality/interval_days to write onto it.
//
//   - ID / Expression / OriginalExpression: the lookup key. ID takes
//     precedence; definitions-style cards expose the long Definition form
//     as the card's Entry while the YAML keeps the original word, so both
//     names are tried.
//   - QuizType: which per-quiz-type log list to scan. For Freeform the
//     matching entry of the paired list is rewritten too (see
//     mirrorOverrideToPair).
//   - LearnedAt: YYYY-MM-DD or RFC3339; identifies the specific log
//     within the list (never blindly logs[0]).
//   - Status / Quality / IntervalDays: the values to write, computed by the
//     caller (an override recomputes them with the interval calculator; an
//     undo passes the captured originals back).
type SetLogValuesInput struct {
	ID                 string
	Expression         string
	OriginalExpression string
	QuizType           QuizType
	LearnedAt          string
	Status             LearnedStatus
	Quality            int
	IntervalDays       int
}

// SetLogValuesResult reports the pre-change values of the affected log
// plus its next-review date after the change. Found is false when no log
// matched the (expression, quiz_type, learned_at) tuple — callers must
// treat that as a soft no-op (the same way Update returns rows-affected
// 0 in SQL).
type SetLogValuesResult struct {
	OriginalQuality      int
	OriginalStatus       string
	OriginalIntervalDays int
	NewNextReviewDate    string
	Found                bool
}

// SetLogValues writes the given status/quality/interval_days onto the log
// identified by (expression/originalExpression, quizType, learnedAt). It is
// the YAML write of both Mark-as-Correct/Incorrect (with recomputed values)
// and Undo (with the captured originals). When the quiz type is one of the
// freeform variants — which write the same answer into two paired log lists
// at submit time — the paired entry is rewritten in the same call so the two
// halves of one logical answer stay in sync.
func (u *LearningHistoryUpdater) SetLogValues(in SetLogValuesInput) SetLogValuesResult {
	expr := u.FindExpressionByID(in.ID, in.Expression, in.OriginalExpression)
	if expr == nil {
		return SetLogValuesResult{}
	}

	primary := in.QuizType.PrimaryLogList()
	logs := getLogsByList(expr, primary)
	idx := indexLogByLearnedAt(logs, in.LearnedAt)
	if idx < 0 {
		return SetLogValuesResult{}
	}

	result := SetLogValuesResult{
		OriginalQuality:      logs[idx].Quality,
		OriginalStatus:       string(logs[idx].Status),
		OriginalIntervalDays: logs[idx].IntervalDays,
	}
	logs[idx].Status = in.Status
	logs[idx].Quality = in.Quality
	logs[idx].IntervalDays = in.IntervalDays
	logs[idx].OverrideInterval = 0
	setLogsByList(expr, primary, logs)
	mirrorOverrideToPair(expr, in.QuizType, logs[idx])

	result.NewNextReviewDate = logs[idx].LearnedAt.AddDate(0, 0, logs[idx].IntervalDays).Format("2006-01-02")
	result.Found = true
	return result
}

// ApplyMark writes the desired correct/incorrect state onto a log.
// Standard / reverse / etymology-non-freeform use the binary
// understood/misunderstood pair; freeform variants use can-be-used to
// match the higher bar the freeform write path sets (active recall).
// It sets only status and quality; the caller recomputes the interval.
func ApplyMark(log *LearningRecord, markCorrect bool, quizType QuizType) {
	if !markCorrect {
		log.Quality = 1
		log.Status = LearnedStatusMisunderstood
		return
	}
	log.Quality = 4
	if quizType == QuizTypeFreeform {
		log.Status = LearnedStatusCanBeUsed
	} else {
		log.Status = LearnedStatusUnderstood
	}
}

// indexLogByLearnedAt returns the index of the log entry whose LearnedAt
// matches the given YYYY-MM-DD or RFC3339 string, or -1 if none match.
func indexLogByLearnedAt(logs []LearningRecord, learnedAt string) int {
	if learnedAt == "" {
		return -1
	}
	for i, log := range logs {
		if log.LearnedAt.Format("2006-01-02") == learnedAt ||
			log.LearnedAt.Format(time.RFC3339) == learnedAt {
			return i
		}
	}
	return -1
}

// mirrorOverrideToPair handles the freeform-pair case: when QuizType is
// Freeform, the write path appends the same answer into two log lists
// (LearnedLogs+ReverseLogs). After overriding one half we must apply the
// same mutation to the matching entry in the other half so the two stay
// consistent. The same-day match-by-learnedAt is how the lookup pairs
// them — the freeform writer stamps both with the same timestamp.
func mirrorOverrideToPair(expr *LearningHistoryExpression, quizType QuizType, updated LearningRecord) {
	var pair logList
	switch quizType {
	case QuizTypeFreeform:
		pair = listReverse
	default:
		return
	}
	pairLogs := getLogsByList(expr, pair)
	idx := indexLogByLearnedAt(pairLogs, updated.LearnedAt.Format(time.RFC3339))
	if idx < 0 {
		idx = indexLogByLearnedAt(pairLogs, updated.LearnedAt.Format("2006-01-02"))
	}
	if idx < 0 {
		return
	}
	pairLogs[idx].Quality = updated.Quality
	pairLogs[idx].Status = updated.Status
	pairLogs[idx].IntervalDays = updated.IntervalDays
	pairLogs[idx].OverrideInterval = updated.OverrideInterval
	setLogsByList(expr, pair, pairLogs)
}

// logList is an internal enum picking which log slice on a
// LearningHistoryExpression to read/write. Kept private to this file so
// SetLogValues / mirrorOverrideToPair speak the same
// language without exposing the discriminator to the rest of the package.
type logList int

const (
	listLearned logList = iota
	listReverse
	listEtymologyOrigin
	listSentence
)

// PrimaryLogList returns the log list a single SetLogValues call mutates
// for the given quiz type. Freeform identifies its primary list here; the
// secondary (paired) list is handled by mirrorOverrideToPair after the
// primary has been written.
func (qt QuizType) PrimaryLogList() logList {
	switch qt {
	case QuizTypeReverse:
		return listReverse
	case QuizTypeEtymologyOrigin:
		return listEtymologyOrigin
	case QuizTypeSentence:
		return listSentence
	default:
		return listLearned
	}
}

func getLogsByList(expr *LearningHistoryExpression, list logList) []LearningRecord {
	switch list {
	case listReverse:
		return expr.ReverseLogs
	case listEtymologyOrigin:
		return expr.EtymologyOriginLogs
	case listSentence:
		return expr.SentenceLogs
	default:
		return expr.LearnedLogs
	}
}

func setLogsByList(expr *LearningHistoryExpression, list logList, logs []LearningRecord) {
	switch list {
	case listReverse:
		expr.ReverseLogs = logs
	case listEtymologyOrigin:
		expr.EtymologyOriginLogs = logs
	case listSentence:
		expr.SentenceLogs = logs
	default:
		expr.LearnedLogs = logs
	}
}

// SetSkippedAt records a skip for the given quiz type at the given timestamp.
// Returns false if the expression isn't found in any history.
func (u *LearningHistoryUpdater) SetSkippedAt(expression, id string, quizType QuizType, skippedAt string) bool {
	expr := u.FindExpressionByID(id, expression)
	if expr == nil {
		return false
	}
	expr.SkippedAt = expr.SkippedAt.Set(quizType, skippedAt)
	return true
}

// EnsureExpressionStubForSkip creates a learned-log-free stub for the
// expression at (notebookID, storyTitle, sceneTitle) when no entry exists
// yet. The stub holds only the expression name; SetSkippedAt then writes
// the skip timestamp onto it. This is the path the notebook detail page's
// per-type skip checkboxes take when the user clicks Skip on a word that
// hasn't been studied yet — without it, the only way to record a skip
// was UpdateOrCreateExpressionWithQuality, which fabricated a fake
// "quality 5" learned_log entry that pretended the user had answered
// the word correctly.
//
// If the expression already exists anywhere in the history, this is a
// no-op and SetSkippedAt updates the existing record in place.
//
// sceneTitle "" stores the stub at the top-level Expressions list
// (flashcard-style); a non-empty value nests it under that scene.
func (u *LearningHistoryUpdater) EnsureExpressionStubForSkip(
	notebookID, storyTitle, sceneTitle, expression, id string,
) {
	if u.FindExpressionByID(id, expression) != nil {
		return
	}
	stub := LearningHistoryExpression{Expression: expression, ID: id}
	if sceneTitle == "" {
		idx := u.findOrCreateStory(notebookID, storyTitle, flatTypeForStory(storyTitle, sceneTitle))
		u.history[idx].Expressions = append(u.history[idx].Expressions, stub)
		return
	}
	storyIdx := u.findOrCreateStory(notebookID, storyTitle, "")
	sceneIdx := u.findOrCreateScene(storyIdx, sceneTitle)
	u.history[storyIdx].Scenes[sceneIdx].Expressions = append(
		u.history[storyIdx].Scenes[sceneIdx].Expressions, stub,
	)
}

// matchOriginEntry decides whether a learning-history entry is a legacy
// per-origin record (Type=origin, matching expression + sense). The
// etymology-origin schedule is now per-word (invariants L1/L4), so no new
// per-origin entries are written; this predicate and FindOriginExpression
// remain only to resolve any pre-existing per-origin records for the
// analytics/override read-back.
func matchOriginEntry(e *LearningHistoryExpression, origin, sense string) bool {
	return e.Type == LearningExpressionTypeOrigin &&
		strings.EqualFold(strings.TrimSpace(e.Expression), strings.TrimSpace(origin)) &&
		e.Sense == sense
}

// FindOriginExpression returns the learning-history entry for the origin
// identified by (sessionTitle, origin, sense), or nil. It is the ONE lookup
// every surface uses — eligibility, the submit-response learned_at read,
// override, and analytics — so they all resolve the same series the write
// path created. Etymology blocks are flat (one session per block, origins at
// the top level), keyed by (origin, sense) via matchOriginEntry.
func FindOriginExpression(histories []LearningHistory, sessionTitle, origin, sense string) *LearningHistoryExpression {
	normalised := normalizeQuotes(sessionTitle)
	for hi := range histories {
		if normalizeQuotes(histories[hi].Metadata.Title) != normalised {
			continue
		}
		for ei := range histories[hi].Expressions {
			if matchOriginEntry(&histories[hi].Expressions[ei], origin, sense) {
				return &histories[hi].Expressions[ei]
			}
		}
	}
	return nil
}

// AssertNoDuplicateOriginsInSession returns a non-nil error if the given
// session block holds two entries for the same (origin, sense). It guarded the
// old per-origin writer against forking a series; the etymology-origin schedule
// is now per-word (invariants L1/L4), so this remains only as a validity check
// over any pre-existing per-origin records.
func AssertNoDuplicateOriginsInSession(history []LearningHistory, notebookID, sessionTitle string) error {
	normalised := normalizeQuotes(sessionTitle)
	type originKey struct{ origin, sense string }
	for _, h := range history {
		if normalizeQuotes(h.Metadata.Title) != normalised {
			continue
		}
		counts := make(map[originKey]int)
		for _, expr := range h.Expressions {
			if expr.Type != LearningExpressionTypeOrigin {
				continue
			}
			name := strings.ToLower(strings.TrimSpace(expr.Expression))
			if name == "" {
				continue
			}
			counts[originKey{name, expr.Sense}]++
		}
		for key, n := range counts {
			if n > 1 {
				return fmt.Errorf(
					"invariant violation: origin %q (sense %q) appears %d times within notebook %q session %q — refusing to write",
					key.origin, key.sense, n, notebookID, sessionTitle,
				)
			}
		}
	}
	return nil
}

// ClearSkippedAt removes the skip for the given quiz type. The expression
// remains skipped for any other quiz types still set in its SkippedAt map.
func (u *LearningHistoryUpdater) ClearSkippedAt(expression, id string, quizType QuizType) bool {
	expr := u.FindExpressionByID(id, expression)
	if expr == nil {
		return false
	}
	expr.SkippedAt.Clear(quizType)
	return true
}
