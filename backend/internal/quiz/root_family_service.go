package quiz

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// rootFamilyRecentWindow is how far back a family answered correctly counts
// as "just answered right": such a family is used as a companion only as a
// last resort (the same rule, and default window, as Relearn).
const rootFamilyRecentWindow = 12 * time.Hour

// SetRootFamilyRepository installs the store of the Root Family quiz's
// per-family series and exclusions. Without it (no database) the quiz fails
// with RFQ-112.
func (s *Service) SetRootFamilyRepository(repo learning.RootFamilyRepository) {
	s.rootFamilyRepo = repo
}

// rootFamilyCatalog is every root family of the etymology notebooks the user
// can see, with the notebooks' display names.
type rootFamilyCatalog struct {
	families []RootFamily
	names    map[string]string // etymology notebook id -> display name
}

func (c rootFamilyCatalog) find(key learning.RootFamilyKey) (RootFamily, bool) {
	canon := key.Canonical()
	for _, f := range c.families {
		if f.Key.Canonical() == canon {
			return f, true
		}
	}
	return RootFamily{}, false
}

// loadRootFamilyCatalog reads the user's visible etymology notebooks and the
// definition words that reference their origins, and groups them into root
// families. It reads notebook content only — never any learning history.
func (s *Service) loadRootFamilyCatalog(userID int64) (rootFamilyCatalog, error) {
	if s.rootFamilyRepo == nil {
		return rootFamilyCatalog{}, apperr.Errorf(apperr.RootFamilyNoDatabase, "root family quiz needs a database")
	}
	reader, err := s.newReader()
	if err != nil {
		return rootFamilyCatalog{}, apperr.Errorf(apperr.RootFamilyContentLoadFailed, "open notebook reader: %w", err)
	}
	visible, err := s.visibleNotebooks(userID)
	if err != nil {
		return rootFamilyCatalog{}, apperr.Errorf(apperr.RootFamilyContentLoadFailed, "resolve notebook visibility of user %d: %w", userID, err)
	}
	var etymologyIDs, definitionIDs []string
	names := make(map[string]string)
	for id, idx := range reader.GetEtymologyIndexes() {
		if visible(id) {
			etymologyIDs = append(etymologyIDs, id)
			names[id] = idx.Name
		}
	}
	for _, id := range reader.GetDefinitionsBookIDs() {
		if visible(id) {
			definitionIDs = append(definitionIDs, id)
		}
	}
	sort.Strings(etymologyIDs)
	sort.Strings(definitionIDs)
	if err := reader.Preload(append(append([]string{}, etymologyIDs...), definitionIDs...)...); err != nil {
		return rootFamilyCatalog{}, apperr.Errorf(apperr.RootFamilyContentLoadFailed, "load etymology and definitions notebooks: %w", err)
	}

	notebooks := make([]rootFamilyOrigins, 0, len(etymologyIDs))
	for _, id := range etymologyIDs {
		origins, err := reader.ReadEtymologyNotebook(id)
		if err != nil {
			return rootFamilyCatalog{}, apperr.Errorf(apperr.RootFamilyContentLoadFailed, "read etymology notebook %q: %w", id, err)
		}
		notebooks = append(notebooks, rootFamilyOrigins{notebookID: id, origins: withOriginSources(reader, id, origins)})
	}

	var words []rootFamilyWord
	for _, id := range definitionIDs {
		sessions, _ := reader.GetDefinitionsNotesByTitle(id)
		for _, session := range sortedKeys(sessions) {
			for _, scene := range sortedKeys(sessions[session]) {
				for _, note := range sessions[session][scene] {
					if len(note.OriginParts) == 0 {
						continue
					}
					words = append(words, rootFamilyWord{bookID: id, word: displayWord(note.Expression, note.Definition), meaning: note.Meaning, note: note.Note, refs: note.OriginParts})
				}
			}
		}
	}
	for _, def := range reader.ReadEtymologyNotebookDefinitions() {
		if !visible(def.NotebookName) {
			continue
		}
		words = append(words, rootFamilyWord{bookID: def.NotebookName, word: displayWord(def.Expression, def.Definition), meaning: def.Meaning, note: def.Note, refs: def.OriginParts})
	}
	return rootFamilyCatalog{families: buildRootFamilies(notebooks, words), names: names}, nil
}

// displayWord is the surface a definition is shown (and grouped) under: its
// `definition:` form when it has one, else its expression.
func displayWord(expression, definition string) string {
	if strings.TrimSpace(definition) != "" {
		return definition
	}
	return expression
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// rootFamilyState is the user's schedule of the families: each family's logs
// (newest first) and its exclusion, keyed by RootFamilyKey.Canonical, and the
// notebooks the user has any root family log in (played).
type rootFamilyState struct {
	logs     map[string][]notebook.LearningRecord
	excluded map[string]bool
	played   map[string]bool
}

func (s *Service) loadRootFamilyState(ctx context.Context, userID int64, notebookIDs []string) (rootFamilyState, error) {
	logs, err := s.rootFamilyRepo.FindLogs(ctx, userID, notebookIDs)
	if err != nil {
		return rootFamilyState{}, apperr.Errorf(apperr.RootFamilyScheduleLoadFailed, "load root family logs: %w", err)
	}
	skips, err := s.rootFamilyRepo.FindSkips(ctx, userID, notebookIDs)
	if err != nil {
		return rootFamilyState{}, apperr.Errorf(apperr.RootFamilyScheduleLoadFailed, "load root family exclusions: %w", err)
	}
	state := rootFamilyState{logs: make(map[string][]notebook.LearningRecord), excluded: make(map[string]bool), played: make(map[string]bool)}
	for _, l := range logs {
		state.played[l.Key.NotebookID] = true
		canon := l.Key.Canonical()
		state.logs[canon] = append(state.logs[canon], notebook.LearningRecord{
			Status:       notebook.LearnedStatus(l.Status),
			LearnedAt:    notebook.NewDate(l.LearnedAt),
			Quality:      l.Quality,
			QuizType:     string(notebook.QuizTypeRootFamily),
			IntervalDays: l.IntervalDays,
		})
	}
	for _, sk := range skips {
		state.excluded[sk.Key.Canonical()] = true
	}
	return state, nil
}

// rootFamilyDue reports whether a family's series is due: never studied, last
// answered wrong, or its interval has passed (calendar days).
func rootFamilyDue(logs []notebook.LearningRecord, now time.Time) bool {
	if len(logs) == 0 {
		return true
	}
	last := logs[0]
	if last.Status == notebook.LearnedStatusMisunderstood || last.IntervalDays <= 0 {
		return true
	}
	return now.Sub(last.LearnedAt.Time) >= time.Duration(last.IntervalDays)*24*time.Hour
}

// RootFamilyNotebookSummary is one etymology notebook on the Root Family start
// screen.
type RootFamilyNotebookSummary struct {
	NotebookID     string
	Name           string
	FamilyCount    int // quizzable, not excluded
	DueFamilyCount int
	// UnsortableFamilyCount is the due families no round can be built for:
	// nothing to sort them against, so a session can't ask them.
	UnsortableFamilyCount int
	// Sections splits the counts by family Section, in first-seen order.
	Sections []RootFamilySectionSummary
}

// RootFamilySectionSummary is the counts of one notebook unit (a family's
// Section).
type RootFamilySectionSummary struct {
	Title          string
	FamilyCount    int
	DueFamilyCount int
}

// RootFamilyOptions is the Root Family start screen: the notebooks with
// quizzable families. The excluded families are listed, paged, on the
// etymology notebook page (ExcludedRootFamilies).
type RootFamilyOptions struct {
	Notebooks []RootFamilyNotebookSummary
}

// RootFamilyOptions lists the etymology notebooks that have root families to
// sort, with how many a session would grade and save. The due counts are the targets of the very plan
// StartRootFamilyQuiz composes (rootFamilyPlan), so they equal what a session
// over the same notebook or units saves — a due family no round can be built
// for is not counted but reported as UnsortableFamilyCount.
func (s *Service) RootFamilyOptions(ctx context.Context, userID int64) (RootFamilyOptions, error) {
	catalog, err := s.loadRootFamilyCatalog(userID)
	if err != nil {
		return RootFamilyOptions{}, err
	}
	ids := sortedKeys(catalog.names)
	state, err := s.loadRootFamilyState(ctx, userID, ids)
	if err != nil {
		return RootFamilyOptions{}, err
	}
	now := time.Now()
	counted := make(map[string]bool)
	unsortable := make(map[string]int)
	for _, id := range ids {
		// Which families are targets doesn't depend on the shuffle, so any
		// seed gives the counts the real start will save.
		plan, _ := rootFamilyPlan(catalog, state, id, nil, now, rand.New(rand.NewSource(1)))
		for _, r := range plan.Rounds {
			for _, k := range r.Targets {
				counted[k.Canonical()] = true
			}
		}
		unsortable[id] = len(plan.Undrillable)
	}
	summaries := make(map[string]*RootFamilyNotebookSummary)
	var out RootFamilyOptions
	for _, f := range catalog.families {
		if !f.quizzable() {
			continue
		}
		canon := f.Key.Canonical()
		if state.excluded[canon] {
			continue
		}
		sum, ok := summaries[f.Key.NotebookID]
		if !ok {
			sum = &RootFamilyNotebookSummary{NotebookID: f.Key.NotebookID, Name: catalog.names[f.Key.NotebookID]}
			summaries[f.Key.NotebookID] = sum
		}
		due := counted[canon]
		sum.FamilyCount++
		if due {
			sum.DueFamilyCount++
		}
		sec := sectionSummary(sum, f.Section)
		sec.FamilyCount++
		if due {
			sec.DueFamilyCount++
		}
	}
	for _, id := range ids {
		if sum, ok := summaries[id]; ok {
			sum.UnsortableFamilyCount = unsortable[id]
			out.Notebooks = append(out.Notebooks, *sum)
		}
	}
	return out, nil
}

// sectionSummary returns sum's summary of section, adding it when new.
func sectionSummary(sum *RootFamilyNotebookSummary, section string) *RootFamilySectionSummary {
	for i := range sum.Sections {
		if sum.Sections[i].Title == section {
			return &sum.Sections[i]
		}
	}
	sum.Sections = append(sum.Sections, RootFamilySectionSummary{Title: section})
	return &sum.Sections[len(sum.Sections)-1]
}

// rootFamilyPlan composes the rounds of one notebook narrowed to sections
// (none: the whole notebook), with Relearn's composition: every due,
// quizzable, non-excluded family of the selection is a target — graded and
// saved — of exactly one round. Its companions keep the sort meaningful and
// are neither counted nor saved: families of the same unit, then of the same
// notebook, then ONE of another notebook the user has played; families
// answered correctly in the last rootFamilyRecentWindow only as a last
// resort. A due family no round can be built for is Undrillable.
//
// Which families are targets depends only on the notebooks and the schedule,
// never on rng: a due family gets a round iff some family forms a viable
// round with it or it has look-alikes. So RootFamilyOptions counts with the
// same plan. It also returns the candidate families, for validateLookAlikes.
func rootFamilyPlan(catalog rootFamilyCatalog, state rootFamilyState, notebookID string, sections []string, now time.Time, rng *rand.Rand) (RelearnRootFamilies, []RootFamily) {
	var candidates []RootFamily
	due := make(map[string]bool)
	for _, f := range catalog.families {
		canon := f.Key.Canonical()
		own := f.Key.NotebookID == notebookID
		if state.excluded[canon] || (!own && !state.played[f.Key.NotebookID]) {
			continue
		}
		candidates = append(candidates, f)
		if own && f.quizzable() && inSections(sections, f.Section) && rootFamilyDue(state.logs[canon], now) {
			due[canon] = true
		}
	}
	recent := relearnRecentlyCorrect(candidates, state, now.Add(-rootFamilyRecentWindow))
	return composeRelearnRootFamilyRounds(candidates, due, recent, rng), candidates
}

// StartRootFamilyQuiz composes a session over notebookIDs. Which families it
// asks and saves (the targets) is each notebook's plan (rootFamilyPlan), so
// the start screen's counts stay exact; the rounds are then composed over
// ALL the selected notebooks at once, so the due families are mixed with each
// other across notebooks and units, and a non-due companion joins only a
// family that would otherwise have nothing to sort against. sections narrows
// a notebook to the families whose Section it lists; a notebook without an
// entry (or with an empty one) gives all its families. A notebook that isn't
// a visible etymology notebook is RFQ-113; an invalid look-alike among the
// round candidates is RFQ-107.
func (s *Service) StartRootFamilyQuiz(ctx context.Context, userID int64, notebookIDs []string, sections map[string][]string, rng *rand.Rand) ([]RootFamilyRound, error) {
	catalog, err := s.loadRootFamilyCatalog(userID)
	if err != nil {
		return nil, err
	}
	selected := make(map[string]bool, len(notebookIDs))
	for _, id := range notebookIDs {
		if _, ok := catalog.names[id]; !ok {
			return nil, apperr.Errorf(apperr.RootFamilyNotebookNotFound, "notebook %q is not an etymology notebook user %d can see", id, userID)
		}
		selected[id] = true
	}
	state, err := s.loadRootFamilyState(ctx, userID, sortedKeys(catalog.names))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	targets := make(map[string]bool)
	for _, id := range sortedKeys(selected) {
		plan, candidates := rootFamilyPlan(catalog, state, id, sections[id], now, rng)
		if err := validateLookAlikes(candidates); err != nil {
			return nil, err
		}
		for _, r := range plan.Rounds {
			for _, k := range r.Targets {
				targets[k.Canonical()] = true
			}
		}
		if len(plan.Undrillable) > 0 {
			slog.WarnContext(ctx, "due root families without a round", "user_id", userID, "families", rootFamilyCanonicals(plan.Undrillable))
		}
	}
	// Every notebook a plan could take a companion from: the selected ones
	// and the ones the user has played.
	var candidates []RootFamily
	for _, f := range catalog.families {
		if (selected[f.Key.NotebookID] || state.played[f.Key.NotebookID]) && !state.excluded[f.Key.Canonical()] {
			candidates = append(candidates, f)
		}
	}
	recent := relearnRecentlyCorrect(candidates, state, now.Add(-rootFamilyRecentWindow))
	session := composeRelearnRootFamilyRounds(candidates, targets, recent, rng)
	if len(session.Undrillable) > 0 {
		// Can't happen: each target had a round within its own notebook's
		// candidates, a subset of these.
		return nil, apperr.Errorf(apperr.RootFamilyFailed, "due root families %v of user %d got no round across the selected notebooks", rootFamilyCanonicals(session.Undrillable), userID)
	}
	rounds := make([]RootFamilyRound, 0, len(session.Rounds))
	for _, r := range session.Rounds {
		r.Round.Targets = r.Targets
		rounds = append(rounds, r.Round)
	}
	return rounds, nil
}

// inSections reports whether a family of section is in a notebook narrowed to
// titles; no titles means the whole notebook.
func inSections(titles []string, section string) bool {
	return len(titles) == 0 || slices.Contains(titles, section)
}

// RootFamilyGroup is one group the learner formed: its words and the root
// meaning typed for it.
type RootFamilyGroup struct {
	Words   []string
	Meaning string
}

// RootFamilySubmission is one sorted round: the round's families and targets
// (as Start returned them), the groups, and the words put in "Not related".
// Relearn submissions carry no targets (Relearn saves nothing).
type RootFamilySubmission struct {
	Families   []learning.RootFamilyKey
	Targets    []learning.RootFamilyKey
	Groups     []RootFamilyGroup
	NotRelated []string
}

// RootFamilyMemberResult is one member word of a family in the feedback.
type RootFamilyMemberResult struct {
	Word            string
	Meaning         string
	Note            string
	Parts           []WordOriginPart
	InRound         bool
	PlacedCorrectly bool
	PlacedGroup     int // group index the word was put in, -1 for "Not related"
}

// RootFamilyResult is the grade of one family of a round.
type RootFamilyResult struct {
	Family          RootFamily
	MatchedGroup    int // -1 when no group matched
	SortedCorrectly bool
	MeaningCorrect  bool
	Correct         bool
	MeaningAnswer   string
	MeaningReason   string
	Members         []RootFamilyMemberResult
	LearnedAt       string
	NextReviewDate  string
	// AttemptID is the saved root_family_logs row of this result, which Mark
	// as correct / incorrect and Undo name; 0 when nothing was saved (Relearn,
	// or a companion).
	AttemptID int64
	// Counted is true when the Roots quiz saved this result: the family is a
	// target of the round. A companion's result is shown only.
	Counted bool
	// meaningGrading is how the typed meaning was graded, recorded with the
	// saved attempt.
	meaningGrading Grading
}

// RootFamilyLookAlikeResult is the feedback for one look-alike of a round.
type RootFamilyLookAlikeResult struct {
	Word            string
	Note            string
	LooksLike       string // the origin it resembles
	PlacedCorrectly bool
	PlacedGroup     int
}

// RootFamilyRoundResult is a graded round.
type RootFamilyRoundResult struct {
	Families   []RootFamilyResult
	LookAlikes []RootFamilyLookAlikeResult
}

// resolveRootFamilySubmission re-resolves a round from the notebooks alone (no
// server session): every family must still exist (RFQ-103), every word must be
// a member of exactly one of the round's families or one of their look-alikes
// (RFQ-104), and the sort must be well-formed (RFQ-105).
func resolveRootFamilySubmission(catalog rootFamilyCatalog, sub RootFamilySubmission) ([]RootFamily, []rootFamilyPlacement, error) {
	if len(sub.Groups) > len(sub.Families) {
		return nil, nil, apperr.Errorf(apperr.RootFamilyInvalidSubmission, "%d groups for %d families", len(sub.Groups), len(sub.Families))
	}
	families := make([]RootFamily, len(sub.Families))
	familyOf := make(map[string]int) // member word -> family index; -2 when in two round families
	lookAlikeOf := make(map[string]int)
	for i, key := range sub.Families {
		f, ok := catalog.find(key)
		if !ok {
			return nil, nil, apperr.Errorf(apperr.RootFamilyNotFound, "root family %q is not in the notebooks", key.Canonical())
		}
		families[i] = f
	}
	for i, f := range families {
		for _, m := range f.Members {
			w := normalizeRootField(m.Word)
			if _, dup := familyOf[w]; dup {
				familyOf[w] = -2
				continue
			}
			familyOf[w] = i
		}
	}
	for i, f := range families {
		for _, la := range f.LookAlikes {
			w := normalizeRootField(la.Word)
			if _, isMember := familyOf[w]; !isMember {
				lookAlikeOf[w] = i
			}
		}
	}

	var placements []rootFamilyPlacement
	placed := make(map[string]bool)
	present := make([]bool, len(families))
	place := func(word string, group int) error {
		w := normalizeRootField(word)
		if placed[w] {
			return apperr.Errorf(apperr.RootFamilyInvalidSubmission, "word %q is placed twice", word)
		}
		placed[w] = true
		f, isMember := familyOf[w]
		if isMember && f >= 0 {
			present[f] = true
			placements = append(placements, rootFamilyPlacement{word: strings.TrimSpace(word), group: group, family: f})
			return nil
		}
		if _, isLookAlike := lookAlikeOf[w]; isLookAlike && !isMember {
			placements = append(placements, rootFamilyPlacement{word: strings.TrimSpace(word), group: group, family: -1})
			return nil
		}
		return apperr.Errorf(apperr.RootFamilyWordNotInRound, "word %q is not in exactly one family of the round %v nor a look-alike of one", word, rootFamilyCanonicals(sub.Families))
	}
	for g, group := range sub.Groups {
		for _, w := range group.Words {
			if err := place(w, g); err != nil {
				return nil, nil, err
			}
		}
	}
	for _, w := range sub.NotRelated {
		if err := place(w, -1); err != nil {
			return nil, nil, err
		}
	}
	for i, ok := range present {
		if !ok {
			return nil, nil, apperr.Errorf(apperr.RootFamilyInvalidSubmission, "family %q of the round has no word in the submission", families[i].Key.Canonical())
		}
	}
	return families, placements, nil
}

func rootFamilyCanonicals(keys []learning.RootFamilyKey) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k.Canonical()
	}
	return out
}

// gradeRootFamilyMeanings grades the meaning typed for each family's matched
// group with the lenient meaning grader (one request for the round). An empty
// meaning, or a family with no matched group, is wrong without asking the
// grader. Each grade's Grading says which of these graded it.
func (s *Service) gradeRootFamilyMeanings(ctx context.Context, userID int64, families []RootFamily, matched []int, groups []RootFamilyGroup) ([]GradeResult, error) {
	grades := make([]GradeResult, len(families))
	var asks []inference.Expression
	var askFamily []int
	for f, g := range matched {
		if g < 0 {
			const reason = "None of your groups matched this family."
			grades[f] = GradeResult{Reason: reason, Grading: Grading{By: learning.GradedByNoGroup, Reason: reason}}
			continue
		}
		answer := strings.TrimSpace(groups[g].Meaning)
		if answer == "" {
			const reason = "No meaning was given for this group."
			grades[f] = GradeResult{Reason: reason, Grading: Grading{By: learning.GradedByEmptyAnswer, Reason: reason}}
			continue
		}
		asks = append(asks, rootMeaningAsk(families[f].Origin, families[f].Language, families[f].Meaning, answer))
		askFamily = append(askFamily, f)
	}
	if len(asks) == 0 {
		return grades, nil
	}
	ctx, cancel := context.WithTimeout(ctx, interactiveGradeTimeout)
	defer cancel()
	client, err := s.clientResolver.ResolveClient(ctx, userID)
	if err != nil {
		return nil, apperr.Errorf(apperr.RootFamilyGradeFailed, "resolve grader of user %d: %w", userID, err)
	}
	res, err := client.AnswerMeanings(ctx, inference.AnswerMeaningsRequest{Expressions: asks})
	if err != nil {
		return nil, apperr.Errorf(apperr.RootFamilyGradeFailed, "grade %d root meanings: %w", len(asks), err)
	}
	if len(res.Answers) != len(asks) {
		return nil, apperr.Errorf(apperr.RootFamilyGradeFailed, "grader returned %d answers for %d root meanings", len(res.Answers), len(asks))
	}
	grader := inference.DescribeGrader(client)
	for i, f := range askFamily {
		grades[f] = meaningGradeResult(res.Answers[i], asks[i].Meaning, families[f].Meaning, grader)
	}
	return grades, nil
}

// rootMeaningAsk is the meaning grader's question for the meaning answer typed
// for a root: the origin named with its language, graded against the root's
// stored meaning.
func rootMeaningAsk(origin, language, meaning, answer string) inference.Expression {
	return inference.Expression{
		Expression:       fmt.Sprintf("%s (%s root)", origin, language),
		Meaning:          answer,
		ReferenceMeaning: meaning,
	}
}

// gradeRootFamilyRound resolves a submitted round against catalog and grades
// it: the sort (gradeRootFamilySort) and the typed root meanings (the lenient
// meaning grader). It reads no review history and writes nothing; it is the
// ONE grading path of both the Roots quiz and its Relearn re-drill. qualities
// holds, per family, the quality a log of this grade would carry.
func (s *Service) gradeRootFamilyRound(ctx context.Context, userID int64, catalog rootFamilyCatalog, sub RootFamilySubmission) (RootFamilyRoundResult, []int, error) {
	families, placements, err := resolveRootFamilySubmission(catalog, sub)
	if err != nil {
		return RootFamilyRoundResult{}, nil, err
	}
	sorting := gradeRootFamilySort(len(families), len(sub.Groups), placements)
	meanings, err := s.gradeRootFamilyMeanings(ctx, userID, families, sorting.matched, sub.Groups)
	if err != nil {
		return RootFamilyRoundResult{}, nil, err
	}
	result := RootFamilyRoundResult{Families: make([]RootFamilyResult, len(families))}
	qualities := make([]int, len(families))
	for f, family := range families {
		r := RootFamilyResult{
			Family:          family,
			MatchedGroup:    sorting.matched[f],
			SortedCorrectly: sorting.sorted[f],
			MeaningCorrect:  meanings[f].Correct,
			MeaningReason:   meanings[f].Reason,
			meaningGrading:  meanings[f].Grading,
		}
		if g := sorting.matched[f]; g >= 0 {
			r.MeaningAnswer = strings.TrimSpace(sub.Groups[g].Meaning)
		}
		r.Correct = r.SortedCorrectly && r.MeaningCorrect
		r.Members = rootFamilyMemberResults(family, f, sorting.matched[f], placements)
		// A correct root moves ONE step up the interval ladder (1 → 7 → 30 → …):
		// the Roots quiz has no response time, so the grader's "fast" quality
		// would jump two steps and push a root just learned straight to a
		// month away. The meaning override uses the same quality.
		qualities[f] = int(notebook.QualityWrong)
		if r.Correct {
			qualities[f] = int(notebook.QualityCorrect)
		}
		result.Families[f] = r
	}
	for _, p := range placements {
		if p.family >= 0 {
			continue
		}
		result.LookAlikes = append(result.LookAlikes, lookAlikeResult(families, p))
	}
	return result, qualities, nil
}

// SubmitRootFamilyRound grades one sorted round and records one log per
// TARGET family in the family's own series — all of them or none
// (RFQ-101/102). The round's companions are graded for the feedback only:
// nothing is written for them and their schedule doesn't move. The targets
// are checked statelessly first: each must be a family of the round that is
// still due and not excluded, else nothing is graded or saved (RFQ-118). It
// never reads or writes any word's learning history.
func (s *Service) SubmitRootFamilyRound(ctx context.Context, userID int64, sub RootFamilySubmission) (RootFamilyRoundResult, error) {
	catalog, err := s.loadRootFamilyCatalog(userID)
	if err != nil {
		return RootFamilyRoundResult{}, err
	}
	notebookIDs := make([]string, 0, len(sub.Targets))
	for _, k := range sub.Targets {
		notebookIDs = append(notebookIDs, k.NotebookID)
	}
	state, err := s.loadRootFamilyState(ctx, userID, notebookIDs)
	if err != nil {
		return RootFamilyRoundResult{}, err
	}
	if err := checkRootFamilyTargets(catalog, state, sub, time.Now()); err != nil {
		return RootFamilyRoundResult{}, err
	}
	result, qualities, err := s.gradeRootFamilyRound(ctx, userID, catalog, sub)
	if err != nil {
		return RootFamilyRoundResult{}, err
	}

	targets := make(map[string]bool, len(sub.Targets))
	for _, k := range sub.Targets {
		targets[k.Canonical()] = true
	}
	calculator, err := s.rootFamilyCalculator(ctx, userID)
	if err != nil {
		return RootFamilyRoundResult{}, err
	}
	now := time.Now()
	var logs []learning.RootFamilyLog
	var saved []int // result index of each log
	for f := range result.Families {
		r := &result.Families[f]
		if !targets[r.Family.Key.Canonical()] {
			continue
		}
		r.Counted = true
		status := notebook.LearnedStatusMisunderstood
		if r.Correct {
			status = notebook.LearnedStatusUnderstood
		}
		interval := rootFamilyInterval(calculator, state.logs[r.Family.Key.Canonical()], status, qualities[f], now)
		logs = append(logs, learning.RootFamilyLog{
			UserID: userID, Key: r.Family.Key, Status: string(status),
			SortedCorrectly: r.SortedCorrectly, MeaningCorrect: r.MeaningCorrect, MeaningAnswer: r.MeaningAnswer,
			Quality: qualities[f], IntervalDays: interval, LearnedAt: now,
		})
		saved = append(saved, f)
		attempt := savedAttempt(&learning.LearningLog{LearnedAt: now, IntervalDays: interval})
		r.LearnedAt, r.NextReviewDate = attempt.LearnedAt, attempt.NextReviewDate
	}
	ids, err := s.rootFamilyRepo.CreateLogs(ctx, logs)
	if err != nil {
		if apperr.CodeOf(err) == apperr.Unknown {
			err = apperr.Errorf(apperr.RootFamilySaveFailed, "save root family round: %w", err)
		}
		return RootFamilyRoundResult{}, err
	}
	for i, f := range saved {
		result.Families[f].AttemptID = ids[i]
		s.recordAnswerGrade(ctx, rootFamilyAnswerGrade(userID, result.Families[f], ids[i]))
	}
	return result, nil
}

// checkRootFamilyTargets fails with RFQ-118 unless the submission names at
// least one target and every target is a distinct family of the round that is
// quizzable, not excluded and still due (RFQ-103 when it no longer exists).
func checkRootFamilyTargets(catalog rootFamilyCatalog, state rootFamilyState, sub RootFamilySubmission, now time.Time) error {
	if len(sub.Targets) == 0 {
		return apperr.Errorf(apperr.RootFamilyTargetMismatch, "round %v has no targets", rootFamilyCanonicals(sub.Families))
	}
	inRound := make(map[string]bool, len(sub.Families))
	for _, k := range sub.Families {
		inRound[k.Canonical()] = true
	}
	seen := make(map[string]bool, len(sub.Targets))
	for _, k := range sub.Targets {
		canon := k.Canonical()
		f, ok := catalog.find(k)
		switch {
		case !inRound[canon] || seen[canon]:
			return apperr.Errorf(apperr.RootFamilyTargetMismatch, "target %s is not a distinct family of round %v", canon, rootFamilyCanonicals(sub.Families))
		case !ok:
			return apperr.Errorf(apperr.RootFamilyNotFound, "target %s is no longer in the notebooks", canon)
		case !f.quizzable() || state.excluded[canon] || !rootFamilyDue(state.logs[canon], now):
			return apperr.Errorf(apperr.RootFamilyTargetMismatch, "target %s is no longer a due family", canon)
		}
		seen[canon] = true
	}
	return nil
}

// rootFamilyCalculator is the calculator userID's root family attempts are
// scheduled with: their own review schedule, else the quiz config default
// (intervals.CalculatorFor). A failed lookup is RFQ-109.
func (s *Service) rootFamilyCalculator(ctx context.Context, userID int64) (notebook.IntervalCalculator, error) {
	calculator, err := s.intervals.CalculatorFor(ctx, userID)
	if err != nil {
		return nil, apperr.Errorf(apperr.RootFamilyScheduleLoadFailed, "load the review schedule of user %d: %w", userID, err)
	}
	return calculator, nil
}

// rootFamilyInterval is THE interval of a graded root family attempt: the
// calculator's next interval after the family's earlier logs (older, newest
// first) for an attempt of status and quality at learnedAt. Grading a round
// and marking a result correct / incorrect both use it, with the user's
// calculator (rootFamilyCalculator).
func rootFamilyInterval(calculator notebook.IntervalCalculator, older []notebook.LearningRecord, status notebook.LearnedStatus, quality int, learnedAt time.Time) int {
	tentative := notebook.LearningRecord{Status: status, LearnedAt: notebook.NewDate(learnedAt), Quality: quality, QuizType: string(notebook.QuizTypeRootFamily)}
	interval, _ := calculator.NextIntervalForWrite(older, tentative)
	return interval
}

func rootFamilyMemberResults(family RootFamily, familyIndex, matchedGroup int, placements []rootFamilyPlacement) []RootFamilyMemberResult {
	where := make(map[string]int)
	for _, p := range placements {
		if p.family == familyIndex {
			where[normalizeRootField(p.word)] = p.group
		}
	}
	out := make([]RootFamilyMemberResult, len(family.Members))
	for i, m := range family.Members {
		out[i] = RootFamilyMemberResult{Word: m.Word, Meaning: m.Meaning, Note: m.Note, Parts: m.Parts, PlacedGroup: -1}
		g, inRound := where[normalizeRootField(m.Word)]
		if !inRound {
			continue
		}
		out[i].InRound = true
		out[i].PlacedGroup = g
		out[i].PlacedCorrectly = matchedGroup >= 0 && g == matchedGroup
	}
	return out
}

func lookAlikeResult(families []RootFamily, p rootFamilyPlacement) RootFamilyLookAlikeResult {
	r := RootFamilyLookAlikeResult{Word: p.word, PlacedCorrectly: p.group < 0, PlacedGroup: p.group}
	for _, f := range families {
		for _, la := range f.LookAlikes {
			if normalizeRootField(la.Word) == normalizeRootField(p.word) {
				r.Note = la.Note
				r.LooksLike = f.Origin
				return r
			}
		}
	}
	return r
}

// resolveRootFamily returns the family key names, or RFQ-103 when the
// learner's notebooks have no such family.
func (s *Service) resolveRootFamily(userID int64, key learning.RootFamilyKey) (RootFamily, error) {
	catalog, err := s.loadRootFamilyCatalog(userID)
	if err != nil {
		return RootFamily{}, err
	}
	f, ok := catalog.find(key)
	if !ok {
		return RootFamily{}, apperr.Errorf(apperr.RootFamilyNotFound, "root family %q is not in the notebooks of user %d", key.Canonical(), userID)
	}
	return f, nil
}

// ExcludeRootFamily stops quizzing a family (the deliberate Exclude action).
func (s *Service) ExcludeRootFamily(ctx context.Context, userID int64, key learning.RootFamilyKey) error {
	f, err := s.resolveRootFamily(userID, key)
	if err != nil {
		return err
	}
	return s.rootFamilyRepo.Skip(ctx, userID, f.Key, time.Now())
}

// ResumeRootFamily makes an excluded family quizzable again. Resuming a family
// that isn't excluded changes nothing, so it fails with RFQ-110.
func (s *Service) ResumeRootFamily(ctx context.Context, userID int64, key learning.RootFamilyKey) error {
	f, err := s.resolveRootFamily(userID, key)
	if err != nil {
		return err
	}
	resumed, err := s.rootFamilyRepo.Resume(ctx, userID, f.Key)
	if err != nil {
		return err
	}
	if !resumed {
		return apperr.Errorf(apperr.RootFamilyNotExcluded, "resume %q for user %d: the family is not excluded", f.Key.Canonical(), userID)
	}
	return nil
}

const (
	// ExcludedRootFamiliesDefaultPageSize is the page size of a list of
	// excluded root families asked without one.
	ExcludedRootFamiliesDefaultPageSize = 20
	// ExcludedRootFamiliesMaxPageSize caps the page size a request may ask.
	ExcludedRootFamiliesMaxPageSize = 100
)

// ExcludedRootFamilyPage is one page of a notebook's excluded root families.
type ExcludedRootFamilyPage struct {
	Families     []RootFamily
	NotebookName string
	Total        int
}

// ExcludedRootFamilies pages through the families of the etymology notebook
// notebookID the user excluded, newest exclusion first (ties by key), so they
// can be resumed. Only families the notebook still has are listed, so every
// listed family can be resumed and Total counts exactly those. pageSize 0 is
// ExcludedRootFamiliesDefaultPageSize; a negative or over-the-cap page size or
// a negative offset is RFQ-120, a notebook the user can't see RFQ-113.
//
// The exclusions of one notebook are at most its roots, so they are read
// whole and filtered against the notebook content before slicing the page.
func (s *Service) ExcludedRootFamilies(ctx context.Context, userID int64, notebookID string, pageSize, offset int) (ExcludedRootFamilyPage, error) {
	if pageSize < 0 || pageSize > ExcludedRootFamiliesMaxPageSize || offset < 0 {
		return ExcludedRootFamilyPage{}, apperr.Errorf(apperr.RootFamilyInvalidPage, "page size %d, offset %d: out of range", pageSize, offset)
	}
	if pageSize == 0 {
		pageSize = ExcludedRootFamiliesDefaultPageSize
	}
	catalog, err := s.loadRootFamilyCatalog(userID)
	if err != nil {
		return ExcludedRootFamilyPage{}, err
	}
	name, ok := catalog.names[notebookID]
	if !ok {
		return ExcludedRootFamilyPage{}, apperr.Errorf(apperr.RootFamilyNotebookNotFound, "notebook %q is not an etymology notebook user %d can see", notebookID, userID)
	}
	skips, err := s.rootFamilyRepo.FindSkips(ctx, userID, []string{notebookID})
	if err != nil {
		return ExcludedRootFamilyPage{}, apperr.Errorf(apperr.RootFamilyScheduleLoadFailed, "load root family exclusions: %w", err)
	}
	sort.Slice(skips, func(i, j int) bool {
		if !skips[i].SkippedAt.Equal(skips[j].SkippedAt) {
			return skips[i].SkippedAt.After(skips[j].SkippedAt)
		}
		return skips[i].Key.Canonical() < skips[j].Key.Canonical()
	})
	byKey := make(map[string]RootFamily, len(catalog.families))
	for _, f := range catalog.families {
		if f.Key.NotebookID == notebookID && f.quizzable() {
			byKey[f.Key.Canonical()] = f
		}
	}
	var families []RootFamily
	for _, sk := range skips {
		if f, ok := byKey[sk.Key.Canonical()]; ok {
			families = append(families, f)
		}
	}
	page := ExcludedRootFamilyPage{NotebookName: name, Total: len(families)}
	if offset < len(families) {
		page.Families = families[offset:min(offset+pageSize, len(families))]
	}
	return page, nil
}
