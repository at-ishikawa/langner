package notebook

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type LearningHistory struct {
	Metadata    LearningHistoryMetadata     `yaml:"metadata"`
	Scenes      []LearningScene             `yaml:"scenes,omitempty"`
	Expressions []LearningHistoryExpression `yaml:"expressions,omitempty"`
}

type LearningHistoryMetadata struct {
	NotebookID string `yaml:"id"`
	Title      string `yaml:"title"`
	Type       string `yaml:"type,omitempty"`
}

func NewLearningHistories(directory string) (map[string][]LearningHistory, error) {
	return loadYamlFilesAsMap[[]LearningHistory](directory, func(path string, info os.FileInfo) bool {
		return !info.IsDir() && filepath.Ext(path) == ".yml"
	})
}

// ReadLearningHistoryFile loads a single notebook's learning history YAML.
// Use this on the hot path of Skip/Resume RPCs to avoid the cost of
// NewLearningHistories, which walks and parses every file in the directory.
func ReadLearningHistoryFile(path string) ([]LearningHistory, error) {
	return readYamlFile[[]LearningHistory](path)
}

// JournalStoryTitle is the sentinel story title under which grammar (journal)
// learning history is bucketed, analogous to "flashcards" for flashcard cards.
const JournalStoryTitle = "journal"

// isFlatMetadataType reports whether a learning history's Metadata.Type uses
// the flat top-level Expressions shape instead of nested Scenes. Flashcard,
// grammar (journal), and etymology notebooks are all flat: an etymology block
// is one session's origins, keyed by (origin, sense), with no scene level.
func isFlatMetadataType(metadataType string) bool {
	return metadataType == "flashcard" || metadataType == "grammar" || metadataType == LearningHistoryTypeEtymology
}

// LearningHistoryTypeEtymology is the Metadata.Type marker for a flat
// etymology learning-history block (one session's origins).
const LearningHistoryTypeEtymology = "etymology"

// flatTypeForStory returns the flat learning-history Metadata.Type for a
// notebook's sentinel story title, or "" when the notebook uses nested scenes.
func flatTypeForStory(storyTitle, sceneTitle string) string {
	if sceneTitle != "" {
		return ""
	}
	switch storyTitle {
	case "flashcards":
		return "flashcard"
	case JournalStoryTitle:
		return "grammar"
	}
	return ""
}

// CoversTitle reports whether h holds the learning series of an entry shown
// under title. A flashcard history covers every deck title: within one notebook
// a card is identified by its note, and deck titles only group cards for
// display, so regrouping a notebook's decks must not orphan the cards' logs or
// skip flags. Callers pass one notebook's histories, so this never reaches
// another notebook's series. Every other kind matches its title.
func (h LearningHistory) CoversTitle(title string) bool {
	if h.Metadata.Type == "flashcard" {
		return true
	}
	return normalizeQuotes(h.Metadata.Title) == normalizeQuotes(title)
}

func (h LearningHistory) GetLogs(
	notebookTitle, sceneTitle string, definition Note,
) []LearningRecord {
	if !h.CoversTitle(notebookTitle) {
		return nil
	}

	// For flat types (flashcard, grammar), search in expressions directly
	if isFlatMetadataType(h.Metadata.Type) {
		for _, expression := range h.Expressions {
			if !MatchesEntry(&expression, definition.ID, definition.Expression, definition.Definition) {
				continue
			}
			if len(expression.LearnedLogs) > 0 {
				return expression.LearnedLogs
			}
		}
		return nil
	}

	// Search through scenes for the matching scene title
	normalizedSceneTitle := normalizeQuotes(sceneTitle)
	for _, scene := range h.Scenes {
		if normalizeQuotes(scene.Metadata.Title) != normalizedSceneTitle {
			continue
		}

		// Search through expressions in this scene
		for _, expression := range scene.Expressions {
			if !MatchesEntry(&expression, definition.ID, definition.Expression, definition.Definition) {
				continue
			}
			if len(expression.LearnedLogs) > 0 {
				return expression.LearnedLogs
			}
		}
	}
	return nil
}

// GetReverseLogs returns the reverse-quiz learning logs for the matching
// expression. Used to hydrate Note.ReverseLogs for PDF/notebook export so the
// filter can consider both forward and reverse tracks.
func (h LearningHistory) GetReverseLogs(
	notebookTitle, sceneTitle string, definition Note,
) []LearningRecord {
	if !h.CoversTitle(notebookTitle) {
		return nil
	}

	if isFlatMetadataType(h.Metadata.Type) {
		for _, expression := range h.Expressions {
			if !MatchesEntry(&expression, definition.ID, definition.Expression, definition.Definition) {
				continue
			}
			return expression.ReverseLogs
		}
		return nil
	}

	normalizedSceneTitle := normalizeQuotes(sceneTitle)
	for _, scene := range h.Scenes {
		if normalizeQuotes(scene.Metadata.Title) != normalizedSceneTitle {
			continue
		}
		for _, expression := range scene.Expressions {
			if !MatchesEntry(&expression, definition.ID, definition.Expression, definition.Definition) {
				continue
			}
			return expression.ReverseLogs
		}
	}
	return nil
}

// MatchesEntry reports whether a learning-history entry is the one for a
// card identified by (id, expression, originalExpression). A tagged entry
// (non-empty ID) matches ONLY its exact id. A legacy entry (empty ID)
// matches by expression, so pre-migration id-less data still resolves.
func MatchesEntry(e *LearningHistoryExpression, id, expression, originalExpression string) bool {
	if e == nil {
		return false
	}
	matchesExpr := e.Expression == expression || (originalExpression != "" && e.Expression == originalExpression)
	if id == "" {
		// An id-less query — a concept write redirected to the head
		// expression (SaveResult clears the member id), or pre-migration data
		// — matches by expression even against an id-bearing entry, so it
		// lands on the migrated series instead of forking a new id-less
		// duplicate. A genuine homograph always carries an id on the query
		// side, so this never merges two real senses.
		return matchesExpr
	}
	// An id-bearing query matches a tagged entry only on exact id (keeping
	// homograph senses apart) and adopts a legacy id-less entry by expression
	// (the updater then upgrades that entry in place).
	if e.ID != "" {
		return e.ID == id
	}
	return matchesExpr
}

type LearningScene struct {
	Metadata    LearningSceneMetadata `yaml:"metadata"`
	Expressions []LearningHistoryExpression
}

type LearningSceneMetadata struct {
	Title string `yaml:"title"`
}

// LearningRecord represents a single learning event for an expression
type LearningRecord struct {
	Status           LearnedStatus `yaml:"status,omitempty"`
	LearnedAt        Date          `yaml:"learned_at,omitempty"`
	Quality          int           `yaml:"quality,omitempty"`           // 0-5 grade
	ResponseTimeMs   int64         `yaml:"response_time_ms,omitempty"`  // milliseconds
	QuizType         string        `yaml:"quiz_type,omitempty"`         // "freeform" or "notebook"
	IntervalDays     int           `yaml:"interval_days,omitempty"`     // days until next review
	OverrideInterval int           `yaml:"override_interval,omitempty"` // manually-set interval (non-zero = user override)
}

type LearningHistoryExpression struct {
	Expression string `yaml:"expression"`
	// ID is the stable identity of the source entry this log series belongs
	// to. When set, lookups match on ID exactly; when empty (legacy
	// pre-migration data) they fall back to the expression string. See
	// MatchesEntry.
	ID string `yaml:"id,omitempty"`
	// Type distinguishes vocabulary entries from etymology-origin entries
	// when their `expression` strings collide. "" or "vocabulary" means a
	// regular vocab entry; "origin" means an etymology origin. Without
	// this field, an entry with the same name in both senses (e.g. "ego"
	// the English word AND the Latin root) would dedup into one record
	// and the YAML would be ambiguous about which is being tracked.
	// Backward-compatible: legacy entries without Type are treated as
	// vocabulary by all readers.
	Type string `yaml:"type,omitempty"`
	// Sense disambiguates same-session multi-sense etymology origins (e.g.
	// pathos = "feeling" vs pathos = "disease", both in one session). It is
	// part of the canonical origin key alongside (session_title, expression)
	// so each sense keeps its own log series. Empty for vocabulary entries and
	// single-sense origins.
	Sense          string           `yaml:"sense,omitempty"`
	LearnedLogs    []LearningRecord `yaml:"learned_logs"`
	EasinessFactor float64          `yaml:"-"` // derived on the fly from logs

	// Reverse quiz fields - track separately from regular quiz
	ReverseLogs           []LearningRecord `yaml:"reverse_logs,omitempty"`
	ReverseEasinessFactor float64          `yaml:"-"` // derived on the fly from logs

	// Etymology origin quiz fields — the single learning-log series a WORD
	// carries for the etymology-origin quiz. One series per word (invariants
	// L1/L4), regardless of how many origin cards show it; the origin is only
	// presentation grouping and carries no schedule of its own.
	EtymologyOriginLogs           []LearningRecord `yaml:"etymology_origin_logs,omitempty"`
	EtymologyOriginEasinessFactor float64          `yaml:"-"` // derived on the fly from logs

	// SentenceLogs is the Word → Sentence series: one per word (invariants
	// L1/L4), separate from LearnedLogs so a usage miss leaves the word's
	// Word → Meaning schedule untouched.
	SentenceLogs []LearningRecord `yaml:"sentence_logs,omitempty"`

	// SkippedAt records, per quiz type, when the user excluded this expression
	// from that quiz mode. A word skipped only from `reverse` will still appear
	// in `notebook` (standard) and `freeform`. Legacy plain-string YAML values
	// (a single timestamp meaning "skipped from everywhere") are upgraded to a
	// fully-populated map at unmarshal time.
	SkippedAt SkippedAtMap `yaml:"skipped_at,omitempty"`
}

// LearningExpressionType is the discriminator for LearningHistoryExpression.Type.
// "" / "vocabulary" — a vocab word entry (default and legacy).
// "origin" — an etymology origin (root, prefix, suffix).
const (
	LearningExpressionTypeVocabulary = "vocabulary"
	LearningExpressionTypeOrigin     = "origin"
)

// ExpressionTypeForQuizType returns the LearningHistoryExpression.Type value
// the quiz mode operates on. Etymology quiz modes target origin entries;
// every other mode (standard, reverse, freeform) targets vocabulary
// entries. Used by skip/resume and reader lookups so an "ego"-the-vocab
// entry and an "ego"-the-origin entry can coexist in the same scene
// without each kind clobbering the other's logs and skip state.
func ExpressionTypeForQuizType(quizType QuizType) string {
	switch quizType {
	case QuizTypeEtymologyOrigin:
		return LearningExpressionTypeOrigin
	default:
		return LearningExpressionTypeVocabulary
	}
}

// MatchesExpressionType reports whether expr's Type field matches target.
// "vocabulary" matches both empty and "vocabulary" (legacy back-compat);
// "origin" matches only entries explicitly marked "origin".
func MatchesExpressionType(expr *LearningHistoryExpression, target string) bool {
	if expr == nil {
		return false
	}
	switch target {
	case LearningExpressionTypeOrigin:
		return expr.Type == LearningExpressionTypeOrigin
	default:
		return expr.Type == "" || expr.Type == LearningExpressionTypeVocabulary
	}
}

// SkippedAtMap maps a quiz type string (e.g. "reverse", "etymology_freeform")
// to an RFC3339 timestamp marking when that quiz mode's exclusion was set.
type SkippedAtMap map[string]string

// allQuizTypeKeys returns every quiz type string the system can record a
// skip against. Kept private to this file because the canonical list lives
// in quiz_type.go; this helper is only used by the legacy-format upgrade.
func allQuizTypeKeys() []string {
	return []string{
		string(QuizTypeNotebook),
		string(QuizTypeReverse),
		string(QuizTypeFreeform),
		string(QuizTypeEtymologyOrigin),
		string(QuizTypeGrammar),
		string(QuizTypeSentence),
	}
}

// UnmarshalYAML accepts both the new map shape and the pre-migration plain
// string. A bare string upgrades to a map with the timestamp written under
// every quiz type key, matching the old "skipped from everywhere" semantics.
func (m *SkippedAtMap) UnmarshalYAML(value *yaml.Node) error {
	if value == nil {
		return nil
	}
	switch value.Kind {
	case yaml.ScalarNode:
		if value.Value == "" {
			*m = nil
			return nil
		}
		out := make(SkippedAtMap, len(allQuizTypeKeys()))
		for _, k := range allQuizTypeKeys() {
			out[k] = value.Value
		}
		*m = out
		return nil
	case yaml.MappingNode:
		out := make(SkippedAtMap, len(value.Content)/2)
		for i := 0; i+1 < len(value.Content); i += 2 {
			k := value.Content[i].Value
			v := value.Content[i+1].Value
			if k != "" && v != "" {
				out[k] = v
			}
		}
		if len(out) == 0 {
			*m = nil
			return nil
		}
		*m = out
		return nil
	default:
		return fmt.Errorf("skipped_at must be a string or mapping, got kind %d", value.Kind)
	}
}

// IsSkipped reports whether the expression is excluded from the given quiz type.
func (m SkippedAtMap) IsSkipped(quizType QuizType) bool {
	if m == nil {
		return false
	}
	return m[string(quizType)] != ""
}

// IsSkippedAny reports whether the expression is excluded from at least one quiz type.
// Used for UI badges that summarise per-type skips.
func (m SkippedAtMap) IsSkippedAny() bool {
	for _, v := range m {
		if v != "" {
			return true
		}
	}
	return false
}

// SkippedTypes returns the quiz types this expression is excluded from, in
// the canonical order from allQuizTypeKeys.
func (m SkippedAtMap) SkippedTypes() []string {
	if len(m) == 0 {
		return nil
	}
	var out []string
	for _, k := range allQuizTypeKeys() {
		if m[k] != "" {
			out = append(out, k)
		}
	}
	return out
}

// Set records a skip for the given quiz type at the given timestamp.
// Returns the (possibly newly allocated) map so callers writing into a
// nil-valued field get the result back.
func (m SkippedAtMap) Set(quizType QuizType, at string) SkippedAtMap {
	if m == nil {
		m = make(SkippedAtMap)
	}
	m[string(quizType)] = at
	return m
}

// Clear removes the skip for the given quiz type (no-op if not set).
func (m SkippedAtMap) Clear(quizType QuizType) {
	if m == nil {
		return
	}
	delete(m, string(quizType))
}

func (exp LearningHistoryExpression) GetLatestStatus() LearnedStatus {
	if len(exp.LearnedLogs) == 0 {
		return LearnedStatusLearning
	}
	// Get the first element since new logs are prepended
	lastLog := exp.LearnedLogs[0]
	return lastLog.Status
}

// LogSlot returns the quiz type naming the log list (and so the schedule)
// quizType's logs belong to: reverse, etymology_origin and sentence have their
// own lists; every other quiz type (notebook, freeform, grammar, legacy empty)
// shares LearnedLogs and maps to notebook. GetLogsForQuizType,
// SetLogsForQuizType, the DB history reconstruction and the interval repair
// all route through it, so they agree on which logs form one series.
func LogSlot(quizType QuizType) QuizType {
	switch quizType {
	case QuizTypeReverse, QuizTypeEtymologyOrigin, QuizTypeSentence:
		return quizType
	default:
		return QuizTypeNotebook
	}
}

// GetLogsForQuizType returns learning logs for the specified quiz type.
func (exp LearningHistoryExpression) GetLogsForQuizType(quizType QuizType) []LearningRecord {
	switch LogSlot(quizType) {
	case QuizTypeReverse:
		return exp.ReverseLogs
	case QuizTypeEtymologyOrigin:
		return exp.EtymologyOriginLogs
	case QuizTypeSentence:
		return exp.SentenceLogs
	default:
		return exp.LearnedLogs
	}
}

// SetLogsForQuizType sets learning logs for the specified quiz type.
func (exp *LearningHistoryExpression) SetLogsForQuizType(quizType QuizType, logs []LearningRecord) {
	switch LogSlot(quizType) {
	case QuizTypeReverse:
		exp.ReverseLogs = logs
	case QuizTypeEtymologyOrigin:
		exp.EtymologyOriginLogs = logs
	case QuizTypeSentence:
		exp.SentenceLogs = logs
	default:
		exp.LearnedLogs = logs
	}
}

// NeedsForwardReview returns true if the expression needs forward quiz review
// based on spaced repetition algorithm
func (exp LearningHistoryExpression) NeedsForwardReview() bool {
	if len(exp.LearnedLogs) == 0 {
		return true
	}

	lastLog := exp.LearnedLogs[0]

	// Always include misunderstood expressions for review
	if lastLog.Status == LearnedStatusMisunderstood {
		return true
	}

	// Use stored interval if available
	threshold := lastLog.IntervalDays
	if threshold == 0 {
		// Fallback: calculate based on correct streak
		correctCount := 0
		for _, log := range exp.LearnedLogs {
			if log.Status != LearnedStatusMisunderstood && log.Status != LearnedStatusLearning {
				correctCount++
			}
		}
		threshold = GetThresholdDaysFromCount(correctCount)
	}

	// Calculate elapsed days since last review
	now := time.Now()
	elapsed := now.Sub(lastLog.LearnedAt.Time)
	elapsedDays := int(elapsed.Hours() / 24)

	// Need review if elapsed days >= threshold
	return elapsedDays >= threshold
}

// GetEasinessFactorForQuizType returns the easiness factor for the specified quiz type
func (exp LearningHistoryExpression) GetEasinessFactorForQuizType(quizType QuizType) float64 {
	switch quizType {
	case QuizTypeReverse:
		if exp.ReverseEasinessFactor == 0 {
			return DefaultEasinessFactor
		}
		return exp.ReverseEasinessFactor
	case QuizTypeEtymologyOrigin:
		if exp.EtymologyOriginEasinessFactor == 0 {
			return DefaultEasinessFactor
		}
		return exp.EtymologyOriginEasinessFactor
	default:
		if exp.EasinessFactor == 0 {
			return DefaultEasinessFactor
		}
		return exp.EasinessFactor
	}
}

// AddRecordWithQualityForReverse adds a new learning record for reverse quiz with quality data.
func (exp *LearningHistoryExpression) AddRecordWithQualityForReverse(
	calculator IntervalCalculator,
	isCorrect, isKnownWord bool,
	quality int,
	responseTimeMs int64,
	quizType QuizType,
) {
	status := LearnedStatusMisunderstood
	if isCorrect {
		if isKnownWord {
			status = LearnedStatusUnderstood
		} else {
			status = LearnedStatusCanBeUsed
		}
	}

	tentative := LearningRecord{
		Status:         status,
		LearnedAt:      NewDate(),
		Quality:        quality,
		ResponseTimeMs: responseTimeMs,
		QuizType:       string(quizType),
	}
	tentative.IntervalDays, _ = calculator.NextIntervalForWrite(exp.ReverseLogs, tentative)

	exp.ReverseLogs = append([]LearningRecord{tentative}, exp.ReverseLogs...)
}

// NeedsReview reports whether quizType's series (GetLogsForQuizType) is due:
// it has no logs, its newest log is a miss, or the newest log's interval has
// elapsed.
func (exp LearningHistoryExpression) NeedsReview(quizType QuizType) bool {
	logs := exp.GetLogsForQuizType(quizType)
	if len(logs) == 0 {
		return true
	}

	lastLog := logs[0]
	if lastLog.Status == LearnedStatusMisunderstood {
		return true
	}

	threshold := lastLog.IntervalDays
	if threshold == 0 {
		correctCount := 0
		for _, log := range logs {
			if log.Status != LearnedStatusMisunderstood && log.Status != LearnedStatusLearning {
				correctCount++
			}
		}
		threshold = GetThresholdDaysFromCount(correctCount)
	}

	now := time.Now()
	elapsed := now.Sub(lastLog.LearnedAt.Time)
	elapsedDays := int(elapsed.Hours() / 24)
	return elapsedDays >= threshold
}

// HasAnyCorrectAnswer returns true if the expression has at least one correct answer
// in the forward quiz (LearnedLogs). This is used to determine if a word is ready
// for reverse quiz - words should be learned in forward direction first.
func (exp LearningHistoryExpression) HasAnyCorrectAnswer() bool {
	for _, log := range exp.LearnedLogs {
		if log.Status == LearnedStatusUnderstood ||
			log.Status == LearnedStatusCanBeUsed ||
			log.Status == learnedStatusIntuitivelyUsed {
			return true
		}
	}
	return false
}

// HasCorrectStandardAnswer reports whether the word was answered correctly at
// least once in Word → Meaning: a correct LearnedLogs record of quiz type
// notebook (or a legacy record without a quiz type). Freeform and grammar
// records share LearnedLogs but don't count. It is what makes a word eligible
// for Word → Sentence: learn the meaning first, practise using it after.
func (exp LearningHistoryExpression) HasCorrectStandardAnswer() bool {
	for _, log := range exp.LearnedLogs {
		if log.QuizType != "" && log.QuizType != string(QuizTypeNotebook) {
			continue
		}
		if log.Status == LearnedStatusUnderstood ||
			log.Status == LearnedStatusCanBeUsed ||
			log.Status == learnedStatusIntuitivelyUsed {
			return true
		}
	}
	return false
}

// HasAnyCorrectAnswerInAnyDirection returns true if the expression has at
// least one correct answer in either the forward (LearnedLogs) or the
// reverse (ReverseLogs) track. Used by the quiz card gate to decide
// whether a word counts as "studied" (defer to SR interval) or
// "unstudied" (gated by the includeUnstudied toggle). A correct answer
// in any direction is enough — the toggle is meant to gate pristine
// words, not to bypass SR for words the user has already engaged with.
func (exp LearningHistoryExpression) HasAnyCorrectAnswerInAnyDirection() bool {
	if exp.HasAnyCorrectAnswer() {
		return true
	}
	for _, log := range exp.ReverseLogs {
		if log.Status == LearnedStatusUnderstood ||
			log.Status == LearnedStatusCanBeUsed ||
			log.Status == learnedStatusIntuitivelyUsed {
			return true
		}
	}
	return false
}

// HasFreeformAnswer returns true if the expression has at least one freeform quiz
// answer recorded in LearnedLogs. Vocabulary words must be answered in freeform mode
// first before becoming eligible for standard or reverse quizzes.
func (exp LearningHistoryExpression) HasFreeformAnswer() bool {
	for _, log := range exp.LearnedLogs {
		if log.QuizType == string(QuizTypeFreeform) {
			return true
		}
	}
	return false
}

// HasCorrectEtymologyAnswer returns true if the origin has at least one
// correct answer in its etymology-origin log series.
func (exp LearningHistoryExpression) HasCorrectEtymologyAnswer() bool {
	isCorrect := func(s LearnedStatus) bool {
		return s == LearnedStatusUnderstood ||
			s == LearnedStatusCanBeUsed ||
			s == learnedStatusIntuitivelyUsed
	}
	for _, log := range exp.EtymologyOriginLogs {
		if isCorrect(log.Status) {
			return true
		}
	}
	return false
}

// NeedsReverseReview returns true if the expression needs reverse quiz review
// based on spaced repetition algorithm
func (exp LearningHistoryExpression) NeedsReverseReview() bool {
	if len(exp.ReverseLogs) == 0 {
		return true
	}

	lastLog := exp.ReverseLogs[0]

	// Always include misunderstood expressions for review
	if lastLog.Status == LearnedStatusMisunderstood {
		return true
	}

	// Use stored interval if available
	threshold := lastLog.IntervalDays
	if threshold == 0 {
		// Fallback: calculate based on correct streak
		correctCount := 0
		for _, log := range exp.ReverseLogs {
			if log.Status != LearnedStatusMisunderstood && log.Status != LearnedStatusLearning {
				correctCount++
			}
		}
		threshold = GetThresholdDaysFromCount(correctCount)
	}

	// Calculate elapsed days since last review
	// LearnedAt is stored as RFC3339 timestamp, so we can calculate actual elapsed time
	now := time.Now()
	elapsed := now.Sub(lastLog.LearnedAt.Time)
	elapsedDays := int(elapsed.Hours() / 24)

	// Need review if elapsed days >= threshold
	return elapsedDays >= threshold
}

// AddRecordWithQuality adds a new learning record with quality data to
// quizType's series (LogSlot): LearnedLogs for notebook / freeform / grammar,
// SentenceLogs for sentence.
func (exp *LearningHistoryExpression) AddRecordWithQuality(
	calculator IntervalCalculator,
	isCorrect, isKnownWord bool,
	quality int,
	responseTimeMs int64,
	quizType QuizType,
) {
	status := LearnedStatusMisunderstood
	if isCorrect {
		if isKnownWord {
			status = LearnedStatusUnderstood
		} else {
			status = LearnedStatusCanBeUsed
		}
	}

	tentative := LearningRecord{
		Status:         status,
		LearnedAt:      NewDate(),
		Quality:        quality,
		ResponseTimeMs: responseTimeMs,
		QuizType:       string(quizType),
	}
	logs := exp.GetLogsForQuizType(quizType)
	tentative.IntervalDays, _ = calculator.NextIntervalForWrite(logs, tentative)

	exp.SetLogsForQuizType(quizType, append([]LearningRecord{tentative}, logs...))
}

// IsExpressionSkipped checks whether a note is excluded from the given quiz
// type. Per-type skips replaced the old "skipped from everything" string —
// each call site supplies the quiz mode it's filtering for.
func IsExpressionSkipped(histories []LearningHistory, event, sceneTitle string, expression, definition, id string, quizType QuizType) bool {
	for _, hist := range histories {
		if !hist.CoversTitle(event) {
			continue
		}
		if hist.Metadata.Type == "flashcard" {
			for _, expr := range hist.Expressions {
				if MatchesEntry(&expr, id, expression, definition) {
					return expr.SkippedAt.IsSkipped(quizType)
				}
			}
			continue
		}
		for _, scene := range hist.Scenes {
			if scene.Metadata.Title != sceneTitle {
				continue
			}
			for _, expr := range scene.Expressions {
				if MatchesEntry(&expr, id, expression, definition) {
					return expr.SkippedAt.IsSkipped(quizType)
				}
			}
		}
	}
	return false
}

// Validate validates a LearningHistoryExpression
func (exp *LearningHistoryExpression) Validate(location string) []ValidationError {
	var errors []ValidationError

	// Check if expression is not empty
	if strings.TrimSpace(exp.Expression) == "" {
		errors = append(errors, ValidationError{
			Location: location,
			Message:  "expression field is empty",
		})
		return errors
	}

	// Skip validation if no learned_logs
	if len(exp.LearnedLogs) == 0 {
		return errors
	}

	// Validate learned logs
	validStatuses := map[LearnedStatus]bool{
		LearnedStatusLearning:        true,
		LearnedStatusMisunderstood:   true,
		LearnedStatusUnderstood:      true,
		LearnedStatusCanBeUsed:       true,
		learnedStatusIntuitivelyUsed: true,
	}

	var prevDate time.Time

	for logIdx, log := range exp.LearnedLogs {
		logLocation := fmt.Sprintf("%s -> log[%d]", location, logIdx)

		// Validate status
		if !validStatuses[log.Status] {
			errors = append(errors, ValidationError{
				Location: logLocation,
				Message:  fmt.Sprintf("invalid status: %q", log.Status),
				Suggestions: []string{
					"valid statuses are: '', 'misunderstood', 'understood', 'usable', 'intuitive'",
				},
			})
		}

		// Validate date format and required field
		if log.LearnedAt.IsZero() {
			errors = append(errors, ValidationError{
				Location: logLocation,
				Message:  "learned_at is required but missing or invalid",
				Suggestions: []string{
					"use format YYYY-MM-DD",
				},
			})
			continue
		}

		// Check chronological order (logs should be sorted newest first)
		if logIdx > 0 && log.LearnedAt.After(prevDate) {
			errors = append(errors, ValidationError{
				Location: logLocation,
				Message:  fmt.Sprintf("learned_logs not in chronological order (newest first): %s comes after %s", log.LearnedAt.Format("2006-01-02"), prevDate.Format("2006-01-02")),
				Suggestions: []string{
					"sort learned_logs by date in descending order (newest first)",
				},
			})
		}
		prevDate = log.LearnedAt.Time
	}

	return errors
}

// Validate validates a LearningScene
func (scene *LearningScene) Validate(location string) []ValidationError {
	var errors []ValidationError

	for exprIdx, expr := range scene.Expressions {
		exprLocation := fmt.Sprintf("%s -> expression[%d]: %s", location, exprIdx, expr.Expression)
		if exprErrors := expr.Validate(exprLocation); len(exprErrors) > 0 {
			errors = append(errors, exprErrors...)
		}
	}

	return errors
}

// Validate validates a LearningHistory
func (h *LearningHistory) Validate(location string) []ValidationError {
	var errors []ValidationError

	// For flat types (flashcard, grammar), validate expressions directly
	if isFlatMetadataType(h.Metadata.Type) {
		for exprIdx, expr := range h.Expressions {
			exprLocation := fmt.Sprintf("%s -> expression[%d]: %s", location, exprIdx, expr.Expression)
			if exprErrors := expr.Validate(exprLocation); len(exprErrors) > 0 {
				errors = append(errors, exprErrors...)
			}
		}

		// Check for duplicate expressions in flat format. Key by
		// (expression, id, sense) so two entries that share a spelling but
		// carry distinct ids (e.g. two senses of "bank") or distinct senses
		// (multi-sense etymology origins in one session) are NOT flagged as
		// duplicates — they are separate log series.
		type flatKey struct{ expression, id, sense string }
		expressionSeen := make(map[flatKey]bool)
		for _, expr := range h.Expressions {
			expression := strings.TrimSpace(expr.Expression)
			if expression == "" {
				continue
			}
			key := flatKey{expression, expr.ID, expr.Sense}
			if expressionSeen[key] {
				errors = append(errors, ValidationError{
					Location: location,
					Message:  fmt.Sprintf("duplicate expression %q in flat learning history", expression),
				})
			}
			expressionSeen[key] = true
		}

		return errors
	}

	// For story type (default), validate scenes
	for sceneIdx, scene := range h.Scenes {
		sceneLocation := fmt.Sprintf("%s -> scene[%d]: %s", location, sceneIdx, scene.Metadata.Title)
		if sceneErrors := scene.Validate(sceneLocation); len(sceneErrors) > 0 {
			errors = append(errors, sceneErrors...)
		}
	}

	// Check for duplicate expressions across different scenes in the same
	// episode. Key by (name, type) so a vocab entry and an etymology-origin
	// entry that share a name (e.g. vocab "peer" + Latin root "peer") are
	// allowed to coexist; the rest of the codebase already treats them as
	// distinct via the same composite key.
	// Key by (name, type, id) so two entries that share a spelling but
	// carry distinct ids are allowed to coexist across scenes; only
	// genuinely same-identity duplicates (same name+type and same id, or
	// both id-less legacy) are reported.
	type exprKey struct{ name, typ, id string }
	normaliseType := func(t string) string {
		if t == LearningExpressionTypeVocabulary {
			return ""
		}
		return t
	}
	episodeExpressions := make(map[exprKey][]string) // (name, typ, id) -> list of scene titles
	for _, scene := range h.Scenes {
		sceneTitle := strings.TrimSpace(scene.Metadata.Title)
		for _, expr := range scene.Expressions {
			expression := strings.TrimSpace(expr.Expression)
			if expression == "" {
				continue
			}
			episodeExpressions[exprKey{name: expression, typ: normaliseType(expr.Type), id: expr.ID}] = append(
				episodeExpressions[exprKey{name: expression, typ: normaliseType(expr.Type), id: expr.ID}], sceneTitle,
			)
		}
	}

	// Report duplicates across scenes
	for key, scenes := range episodeExpressions {
		if len(scenes) > 1 {
			errors = append(errors, ValidationError{
				Location: location,
				Message:  fmt.Sprintf("expression %q appears in multiple scenes: %v", key.name, scenes),
				Suggestions: []string{
					"run validate --fix to merge duplicate expressions",
				},
			})
		}
	}

	return errors
}
