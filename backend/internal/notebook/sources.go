package notebook

import (
	"fmt"
	"net/url"
	"path"
	"strings"
)

// NotebookSource is one source a family's index.yml declares under
// `sources:`: where some of the notebook's content came from and under which
// license. Only ID and Name are required. Link is an optional per-item URL
// template whose `{ref}` is replaced by the URL-encoded ref of a content
// reference ("<id>:<ref>").
type NotebookSource struct {
	ID         string `yaml:"id"`
	Name       string `yaml:"name"`
	URL        string `yaml:"url,omitempty"`
	Link       string `yaml:"link,omitempty"`
	License    string `yaml:"license,omitempty"`
	LicenseURL string `yaml:"license_url,omitempty"`
}

// Attribution is a content reference resolved against its family's declared
// sources: what the UI shows under an example or next to a field (see
// SourceResolver.Resolve).
type Attribution struct {
	SourceID   string
	Name       string
	License    string
	LicenseURL string
	Link       string
}

// NoteSourceFields are the keys a note's `sources:` map may use.
var NoteSourceFields = []string{"meaning", "definition", "origin", "note", "pronunciation", "synonyms", "antonyms"}

// OriginSourceFields are the keys an etymology origin's `sources:` map may use.
var OriginSourceFields = []string{"meaning", "note"}

// splitSourceRef splits a content reference into its source id and the
// opaque ref after the first ':' (which may itself contain ':' or spaces).
func splitSourceRef(ref string) (id, item string, hasItem bool) {
	id, item, hasItem = strings.Cut(ref, ":")
	return strings.TrimSpace(id), item, hasItem
}

// SourceResolver resolves content references against the sources a notebook
// declares. It holds the declarations of one or more of the notebook's
// families, tried in order; each family's own references are validated against
// that family alone (see CheckSources). The zero value resolves nothing.
type SourceResolver struct {
	families [][]NotebookSource
}

// NewSourceResolver returns a resolver over the given families' declarations,
// tried in order.
func NewSourceResolver(families ...[]NotebookSource) SourceResolver {
	return SourceResolver{families: families}
}

// Resolve returns the attribution of ref, or nil when ref is empty (the
// author's own writing) or names no declared source. The link is the source's
// link template with {ref} replaced by the URL-encoded ref, or the source's
// URL when ref has no ":<ref>" part or the source has no template.
func (r SourceResolver) Resolve(ref string) *Attribution {
	if strings.TrimSpace(ref) == "" {
		return nil
	}
	id, item, hasItem := splitSourceRef(ref)
	for _, sources := range r.families {
		for _, s := range sources {
			if s.ID != id {
				continue
			}
			a := Attribution{SourceID: s.ID, Name: s.Name, License: s.License, LicenseURL: s.LicenseURL, Link: s.URL}
			if hasItem && item != "" && s.Link != "" {
				a.Link = strings.ReplaceAll(s.Link, "{ref}", escapeSourceRef(item))
			}
			return &a
		}
	}
	return nil
}

// ResolveFields resolves a `sources:` map (field → reference); nil when no
// field resolves.
func (r SourceResolver) ResolveFields(refs map[string]string) map[string]Attribution {
	var out map[string]Attribution
	for field, ref := range refs {
		a := r.Resolve(ref)
		if a == nil {
			continue
		}
		if out == nil {
			out = make(map[string]Attribution, len(refs))
		}
		out[field] = *a
	}
	return out
}

// escapeSourceRef URL-encodes a ref as a path: spaces and reserved characters
// such as '?' and '#' are escaped, while '/' and ':' are kept so a ref like
// "author/title" or "Appendix:Colors" still names its page.
func escapeSourceRef(item string) string {
	return (&url.URL{Path: item}).EscapedPath()
}

// forEachFamilyItem calls the given functions for every note, origin and
// legacy etymology definition of a family, with the path of its file.
func forEachFamilyItem(fc *FamilyContent, note func(file string, n *Note), origin func(file string, o *EtymologyOrigin), legacyDef func(file string, d *EtymologyDefinitionEntry)) {
	for fi := range fc.Files {
		f := &fc.Files[fi]
		p := path.Clean(f.Path)
		for i := range f.Stories {
			for j := range f.Stories[i].Scenes {
				for k := range f.Stories[i].Scenes[j].Definitions {
					note(p, &f.Stories[i].Scenes[j].Definitions[k])
				}
			}
		}
		for i := range f.Flashcards {
			for j := range f.Flashcards[i].Cards {
				note(p, &f.Flashcards[i].Cards[j])
			}
		}
		for i := range f.Definitions {
			for j := range f.Definitions[i].Scenes {
				for k := range f.Definitions[i].Scenes[j].Expressions {
					note(p, &f.Definitions[i].Scenes[j].Expressions[k])
				}
			}
		}
		for i := range f.Etymology {
			for j := range f.Etymology[i].Scenes {
				for k := range f.Etymology[i].Scenes[j].Origins {
					origin(p, &f.Etymology[i].Scenes[j].Origins[k])
				}
			}
		}
		if l := f.EtymologyLegacy; l != nil {
			for i := range l.Origins {
				origin(p, &l.Origins[i])
			}
			for i := range l.Definitions {
				legacyDef(p, &l.Definitions[i])
			}
		}
	}
}

// SourceIssue is a problem with a family's sources or a content reference.
// Warning issues don't stop a push; the others do.
type SourceIssue struct {
	Warning bool
	Message string
}

// CheckSources validates the sources of every family of nc: each family's
// declarations, and every content reference against the sources that same
// family declares. Errors: a reference to an undeclared source, a `sources:`
// key outside the allowed list, a source declared twice or without an id or
// name. Warnings: a declared source nothing references, and a reference with
// a ":<ref>" part to a source without a link template.
//
// It also warns about a word that is in both the flashcards and the
// definitions family: the flashcard is the word, so the definitions entry —
// and any attribution on it — is ignored (see Reader.withoutFlashcardWords).
func CheckSources(nc NotebookContent) []SourceIssue {
	var issues []SourceIssue
	for fi := range nc.Families {
		issues = append(issues, checkFamilySources(&nc.Families[fi])...)
	}
	return append(issues, checkFlashcardDuplicates(nc)...)
}

func checkFlashcardDuplicates(nc NotebookContent) []SourceIssue {
	cards, defs := nc.Family(FamilyFlashcards), nc.Family(FamilyDefinitions)
	if cards == nil || defs == nil {
		return nil
	}
	taken := make(map[string]bool)
	forEachFamilyItem(cards, func(_ string, n *Note) {
		taken[strings.ToLower(strings.TrimSpace(n.Expression))] = true
	}, func(string, *EtymologyOrigin) {}, func(string, *EtymologyDefinitionEntry) {})
	var issues []SourceIssue
	forEachFamilyItem(defs, func(file string, n *Note) {
		if taken[strings.ToLower(strings.TrimSpace(n.Expression))] {
			issues = append(issues, SourceIssue{Warning: true, Message: fmt.Sprintf(
				"%s/%s: expression %q is also a card in %s/; the card is the word and this entry is ignored",
				FamilyDefinitions, file, n.Expression, FamilyFlashcards)})
		}
	}, func(string, *EtymologyOrigin) {}, func(string, *EtymologyDefinitionEntry) {})
	return issues
}

func checkFamilySources(fc *FamilyContent) []SourceIssue {
	var issues []SourceIssue
	errorf := func(format string, args ...any) {
		issues = append(issues, SourceIssue{Message: fmt.Sprintf(format, args...)})
	}
	warnf := func(format string, args ...any) {
		issues = append(issues, SourceIssue{Warning: true, Message: fmt.Sprintf(format, args...)})
	}
	index := fc.Family + "/index.yml"

	declared := make(map[string]NotebookSource, len(fc.Sources))
	for i, s := range fc.Sources {
		switch {
		case strings.TrimSpace(s.ID) == "":
			errorf("%s: source #%d has no id", index, i+1)
			continue
		case strings.TrimSpace(s.Name) == "":
			errorf("%s: source %q has no name", index, s.ID)
		}
		if _, dup := declared[s.ID]; dup {
			errorf("%s: source %q is declared twice", index, s.ID)
			continue
		}
		declared[s.ID] = s
	}

	used := make(map[string]bool)
	checkRef := func(file, item, ref string) {
		if strings.TrimSpace(ref) == "" {
			return
		}
		id, ref2, hasItem := splitSourceRef(ref)
		s, ok := declared[id]
		if !ok {
			errorf("%s/%s: %s: source %q refers to %q, which %s does not declare under sources:", fc.Family, file, item, ref, id, index)
			return
		}
		used[id] = true
		if hasItem && ref2 != "" && s.Link == "" {
			warnf("%s/%s: %s: source %q has a ref, but source %q has no link template to turn it into a link", fc.Family, file, item, ref, id)
		}
	}
	checkFields := func(file, item string, refs map[string]string, allowed []string) {
		for _, field := range sortedKeys(refs) {
			if !containsString(allowed, field) {
				errorf("%s/%s: %s: sources: key %q is not allowed (use one of %s)", fc.Family, file, item, field, strings.Join(allowed, ", "))
				continue
			}
			checkRef(file, fmt.Sprintf("%s (%s)", item, field), refs[field])
		}
	}
	checkExamples := func(file, item string, examples Examples) {
		for i, ex := range examples {
			checkRef(file, fmt.Sprintf("%s (example %d)", item, i+1), ex.Source)
		}
	}
	forEachFamilyItem(fc, func(file string, n *Note) {
		item := fmt.Sprintf("expression %q", noteName(*n))
		checkFields(file, item, n.Sources, NoteSourceFields)
		checkExamples(file, item, n.Examples)
	}, func(file string, o *EtymologyOrigin) {
		checkFields(file, fmt.Sprintf("origin %q", o.Origin), o.Sources, OriginSourceFields)
	}, func(file string, d *EtymologyDefinitionEntry) {
		item := fmt.Sprintf("expression %q", d.GetExpression())
		checkFields(file, item, d.Sources, NoteSourceFields)
		checkExamples(file, item, d.Examples)
	})

	for _, s := range fc.Sources {
		if s.ID != "" && !used[s.ID] {
			warnf("%s: source %q is declared but nothing refers to it", index, s.ID)
		}
	}
	return issues
}

func noteName(n Note) string {
	if n.Expression != "" {
		return n.Expression
	}
	return n.Definition
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// CheckBundleSources parses a notebook bundle without failing on its sources
// and returns CheckSources' issues, for `langner validate`. The error is a
// parse failure unrelated to sources.
func CheckBundleSources(id string, files []NotebookFile) ([]SourceIssue, error) {
	content, err := parseBundleFiles(id, files)
	if err != nil {
		return nil, err
	}
	return CheckSources(content), nil
}

// sourceErrors returns CheckSources' errors as one error, or nil.
func sourceErrors(nc NotebookContent) error {
	var msgs []string
	for _, issue := range CheckSources(nc) {
		if !issue.Warning {
			msgs = append(msgs, issue.Message)
		}
	}
	if len(msgs) == 0 {
		return nil
	}
	return fmt.Errorf("invalid sources:\n  %s", strings.Join(msgs, "\n  "))
}
