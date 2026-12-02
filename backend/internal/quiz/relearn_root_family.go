package quiz

import (
	"context"
	"log/slog"
	"math"
	"math/rand"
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
// other families are companions — non-missed families of the same notebook
// that keep the sort meaningful; their result is shown but not counted.
type RelearnRootFamilyRound struct {
	Round   RootFamilyRound
	Targets []learning.RootFamilyKey
}

// RelearnRootFamilies is the root-family part of a Relearn session.
type RelearnRootFamilies struct {
	Rounds []RelearnRootFamilyRound
	// Undrillable are missed families no round could be built for: the
	// family has no look-alikes and no other quizzable family shares its
	// notebook to sort it against. They are reported, never dropped silently.
	Undrillable []learning.RootFamilyKey
}

// relearnMissedFamily reports whether a family belongs in Relearn: its NEWEST
// log is incorrect and falls inside [windowStart, now) — the same rule as a
// missed word (LoadRelearnPool). logs are the family's logs keyed by
// RootFamilyKey.Canonical (the one family key, L2), in any order.
func relearnMissedFamily(logs []notebook.LearningRecord, windowStart time.Time) bool {
	if len(logs) == 0 {
		return false
	}
	latest := logs[0]
	for _, l := range logs[1:] {
		if l.LearnedAt.After(latest.LearnedAt.Time) {
			latest = l
		}
	}
	return latest.Status == notebook.LearnedStatusMisunderstood && !latest.LearnedAt.Before(windowStart)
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
	// Companions come from the missed families' own notebooks, like the
	// Roots quiz composes a round within the notebooks it was started on.
	notebooks := make(map[string]bool)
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
		return RelearnRootFamilies{}, err
	}
	out := composeRelearnRootFamilyRounds(candidates, missed, rng)
	if len(out.Undrillable) > 0 {
		slog.WarnContext(ctx, "relearn root families without a round", "user_id", userID, "families", rootFamilyCanonicals(out.Undrillable))
	}
	return out, nil
}

// composeRelearnRootFamilyRounds builds the Relearn rounds with the Roots
// quiz's own composition (composeRootFamilySession), the missed families
// standing in for the due ones: each missed family anchors a round and
// gathers up to two companions — other missed families first within the same
// section / look-alike spellings, else non-missed families of that section,
// else other missed families. A missed family that still has no round (no
// look-alikes, no companion found) gets any viable family of its notebook as
// a companion; if there is none it is reported as undrillable.
func composeRelearnRootFamilyRounds(families []RootFamily, missed map[string]bool, rng *rand.Rand) RelearnRootFamilies {
	var out RelearnRootFamilies
	rounds := composeRootFamilySession(families, missed, rng, math.MaxInt)
	covered := make(map[string]bool)
	for _, r := range rounds {
		for _, k := range r.Families {
			covered[k.Canonical()] = true
		}
	}
	for a, f := range families {
		canon := f.Key.Canonical()
		if !missed[canon] || covered[canon] {
			continue
		}
		round, ok := relearnFallbackRound(families, a, rng)
		if !ok {
			out.Undrillable = append(out.Undrillable, f.Key)
			continue
		}
		for _, k := range round.Families {
			covered[k.Canonical()] = true
		}
		rounds = append(rounds, round)
	}
	for _, r := range rounds {
		rr := RelearnRootFamilyRound{Round: r}
		for _, k := range r.Families {
			if missed[k.Canonical()] {
				rr.Targets = append(rr.Targets, k)
			}
		}
		out.Rounds = append(out.Rounds, rr)
	}
	return out
}

// relearnFallbackRound pairs the anchor with any other quizzable family of its
// notebook that keeps the round viable (a companion may already appear in
// another round: a companion's result is not counted, so reusing it is
// harmless).
func relearnFallbackRound(families []RootFamily, anchor int, rng *rand.Rand) (RootFamilyRound, bool) {
	var others []int
	for i, f := range families {
		if i != anchor && f.quizzable() && f.Key.NotebookID == families[anchor].Key.NotebookID {
			others = append(others, i)
		}
	}
	rng.Shuffle(len(others), func(i, j int) { others[i], others[j] = others[j], others[i] })
	for _, c := range others {
		if chosen := []int{anchor, c}; roundViable(families, chosen) {
			return buildRootFamilyRound(families, chosen, rng)
		}
	}
	return RootFamilyRound{}, false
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
