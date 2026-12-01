package quiz

import (
	"math/rand"
	"sort"
	"strings"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// The Root Family quiz: the learner sorts a mixed set of words into root
// families (unlabeled groups plus a "Not related" group for look-alike decoys)
// and names each family's root meaning. It is graded and scheduled PER ROOT
// FAMILY, keyed by learning.RootFamilyKey, and never reads or writes a word's
// Standard/Reverse learning history.

const (
	// rootFamilyRoundWords is the target size of a round ("about 8 words").
	rootFamilyRoundWords = 8
	// rootFamilyMinMembers / rootFamilyMaxMembers bound how many words of one
	// family a round shows.
	rootFamilyMinMembers = 2
	rootFamilyMaxMembers = 4
	// rootFamilyMaxCompanions is how many families join the anchor family.
	rootFamilyMaxCompanions = 2
	// rootFamilyMaxLookAlikes is how many look-alike decoys a round shows.
	rootFamilyMaxLookAlikes = 2
	// rootFamilySimilarPrefix is how long a leading substring two families'
	// English forms must share to count as look-alike families.
	rootFamilySimilarPrefix = 3
)

// RootFamily is one root family: a root-type etymology origin and every
// definition word whose origin_parts reference it.
type RootFamily struct {
	Key          learning.RootFamilyKey
	Section      string // the session (unit) the origin is first declared in
	Origin       string
	Language     string
	Meaning      string
	Note         string
	EnglishForms []string
	Forms        []string
	LookAlikes   []notebook.LookAlike
	Members      []RootFamilyMember // sorted by word
}

// RootFamilyMember is one word of a family.
type RootFamilyMember struct {
	Word    string
	Meaning string
	// families holds the canonical keys of EVERY root family the word belongs
	// to (two or more for a word built from several roots).
	families []string
}

// quizzable reports whether the family has enough members to be sorted.
func (f RootFamily) quizzable() bool { return len(f.Members) >= rootFamilyMinMembers }

// rootFamilyOrigins is one etymology notebook's declared origins.
type rootFamilyOrigins struct {
	notebookID string
	origins    []notebook.EtymologyOrigin
}

// rootFamilyWord is one definition word with its origin references, from the
// notebook (definitions book or etymology notebook) it is declared in.
type rootFamilyWord struct {
	bookID  string
	word    string
	meaning string
	refs    []notebook.OriginPartRef
}

func normalizeRootField(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func isRootOrigin(o notebook.EtymologyOrigin) bool {
	t := normalizeRootField(o.Type)
	return t == "" || t == "root"
}

// resolveRootRef returns the key of the origin a reference points at within
// one notebook's origins, and whether that origin is a root. The reference's
// sense must match; a reference without a sense falls back to the first
// declared sense, and one without a language to any language.
func resolveRootRef(nb rootFamilyOrigins, ref notebook.OriginPartRef) (learning.RootFamilyKey, bool, bool) {
	origin, language, sense := normalizeRootField(ref.Origin), normalizeRootField(ref.Language), normalizeRootField(ref.Sense)
	matches := func(o notebook.EtymologyOrigin, exactSense bool) bool {
		if normalizeRootField(o.Origin) != origin {
			return false
		}
		if language != "" && normalizeRootField(o.Language) != language {
			return false
		}
		return !exactSense || normalizeRootField(o.Sense) == sense
	}
	for _, exact := range []bool{true, false} {
		if !exact && sense != "" {
			break
		}
		for _, o := range nb.origins {
			if matches(o, exact) {
				key := learning.RootFamilyKey{NotebookID: nb.notebookID, Origin: o.Origin, Language: o.Language, Sense: o.Sense}
				return key, isRootOrigin(o), true
			}
		}
	}
	return learning.RootFamilyKey{}, false, false
}

// buildRootFamilies groups words into root families. Only root-type origins
// form families (prefixes and suffixes are ignored); the same origin declared
// in several sessions of a notebook is one family. A word's reference resolves
// in the word's own notebook first, then in the other notebooks by id.
func buildRootFamilies(notebooks []rootFamilyOrigins, words []rootFamilyWord) []RootFamily {
	sort.Slice(notebooks, func(i, j int) bool { return notebooks[i].notebookID < notebooks[j].notebookID })
	byID := make(map[string]rootFamilyOrigins, len(notebooks))
	var families []RootFamily
	index := make(map[string]int)
	for _, nb := range notebooks {
		byID[nb.notebookID] = nb
		for _, o := range nb.origins {
			if !isRootOrigin(o) {
				continue
			}
			key := learning.RootFamilyKey{NotebookID: nb.notebookID, Origin: o.Origin, Language: o.Language, Sense: o.Sense}
			i, ok := index[key.Canonical()]
			if !ok {
				index[key.Canonical()] = len(families)
				families = append(families, RootFamily{Key: key, Section: o.SessionTitle, Origin: o.Origin, Language: o.Language})
				i = len(families) - 1
			}
			mergeRootOrigin(&families[i], o)
		}
	}

	type wordInfo struct {
		word, meaning string
		families      map[string]bool
		order         []string
	}
	byWord := make(map[string]*wordInfo)
	var wordOrder []string
	for _, w := range words {
		lower := normalizeRootField(w.word)
		if lower == "" {
			continue
		}
		info, ok := byWord[lower]
		if !ok {
			info = &wordInfo{word: strings.TrimSpace(w.word), meaning: w.meaning, families: make(map[string]bool)}
			byWord[lower] = info
			wordOrder = append(wordOrder, lower)
		}
		if info.meaning == "" {
			info.meaning = w.meaning
		}
		for _, ref := range w.refs {
			key, isRoot, ok := resolveRootRefInNotebooks(byID, notebooks, w.bookID, ref)
			if !ok || !isRoot || info.families[key.Canonical()] {
				continue
			}
			info.families[key.Canonical()] = true
			info.order = append(info.order, key.Canonical())
		}
	}
	for _, lower := range wordOrder {
		info := byWord[lower]
		for _, canon := range info.order {
			f := &families[index[canon]]
			f.Members = append(f.Members, RootFamilyMember{Word: info.word, Meaning: info.meaning, families: info.order})
		}
	}
	for i := range families {
		sort.SliceStable(families[i].Members, func(a, b int) bool {
			return normalizeRootField(families[i].Members[a].Word) < normalizeRootField(families[i].Members[b].Word)
		})
	}
	return families
}

func resolveRootRefInNotebooks(byID map[string]rootFamilyOrigins, sorted []rootFamilyOrigins, bookID string, ref notebook.OriginPartRef) (learning.RootFamilyKey, bool, bool) {
	if nb, ok := byID[bookID]; ok {
		if key, isRoot, found := resolveRootRef(nb, ref); found {
			return key, isRoot, true
		}
	}
	for _, nb := range sorted {
		if nb.notebookID == bookID {
			continue
		}
		if key, isRoot, found := resolveRootRef(nb, ref); found {
			return key, isRoot, true
		}
	}
	return learning.RootFamilyKey{}, false, false
}

// mergeRootOrigin folds one declaration of the family's origin into it: every
// distinct meaning, note, English form, form and look-alike is kept, in order.
func mergeRootOrigin(f *RootFamily, o notebook.EtymologyOrigin) {
	f.Meaning = appendDistinctText(f.Meaning, o.Meaning, "; ")
	f.Note = appendDistinctText(f.Note, o.Note, " ")
	f.EnglishForms = appendDistinct(f.EnglishForms, o.EnglishForms...)
	for _, form := range o.Forms {
		f.Forms = appendDistinct(f.Forms, form.Form)
	}
	for _, la := range o.LookAlikes {
		dup := false
		for _, have := range f.LookAlikes {
			if normalizeRootField(have.Word) == normalizeRootField(la.Word) {
				dup = true
				break
			}
		}
		if !dup {
			f.LookAlikes = append(f.LookAlikes, la)
		}
	}
}

func appendDistinctText(have, add, sep string) string {
	add = strings.TrimSpace(add)
	if add == "" || strings.Contains(have, add) {
		return have
	}
	if have == "" {
		return add
	}
	return have + sep + add
}

func appendDistinct(list []string, items ...string) []string {
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		dup := false
		for _, have := range list {
			if strings.EqualFold(have, item) {
				dup = true
				break
			}
		}
		if !dup {
			list = append(list, item)
		}
	}
	return list
}

// validateLookAlikes fails (RFQ-107) when a family lists a look-alike with no
// word, or one that is a member of the family itself.
func validateLookAlikes(families []RootFamily) error {
	for _, f := range families {
		for _, la := range f.LookAlikes {
			word := normalizeRootField(la.Word)
			if word == "" {
				return apperr.Errorf(apperr.RootFamilyInvalidLookAlike, "origin %q of notebook %q has a look_alikes entry with no word", f.Origin, f.Key.NotebookID)
			}
			for _, m := range f.Members {
				if normalizeRootField(m.Word) == word {
					return apperr.Errorf(apperr.RootFamilyInvalidLookAlike, "look-alike %q of origin %q in notebook %q is a member of that origin's own family", la.Word, f.Origin, f.Key.NotebookID)
				}
			}
		}
	}
	return nil
}

// RootFamilyRound is one sorting task: the families it covers (in a fixed
// order — submit sends them back) and the shuffled words to sort.
type RootFamilyRound struct {
	Families      []learning.RootFamilyKey
	Words         []string
	HasLookAlikes bool
}

// eligibleMembers returns f's members that can appear in a round of the
// families in inRound: a word in two of the round's families has no single
// right group, so it is left out.
func eligibleMembers(f RootFamily, inRound map[string]bool) []RootFamilyMember {
	self := f.Key.Canonical()
	var out []RootFamilyMember
	for _, m := range f.Members {
		ok := true
		for _, k := range m.families {
			if k != self && inRound[k] {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, m)
		}
	}
	return out
}

// similarRootForms reports whether two families' spellings look alike: some
// English form (or the origin itself) of each shares a leading substring of
// rootFamilySimilarPrefix letters.
func similarRootForms(a, b RootFamily) bool {
	formsOf := func(f RootFamily) []string {
		out := []string{normalizeRootField(f.Origin)}
		for _, ef := range f.EnglishForms {
			out = append(out, normalizeRootField(ef))
		}
		return out
	}
	for _, x := range formsOf(a) {
		for _, y := range formsOf(b) {
			if len(x) >= rootFamilySimilarPrefix && len(y) >= rootFamilySimilarPrefix && x[:rootFamilySimilarPrefix] == y[:rootFamilySimilarPrefix] {
				return true
			}
		}
	}
	return false
}

// composeRootFamilySession builds a session's rounds from the quizzable,
// non-excluded families. Each due family anchors a round (in random order);
// the anchor gets up to two companion families, preferring families of the
// same notebook section, then families whose spellings look alike, then other
// due families. Every family appears in at most one round. due is keyed by
// RootFamilyKey.Canonical.
func composeRootFamilySession(families []RootFamily, due map[string]bool, rng *rand.Rand, maxRounds int) []RootFamilyRound {
	var anchors []int
	for i, f := range families {
		if f.quizzable() && due[f.Key.Canonical()] {
			anchors = append(anchors, i)
		}
	}
	rng.Shuffle(len(anchors), func(i, j int) { anchors[i], anchors[j] = anchors[j], anchors[i] })

	used := make(map[int]bool)
	var rounds []RootFamilyRound
	for _, a := range anchors {
		if len(rounds) >= maxRounds {
			break
		}
		if used[a] {
			continue
		}
		chosen := pickCompanions(families, a, due, used, rng)
		round, ok := buildRootFamilyRound(families, chosen, rng)
		if !ok {
			continue
		}
		for _, i := range chosen {
			used[i] = true
		}
		rounds = append(rounds, round)
	}
	return rounds
}

// pickCompanions returns the anchor plus up to rootFamilyMaxCompanions
// companions, tier by tier (same section, look-alike spellings, other due
// families); within the first two tiers due families come first, and the
// last tier only supplies a single companion when the first two found none.
// A companion is only added when every family keeps at least two eligible
// members.
func pickCompanions(families []RootFamily, anchor int, due map[string]bool, used map[int]bool, rng *rand.Rand) []int {
	a := families[anchor]
	var sameSection, similar, otherDue []int
	for i, f := range families {
		if i == anchor || used[i] || !f.quizzable() {
			continue
		}
		switch {
		case f.Key.NotebookID == a.Key.NotebookID && f.Section == a.Section:
			sameSection = append(sameSection, i)
		case similarRootForms(a, f):
			similar = append(similar, i)
		case due[f.Key.Canonical()]:
			otherDue = append(otherDue, i)
		}
	}
	dueFirst := func(ids []int) []int {
		rng.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
		sort.SliceStable(ids, func(i, j int) bool {
			return due[families[ids[i]].Key.Canonical()] && !due[families[ids[j]].Key.Canonical()]
		})
		return ids
	}
	chosen := []int{anchor}
	for tier, ids := range [][]int{dueFirst(sameSection), dueFirst(similar), dueFirst(otherDue)} {
		// An unrelated due family only fills in when nothing better was
		// found, so it doesn't take a family that pairs better elsewhere.
		if tier == 2 && len(chosen) > 1 {
			break
		}
		for _, c := range ids {
			if len(chosen) > rootFamilyMaxCompanions || (tier == 2 && len(chosen) > 1) {
				return chosen
			}
			if roundViable(families, append(append([]int{}, chosen...), c)) {
				chosen = append(chosen, c)
			}
		}
	}
	return chosen
}

func roundInSet(families []RootFamily, chosen []int) map[string]bool {
	in := make(map[string]bool, len(chosen))
	for _, i := range chosen {
		in[families[i].Key.Canonical()] = true
	}
	return in
}

func roundViable(families []RootFamily, chosen []int) bool {
	in := roundInSet(families, chosen)
	for _, i := range chosen {
		if len(eligibleMembers(families[i], in)) < rootFamilyMinMembers {
			return false
		}
	}
	return true
}

// buildRootFamilyRound samples the chosen families' words and look-alikes. A
// single-family round needs look-alikes (otherwise there is nothing to sort),
// so it reports false without them.
func buildRootFamilyRound(families []RootFamily, chosen []int, rng *rand.Rand) (RootFamilyRound, bool) {
	in := roundInSet(families, chosen)
	memberWords := make(map[string]bool)
	for _, i := range chosen {
		for _, m := range families[i].Members {
			memberWords[normalizeRootField(m.Word)] = true
		}
	}
	var lookAlikes []string
	seen := make(map[string]bool)
	for _, i := range chosen {
		for _, la := range families[i].LookAlikes {
			w := normalizeRootField(la.Word)
			if w == "" || memberWords[w] || seen[w] {
				continue
			}
			seen[w] = true
			lookAlikes = append(lookAlikes, strings.TrimSpace(la.Word))
		}
	}
	rng.Shuffle(len(lookAlikes), func(i, j int) { lookAlikes[i], lookAlikes[j] = lookAlikes[j], lookAlikes[i] })
	if len(lookAlikes) > rootFamilyMaxLookAlikes {
		lookAlikes = lookAlikes[:rootFamilyMaxLookAlikes]
	}
	if len(chosen) == 1 && len(lookAlikes) == 0 {
		return RootFamilyRound{}, false
	}

	eligible := make([][]RootFamilyMember, len(chosen))
	counts := make([]int, len(chosen))
	total := 0
	for k, i := range chosen {
		eligible[k] = eligibleMembers(families[i], in)
		counts[k] = rootFamilyMinMembers
		total += counts[k]
	}
	budget := rootFamilyRoundWords - len(lookAlikes)
	for grew := true; grew && total < budget; {
		grew = false
		for k := range chosen {
			if total >= budget {
				break
			}
			if counts[k] < rootFamilyMaxMembers && counts[k] < len(eligible[k]) {
				counts[k]++
				total++
				grew = true
			}
		}
	}

	round := RootFamilyRound{HasLookAlikes: len(lookAlikes) > 0}
	for k, i := range chosen {
		round.Families = append(round.Families, families[i].Key)
		pool := append([]RootFamilyMember{}, eligible[k]...)
		rng.Shuffle(len(pool), func(x, y int) { pool[x], pool[y] = pool[y], pool[x] })
		for _, m := range pool[:counts[k]] {
			round.Words = append(round.Words, m.Word)
		}
	}
	round.Words = append(round.Words, lookAlikes...)
	rng.Shuffle(len(round.Words), func(i, j int) { round.Words[i], round.Words[j] = round.Words[j], round.Words[i] })
	return round, true
}

// mapGroupsToFamilies matches each group to the family with the most words in
// it; ties go to the family with more words in the round, then to the earlier
// group / family. Each family matches at most one group and each group at most
// one family. counts[g][f] is how many words of family f are in group g;
// totals[f] is how many words of family f the round has. The result holds, per
// family, its matched group index or -1.
func mapGroupsToFamilies(counts [][]int, totals []int) []int {
	type pair struct{ group, family, count int }
	var pairs []pair
	for g := range counts {
		for f, c := range counts[g] {
			if c > 0 {
				pairs = append(pairs, pair{g, f, c})
			}
		}
	}
	sort.SliceStable(pairs, func(i, j int) bool {
		a, b := pairs[i], pairs[j]
		if a.count != b.count {
			return a.count > b.count
		}
		if totals[a.family] != totals[b.family] {
			return totals[a.family] > totals[b.family]
		}
		if a.group != b.group {
			return a.group < b.group
		}
		return a.family < b.family
	})
	matched := make([]int, len(totals))
	for i := range matched {
		matched[i] = -1
	}
	groupTaken := make(map[int]bool)
	for _, p := range pairs {
		if matched[p.family] >= 0 || groupTaken[p.group] {
			continue
		}
		matched[p.family] = p.group
		groupTaken[p.group] = true
	}
	return matched
}

// rootFamilyPlacement is where one submitted word was put: a group index, or
// -1 for "Not related". family is the round family it belongs to, or -1 for a
// look-alike.
type rootFamilyPlacement struct {
	word   string
	group  int
	family int
}

// rootFamilySort is the sorting half of a round's grade.
type rootFamilySort struct {
	matched []int  // per family: matched group, or -1
	sorted  []bool // per family: sorted_correctly
}

// gradeRootFamilySort grades the sort: a family is sorted correctly when it
// matched a group, every one of its words is in that group, and the group
// holds no other word.
func gradeRootFamilySort(familyCount, groupCount int, placements []rootFamilyPlacement) rootFamilySort {
	counts := make([][]int, groupCount)
	for g := range counts {
		counts[g] = make([]int, familyCount)
	}
	totals := make([]int, familyCount)
	groupSize := make([]int, groupCount)
	for _, p := range placements {
		if p.family >= 0 {
			totals[p.family]++
		}
		if p.group < 0 {
			continue
		}
		groupSize[p.group]++
		if p.family >= 0 {
			counts[p.group][p.family]++
		}
	}
	matched := mapGroupsToFamilies(counts, totals)
	sorted := make([]bool, familyCount)
	for f, g := range matched {
		sorted[f] = g >= 0 && counts[g][f] == totals[f] && groupSize[g] == totals[f]
	}
	return rootFamilySort{matched: matched, sorted: sorted}
}
