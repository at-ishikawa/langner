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

func dueAll(families []RootFamily) map[string]bool {
	due := make(map[string]bool)
	for _, f := range families {
		due[f.Key.Canonical()] = true
	}
	return due
}

func TestComposeRootFamilySession(t *testing.T) {
	notebooks, words := rfFixture()
	families := buildRootFamilies(notebooks, words)
	byCanon := make(map[string]RootFamily)
	for _, f := range families {
		byCanon[f.Key.Canonical()] = f
	}

	for seed := int64(1); seed <= 50; seed++ {
		rounds := composeRootFamilySession(families, dueAll(families), rand.New(rand.NewSource(seed)), 10)
		require.NotEmpty(t, rounds, "seed %d", seed)
		seen := make(map[string]bool)
		for _, r := range rounds {
			assert.GreaterOrEqual(t, len(r.Families), 1)
			assert.LessOrEqual(t, len(r.Families), 3)
			inRound := make(map[string]bool)
			for _, k := range r.Families {
				assert.False(t, seen[k.Canonical()], "a family appears in one round per session")
				seen[k.Canonical()] = true
				inRound[k.Canonical()] = true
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
		assert.False(t, seen["nb|zundrare|latin|"], "a one-word family is never quizzed")
	}
}

func TestComposeRootFamilySession_CompanionPreference(t *testing.T) {
	notebooks, words := rfFixture()
	families := buildRootFamilies(notebooks, words)
	only := func(origins ...string) map[string]bool {
		due := make(map[string]bool)
		for _, o := range origins {
			due[familyByOrigin(t, families, o).Key.Canonical()] = true
		}
		return due
	}
	origins := func(r RootFamilyRound) []string {
		var out []string
		for _, k := range r.Families {
			out = append(out, k.Origin)
		}
		return out
	}

	t.Run("same section first", func(t *testing.T) {
		for seed := int64(1); seed <= 20; seed++ {
			rounds := composeRootFamilySession(families, only("plimtor"), rand.New(rand.NewSource(seed)), 10)
			require.Len(t, rounds, 1)
			got := origins(rounds[0])
			require.GreaterOrEqual(t, len(got), 2)
			assert.Equal(t, "plimtor", got[0])
			assert.Equal(t, "skarvus", got[1], "the synonym root of the same unit is the first companion")
		}
	})

	t.Run("look-alike spellings next", func(t *testing.T) {
		nbs := []rootFamilyOrigins{{notebookID: "nb", origins: []notebook.EtymologyOrigin{
			rfOrigin("glorbare", "root", "Latin", "to shine", "UNIT ONE", "glorb"),
			rfOrigin("plimtor", "root", "Greek", "to fear", "UNIT TWO", "plimt"),
			rfOrigin("glorbus", "root", "Latin", "round", "UNIT THREE", "glorbo"),
		}}}
		fams := buildRootFamilies(nbs, []rootFamilyWord{
			rfWord("nb", "glorbify", "glorbare"), rfWord("nb", "glorpish", "glorbare"),
			rfWord("nb", "plimtic", "plimtor"), rfWord("nb", "plimtomania", "plimtor"),
			rfWord("nb", "glorboid", "glorbus"), rfWord("nb", "glorbular", "glorbus"),
		})
		rounds := composeRootFamilySession(fams, map[string]bool{fams[0].Key.Canonical(): true}, rand.New(rand.NewSource(3)), 10)
		require.Len(t, rounds, 1)
		assert.Equal(t, []string{"glorbare", "glorbus"}, origins(rounds[0]),
			"a not-due family with a look-alike spelling joins; an unrelated not-due one doesn't")

		// Without a same-section or look-alike family, another due family
		// is the companion.
		rounds = composeRootFamilySession(fams[:2], dueAll(fams[:2]), rand.New(rand.NewSource(3)), 10)
		require.Len(t, rounds, 1)
		assert.ElementsMatch(t, []string{"glorbare", "plimtor"}, origins(rounds[0]))
	})

	t.Run("max rounds", func(t *testing.T) {
		rounds := composeRootFamilySession(families, dueAll(families), rand.New(rand.NewSource(1)), 1)
		assert.Len(t, rounds, 1)
	})

	t.Run("single family without look-alikes is skipped", func(t *testing.T) {
		nbs := []rootFamilyOrigins{{notebookID: "nb", origins: []notebook.EtymologyOrigin{rfOrigin("vexanare", "root", "Latin", "to carry", "U", "vexan")}}}
		fams := buildRootFamilies(nbs, []rootFamilyWord{rfWord("nb", "vexanate", "vexanare"), rfWord("nb", "vexantry", "vexanare")})
		assert.Empty(t, composeRootFamilySession(fams, dueAll(fams), rand.New(rand.NewSource(1)), 10))

		nbs[0].origins[0].LookAlikes = []notebook.LookAlike{{Word: "vexanthe"}}
		fams = buildRootFamilies(nbs, []rootFamilyWord{rfWord("nb", "vexanate", "vexanare"), rfWord("nb", "vexantry", "vexanare")})
		rounds := composeRootFamilySession(fams, dueAll(fams), rand.New(rand.NewSource(1)), 10)
		require.Len(t, rounds, 1)
		assert.ElementsMatch(t, []string{"vexanate", "vexantry", "vexanthe"}, rounds[0].Words)
		assert.True(t, rounds[0].HasLookAlikes)
	})

	t.Run("deterministic with a seeded rng", func(t *testing.T) {
		a := composeRootFamilySession(families, dueAll(families), rand.New(rand.NewSource(7)), 10)
		b := composeRootFamilySession(families, dueAll(families), rand.New(rand.NewSource(7)), 10)
		assert.Equal(t, a, b)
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
