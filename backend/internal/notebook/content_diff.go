package notebook

import (
	"crypto/sha256"
	"fmt"
	"strconv"

	"gopkg.in/yaml.v3"
)

// Kinds of items a content diff reports, in the order DiffContent returns them.
const (
	DiffKindFiles       = "files"
	DiffKindDefinitions = "definitions"
	DiffKindVocabulary  = "vocabulary"
	DiffKindOrigins     = "origins"
	DiffKindScenes      = "scenes"
	DiffKindCorrections = "corrections"
)

// Kinds a push reports besides the content diff: families a push dropped on
// purpose (--replace-families), and word links of the notebook it removed
// because their word is no longer in the content.
const (
	DiffKindFamilies = "families"
	DiffKindLinks    = "links"
)

var diffKinds = []string{
	DiffKindFiles, DiffKindDefinitions, DiffKindVocabulary,
	DiffKindOrigins, DiffKindScenes, DiffKindCorrections,
}

// ContentChange lists the items of one kind that were added, changed or
// removed between two versions of a notebook's content. Each item is named by
// a short label (a file path, an expression, an origin, …).
type ContentChange struct {
	Kind    string
	Added   []string
	Changed []string
	Removed []string
}

// diffItem is one item of a notebook's content: key is its natural identity
// within its kind, label is how it is shown, and value is its YAML (so any
// field that differs makes the item changed).
type diffItem struct {
	key, label, value string
}

// diffItems collects the items of one notebook's content by kind.
type diffItems struct {
	byKind map[string][]diffItem
	seen   map[string]int
}

// add records an item. A key that repeats within its kind gets an occurrence
// suffix so both items keep an identity.
func (d *diffItems) add(kind, key, label string, value any) error {
	data, err := yaml.Marshal(value)
	if err != nil {
		return fmt.Errorf("marshal %s %q: %w", kind, label, err)
	}
	d.seen[kind+"\x00"+key]++
	if n := d.seen[kind+"\x00"+key]; n > 1 {
		key += "\x00#" + strconv.Itoa(n)
	}
	d.byKind[kind] = append(d.byKind[kind], diffItem{key: key, label: label, value: string(data)})
	return nil
}

// DiffContent compares a notebook's stored content with the content about to
// replace it. Files are compared by family + path and the hash of the YAML
// they render to; items by their natural identity:
//   - definitions: the definitions entry title, scene index and expression;
//   - vocabulary: the story scene (or flashcard deck) and expression;
//   - origins: (origin, language, sense);
//   - scenes: the story entry and scene title (its vocabulary is reported
//     under vocabulary);
//   - corrections: the grammar entry, scene index and the correction's id
//     (its incorrect text when it has none).
//
// An item is changed when any of its fields differs. Only kinds with at least
// one change are returned. Both sides are rendered the same way, so the stored
// content compared with itself has no changes.
func DiffContent(stored, pushed NotebookContent) ([]ContentChange, error) {
	before, err := collectDiffItems(stored)
	if err != nil {
		return nil, err
	}
	after, err := collectDiffItems(pushed)
	if err != nil {
		return nil, err
	}
	var changes []ContentChange
	for _, kind := range diffKinds {
		c := diffKind(kind, before.byKind[kind], after.byKind[kind])
		if len(c.Added)+len(c.Changed)+len(c.Removed) > 0 {
			changes = append(changes, c)
		}
	}
	return changes, nil
}

func diffKind(kind string, before, after []diffItem) ContentChange {
	c := ContentChange{Kind: kind}
	beforeByKey := make(map[string]diffItem, len(before))
	for _, it := range before {
		beforeByKey[it.key] = it
	}
	afterKeys := make(map[string]bool, len(after))
	for _, it := range after {
		afterKeys[it.key] = true
		old, ok := beforeByKey[it.key]
		if !ok {
			c.Added = append(c.Added, it.label)
			continue
		}
		if old.value != it.value {
			c.Changed = append(c.Changed, it.label)
		}
	}
	for _, it := range before {
		if !afterKeys[it.key] {
			c.Removed = append(c.Removed, it.label)
		}
	}
	return c
}

func collectDiffItems(c NotebookContent) (diffItems, error) {
	d := diffItems{byKind: make(map[string][]diffItem), seen: make(map[string]int)}
	files, err := c.Bundle()
	if err != nil {
		return d, err
	}
	for _, f := range files {
		name := f.Family + "/" + f.Path
		sum := sha256.Sum256(f.Content)
		if err := d.add(DiffKindFiles, name, name, fmt.Sprintf("%x", sum)); err != nil {
			return d, err
		}
	}
	for _, fc := range c.Families {
		for _, f := range fc.Files {
			if err := d.addFile(f); err != nil {
				return d, err
			}
		}
	}
	return d, nil
}

func (d *diffItems) addFile(f ContentFile) error {
	for _, nb := range f.Stories {
		for _, scene := range nb.Scenes {
			sceneKey := nb.Event + "\x00" + scene.Title
			for _, n := range scene.Definitions {
				if err := d.add(DiffKindVocabulary, sceneKey+"\x00"+n.Expression, n.Expression, n); err != nil {
					return err
				}
			}
			label := scene.Title
			if label == "" {
				label = nb.Event
			}
			scene.Definitions = nil
			if err := d.add(DiffKindScenes, sceneKey, label, scene); err != nil {
				return err
			}
		}
	}
	for _, deck := range f.Flashcards {
		for _, n := range deck.Cards {
			if err := d.add(DiffKindVocabulary, deck.Title+"\x00"+n.Expression, n.Expression, n); err != nil {
				return err
			}
		}
	}
	for _, defs := range f.Definitions {
		entry := defs.Metadata.Title
		if entry == "" {
			entry = defs.Metadata.Notebook
		}
		for _, scene := range defs.Scenes {
			sceneKey := entry + "\x00" + strconv.Itoa(scene.Metadata.GetIndex())
			for _, n := range scene.Expressions {
				if err := d.add(DiffKindDefinitions, sceneKey+"\x00"+n.Expression, n.Expression, n); err != nil {
					return err
				}
			}
		}
	}
	for _, e := range f.Etymology {
		for _, scene := range e.Scenes {
			for _, o := range scene.Origins {
				if err := d.addOrigin(o); err != nil {
					return err
				}
			}
		}
	}
	if legacy := f.EtymologyLegacy; legacy != nil {
		for _, o := range legacy.Origins {
			if err := d.addOrigin(o); err != nil {
				return err
			}
		}
		for _, def := range legacy.Definitions {
			if err := d.add(DiffKindDefinitions, legacy.Metadata.Title+"\x00\x00"+def.Expression, def.Expression, def); err != nil {
				return err
			}
		}
	}
	for _, g := range f.Grammar {
		for _, scene := range g.Scenes {
			sceneKey := g.Metadata.Title + "\x00" + strconv.Itoa(scene.Metadata.GetIndex())
			for _, corr := range scene.Corrections {
				id := corr.ID
				if id == "" {
					id = corr.Incorrect
				}
				if err := d.add(DiffKindCorrections, sceneKey+"\x00"+id, corr.Incorrect, corr); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (d *diffItems) addOrigin(o EtymologyOrigin) error {
	label := o.Origin
	if o.Sense != "" {
		label += " (" + o.Sense + ")"
	}
	return d.add(DiffKindOrigins, o.Origin+"\x00"+o.Language+"\x00"+o.Sense, label, o)
}
