package notebook_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/notebook"
)

const diffOrigins = `- event: "UNIT ONE"
  scenes:
    - scene: "first roots"
      origins:
        - origin: glorbare
          language: Latin
          meaning: "to shine dimly"
          note: "look for glorb"
        - origin: vexare
          language: Latin
          meaning: "to trouble"
        - origin: vexare
          language: Latin
          sense: shake
          meaning: "to shake"
`

const diffDefinitions = `- metadata:
    title: "UNIT ONE"
  scenes:
    - metadata:
        index: 0
      expressions:
        - expression: glorbid
          meaning: "dimly shining"
          examples:
            - "The glorbid lamp barely lit the hall."
        - expression: vexatory
          meaning: "troubling"
`

const diffStory = `- event: "Episode 1"
  date: 2025-01-01T00:00:00Z
  scenes:
    - scene: "At the cafe"
      conversations:
        - speaker: A
          quote: "Let's break the ice."
      definitions:
        - expression: break the ice
          meaning: "to start a conversation"
`

const diffCards = `- title: "Idioms"
  date: 2025-01-01T00:00:00Z
  cards:
    - expression: piece of cake
      meaning: "something easy"
`

const diffGrammar = `- metadata:
    title: "Episode 1"
  scenes:
    - metadata:
        index: 0
      corrections:
        - incorrect: "I goed home"
          correct: "I went home"
`

func diffBundle(t *testing.T, family string, files map[string]string) notebook.NotebookContent {
	t.Helper()
	nbFiles := []notebook.NotebookFile{{Family: family, Path: "index.yml", Content: []byte("id: nb_diff\nname: Diff\nnotebooks:\n  - ./a.yml\n")}}
	for p, content := range files {
		nbFiles = append(nbFiles, notebook.NotebookFile{Family: family, Path: p, Content: []byte(content)})
	}
	content, err := notebook.ParseBundle("nb_diff", nbFiles)
	require.NoError(t, err)
	return content
}

func TestDiffContent(t *testing.T) {
	replace := func(s, old, new string) string {
		t.Helper()
		require.Contains(t, s, old)
		return strings.Replace(s, old, new, 1)
	}
	tests := []struct {
		name   string
		family string
		before string
		after  string
		want   []notebook.ContentChange
	}{
		{
			name:   "identical content has no changes",
			family: notebook.FamilyEtymology,
			before: diffOrigins,
			after:  diffOrigins,
		},
		{
			name:   "new notebook reports every file and item as added",
			family: notebook.FamilyEtymology,
			after:  diffOrigins,
			want: []notebook.ContentChange{
				{Kind: notebook.DiffKindFiles, Added: []string{"etymology/index.yml", "etymology/a.yml"}},
				{Kind: notebook.DiffKindOrigins, Added: []string{"glorbare", "vexare", "vexare (shake)"}},
			},
		},
		{
			name:   "an origin's note changes",
			family: notebook.FamilyEtymology,
			before: diffOrigins,
			after:  replace(diffOrigins, `note: "look for glorb"`, `note: "look for glorb and glorp"`),
			want: []notebook.ContentChange{
				{Kind: notebook.DiffKindFiles, Changed: []string{"etymology/a.yml"}},
				{Kind: notebook.DiffKindOrigins, Changed: []string{"glorbare"}},
			},
		},
		{
			name:   "an origin is added and another removed",
			family: notebook.FamilyEtymology,
			before: diffOrigins,
			after: replace(diffOrigins, `        - origin: glorbare
          language: Latin
          meaning: "to shine dimly"
          note: "look for glorb"
`, `        - origin: plumere
          language: Latin
          meaning: "to float"
`),
			want: []notebook.ContentChange{
				{Kind: notebook.DiffKindFiles, Changed: []string{"etymology/a.yml"}},
				{Kind: notebook.DiffKindOrigins, Added: []string{"plumere"}, Removed: []string{"glorbare"}},
			},
		},
		{
			name:   "an origin is keyed by its sense too",
			family: notebook.FamilyEtymology,
			before: diffOrigins,
			after: replace(diffOrigins, `        - origin: vexare
          language: Latin
          meaning: "to trouble"
`, ""),
			want: []notebook.ContentChange{
				{Kind: notebook.DiffKindFiles, Changed: []string{"etymology/a.yml"}},
				{Kind: notebook.DiffKindOrigins, Removed: []string{"vexare"}},
			},
		},
		{
			name:   "a definition's example changes",
			family: notebook.FamilyDefinitions,
			before: diffDefinitions,
			after:  replace(diffDefinitions, "barely lit the hall", "barely lit the room"),
			want: []notebook.ContentChange{
				{Kind: notebook.DiffKindFiles, Changed: []string{"definitions/a.yml"}},
				{Kind: notebook.DiffKindDefinitions, Changed: []string{"glorbid"}},
			},
		},
		{
			name:   "a story line changes but its vocabulary does not",
			family: notebook.FamilyStories,
			before: diffStory,
			after:  replace(diffStory, "Let's break the ice.", "Shall we break the ice?"),
			want: []notebook.ContentChange{
				{Kind: notebook.DiffKindFiles, Changed: []string{"stories/a.yml"}},
				{Kind: notebook.DiffKindScenes, Changed: []string{"At the cafe"}},
			},
		},
		{
			name:   "a story word's meaning changes but its scene does not",
			family: notebook.FamilyStories,
			before: diffStory,
			after:  replace(diffStory, "to start a conversation", "to ease tension"),
			want: []notebook.ContentChange{
				{Kind: notebook.DiffKindFiles, Changed: []string{"stories/a.yml"}},
				{Kind: notebook.DiffKindVocabulary, Changed: []string{"break the ice"}},
			},
		},
		{
			name:   "a flashcard is added",
			family: notebook.FamilyFlashcards,
			before: diffCards,
			after: diffCards + `    - expression: under the weather
      meaning: "slightly ill"
`,
			want: []notebook.ContentChange{
				{Kind: notebook.DiffKindFiles, Changed: []string{"flashcards/a.yml"}},
				{Kind: notebook.DiffKindVocabulary, Added: []string{"under the weather"}},
			},
		},
		{
			name:   "a grammar correction's fix changes",
			family: notebook.FamilyGrammars,
			before: diffGrammar,
			after:  replace(diffGrammar, `correct: "I went home"`, `correct: "I went back home"`),
			want: []notebook.ContentChange{
				{Kind: notebook.DiffKindFiles, Changed: []string{"grammars/a.yml"}},
				{Kind: notebook.DiffKindCorrections, Changed: []string{"I goed home"}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stored := notebook.NotebookContent{ID: "nb_diff"}
			if tt.before != "" {
				stored = diffBundle(t, tt.family, map[string]string{"a.yml": tt.before})
			}
			pushed := diffBundle(t, tt.family, map[string]string{"a.yml": tt.after})
			got, err := notebook.DiffContent(stored, pushed)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// Every example notebook compared with itself has no changes, so a re-push of
// unchanged content never reports phantom changes.
func TestDiffContent_ExampleNotebooksMatchThemselves(t *testing.T) {
	contents, err := notebook.LoadDirectoryContent(exampleDirs(t))
	require.NoError(t, err)
	require.NotEmpty(t, contents)
	for _, c := range contents {
		got, err := notebook.DiffContent(c, c)
		require.NoError(t, err)
		assert.Empty(t, got, c.ID)
	}
}
