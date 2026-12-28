package notebook

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const sourcedFlashcardIndex = `id: open-idioms
kind: Flashcard
name: "Everyday idioms"
license: "CC BY-SA 4.0"
license_url: "https://creativecommons.org/licenses/by-sa/4.0/"
sources:
  - id: alpha
    name: Alpha Dictionary
    url: "https://alpha.example/"
    link: "https://alpha.example/wiki/{ref}"
    license: "CC BY-SA 4.0"
    license_url: "https://creativecommons.org/licenses/by-sa/4.0/"
  - id: beta
    name: Beta Sentences
    url: "https://beta.example/"
    license: "CC BY 2.0 FR"
notebooks:
  - ./cards.yml
`

const sourcedFlashcardCards = `- title: Kitchen idioms
  date: 2025-01-01T00:00:00Z
  cards:
    - expression: keep the kettle warm
      id: keep-the-kettle-warm
      meaning: To stay ready for something that may happen soon.
      origin: From keeping water near the boil so tea can be made at once.
      sources:
        meaning: "alpha:keep the kettle warm"
        origin: alpha
      examples:
        - text: We kept the kettle warm all week in case the offer came through.
          highlight: kept the kettle warm
          source: beta
        - Mira keeps the kettle warm for her brother's visits.
`

func sourcedFlashcardBundle(index, cards string) []NotebookFile {
	return []NotebookFile{
		{Family: FamilyFlashcards, Path: "index.yml", Content: []byte(index)},
		{Family: FamilyFlashcards, Path: "cards.yml", Content: []byte(cards)},
	}
}

// An example with a source, a plain-string example and a note's sources map
// all parse, and serialising gives back the same YAML.
func TestNote_Sources_YAMLRoundTrip(t *testing.T) {
	var decks []FlashcardNotebook
	require.NoError(t, yaml.Unmarshal([]byte(sourcedFlashcardCards), &decks))
	card := decks[0].Cards[0]
	assert.Equal(t, map[string]string{"meaning": "alpha:keep the kettle warm", "origin": "alpha"}, card.Sources)
	assert.Equal(t, Examples{
		{Text: "We kept the kettle warm all week in case the offer came through.", Highlight: "kept the kettle warm", Source: "beta"},
		{Text: "Mira keeps the kettle warm for her brother's visits."},
	}, card.Examples)

	out, err := yaml.Marshal(decks)
	require.NoError(t, err)
	assert.Contains(t, string(out), "- Mira keeps the kettle warm for her brother's visits.", "an example without highlight or source stays a scalar")
	assert.Contains(t, string(out), "source: beta")
	var back []FlashcardNotebook
	require.NoError(t, yaml.Unmarshal(out, &back))
	assert.Equal(t, decks, back)
	again, err := yaml.Marshal(back)
	require.NoError(t, err)
	assert.Equal(t, string(out), string(again))

	// A source-only example (no highlight) serialises as a mapping too.
	ex, err := yaml.Marshal(Example{Text: "A sentence.", Source: "beta"})
	require.NoError(t, err)
	assert.Equal(t, "text: A sentence.\nsource: beta\n", string(ex))
}

// The index's license and sources, example sources and field sources survive
// ParseBundle → Bundle → ParseBundle.
func TestParseBundle_SourcesRoundTrip(t *testing.T) {
	nc, err := ParseBundle("open-idioms", sourcedFlashcardBundle(sourcedFlashcardIndex, sourcedFlashcardCards))
	require.NoError(t, err)
	fc := nc.Family(FamilyFlashcards)
	require.NotNil(t, fc)
	assert.Equal(t, "CC BY-SA 4.0", fc.License)
	assert.Equal(t, "https://creativecommons.org/licenses/by-sa/4.0/", fc.LicenseURL)
	require.Len(t, fc.Sources, 2)
	assert.Equal(t, NotebookSource{ID: "beta", Name: "Beta Sentences", URL: "https://beta.example/", License: "CC BY 2.0 FR"}, fc.Sources[1])

	files, err := nc.Bundle()
	require.NoError(t, err)
	back, err := ParseBundle("open-idioms", files)
	require.NoError(t, err)
	assert.Equal(t, nc, back)
	again, err := back.Bundle()
	require.NoError(t, err)
	assert.Equal(t, files, again)
	assert.Contains(t, string(files[0].Content), "license: CC BY-SA 4.0")

	// A notebook without sources renders its index exactly as before.
	plain, err := ParseBundle("plain", sourcedFlashcardBundle("id: plain\nname: Plain\nnotebooks:\n  - ./cards.yml\n",
		"- title: t\n  date: 2025-01-01T00:00:00Z\n  cards:\n    - expression: break the ice\n      meaning: to start a conversation\n"))
	require.NoError(t, err)
	plainFiles, err := plain.Bundle()
	require.NoError(t, err)
	assert.Equal(t, "id: plain\nkind: \"\"\nname: Plain\nnotebooks:\n    - ./cards.yml\n", string(plainFiles[0].Content))
}

func TestCheckSources(t *testing.T) {
	tests := []struct {
		name         string
		index        string
		cards        string
		wantErrors   []string
		wantWarnings []string
	}{
		{
			name:  "every reference resolves",
			index: sourcedFlashcardIndex,
			cards: sourcedFlashcardCards,
		},
		{
			name:  "undeclared source names the file, expression and ref",
			index: sourcedFlashcardIndex,
			cards: strings.Replace(sourcedFlashcardCards, "source: beta", "source: \"gamma:42\"", 1),
			wantErrors: []string{
				`flashcards/cards.yml: expression "keep the kettle warm" (example 1): source "gamma:42" refers to "gamma", which flashcards/index.yml does not declare under sources:`,
			},
			wantWarnings: []string{`flashcards/index.yml: source "beta" is declared but nothing refers to it`},
		},
		{
			name:  "a sources key outside the allowed list",
			index: sourcedFlashcardIndex,
			cards: strings.Replace(sourcedFlashcardCards, "origin: alpha", "memo: alpha", 1),
			wantErrors: []string{
				`flashcards/cards.yml: expression "keep the kettle warm": sources: key "memo" is not allowed (use one of meaning, definition, origin, note, pronunciation, synonyms, antonyms)`,
			},
		},
		{
			name:  "a source declared twice or without id or name",
			index: strings.Replace(sourcedFlashcardIndex, "notebooks:", "  - id: alpha\n    name: Again\n  - name: Nameless id\n  - id: delta\nnotebooks:", 1),
			cards: sourcedFlashcardCards,
			wantErrors: []string{
				`flashcards/index.yml: source "alpha" is declared twice`,
				`flashcards/index.yml: source #4 has no id`,
				`flashcards/index.yml: source "delta" has no name`,
			},
			wantWarnings: []string{`flashcards/index.yml: source "delta" is declared but nothing refers to it`},
		},
		{
			name:  "a ref to a source without a link template",
			index: sourcedFlashcardIndex,
			cards: strings.Replace(sourcedFlashcardCards, "source: beta", "source: \"beta:99999999\"", 1),
			wantWarnings: []string{
				`flashcards/cards.yml: expression "keep the kettle warm" (example 1): source "beta:99999999" has a ref, but source "beta" has no link template to turn it into a link`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nc, err := parseBundleFiles("open-idioms", sourcedFlashcardBundle(tt.index, tt.cards))
			require.NoError(t, err)
			var gotErrors, gotWarnings []string
			for _, issue := range CheckSources(nc) {
				if issue.Warning {
					gotWarnings = append(gotWarnings, issue.Message)
				} else {
					gotErrors = append(gotErrors, issue.Message)
				}
			}
			assert.ElementsMatch(t, tt.wantErrors, gotErrors)
			assert.ElementsMatch(t, tt.wantWarnings, gotWarnings)

			_, err = ParseBundle("open-idioms", sourcedFlashcardBundle(tt.index, tt.cards))
			if len(tt.wantErrors) == 0 {
				assert.NoError(t, err, "warnings don't stop a push")
				return
			}
			require.Error(t, err)
			for _, want := range tt.wantErrors {
				assert.Contains(t, err.Error(), want)
			}
		})
	}
}

func TestSourceResolver_Resolve(t *testing.T) {
	r := NewSourceResolver([]NotebookSource{
		{ID: "alpha", Name: "Alpha", URL: "https://alpha.example/", Link: "https://alpha.example/wiki/{ref}", License: "CC BY-SA 4.0"},
		{ID: "beta", Name: "Beta", URL: "https://beta.example/", License: "CC BY 2.0 FR"},
	})
	tests := []struct {
		name string
		ref  string
		want *Attribution
	}{
		{name: "no reference is the author's own", ref: "", want: nil},
		{name: "undeclared source", ref: "gamma:1", want: nil},
		{
			name: "ref with spaces and further colons is URL-encoded into the template",
			ref:  "alpha:Appendix:keep the kettle warm?",
			want: &Attribution{SourceID: "alpha", Name: "Alpha", License: "CC BY-SA 4.0",
				Link: "https://alpha.example/wiki/Appendix:keep%20the%20kettle%20warm%3F"},
		},
		{
			name: "no ref falls back to the source url",
			ref:  "alpha",
			want: &Attribution{SourceID: "alpha", Name: "Alpha", License: "CC BY-SA 4.0", Link: "https://alpha.example/"},
		},
		{
			name: "a source without a link template falls back to its url",
			ref:  "beta:99999999",
			want: &Attribution{SourceID: "beta", Name: "Beta", License: "CC BY 2.0 FR", Link: "https://beta.example/"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, r.Resolve(tt.ref))
		})
	}
	assert.Equal(t, map[string]Attribution{
		"meaning": {SourceID: "beta", Name: "Beta", License: "CC BY 2.0 FR", Link: "https://beta.example/"},
	}, r.ResolveFields(map[string]string{"meaning": "beta", "origin": "gamma"}))
	assert.Nil(t, SourceResolver{}.ResolveFields(map[string]string{"meaning": "beta"}))
}

// In a composite notebook each family's references resolve against that
// family's own sources only.
func TestParseBundle_CompositeSourcesAreFamilyScoped(t *testing.T) {
	definitionsIndex := "id: open-words\nsources:\n  - id: beta\n    name: Beta Sentences\nnotebooks:\n  - ./definitions.yml\n"
	definitions := `- metadata:
    title: Unit 1
  scenes:
    - metadata:
        title: Kitchen
      expressions:
        - expression: keep the kettle warm
          meaning: To stay ready.
          sources:
            meaning: REF
`
	files := func(ref string) []NotebookFile {
		return append(sourcedFlashcardBundle(sourcedFlashcardIndex, sourcedFlashcardCards),
			NotebookFile{Family: FamilyDefinitions, Path: "index.yml", Content: []byte(definitionsIndex)},
			NotebookFile{Family: FamilyDefinitions, Path: "definitions.yml", Content: []byte(strings.Replace(definitions, "REF", ref, 1))},
		)
	}

	_, err := ParseBundle("open-words", files("alpha"))
	require.Error(t, err, "alpha is declared by the flashcards family, not by definitions")
	assert.Contains(t, err.Error(), `definitions/definitions.yml: expression "keep the kettle warm" (meaning): source "alpha" refers to "alpha", which definitions/index.yml does not declare`)

	nc, err := ParseBundle("open-words", files("beta"))
	require.NoError(t, err)
	reader, err := NewContentReader(context.Background(), NewMemoryContent([]NotebookContent{nc}), nil)
	require.NoError(t, err)

	assert.Equal(t, "Beta Sentences", reader.SourceResolver("open-words", FamilyDefinitions).Resolve("beta").Name)
	assert.Nil(t, reader.SourceResolver("open-words", FamilyDefinitions).Resolve("alpha:x"))
	assert.Equal(t, "Beta Sentences", reader.SourceResolver("open-words", FamilyFlashcards).Resolve("beta").Name,
		"the flashcards family declares its own beta")
	assert.Nil(t, reader.SourceResolver("missing").Resolve("beta"))

	license := reader.NotebookLicense("open-words", FamilyDefinitions)
	assert.Equal(t, "CC BY-SA 4.0", license.License, "the first license declared")
	var names []string
	for _, s := range license.Sources {
		names = append(names, s.Name)
	}
	assert.Equal(t, []string{"Beta Sentences", "Alpha Dictionary", "Beta Sentences"}, names,
		"the definitions family first, then the others; the two different beta sources are both listed")
}

// A word in both the flashcards and the definitions family of a composite
// notebook is the flashcard: the reader drops the definitions entry (one word,
// one learning history) and validation warns about it. Other definitions
// words stay.
func TestComposite_FlashcardWinsOverDefinitionsDuplicate(t *testing.T) {
	definitionsIndex := "id: open-words\nnotebooks:\n  - ./definitions.yml\n"
	definitions := `- metadata:
    title: Unit 1
  scenes:
    - metadata:
        title: Kitchen
      expressions:
        - expression: Keep the kettle warm
          meaning: To keep tea water hot.
        - expression: lose one's temper
          meaning: To become angry.
`
	files := append(sourcedFlashcardBundle(sourcedFlashcardIndex, sourcedFlashcardCards),
		NotebookFile{Family: FamilyDefinitions, Path: "index.yml", Content: []byte(definitionsIndex)},
		NotebookFile{Family: FamilyDefinitions, Path: "definitions.yml", Content: []byte(definitions)},
	)
	nc, err := ParseBundle("open-words", files)
	require.NoError(t, err, "a duplicate is a warning, not an error")

	var warnings []string
	for _, issue := range CheckSources(nc) {
		if issue.Warning {
			warnings = append(warnings, issue.Message)
		}
	}
	assert.Contains(t, warnings, `definitions/definitions.yml: expression "Keep the kettle warm" is also a card in flashcards/; the card is the word and this entry is ignored`)

	reader, err := NewContentReader(context.Background(), NewMemoryContent([]NotebookContent{nc}), nil)
	require.NoError(t, err)
	books, ok := reader.GetDefinitionsBook("open-words")
	require.True(t, ok)
	var kept []string
	for _, b := range books {
		for _, s := range b.Scenes {
			for _, n := range s.Expressions {
				kept = append(kept, n.Expression)
			}
		}
	}
	assert.Equal(t, []string{"lose one's temper"}, kept)
}
