package analytics

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// YAMLRepository reads quiz history from on-disk learning_notes YAML
// files. It walks every history once per call and caches nothing — the
// directory is small enough that a fresh read per request is fine, and
// it keeps the implementation simple.
//
// The optional resolver populates WrongWord.Meaning / ExampleSentence /
// NotebookKind from the source notebooks. Without it the YAML repo
// still works — meanings are simply blank in the response.
type YAMLRepository struct {
	directory string
	resolver  MetadataResolver
	// store, when set, is the DB-backed READ side: analytics reads every
	// attempt from the database through it instead of re-parsing the YAML
	// learning_notes files. It returns the identical
	// map[notebookID][]LearningHistory shape NewLearningHistories produced,
	// so allAttempts flattens it the same way regardless of source. Nil in
	// YAML-only mode. Reading through the same store the quiz service uses
	// keeps analytics symmetric with how logs are written and looked up
	// (learning-history invariant L2).
	store learning.HistoryStore
}

// NewYAMLRepository returns an analytics Repository backed by the YAML
// learning history files under directory.
func NewYAMLRepository(directory string) *YAMLRepository {
	return &YAMLRepository{directory: directory, resolver: NoMetadataResolver()}
}

// WithHistoryStore returns a copy of the repository that reads attempts from
// the given DB-backed history store instead of the YAML files. Pass nil to
// keep reading YAML. Used by bootstrap once the database is connected.
func (r *YAMLRepository) WithHistoryStore(store learning.HistoryStore) *YAMLRepository {
	cp := *r
	cp.store = store
	return &cp
}

// WithMetadataResolver returns a copy of the repository that consults
// the given resolver when building wrong-word cards. Use
// notebook.NewMetadataResolver(reader) in production wiring.
func (r *YAMLRepository) WithMetadataResolver(m MetadataResolver) *YAMLRepository {
	if m == nil {
		m = NoMetadataResolver()
	}
	cp := *r
	cp.resolver = m
	return &cp
}

// yamlAttempt carries one record from the YAML files with enough context
// to filter by notebook/quiz type and look up the parent expression for
// the per-day detail view.
type yamlAttempt struct {
	NotebookID    string
	NotebookTitle string
	SceneTitle    string
	// ID is the learning entry's stable source-entry id (see
	// LearningHistoryExpression.ID). Empty for legacy id-less entries, which
	// fall back to keying by Expression exactly as before.
	ID             string
	Expression     string
	ExpressionType string
	QuizType       string
	// Skipped is true when the expression's SkippedAt map has a non-empty
	// timestamp for this attempt's QuizType. Captured at load time so the
	// per-day detail builder doesn't need to re-walk the history files to
	// answer "is this card currently excluded".
	Skipped bool
	// IntervalDays is the record's stored spaced-repetition interval, used
	// by the Trends level-box aggregation.
	IntervalDays int
	// Seq is the attempt's stable encounter order across the whole load
	// (history files walked in sorted filename order, then each expression's
	// log slots in fixed order: LearnedLogs, ReverseLogs, EtymologyOriginLogs, SentenceLogs).
	// It is the deterministic final tiebreak for the Day Detail card list so a
	// word that was wrong in two quiz modes on the same instant always sorts
	// the same way regardless of Go's map-iteration order — each card still
	// keeps its own recorded QuizType (invariant L3).
	Seq     int
	Attempt Attempt
}

// allAttempts loads every record from every history file, flattens them,
// and applies notebook/quiz-type filters. The result is unsorted. Source is
// the DB store when one is installed, otherwise the on-disk YAML files; both
// yield the same map shape so the flattening below is source-agnostic.
func (r *YAMLRepository) allAttempts(ctx context.Context, filters Filters) ([]yamlAttempt, error) {
	return r.attemptsInRange(ctx, filters, time.Time{}, time.Time{})
}

// attemptsInRange is allAttempts scoped to [from, to). The load is narrowed to
// what the caller needs so a view doesn't pull the whole log table: a notebook
// filter reads only that notebook (LoadForNotebooks — used by WordHistory), and
// a date window reads only that window's logs (LoadForDateRange — used by the
// daily view). With neither it falls back to the whole history (Trends and the
// unfiltered Day Detail need each series' pre-window state, so they can't be
// date-scoped). A zero from/to means unbounded on that end.
func (r *YAMLRepository) attemptsInRange(ctx context.Context, filters Filters, from, to time.Time) ([]yamlAttempt, error) {
	histories, err := r.scopedHistories(ctx, filters, from, to)
	if err != nil {
		return nil, fmt.Errorf("load learning histories: %w", err)
	}
	var out []yamlAttempt
	// The map key is the learning-history filename (one file per notebook),
	// which is the canonical notebook identity — the same value the DB path
	// stores as source_notebook_id. Metadata.Title/id are per-episode
	// (e.g. "Friends S01E01"), so grouping the analytics "notebook"
	// dimension on them would split one notebook into many chapters.
	//
	// Walk the files in sorted name order so the flattened result — and every
	// yamlAttempt.Seq derived from it — is deterministic instead of following
	// Go's randomized map iteration.
	notebookNames := make([]string, 0, len(histories))
	for notebookName := range histories {
		notebookNames = append(notebookNames, notebookName)
	}
	sort.Strings(notebookNames)
	for _, notebookName := range notebookNames {
		if filters.NotebookID != "" && filters.NotebookID != notebookName {
			continue
		}
		for _, h := range histories[notebookName] {
			collectExpressions(h, notebookName, filters.QuizType, &out)
		}
	}
	// Stamp each attempt's stable encounter order (see yamlAttempt.Seq).
	for i := range out {
		out[i].Seq = i
	}
	return out, nil
}

// loadHistories is the single READ entry point: DB store when installed,
// otherwise the YAML learning_notes files. Both return the identical
// map[notebookID][]LearningHistory shape.
func (r *YAMLRepository) loadHistories(ctx context.Context, userID int64) (map[string][]notebook.LearningHistory, error) {
	if r.store != nil {
		// The DB store has no unbounded read: enumerate the notebooks that have
		// history (a cheap indexed-column DISTINCT) and issue a scoped read for
		// exactly those. Result is identical to loading everything, but every SQL
		// read carries a notebook scope. (Trends and the unfiltered Day Detail
		// need each series' full pre-window state, so they can't be date-scoped —
		// hence all notebooks rather than a window here.) Both reads are scoped to
		// the requesting user (auth Phase 2).
		ids, err := r.store.NotebookIDs(ctx, userID)
		if err != nil {
			return nil, fmt.Errorf("list notebook ids: %w", err)
		}
		return r.store.LoadForNotebooks(ctx, ids, userID)
	}
	return notebook.NewLearningHistories(r.directory)
}

// scopedHistories chooses the narrowest DB read that still serves the request:
// notebook-scoped when a notebook filter is set, else date-scoped when a window
// is given, else the whole history. In YAML mode the reader is local so there's
// no egress to save — it loads all and (for the notebook case) filters.
func (r *YAMLRepository) scopedHistories(ctx context.Context, filters Filters, from, to time.Time) (map[string][]notebook.LearningHistory, error) {
	if filters.NotebookID != "" {
		if r.store != nil {
			return r.store.LoadForNotebooks(ctx, []string{filters.NotebookID}, filters.UserID)
		}
		all, err := notebook.NewLearningHistories(r.directory)
		if err != nil {
			return nil, err
		}
		if h, ok := all[filters.NotebookID]; ok {
			return map[string][]notebook.LearningHistory{filters.NotebookID: h}, nil
		}
		return map[string][]notebook.LearningHistory{}, nil
	}
	if r.store != nil && (!from.IsZero() || !to.IsZero()) {
		return r.store.LoadForDateRange(ctx, from, to, filters.UserID)
	}
	return r.loadHistories(ctx, filters.UserID)
}

func collectExpressions(
	h notebook.LearningHistory,
	notebookName, quizTypeFilter string,
	out *[]yamlAttempt,
) {
	// Flashcards have expressions at the top level; stories nest them under
	// scenes. The episode title (h.Metadata.Title) becomes the scene
	// breadcrumb for top-level expressions so the per-day card keeps its
	// context while the notebook dimension stays at the file level.
	for _, exp := range h.Expressions {
		appendExpressionAttempts(exp, notebookName, h.Metadata.Title, quizTypeFilter, out)
	}
	for _, scene := range h.Scenes {
		sceneTitle := scene.Metadata.Title
		if h.Metadata.Title != "" && sceneTitle != "" {
			sceneTitle = h.Metadata.Title + " / " + sceneTitle
		} else if sceneTitle == "" {
			sceneTitle = h.Metadata.Title
		}
		for _, exp := range scene.Expressions {
			appendExpressionAttempts(exp, notebookName, sceneTitle, quizTypeFilter, out)
		}
	}
}

// appendExpressionAttempts flattens one expression's log slots into
// yamlAttempts. A slot (LearnedLogs, ReverseLogs, …) is a STORAGE detail
// shared by several quiz modes — e.g. notebook, freeform, and grammar all
// share LearnedLogs (see GetLogsForQuizType) — not the attempt's type. Each
// record carries its own QuizType field, stamped by the writer
// (AddRecordWithQuality); that recorded value, not the slot it lives in, is
// the label every downstream surface (Trends, Day Detail, History) must
// show. Grouping by slot and stamping the slot's default type would (and
// did) mislabel every grammar and freeform attempt as generic "notebook".
func appendExpressionAttempts(
	exp notebook.LearningHistoryExpression,
	notebookName, sceneTitle, quizTypeFilter string,
	out *[]yamlAttempt,
) {
	slots := []struct {
		defaultType string
		records     []notebook.LearningRecord
	}{
		{string(notebook.QuizTypeNotebook), exp.LearnedLogs},
		{string(notebook.QuizTypeReverse), exp.ReverseLogs},
		{string(notebook.QuizTypeEtymologyOrigin), exp.EtymologyOriginLogs},
		{string(notebook.QuizTypeSentence), exp.SentenceLogs},
	}
	for _, slot := range slots {
		for _, rec := range slot.records {
			if rec.LearnedAt.IsZero() {
				continue
			}
			// The record's own recorded type is authoritative; the slot's
			// default only backfills legacy records written before
			// LearningRecord.QuizType existed.
			quizType := rec.QuizType
			if quizType == "" {
				quizType = slot.defaultType
			}
			if quizTypeFilter != "" && quizTypeFilter != quizType {
				continue
			}
			skipped := exp.SkippedAt.IsSkipped(notebook.QuizType(quizType))
			*out = append(*out, yamlAttempt{
				NotebookID:     notebookName,
				NotebookTitle:  notebookName,
				SceneTitle:     sceneTitle,
				ID:             exp.ID,
				Expression:     exp.Expression,
				ExpressionType: exp.Type,
				QuizType:       quizType,
				Skipped:        skipped,
				IntervalDays:   rec.IntervalDays,
				Attempt: Attempt{
					LearnedAt: rec.LearnedAt.Time,
					QuizType:  quizType,
					IsWrong:   rec.Status == notebook.LearnedStatusMisunderstood,
					Quality:   rec.Quality,
					Status:    string(rec.Status),
				},
			})
		}
	}
}

// wordKey identifies one word × mode log series for the per-day grouping.
// The discriminator field holds the entry's stable id when present, else
// its expression — so two same-spelling ids stay in separate series while
// legacy id-less entries group by spelling exactly as before.
type wordKey struct {
	notebookID    string
	discriminator string
	quizType      string
}

// attemptSeriesKey returns the canonical grouping key for an attempt: keyed
// by id when the entry carries one, otherwise by expression (legacy).
func attemptSeriesKey(a yamlAttempt) wordKey {
	return wordKey{
		notebookID:    a.NotebookID,
		discriminator: seriesDiscriminator(a.ID, a.Expression),
		quizType:      a.QuizType,
	}
}

// attemptMatchesRef reports whether an attempt belongs to the series a
// WordRef identifies. When the ref carries an id, match id exactly; else
// fall back to the expression (legacy id-less lookups).
func attemptMatchesRef(a yamlAttempt, ref WordRef) bool {
	if ref.ID != "" {
		return a.ID == ref.ID
	}
	return a.Expression == ref.Expression
}

// seriesDiscriminator is the single rule mapping (id, expression) to the
// per-series discriminator: the id when present, else the expression. Used
// on both the analytics read grouping and the Trends word-identity keys so
// the id-vs-expression fallback lives in one place.
func seriesDiscriminator(id, expression string) string {
	if id != "" {
		return id
	}
	return expression
}

// DailySummaries aggregates per-day rollups. rangeDays == 0 means
// "all time"; otherwise records older than now-rangeDays are dropped.
func (r *YAMLRepository) DailySummaries(ctx context.Context, rangeDays int, filters Filters) ([]DailySummary, error) {
	cutoff := rangeCutoff(rangeDays)
	// Scope the DB read to the window (the daily view's dominant egress). The
	// loop below still applies cutoff, so YAML mode (unscoped) stays correct.
	attempts, err := r.attemptsInRange(ctx, filters, cutoff, time.Time{})
	if err != nil {
		return nil, err
	}

	type bucket struct {
		total     int
		wrong     int
		notebooks map[string]struct{}
		quizTypes map[string]struct{}
	}
	buckets := map[string]*bucket{}
	for _, a := range attempts {
		if !cutoff.IsZero() && a.Attempt.LearnedAt.Before(cutoff) {
			continue
		}
		key := dayKey(a.Attempt.LearnedAt)
		b, ok := buckets[key]
		if !ok {
			b = &bucket{
				notebooks: map[string]struct{}{},
				quizTypes: map[string]struct{}{},
			}
			buckets[key] = b
		}
		b.total++
		if a.Attempt.IsWrong {
			b.wrong++
		}
		b.notebooks[a.NotebookID] = struct{}{}
		b.quizTypes[a.QuizType] = struct{}{}
	}

	out := make([]DailySummary, 0, len(buckets))
	for key, b := range buckets {
		date, _ := time.Parse("2006-01-02", key)
		out = append(out, DailySummary{
			Date:          date,
			WrongCount:    b.wrong,
			TotalCount:    b.total,
			NotebookCount: len(b.notebooks),
			QuizTypes:     sortedKeys(b.quizTypes),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date.After(out[j].Date) })
	return out, nil
}

// DayDetail returns the wrong words on day plus prev/next day pointers.
func (r *YAMLRepository) DayDetail(ctx context.Context, day time.Time, filters Filters) (DayDetail, error) {
	attempts, err := r.allAttempts(ctx, filters)
	if err != nil {
		return DayDetail{}, err
	}

	dayStr := dayKey(day)
	resolver := forRequest(ctx, r.resolver)
	// Index attempts by (notebookID, id-or-expression, quizType) so we can
	// find each word's full log to compute streak/pattern. Two entries that
	// share a spelling but carry different ids form two independent series;
	// legacy id-less entries fall back to keying by expression exactly as
	// before (see attemptSeriesKey).
	byWord := map[wordKey][]yamlAttempt{}
	dayHas := map[string]bool{} // YYYY-MM-DD -> seen activity
	summary := DailySummary{Date: truncToDay(day)}
	notebooks := map[string]struct{}{}
	quizTypes := map[string]struct{}{}

	for _, a := range attempts {
		key := dayKey(a.Attempt.LearnedAt)
		dayHas[key] = true
		wk := attemptSeriesKey(a)
		byWord[wk] = append(byWord[wk], a)
		if key == dayStr {
			summary.TotalCount++
			if a.Attempt.IsWrong {
				summary.WrongCount++
			}
			notebooks[a.NotebookID] = struct{}{}
			quizTypes[a.QuizType] = struct{}{}
		}
	}
	summary.NotebookCount = len(notebooks)
	summary.QuizTypes = sortedKeys(quizTypes)

	// Collect wrong words for the day. Each card is paired with its hit
	// attempt's stable encounter order (Seq) so the final sort is fully
	// deterministic even though byWord is iterated in Go's randomized map
	// order.
	type dayCard struct {
		word WrongWord
		seq  int
	}
	var cards []dayCard
	for _, records := range byWord {
		// records ordered as encountered; sort by LearnedAt desc to keep
		// newest-first invariant required by streak helpers.
		sort.Slice(records, func(i, j int) bool {
			return records[i].Attempt.LearnedAt.After(records[j].Attempt.LearnedAt)
		})
		// Find the attempt on `day` (latest one on that day).
		var hit *yamlAttempt
		var hitIdx int
		for i := range records {
			if dayKey(records[i].Attempt.LearnedAt) == dayStr && records[i].Attempt.IsWrong {
				hit = &records[i]
				hitIdx = i
				break
			}
		}
		if hit == nil {
			continue
		}
		// Compute streak from this attempt's perspective: treat the matched
		// attempt as the newest. Records older than the day-of-attempt are
		// the "before" run.
		fromHit := make([]Attempt, 0, len(records)-hitIdx)
		for i := hitIdx; i < len(records); i++ {
			fromHit = append(fromHit, records[i].Attempt)
		}
		meta := resolver.Resolve(ctx, hit.NotebookID, hit.ID, hit.Expression, hit.ExpressionType, hit.QuizType)
		cards = append(cards, dayCard{
			seq: hit.Seq,
			word: WrongWord{
				ID:                    hit.ID,
				Expression:            hit.Expression,
				NotebookID:            hit.NotebookID,
				NotebookTitle:         hit.NotebookTitle,
				SceneTitle:            hit.SceneTitle,
				QuizType:              hit.QuizType,
				RecentPattern:         RecentPattern(fromHit),
				CurrentWrongStreak:    CurrentWrongStreak(fromHit),
				PreviousCorrectStreak: PreviousCorrectStreak(fromHit),
				CurrentStatus:         hit.Attempt.Status,
				LearnedAt:             hit.Attempt.LearnedAt,
				Meaning:               meta.Meaning,
				ExampleSentence:       meta.ExampleSentence,
				NotebookKind:          meta.NotebookKind,
				Skipped:               hit.Skipped,
				RelatedGroups:         meta.RelatedGroups,
				DisplayExpression:     meta.DisplayExpression,
			},
		})
	}
	// Newest failure first. Ties (same word wrong in two quiz modes on the same
	// instant) fall back to expression, then to the hit attempt's stable
	// encounter order (Seq) — never to Go's map-iteration order. Each card
	// keeps its own recorded QuizType, so this only fixes the ORDER of two
	// distinct, correctly-labeled cards (invariant L3), it never relabels one.
	sort.Slice(cards, func(i, j int) bool {
		if !cards[i].word.LearnedAt.Equal(cards[j].word.LearnedAt) {
			return cards[i].word.LearnedAt.After(cards[j].word.LearnedAt)
		}
		if cards[i].word.Expression != cards[j].word.Expression {
			return cards[i].word.Expression < cards[j].word.Expression
		}
		return cards[i].seq < cards[j].seq
	})
	wrong := make([]WrongWord, len(cards))
	for i, c := range cards {
		wrong[i] = c.word
	}

	// Find prev/next dates with activity (regardless of correct/wrong) matching filters.
	prev, next := adjacentDates(dayHas, day)

	return DayDetail{
		Summary:      summary,
		WrongWords:   wrong,
		PreviousDate: prev,
		NextDate:     next,
	}, nil
}

// WordHistory returns every attempt for a single (notebook, expression, quiz_type) triple.
func (r *YAMLRepository) WordHistory(ctx context.Context, ref WordRef) (WordHistory, error) {
	attempts, err := r.allAttempts(ctx, Filters{NotebookID: ref.NotebookID, QuizType: ref.QuizType, UserID: ref.UserID})
	if err != nil {
		return WordHistory{}, err
	}
	var matched []yamlAttempt
	var notebookTitle string
	for _, a := range attempts {
		if !attemptMatchesRef(a, ref) {
			continue
		}
		matched = append(matched, a)
		notebookTitle = a.NotebookTitle
	}
	sort.Slice(matched, func(i, j int) bool {
		return matched[i].Attempt.LearnedAt.After(matched[j].Attempt.LearnedAt)
	})
	flat := make([]Attempt, len(matched))
	for i, m := range matched {
		flat[i] = m.Attempt
	}
	entries := make([]AttemptEntry, len(matched))
	for i, m := range matched {
		streakWrong, streakCorrect := StreakBeforeAttempt(flat, i)
		result := PatternCorrect
		if m.Attempt.IsWrong {
			result = PatternWrong
		}
		entries[i] = AttemptEntry{
			Date:                m.Attempt.LearnedAt,
			QuizType:            m.QuizType,
			Result:              result,
			Quality:             m.Attempt.Quality,
			StreakBeforeWrong:   streakWrong,
			StreakBeforeCorrect: streakCorrect,
		}
	}

	currentStatus := ""
	resultID := ref.ID
	if len(matched) > 0 {
		currentStatus = matched[0].Attempt.Status
		if resultID == "" {
			resultID = matched[0].ID
		}
	}
	return WordHistory{
		ID:                 resultID,
		Expression:         ref.Expression,
		NotebookID:         ref.NotebookID,
		NotebookTitle:      notebookTitle,
		CurrentStatus:      currentStatus,
		CurrentWrongStreak: CurrentWrongStreak(flat),
		Attempts:           entries,
	}, nil
}

// Trends loads the attempts in the query's date window matching the
// notebook/quiz filters and delegates to ComputeTrends. Since the end-of-range
// backlog snapshot was removed, the aggregation no longer needs each series'
// full pre-window history — so the read is scoped to [Start, End], a bounded,
// index-friendly query instead of a whole-history scan.
func (r *YAMLRepository) Trends(ctx context.Context, q TrendsQuery) (TrendsResult, error) {
	var endExcl time.Time
	if !q.End.IsZero() {
		endExcl = time.Date(q.End.Year(), q.End.Month(), q.End.Day(), 0, 0, 0, 0, q.End.Location()).AddDate(0, 0, 1)
	}
	attempts, err := r.attemptsInRange(ctx, q.Filters, q.Start, endExcl)
	if err != nil {
		return TrendsResult{}, err
	}
	trendAttempts := make([]TrendAttempt, 0, len(attempts))
	for _, a := range attempts {
		trendAttempts = append(trendAttempts, TrendAttempt{
			ID:            a.ID,
			Expression:    a.Expression,
			NotebookID:    a.NotebookID,
			NotebookTitle: a.NotebookTitle,
			QuizType:      a.QuizType,
			Status:        a.Attempt.Status,
			Quality:       a.Attempt.Quality,
			IntervalDays:  a.IntervalDays,
			LearnedAt:     a.Attempt.LearnedAt,
		})
	}
	return ComputeTrends(trendAttempts, q), nil
}

func rangeCutoff(rangeDays int) time.Time {
	if rangeDays <= 0 {
		return time.Time{}
	}
	return time.Now().UTC().AddDate(0, 0, -rangeDays)
}

// dayKey returns the YYYY-MM-DD bucket for an instant, using the time's
// stored zone. LearningRecord.LearnedAt is written via time.Now() so the
// record carries the server's local zone — the user thinks of an
// evening answer as "today" in their zone, not whatever UTC was when
// they hit submit. The frontend renders the URL date with the same
// local-zone semantics; see frontend/src/app/quiz/complete/page.tsx for
// the matching "today" computation on the Quiz Complete deep link.
func dayKey(t time.Time) string {
	return t.Format("2006-01-02")
}

func truncToDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func sortedKeys(m map[string]struct{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func adjacentDates(have map[string]bool, target time.Time) (prev, next time.Time) {
	targetKey := dayKey(target)
	keys := make([]string, 0, len(have))
	for k := range have {
		if k == targetKey {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys) // ascending
	for _, k := range keys {
		if k < targetKey {
			d, _ := time.Parse("2006-01-02", k)
			if prev.IsZero() || d.After(prev) {
				prev = d
			}
		} else {
			d, _ := time.Parse("2006-01-02", k)
			if next.IsZero() || d.Before(next) {
				next = d
			}
		}
	}
	return prev, next
}
