package quiz

import (
	"context"
	"log/slog"
	"math/rand"
	"sort"
	"time"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// Relearn re-drills the root families the learner recently got wrong in the
// Roots quiz, with the Roots quiz's own round (sort the words into unlabeled
// groups, then name each group's root). Like every Relearn card it persists
// NOTHING: a Relearn round writes no root_family_logs row and no word log, and
// Relearn never excludes or resumes a family.

// RelearnRootFamilyRound is one Relearn root-family round: a Roots quiz round
// and the families of it that are being relearned (Targets). The round's
// other families are companions — families that keep the sort meaningful,
// possibly from another notebook the user has played (see
// relearnRootFamilyRound); their result is shown but not counted.
// NotebookNames names the notebook of every family in the round.
type RelearnRootFamilyRound struct {
	Round         RootFamilyRound
	Targets       []learning.RootFamilyKey
	NotebookNames map[string]string
}

// RelearnRootFamilies is the root-family part of a Relearn session.
type RelearnRootFamilies struct {
	Rounds []RelearnRootFamilyRound
	// Undrillable are missed families no round could be built for: the
	// family has no look-alikes and no companion family exists in its own
	// notebook or any other notebook the user has played. They are reported,
	// never dropped silently.
	Undrillable []learning.RootFamilyKey
}

// relearnRecentStatus is the status of a family's NEWEST log when that log
// falls inside [windowStart, now), else "" — the same window rule as a missed
// word (LoadRelearnPool). logs are the family's logs keyed by
// RootFamilyKey.Canonical (the one family key, L2), in any order.
func relearnRecentStatus(logs []notebook.LearningRecord, windowStart time.Time) notebook.LearnedStatus {
	if len(logs) == 0 {
		return ""
	}
	latest := logs[0]
	for _, l := range logs[1:] {
		if l.LearnedAt.After(latest.LearnedAt.Time) {
			latest = l
		}
	}
	if latest.LearnedAt.Before(windowStart) {
		return ""
	}
	return latest.Status
}

// relearnMissedFamily reports whether a family belongs in Relearn: its newest
// log is incorrect and inside the window.
func relearnMissedFamily(logs []notebook.LearningRecord, windowStart time.Time) bool {
	return relearnRecentStatus(logs, windowStart) == notebook.LearnedStatusMisunderstood
}

// relearnMissedFamilies returns the canonical keys of the quizzable,
// non-excluded families of catalog the learner missed inside the window.
func relearnMissedFamilies(families []RootFamily, state rootFamilyState, windowStart time.Time) map[string]bool {
	missed := make(map[string]bool)
	for _, f := range families {
		canon := f.Key.Canonical()
		if !f.quizzable() || state.excluded[canon] {
			continue
		}
		if relearnMissedFamily(state.logs[canon], windowStart) {
			missed[canon] = true
		}
	}
	return missed
}

// relearnRecentlyCorrect returns the canonical keys of the families whose
// newest log is CORRECT and inside the window: the learner just answered them
// right, so Relearn uses them as companions only as a last resort.
func relearnRecentlyCorrect(families []RootFamily, state rootFamilyState, windowStart time.Time) map[string]bool {
	recent := make(map[string]bool)
	for _, f := range families {
		canon := f.Key.Canonical()
		if relearnRecentStatus(state.logs[canon], windowStart) == notebook.LearnedStatusUnderstood {
			recent[canon] = true
		}
	}
	return recent
}

// loadRelearnMissedFamilies loads the catalog of the user's visible root
// families, their review state, and which of them are missed in the window.
// It reads only; without a database (no root family series can exist) it
// returns an empty catalog.
func (s *Service) loadRelearnMissedFamilies(ctx context.Context, userID int64, windowStart time.Time) (rootFamilyCatalog, rootFamilyState, map[string]bool, error) {
	if s.rootFamilyRepo == nil {
		return rootFamilyCatalog{}, rootFamilyState{}, nil, nil
	}
	catalog, err := s.loadRootFamilyCatalog(userID)
	if err != nil {
		return rootFamilyCatalog{}, rootFamilyState{}, nil, err
	}
	state, err := s.loadRootFamilyState(ctx, userID, sortedKeys(catalog.names))
	if err != nil {
		return rootFamilyCatalog{}, rootFamilyState{}, nil, err
	}
	return catalog, state, relearnMissedFamilies(catalog.families, state, windowStart), nil
}

// LoadRelearnRootFamilies composes the Relearn rounds of the root families the
// learner missed inside [windowStart, now). It writes nothing.
func (s *Service) LoadRelearnRootFamilies(ctx context.Context, userID int64, windowStart time.Time, rng *rand.Rand) (RelearnRootFamilies, error) {
	catalog, state, missed, err := s.loadRelearnMissedFamilies(ctx, userID, windowStart)
	if err != nil || len(missed) == 0 {
		return RelearnRootFamilies{}, err
	}
	candidates, err := relearnRootFamilyCandidates(catalog, state, missed)
	if err != nil {
		return RelearnRootFamilies{}, err
	}
	out := composeRelearnRootFamilyRounds(candidates, missed, relearnRecentlyCorrect(candidates, state, windowStart), rng)
	nameRelearnRootFamilyNotebooks(&out, catalog)
	if len(out.Undrillable) > 0 {
		slog.WarnContext(ctx, "relearn root families without a round", "user_id", userID, "families", rootFamilyCanonicals(out.Undrillable))
	}
	return out, nil
}

// RetryRelearnRootFamilies composes fresh rounds for the targets of a Relearn
// round answered wrong, so a retry mixes them with OTHER root families rather
// than re-asking the same groups. avoid lists the families the learner just
// sorted (the round's other families and those relearned this session): like
// the families answered correctly in the window, they are companions only
// when nothing else is available. Targets no longer missed since windowStart
// are dropped (answered correctly elsewhere); with none left the retry is
// RLN-103. A target no round can be built for any more is RLN-105.
func (s *Service) RetryRelearnRootFamilies(ctx context.Context, userID int64, targets, avoid []learning.RootFamilyKey, windowStart time.Time, rng *rand.Rand) (RelearnRootFamilies, error) {
	catalog, state, missed, err := s.loadRelearnMissedFamilies(ctx, userID, windowStart)
	if err != nil {
		return RelearnRootFamilies{}, err
	}
	retry := make(map[string]bool, len(targets))
	for _, k := range targets {
		if missed[k.Canonical()] {
			retry[k.Canonical()] = true
		}
	}
	if len(retry) == 0 {
		return RelearnRootFamilies{}, apperr.Errorf(apperr.RelearnRootFamilyGone, "no retry target %v is missed since %s for user %d", rootFamilyCanonicals(targets), windowStart.Format(time.RFC3339), userID)
	}
	candidates, err := relearnRootFamilyCandidates(catalog, state, missed)
	if err != nil {
		return RelearnRootFamilies{}, err
	}
	lastResort := relearnRecentlyCorrect(candidates, state, windowStart)
	for _, k := range avoid {
		if !retry[k.Canonical()] {
			lastResort[k.Canonical()] = true
		}
	}
	out := composeRelearnRootFamilyRounds(candidates, retry, lastResort, rng)
	if len(out.Undrillable) > 0 {
		return RelearnRootFamilies{}, apperr.Errorf(apperr.RelearnRootFamilyUndrillable, "no retry round for %v of user %d", rootFamilyCanonicals(out.Undrillable), userID)
	}
	nameRelearnRootFamilyNotebooks(&out, catalog)
	return out, nil
}

// relearnRootFamilyCandidates is every family a Relearn round may hold: the
// non-excluded families of the missed families' notebooks and of every other
// notebook the user has played the Roots quiz on.
func relearnRootFamilyCandidates(catalog rootFamilyCatalog, state rootFamilyState, missed map[string]bool) ([]RootFamily, error) {
	// Companions come from the missed families' own notebooks and from every
	// other notebook the user has played the Roots quiz on (state.played:
	// visible notebooks with a root_family_logs row of this user).
	notebooks := make(map[string]bool, len(state.played))
	for id := range state.played {
		notebooks[id] = true
	}
	for _, f := range catalog.families {
		if missed[f.Key.Canonical()] {
			notebooks[f.Key.NotebookID] = true
		}
	}
	var candidates []RootFamily
	for _, f := range catalog.families {
		if notebooks[f.Key.NotebookID] && !state.excluded[f.Key.Canonical()] {
			candidates = append(candidates, f)
		}
	}
	if err := validateLookAlikes(candidates); err != nil {
		return nil, err
	}
	return candidates, nil
}

// nameRelearnRootFamilyNotebooks names the notebook of every family of the
// rounds.
func nameRelearnRootFamilyNotebooks(out *RelearnRootFamilies, catalog rootFamilyCatalog) {
	for i := range out.Rounds {
		out.Rounds[i].NotebookNames = make(map[string]string)
		for _, k := range out.Rounds[i].Round.Families {
			out.Rounds[i].NotebookNames[k.NotebookID] = catalog.names[k.NotebookID]
		}
	}
}

// composeRelearnRootFamilyRounds builds one round per missed family not yet
// covered by an earlier round, in random (rng) order. The missed families are
// mixed with EACH OTHER, from any notebook or unit, in rounds of as even a
// size as possible (at most 1+rootFamilyMaxCompanions; e.g. four make two
// rounds of two, not three and one). A missed family is a target of exactly
// one round (the first that includes it); in any other round it is, like a
// non-missed family, an uncounted companion. A missed family no round can be
// built for is undrillable. Used by Relearn (missed = the families missed in
// the window) and the Roots quiz (missed = the due families).
func composeRelearnRootFamilyRounds(families []RootFamily, missed, recentlyCorrect map[string]bool, rng *rand.Rand) RelearnRootFamilies {
	var anchors []int
	for i, f := range families {
		if f.quizzable() && missed[f.Key.Canonical()] {
			anchors = append(anchors, i)
		}
	}
	rng.Shuffle(len(anchors), func(i, j int) { anchors[i], anchors[j] = anchors[j], anchors[i] })
	size := evenRoundSize(len(anchors))

	var out RelearnRootFamilies
	covered := make(map[int]bool)
	for _, a := range anchors {
		if covered[a] {
			continue
		}
		round, chosen, ok := relearnRootFamilyRound(families, a, size, missed, recentlyCorrect, covered, rng)
		if !ok {
			out.Undrillable = append(out.Undrillable, families[a].Key)
			continue
		}
		rr := RelearnRootFamilyRound{Round: round}
		for _, i := range chosen {
			if missed[families[i].Key.Canonical()] && !covered[i] {
				covered[i] = true
				rr.Targets = append(rr.Targets, families[i].Key)
			}
		}
		out.Rounds = append(out.Rounds, rr)
	}
	return out
}

// evenRoundSize is the number of families per round that splits n missed
// families into the fewest rounds of at most 1+rootFamilyMaxCompanions, as
// evenly as possible.
func evenRoundSize(n int) int {
	most := 1 + rootFamilyMaxCompanions
	if n <= most {
		return max(n, 1)
	}
	rounds := (n + most - 1) / most
	return (n + rounds - 1) / rounds
}

// relearnRootFamilyRound builds the round of the missed family anchor. It is
// first filled, up to size families, with other missed families no round
// covers yet — from ANY notebook or unit, so the round mixes only roots the
// learner has to answer. Only when none fits does it take companions, in this
// order of preference, missed families no round covers yet first within each
// tier (a covered one may still serve as an uncounted companion):
//  1. families of the same unit (notebook section);
//  2. other families of the same notebook;
//  3. only when the anchor has no companion from 1–2 — whether or not it has
//     look-alikes of its own: ONE family of another notebook among families
//     (the caller passes only notebooks the user has played).
//
// Families the learner just answered correctly (recentlyCorrect) are left out
// of 1–3: shown again while sorting, they would look like Relearn re-asking
// roots the learner got right. Only when 1–3 find nothing is ONE of them used,
// same unit first.
//
// Up to rootFamilyMaxCompanions companions are taken from the first of tiers
// 1–2 that has any, each only while every family keeps enough members
// (roundViable). The families' look-alikes are added on top. With no
// companion anywhere, a look-alike-only round is the last fallback; without
// look-alikes either, the family can't be drilled.
func relearnRootFamilyRound(families []RootFamily, anchor, size int, missed, recentlyCorrect map[string]bool, covered map[int]bool, rng *rand.Rand) (RootFamilyRound, []int, bool) {
	a := families[anchor]
	// tiers[0..2]: same unit, same notebook, other notebook. recent holds
	// the recently-correct families in the same three tiers.
	var tiers, recent [3][]int
	for i, f := range families {
		if i == anchor || !f.quizzable() {
			continue
		}
		t := 2
		switch {
		case f.Key.NotebookID == a.Key.NotebookID && f.Section == a.Section:
			t = 0
		case f.Key.NotebookID == a.Key.NotebookID:
			t = 1
		}
		if recentlyCorrect[f.Key.Canonical()] {
			recent[t] = append(recent[t], i)
		} else {
			tiers[t] = append(tiers[t], i)
		}
	}
	// pending: a missed family no round covers yet, so it is relearned here.
	pending := func(i int) bool { return missed[families[i].Key.Canonical()] && !covered[i] }
	missedFirst := func(ids []int) []int {
		rng.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
		sort.SliceStable(ids, func(i, j int) bool { return pending(ids[i]) && !pending(ids[j]) })
		return ids
	}
	viableWith := func(chosen []int, c int) bool {
		return roundViable(families, append(append([]int{}, chosen...), c))
	}

	chosen := []int{anchor}
	var others []int
	for t := range tiers {
		for _, i := range append(append([]int{}, tiers[t]...), recent[t]...) {
			if pending(i) {
				others = append(others, i)
			}
		}
	}
	rng.Shuffle(len(others), func(i, j int) { others[i], others[j] = others[j], others[i] })
	for _, c := range others {
		if len(chosen) >= size {
			break
		}
		if viableWith(chosen, c) {
			chosen = append(chosen, c)
		}
	}
	for _, ids := range [][]int{missedFirst(tiers[0]), missedFirst(tiers[1])} {
		// A later tier only fills in when the earlier one found nothing.
		if len(chosen) > 1 {
			break
		}
		for _, c := range ids {
			if len(chosen) > rootFamilyMaxCompanions {
				break
			}
			if viableWith(chosen, c) {
				chosen = append(chosen, c)
			}
		}
	}
	// Then ONE family of another notebook; then, as the last resort, ONE
	// family the learner just answered correctly (same unit first).
	lastResort := append(append(missedFirst(recent[0]), missedFirst(recent[1])...), missedFirst(recent[2])...)
	for _, ids := range [][]int{missedFirst(tiers[2]), lastResort} {
		if len(chosen) > 1 {
			break
		}
		for _, c := range ids {
			if viableWith(chosen, c) {
				chosen = append(chosen, c)
				break
			}
		}
	}
	// Look-alikes join on top (buildRootFamilyRound); a family with no
	// companion anywhere still gets a look-alike-only round when it has any.
	round, ok := buildRootFamilyRound(families, chosen, rng)
	if !ok {
		return RootFamilyRound{}, nil, false
	}
	return round, chosen, true
}

// SubmitRelearnRootFamilyRound grades a Relearn root-family round with the
// Roots quiz's grading (sort + lenient meaning grader) and records NOTHING: no
// root_family_logs row, no word log. The round is re-resolved from the
// notebooks alone (no server session). At least one of its families must
// still be among the families missed since windowStart, else the round is
// stale (RLN-103).
func (s *Service) SubmitRelearnRootFamilyRound(ctx context.Context, userID int64, sub RootFamilySubmission, windowStart time.Time) (RootFamilyRoundResult, error) {
	if s.rootFamilyRepo == nil {
		return RootFamilyRoundResult{}, apperr.Errorf(apperr.RootFamilyNoDatabase, "relearn root family round needs a database")
	}
	catalog, _, missed, err := s.loadRelearnMissedFamilies(ctx, userID, windowStart)
	if err != nil {
		return RootFamilyRoundResult{}, err
	}
	stillMissed := false
	for _, k := range sub.Families {
		if missed[k.Canonical()] {
			stillMissed = true
			break
		}
	}
	if !stillMissed {
		return RootFamilyRoundResult{}, apperr.Errorf(apperr.RelearnRootFamilyGone, "no family of the round %v is missed since %s for user %d", rootFamilyCanonicals(sub.Families), windowStart.Format(time.RFC3339), userID)
	}
	result, _, err := s.gradeRootFamilyRound(ctx, userID, catalog, sub)
	return result, err
}
