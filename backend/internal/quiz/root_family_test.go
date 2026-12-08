package quiz

import (
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// Invented roots and words only (glorb "to shine", vexan "to carry", plimt /
// skarv "to fear"), never a learner's notebook content.

func rfOrigin(origin, typ, language, meaning, session string, forms ...string) notebook.EtymologyOrigin {
	return notebook.EtymologyOrigin{Origin: origin, Type: typ, Language: language, Meaning: meaning, SessionTitle: session, EnglishForms: forms}
}

func rfWord(book, word string, refs ...string) rootFamilyWord {
	w := rootFamilyWord{bookID: book, word: word, meaning: "meaning of " + word}
	for _, r := range refs {
		parts := strings.SplitN(r, "|", 3)
		ref := notebook.OriginPartRef{Origin: parts[0]}
		if len(parts) > 1 {
			ref.Language = parts[1]
		}
		if len(parts) > 2 {
			ref.Sense = parts[2]
		}
		w.refs = append(w.refs, ref)
	}
	return w
}

// rfFixture is a small notebook: three roots in UNIT ONE (glorbare, vexanare,
// a single-word zundrare), two synonym "fear" roots in UNIT TWO, a prefix and
// a suffix, and a word built from two roots.
func rfFixture() ([]rootFamilyOrigins, []rootFamilyWord) {
	glorb := rfOrigin("glorbare", "root", "Latin", "to shine", "UNIT ONE", "glorb", "glorp")
	glorb.LookAlikes = []notebook.LookAlike{{Word: "glorbin", Note: "an unrelated word for a small cup"}}
	notebooks := []rootFamilyOrigins{{notebookID: "nb", origins: []notebook.EtymologyOrigin{
		glorb,
		rfOrigin("vexanare", "root", "Latin", "to carry", "UNIT ONE", "vexan"),
		rfOrigin("zundrare", "", "Latin", "to bind", "UNIT ONE", "zundr"),
		rfOrigin("re", "prefix", "Latin", "again", "UNIT ONE", "re"),
		rfOrigin("ant", "suffix", "Latin", "one who", "UNIT ONE", "ant"),
		rfOrigin("plimtor", "root", "Greek", "to fear", "UNIT TWO", "plimt"),
		rfOrigin("skarvus", "root", "Latin", "to fear", "UNIT TWO", "skarv"),
		rfOrigin("glorbare", "root", "Latin", "to gleam", "UNIT TWO", "glorb"),
	}}}
	words := []rootFamilyWord{
		rfWord("nb", "glorbify", "glorbare|Latin"),
		rfWord("nb", "reglorbant", "re|Latin", "glorbare|Latin", "ant|Latin"),
		rfWord("nb", "glorpish", "glorbare|Latin"),
		rfWord("nb", "vexanate", "vexanare|Latin"),
		rfWord("nb", "transvexant", "vexanare|Latin"),
		rfWord("nb", "vexantry", "vexanare"),
		rfWord("nb", "glorbivexant", "glorbare|Latin", "vexanare|Latin"),
		rfWord("nb", "zundrate", "zundrare|Latin"),
		rfWord("nb", "replay", "re|Latin"),
		rfWord("nb", "plimtic", "plimtor|Greek"),
		rfWord("nb", "plimtomania", "plimtor|Greek"),
		rfWord("nb", "skarvid", "skarvus|Latin"),
		rfWord("nb", "unskarvable", "skarvus|Latin"),
	}
	return notebooks, words
}

func familyByOrigin(t *testing.T, families []RootFamily, origin string) RootFamily {
	t.Helper()
	for _, f := range families {
		if f.Origin == origin {
			return f
		}
	}
	require.Failf(t, "family not found", "origin %q", origin)
	return RootFamily{}
}

func memberWords(f RootFamily) []string {
	var out []string
	for _, m := range f.Members {
		out = append(out, m.Word)
	}
	return out
}

func TestBuildRootFamilies(t *testing.T) {
	notebooks, words := rfFixture()
	families := buildRootFamilies(notebooks, words)

	var origins []string
	for _, f := range families {
		origins = append(origins, f.Origin)
	}
	assert.Equal(t, []string{"glorbare", "vexanare", "zundrare", "plimtor", "skarvus"}, origins,
		"prefixes and suffixes form no family; a root declared in two units is one family")

	glorb := familyByOrigin(t, families, "glorbare")
	assert.Equal(t, []string{"glorbify", "glorbivexant", "glorpish", "reglorbant"}, memberWords(glorb))
	assert.Equal(t, "to shine; to gleam", glorb.Meaning, "every declared meaning is kept")
	assert.Equal(t, []string{"glorb", "glorp"}, glorb.EnglishForms)
	assert.Equal(t, "UNIT ONE", glorb.Section, "the section is where the root is first declared")
	assert.Equal(t, learning.RootFamilyKey{NotebookID: "nb", Origin: "glorbare", Language: "Latin"}, glorb.Key)

	vexan := familyByOrigin(t, families, "vexanare")
	assert.Equal(t, []string{"glorbivexant", "transvexant", "vexanate", "vexantry"}, memberWords(vexan),
		"a reference without a language still resolves; a two-root word is in both families")

	assert.False(t, familyByOrigin(t, families, "zundrare").quizzable(), "a one-word family is skipped")
	assert.True(t, glorb.quizzable())
}

func TestBuildRootFamilies_SenseAndCrossNotebook(t *testing.T) {
	notebooks := []rootFamilyOrigins{
		{notebookID: "roots", origins: []notebook.EtymologyOrigin{
			{Origin: "plimtor", Language: "Greek", Sense: "fear", Meaning: "to fear"},
			{Origin: "plimtor", Language: "Greek", Sense: "flee", Meaning: "to flee"},
		}},
	}
	words := []rootFamilyWord{
		rfWord("book", "plimtic", "plimtor|Greek|fear"),
		rfWord("book", "plimtaway", "plimtor|Greek|flee"),
		rfWord("book", "plimtish", "plimtor|Greek"),
	}
	families := buildRootFamilies(notebooks, words)
	require.Len(t, families, 2)
	assert.Equal(t, "fear", families[0].Key.Sense)
	assert.Equal(t, []string{"plimtic", "plimtish"}, memberWords(families[0]),
		"a word in another notebook resolves its sense; a sense-less reference takes the first sense")
	assert.Equal(t, []string{"plimtaway"}, memberWords(families[1]))
}

// A member carries its definition's note as written; a word declared in more
// than one place keeps ONE note, merged the way its meaning is (the first
// non-empty declaration wins).
func TestBuildRootFamilies_MemberNote(t *testing.T) {
	notebooks := []rootFamilyOrigins{{notebookID: "nb", origins: []notebook.EtymologyOrigin{
		rfOrigin("glorbare", "root", "Latin", "to shine", "UNIT ONE", "glorb"),
		rfOrigin("vexanare", "root", "Latin", "to carry", "UNIT ONE", "vexan"),
	}}}
	withNote := func(w rootFamilyWord, note string) rootFamilyWord {
		w.note = note
		return w
	}
	words := []rootFamilyWord{
		withNote(rfWord("nb", "glorbant", "glorbare|Latin"), `Link: shining out → standing out. From L. glorbare, "to shine."`),
		rfWord("nb", "glorpish", "glorbare|Latin"),
		// vexation: declared first without a note, then with one, then with another.
		rfWord("nb", "vexation", "vexanare|Latin"),
		withNote(rfWord("other", "Vexation", "vexanare|Latin"), "Link: being carried off → being upset."),
		withNote(rfWord("other", "vexation", "vexanare|Latin"), "a later, different note"),
		rfWord("nb", "vexanate", "vexanare|Latin"),
	}
	notes := func(f RootFamily) map[string]string {
		out := make(map[string]string)
		for _, m := range f.Members {
			out[m.Word] = m.Note
		}
		return out
	}
	families := buildRootFamilies(notebooks, words)
	assert.Equal(t, map[string]string{
		"glorbant": `Link: shining out → standing out. From L. glorbare, "to shine."`,
		"glorpish": "",
	}, notes(familyByOrigin(t, families, "glorbare")), "the note is kept as written, Link: prefix included; a word without one has none")
	assert.Equal(t, map[string]string{
		"vexation": "Link: being carried off → being upset.",
		"vexanate": "",
	}, notes(familyByOrigin(t, families, "vexanare")), "a word declared three times is one member with the first non-empty note")
}

func TestRootFamilyKey_Canonical(t *testing.T) {
	a := learning.RootFamilyKey{NotebookID: "nb", Origin: "Glorbare ", Language: "LATIN"}
	b := learning.RootFamilyKey{NotebookID: "nb", Origin: "glorbare", Language: "Latin", Sense: ""}
	assert.Equal(t, a.Canonical(), b.Canonical())
	assert.Equal(t, "nb|glorbare|latin|", b.Canonical())
	assert.NotEqual(t, b.Canonical(), learning.RootFamilyKey{NotebookID: "nb", Origin: "glorbare", Language: "Latin", Sense: "x"}.Canonical())
}

func TestLookAlikes_Parse(t *testing.T) {
	entries, err := notebook.ReadEtymologyFromBytes([]byte(`
- event: "UNIT ONE"
  scenes:
    - scene: "glorb"
      origins:
        - origin: glorbare
          language: Latin
          meaning: "to shine"
          look_alikes:
            - { word: glorbin, note: "from an unrelated word for a small cup" }
            - { word: glorbet }
        - origin: vexanare
          language: Latin
          meaning: "to carry"
`))
	require.NoError(t, err)
	origins := entries[0].Scenes[0].Origins
	assert.Equal(t, []notebook.LookAlike{
		{Word: "glorbin", Note: "from an unrelated word for a small cup"},
		{Word: "glorbet"},
	}, origins[0].LookAlikes)
	assert.Empty(t, origins[1].LookAlikes, "look_alikes is optional")
}

func TestValidateLookAlikes(t *testing.T) {
	notebooks, words := rfFixture()
	tests := []struct {
		name      string
		lookAlike notebook.LookAlike
		wantErr   bool
	}{
		{name: "unrelated word", lookAlike: notebook.LookAlike{Word: "glorbet"}},
		{name: "a word of another family is fine", lookAlike: notebook.LookAlike{Word: "vexanate"}},
		{name: "a member of the same family", lookAlike: notebook.LookAlike{Word: "Glorbify"}, wantErr: true},
		{name: "no word", lookAlike: notebook.LookAlike{Word: " ", Note: "x"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nbs := []rootFamilyOrigins{{notebookID: notebooks[0].notebookID, origins: append([]notebook.EtymologyOrigin{}, notebooks[0].origins...)}}
			nbs[0].origins[0].LookAlikes = []notebook.LookAlike{tt.lookAlike}
			err := validateLookAlikes(buildRootFamilies(nbs, words))
			if !tt.wantErr {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Equal(t, apperr.RootFamilyInvalidLookAlike, apperr.CodeOf(err))
		})
	}
}

// planState is a schedule: logs keyed by canonical key, nothing excluded,
// played lists the notebooks with any root family log.
func planState(logs map[string][]notebook.LearningRecord, played ...string) rootFamilyState {
	st := rootFamilyState{logs: logs, excluded: map[string]bool{}, played: map[string]bool{}}
	if st.logs == nil {
		st.logs = map[string][]notebook.LearningRecord{}
	}
	for _, id := range played {
		st.played[id] = true
	}
	return st
}

// learnedCorrectly is a schedule entry that is not due (answered right, a
// week to go).
func learnedCorrectly() []notebook.LearningRecord {
	return []notebook.LearningRecord{{
		Status: notebook.LearnedStatusUnderstood, LearnedAt: notebook.NewDate(time.Now().Add(-time.Hour)), Quality: 4, IntervalDays: 7,
	}}
}

func planOf(families []RootFamily, st rootFamilyState, notebookID string, sections []string, seed int64) RelearnRootFamilies {
	catalog := rootFamilyCatalog{families: families, names: map[string]string{"nb": "NB", "nb2": "NB2"}}
	plan, _ := rootFamilyPlan(catalog, st, notebookID, sections, time.Now(), rand.New(rand.NewSource(seed)))
	return plan
}

func planTargets(plan RelearnRootFamilies) []string {
	var out []string
	for _, r := range plan.Rounds {
		for _, k := range r.Targets {
			out = append(out, k.Origin)
		}
	}
	return out
}

func TestRootFamilyPlan_RoundShape(t *testing.T) {
	notebooks, words := rfFixture()
	families := buildRootFamilies(notebooks, words)
	byCanon := make(map[string]RootFamily)
	for _, f := range families {
		byCanon[f.Key.Canonical()] = f
	}

	for seed := int64(1); seed <= 50; seed++ {
		plan := planOf(families, planState(nil), "nb", nil, seed)
		require.NotEmpty(t, plan.Rounds, "seed %d", seed)
		targeted := make(map[string]int)
		for _, rr := range plan.Rounds {
			r := rr.Round
			assert.GreaterOrEqual(t, len(r.Families), 1)
			assert.LessOrEqual(t, len(r.Families), 3)
			inRound := make(map[string]bool)
			for _, k := range r.Families {
				inRound[k.Canonical()] = true
			}
			for _, k := range rr.Targets {
				assert.True(t, inRound[k.Canonical()], "a target is a family of its round")
				targeted[k.Canonical()]++
			}
			assert.LessOrEqual(t, len(r.Words), rootFamilyRoundWords)
			perFamily := make(map[string]int)
			lookAlikes := 0
			for _, w := range r.Words {
				var homes []string
				for _, k := range r.Families {
					for _, m := range byCanon[k.Canonical()].Members {
						if m.Word == w {
							homes = append(homes, k.Canonical())
						}
					}
				}
				require.LessOrEqual(t, len(homes), 1, "word %q has one right group (seed %d)", w, seed)
				if len(homes) == 0 {
					lookAlikes++
					continue
				}
				perFamily[homes[0]]++
			}
			assert.LessOrEqual(t, lookAlikes, rootFamilyMaxLookAlikes)
			assert.Equal(t, lookAlikes > 0, r.HasLookAlikes)
			for _, k := range r.Families {
				n := perFamily[k.Canonical()]
				assert.GreaterOrEqual(t, n, 2, "seed %d family %s", seed, k.Canonical())
				assert.LessOrEqual(t, n, 4)
			}
			if len(r.Families) == 1 {
				assert.Positive(t, lookAlikes, "a one-family round needs look-alikes")
			}
			if inRound["nb|glorbare|latin|"] && inRound["nb|vexanare|latin|"] {
				assert.NotContains(t, r.Words, "glorbivexant", "a two-root word is left out when both its families are in the round")
			}
		}
		// Every due family is the target of exactly one round, whatever the
		// shuffle: that is what makes the start screen's count exact.
		assert.Equal(t, map[string]int{
			"nb|glorbare|latin|": 1, "nb|vexanare|latin|": 1, "nb|plimtor|greek|": 1, "nb|skarvus|latin|": 1,
		}, targeted, "seed %d", seed)
	}
}

func TestRootFamilyPlan_Targets(t *testing.T) {
	notebooks, words := rfFixture()
	families := buildRootFamilies(notebooks, words)
	canon := func(origin string) string { return familyByOrigin(t, families, origin).Key.Canonical() }
	notDue := func(origins ...string) map[string][]notebook.LearningRecord {
		logs := make(map[string][]notebook.LearningRecord)
		for _, o := range origins {
			logs[canon(o)] = learnedCorrectly()
		}
		return logs
	}

	t.Run("a non-due family of the same unit is an uncounted companion", func(t *testing.T) {
		for seed := int64(1); seed <= 20; seed++ {
			plan := planOf(families, planState(notDue("skarvus", "glorbare", "vexanare")), "nb", nil, seed)
			require.Len(t, plan.Rounds, 1)
			got := plan.Rounds[0].Round.Families
			require.Len(t, got, 2)
			assert.Equal(t, "plimtor", got[0].Origin)
			assert.Equal(t, "skarvus", got[1].Origin, "the synonym root of the same unit is the companion")
			assert.Equal(t, []string{"plimtor"}, planTargets(plan), "only the due family is counted")
		}
	})

	t.Run("units narrow the targets, not the companions", func(t *testing.T) {
		plan := planOf(families, planState(nil), "nb", []string{"UNIT TWO"}, 1)
		assert.ElementsMatch(t, []string{"plimtor", "skarvus"}, planTargets(plan))
		plan = planOf(families, planState(nil), "nb", []string{"UNIT ONE"}, 1)
		assert.ElementsMatch(t, []string{"glorbare", "vexanare"}, planTargets(plan))
	})

	t.Run("nothing due, no rounds", func(t *testing.T) {
		plan := planOf(families, planState(notDue("glorbare", "vexanare", "plimtor", "skarvus")), "nb", nil, 1)
		assert.Empty(t, plan.Rounds)
	})

	t.Run("a lone family borrows a companion only from a played notebook", func(t *testing.T) {
		lone := []rootFamilyOrigins{{notebookID: "nb2", origins: []notebook.EtymologyOrigin{rfOrigin("dravare", "root", "Latin", "to pull", "U", "drav")}}}
		all := buildRootFamilies(append(append([]rootFamilyOrigins{}, notebooks...), lone...),
			append(append([]rootFamilyWord{}, words...), rfWord("nb2", "dravish", "dravare"), rfWord("nb2", "redravant", "dravare")))
		plan := planOf(all, planState(nil), "nb2", nil, 1)
		assert.Empty(t, plan.Rounds)
		require.Len(t, plan.Undrillable, 1, "no companion and no look-alikes: it can't be asked, so it isn't counted")

		plan = planOf(all, planState(nil, "nb"), "nb2", nil, 1)
		require.Len(t, plan.Rounds, 1)
		assert.Len(t, plan.Rounds[0].Round.Families, 2)
		assert.Equal(t, []string{"dravare"}, planTargets(plan), "the borrowed family is not counted")
	})

	t.Run("a single family with look-alikes gets a round of its own", func(t *testing.T) {
		nbs := []rootFamilyOrigins{{notebookID: "nb", origins: []notebook.EtymologyOrigin{rfOrigin("vexanare", "root", "Latin", "to carry", "U", "vexan")}}}
		nbs[0].origins[0].LookAlikes = []notebook.LookAlike{{Word: "vexanthe"}}
		fams := buildRootFamilies(nbs, []rootFamilyWord{rfWord("nb", "vexanate", "vexanare"), rfWord("nb", "vexantry", "vexanare")})
		plan := planOf(fams, planState(nil), "nb", nil, 1)
		require.Len(t, plan.Rounds, 1)
		assert.ElementsMatch(t, []string{"vexanate", "vexantry", "vexanthe"}, plan.Rounds[0].Round.Words)
		assert.True(t, plan.Rounds[0].Round.HasLookAlikes)
	})

	t.Run("deterministic with a seeded rng", func(t *testing.T) {
		assert.Equal(t, planOf(families, planState(nil), "nb", nil, 7), planOf(families, planState(nil), "nb", nil, 7))
	})
}

func TestMapGroupsToFamilies(t *testing.T) {
	tests := []struct {
		name   string
		counts [][]int
		totals []int
		want   []int
	}{
		{name: "one group per family", counts: [][]int{{0, 3}, {2, 0}}, totals: []int{2, 3}, want: []int{1, 0}},
		{name: "family split across groups takes the bigger part", counts: [][]int{{2, 0}, {1, 3}}, totals: []int{3, 3}, want: []int{0, 1}},
		{name: "tie goes to the family with more words in the round", counts: [][]int{{2, 2}}, totals: []int{2, 4}, want: []int{-1, 0}},
		{name: "full tie goes to the earlier family", counts: [][]int{{2, 2}, {0, 1}}, totals: []int{3, 3}, want: []int{0, 1}},
		{name: "a family matches at most one group", counts: [][]int{{2, 0}, {2, 0}}, totals: []int{4, 2}, want: []int{0, -1}},
		{name: "empty group matches nothing", counts: [][]int{{0, 0}, {2, 2}}, totals: []int{2, 2}, want: []int{1, -1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, mapGroupsToFamilies(tt.counts, tt.totals))
		})
	}
}

func TestGradeRootFamilySort(t *testing.T) {
	p := func(word string, group, family int) rootFamilyPlacement {
		return rootFamilyPlacement{word: word, group: group, family: family}
	}
	tests := []struct {
		name        string
		groups      int
		placements  []rootFamilyPlacement
		wantSorted  []bool
		wantMatched []int
	}{
		{
			name:   "perfect sort",
			groups: 2,
			placements: []rootFamilyPlacement{
				p("glorbify", 1, 0), p("glorpish", 1, 0), p("vexanate", 0, 1), p("vexantry", 0, 1), p("glorbin", -1, -1),
			},
			wantSorted: []bool{true, true}, wantMatched: []int{1, 0},
		},
		{
			name:   "one misplaced word fails its family and the family whose group got it",
			groups: 2,
			placements: []rootFamilyPlacement{
				p("glorbify", 0, 0), p("glorpish", 0, 0), p("reglorbant", 1, 0),
				p("vexanate", 1, 1), p("vexantry", 1, 1), p("transvexant", 1, 1),
			},
			wantSorted: []bool{false, false}, wantMatched: []int{0, 1},
		},
		{
			name:   "a look-alike in a family group fails that family",
			groups: 2,
			placements: []rootFamilyPlacement{
				p("glorbify", 0, 0), p("glorpish", 0, 0), p("glorbin", 0, -1),
				p("vexanate", 1, 1), p("vexantry", 1, 1),
			},
			wantSorted: []bool{false, true}, wantMatched: []int{0, 1},
		},
		{
			name:   "a family word in Not related fails the family",
			groups: 1,
			placements: []rootFamilyPlacement{
				p("glorbify", 0, 0), p("glorpish", -1, 0),
			},
			wantSorted: []bool{false}, wantMatched: []int{0},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := gradeRootFamilySort(len(tt.wantSorted), tt.groups, tt.placements)
			assert.Equal(t, tt.wantSorted, got.sorted)
			assert.Equal(t, tt.wantMatched, got.matched)
		})
	}
}

func TestRootFamilyDue(t *testing.T) {
	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	rec := func(status notebook.LearnedStatus, daysAgo, interval int) []notebook.LearningRecord {
		return []notebook.LearningRecord{{Status: status, LearnedAt: notebook.NewDate(now.AddDate(0, 0, -daysAgo)), IntervalDays: interval}}
	}
	tests := []struct {
		name string
		logs []notebook.LearningRecord
		want bool
	}{
		{name: "never studied", want: true},
		{name: "last answer wrong", logs: rec(notebook.LearnedStatusMisunderstood, 0, 1), want: true},
		{name: "within its interval", logs: rec(notebook.LearnedStatusUnderstood, 2, 7), want: false},
		{name: "interval passed", logs: rec(notebook.LearnedStatusUnderstood, 7, 7), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, rootFamilyDue(tt.logs, now))
		})
	}
}
