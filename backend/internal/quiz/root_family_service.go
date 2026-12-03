package quiz

import (
	"context"
	"fmt"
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

// rootFamilyMaxRounds bounds one Root Family session, the way the other
// quizzes bound a session to a finishable size; whatever isn't reached stays
// due for the next session.
const rootFamilyMaxRounds = 10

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
		notebooks = append(notebooks, rootFamilyOrigins{notebookID: id, origins: origins})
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
					words = append(words, rootFamilyWord{bookID: id, word: displayWord(note.Expression, note.Definition), meaning: note.Meaning, refs: note.OriginParts})
				}
			}
		}
	}
	for _, def := range reader.ReadEtymologyNotebookDefinitions() {
		if !visible(def.NotebookName) {
			continue
		}
		words = append(words, rootFamilyWord{bookID: def.NotebookName, word: displayWord(def.Expression, def.Definition), meaning: def.Meaning, refs: def.OriginParts})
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
// quizzable families and the families the learner excluded.
type RootFamilyOptions struct {
	Notebooks []RootFamilyNotebookSummary
	Excluded  []RootFamily
	// NotebookNames maps each etymology notebook id to its display name.
	NotebookNames map[string]string
}

// RootFamilyOptions lists the etymology notebooks that have root families to
// sort, with how many are due, plus the excluded families (to resume).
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
	summaries := make(map[string]*RootFamilyNotebookSummary)
	out := RootFamilyOptions{NotebookNames: catalog.names}
	for _, f := range catalog.families {
		if !f.quizzable() {
			continue
		}
		canon := f.Key.Canonical()
		if state.excluded[canon] {
			out.Excluded = append(out.Excluded, f)
			continue
		}
		sum, ok := summaries[f.Key.NotebookID]
		if !ok {
			sum = &RootFamilyNotebookSummary{NotebookID: f.Key.NotebookID, Name: catalog.names[f.Key.NotebookID]}
			summaries[f.Key.NotebookID] = sum
		}
		due := rootFamilyDue(state.logs[canon], now)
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

// StartRootFamilyQuiz composes a session of rounds over the due, non-excluded
// families of notebookIDs. sections narrows a notebook to the families whose
// Section it lists; a notebook without an entry (or with an empty one) gives
// all its families. A notebook that isn't a visible etymology notebook is
// RFQ-113; an invalid look-alike in one is RFQ-107.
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
	var families []RootFamily
	for _, f := range catalog.families {
		if selected[f.Key.NotebookID] && inSections(sections[f.Key.NotebookID], f.Section) {
			families = append(families, f)
		}
	}
	if err := validateLookAlikes(families); err != nil {
		return nil, err
	}
	state, err := s.loadRootFamilyState(ctx, userID, notebookIDs)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	due := make(map[string]bool)
	var candidates []RootFamily
	for _, f := range families {
		canon := f.Key.Canonical()
		if state.excluded[canon] {
			continue
		}
		candidates = append(candidates, f)
		due[canon] = rootFamilyDue(state.logs[canon], now)
	}
	return composeRootFamilySession(candidates, due, rng, rootFamilyMaxRounds), nil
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

// RootFamilySubmission is one sorted round: the round's families (as Start
// returned them), the groups, and the words put in "Not related".
type RootFamilySubmission struct {
	Families   []learning.RootFamilyKey
	Groups     []RootFamilyGroup
	NotRelated []string
}

// RootFamilyMemberResult is one member word of a family in the feedback.
type RootFamilyMemberResult struct {
	Word            string
	Meaning         string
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
	// as correct / incorrect and Undo name; 0 when nothing was saved (Relearn).
	AttemptID int64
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

// rootFamilyMeaningGrade is the grade of one typed root meaning.
type rootFamilyMeaningGrade struct {
	correct bool
	reason  string
	quality int
}

// gradeRootFamilyMeanings grades the meaning typed for each family's matched
// group with the lenient meaning grader (one request for the round). An empty
// meaning, or a family with no matched group, is wrong without asking the
// grader.
func (s *Service) gradeRootFamilyMeanings(ctx context.Context, userID int64, families []RootFamily, matched []int, groups []RootFamilyGroup) ([]rootFamilyMeaningGrade, error) {
	grades := make([]rootFamilyMeaningGrade, len(families))
	var asks []inference.Expression
	var askFamily []int
	for f, g := range matched {
		grades[f] = rootFamilyMeaningGrade{reason: "No meaning was given for this group.", quality: int(notebook.QualityWrong)}
		if g < 0 {
			grades[f].reason = "None of your groups matched this family."
			continue
		}
		answer := strings.TrimSpace(groups[g].Meaning)
		if answer == "" {
			continue
		}
		asks = append(asks, inference.Expression{
			Expression:       fmt.Sprintf("%s (%s root)", families[f].Origin, families[f].Language),
			Meaning:          answer,
			ReferenceMeaning: families[f].Meaning,
		})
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
	for i, f := range askFamily {
		correct, reason, quality := extractAnswerResult(res.Answers[i])
		grades[f] = rootFamilyMeaningGrade{correct: correct, reason: ensureActionableReason(correct, reason, families[f].Meaning), quality: quality}
	}
	return grades, nil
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
			MeaningCorrect:  meanings[f].correct,
			MeaningReason:   meanings[f].reason,
		}
		if g := sorting.matched[f]; g >= 0 {
			r.MeaningAnswer = strings.TrimSpace(sub.Groups[g].Meaning)
		}
		r.Correct = r.SortedCorrectly && r.MeaningCorrect
		r.Members = rootFamilyMemberResults(family, f, sorting.matched[f], placements)
		qualities[f] = int(notebook.QualityWrong)
		if r.Correct {
			qualities[f] = meanings[f].quality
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
// family in the family's own series — all of them or none (RFQ-101/102). It
// never reads or writes any word's learning history.
func (s *Service) SubmitRootFamilyRound(ctx context.Context, userID int64, sub RootFamilySubmission) (RootFamilyRoundResult, error) {
	catalog, err := s.loadRootFamilyCatalog(userID)
	if err != nil {
		return RootFamilyRoundResult{}, err
	}
	result, qualities, err := s.gradeRootFamilyRound(ctx, userID, catalog, sub)
	if err != nil {
		return RootFamilyRoundResult{}, err
	}

	notebookIDs := make([]string, 0, len(result.Families))
	for _, r := range result.Families {
		notebookIDs = append(notebookIDs, r.Family.Key.NotebookID)
	}
	state, err := s.loadRootFamilyState(ctx, userID, notebookIDs)
	if err != nil {
		return RootFamilyRoundResult{}, err
	}

	now := time.Now()
	logs := make([]learning.RootFamilyLog, len(result.Families))
	for f := range result.Families {
		r := &result.Families[f]
		status := notebook.LearnedStatusMisunderstood
		if r.Correct {
			status = notebook.LearnedStatusUnderstood
		}
		interval := s.rootFamilyInterval(state.logs[r.Family.Key.Canonical()], status, qualities[f], now)
		logs[f] = learning.RootFamilyLog{
			UserID: userID, Key: r.Family.Key, Status: string(status),
			SortedCorrectly: r.SortedCorrectly, MeaningCorrect: r.MeaningCorrect, MeaningAnswer: r.MeaningAnswer,
			Quality: qualities[f], IntervalDays: interval, LearnedAt: now,
		}
		saved := savedAttempt(&learning.LearningLog{LearnedAt: now, IntervalDays: interval})
		r.LearnedAt, r.NextReviewDate = saved.LearnedAt, saved.NextReviewDate
	}
	ids, err := s.rootFamilyRepo.CreateLogs(ctx, logs)
	if err != nil {
		if apperr.CodeOf(err) == apperr.Unknown {
			err = apperr.Errorf(apperr.RootFamilySaveFailed, "save root family round: %w", err)
		}
		return RootFamilyRoundResult{}, err
	}
	for f := range result.Families {
		result.Families[f].AttemptID = ids[f]
	}
	return result, nil
}

// rootFamilyInterval is THE interval of a graded root family attempt: the
// calculator's next interval after the family's earlier logs (older, newest
// first) for an attempt of status and quality at learnedAt. Grading a round
// and marking a result correct / incorrect both use it.
func (s *Service) rootFamilyInterval(older []notebook.LearningRecord, status notebook.LearnedStatus, quality int, learnedAt time.Time) int {
	tentative := notebook.LearningRecord{Status: status, LearnedAt: notebook.NewDate(learnedAt), Quality: quality, QuizType: string(notebook.QuizTypeRootFamily)}
	interval, _ := s.calculator.NextIntervalForWrite(older, tentative)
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
		out[i] = RootFamilyMemberResult{Word: m.Word, Meaning: m.Meaning, PlacedGroup: -1}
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
