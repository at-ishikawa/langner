# Etymology Notebook Schema

Spec for files under `notebooks/etymology/<book>/sessionN.yml` (and the
example under `examples/etymology/common-roots/origins.yml`).

A session file may carry three sections: `origins:` (required), and the
optional `concepts:` and `relations:` blocks added in this PR. Each origin
may also carry an optional `forms:` list. A worked example using neutral,
non-proprietary Latin roots lives next to this file
(`examples/etymology/common-roots/origins.yml`).

## Top-level shape

```yaml
metadata:
  title: "Session N"

origins:
  - origin: ...
    language: ...
    meaning: ...
    type: prefix | suffix          # optional
    sense: ...                     # optional, see "Same-session multi-sense"
    forms: [...]                   # optional, see "Forms"
    english_forms: [...]           # optional, see "English forms"
    note: ...                      # optional, see "Origin note"
    look_alikes: [...]             # optional, see "Look-alikes"

concepts:                          # optional, see "Concepts"
  - key: ...
    meaning: ...
    note: ...                      # optional
    members: [...]

relations:                         # optional, see "Relations"
  - { type: ..., between: [A, B] } # undirected
  - { type: ..., from: A, to: B }  # directed
```

## Same-session multi-sense origins

Most origins have one sense per session and need no `sense:` field. The
field exists for the rare case where a session declares the same origin
twice with different meanings — e.g. Greek `pathos` is "feeling" in some
derivations (sympathy, empathy, apathy) and "disease, suffering" in others
(osteopath, psychopath). Each sense needs its own row so the right card
is shown for the right English derivation:

```yaml
origins:
  - origin: pathos
    language: Greek
    sense: feeling                # NEW
    meaning: "feeling"
  - origin: pathos
    language: Greek
    sense: disease                # NEW
    meaning: "disease, suffering"
```

Definitions then pin their `origin_parts` reference with the same `sense:`
token so each derived English word lines up with the right meaning:

```yaml
# osteopath uses the "disease" sense
- expression: osteopath
  origin_parts:
    - origin: osteon
      language: Greek
    - origin: pathos
      language: Greek
      sense: disease
```

A reference without `sense:` against a multi-sense origin still resolves
(picks the first declared sense) and emits a validator warning prompting
you to pin it. The DB unique key is
`(notebook_id, session_title, sense, origin, language)`, so single-sense
origins keep `sense=""` and their DB rows are unchanged from before.

## Forms

A list of inflectional / morphological variants of an origin (Latin
principal parts, French gender, Greek noun stems, German strong-verb
forms, …). Each form has at least a `form` string and a `role` string.
Role values are free strings — conventions are per-language and only need
to be consistent within a single origin's forms.

```yaml
- origin: dict
  language: Latin
  meaning: to say, to speak
  forms:
    - { form: dico,   role: present_active_indicative }
    - { form: dicere, role: present_active_infinitive }
    - { form: dictum, role: supine, note: "produces diction, dictionary" }
```

A definition that derives from one specific form can pin its origin
reference via `from_form`:

```yaml
# in a definitions notebook
- expression: dictionary
  origin_parts:
    - origin: dict
      language: Latin
      from_form: dictum   # must match one of forms[].form on the referenced origin
```

`from_form` is optional. When set, the validator checks that it matches
EITHER a source-language `forms[].form` OR one of the origin's
`english_forms` (see "English forms") declared on the referenced origin
within the same session. A derived word often surfaces its origin through
its English combining spelling (e.g. `deficient` surfaces `facere` via the
English form `fic`), so `english_forms` is a legitimate source of
`from_form` values.

## English forms

`english_forms` is an optional list of the English combining-form spellings
a Latin/Greek origin surfaces as inside English words. They are distinct
from `forms` (which holds the source-language inflectional variants, e.g.
the Latin principal parts) and are NOT aliases of the origin — they are
purely how the origin shows up in English derivations. Study context only;
never quizzed.

```yaml
- origin: facere
  language: Latin
  meaning: "to make, to do"
  forms:
    - { form: facio,  role: present_active_indicative }
    - { form: facere, role: present_active_infinitive }
    - { form: factum, role: supine }
  english_forms: [fac, fic, fect, fy]   # how it appears in English words
```

## Origin note

`note` (at the origin level) is an optional free-text pedagogical hint
about the origin — e.g. a reminder of which English spellings to watch for.
Study context only; never quizzed. (This is the origin-level counterpart of
the concept-level `note`.)

```yaml
- origin: facere
  language: Latin
  meaning: "to make, to do"
  note: "Be on the lookout for words with fic, fect, and fy."
```

## Look-alikes

`look_alikes` is an optional list of English words that LOOK like they
contain the origin but come from something unrelated. The Root Family quiz
mixes them into a round as decoys for its "Not related" group. `word` is
required; `note` (why the word is unrelated) is optional and shown in the
quiz feedback. A look-alike must not be one of the origin's own words (a
definition whose `origin_parts` reference the origin) — the quiz refuses to
start with an error code until it is removed. A notebook without
`look_alikes` still works; its rounds just have no decoys. See
`examples/etymology/root-families-demo/origins.yml`.

```yaml
- origin: glorbare
  type: root
  language: Latin
  meaning: "to shine"
  english_forms: [glorb, glorp]
  look_alikes:
    - { word: glorbin, note: "from an unrelated Old English word for a small cup" }
```

## Concepts

A concept is a named grouping of origins. Use it for synonym clusters
(members share a meaning across languages) or for thematic groupings
(members that belong together but have distinct meanings, e.g., kinship
roles). The semantic relation between two concepts (antonym, hypernym, …)
lives in the `relations:` block; concepts themselves carry no
inter-concept fields.

```yaml
concepts:
  - key: goodness                  # unique per book; see "Cross-session"
    meaning: good                  # human-readable gloss
    note: positive evaluative root # optional, free text
    members:
      - { origin: bene, language: Latin }
```

### Cross-session unification

`concept.key` is unique **per book**, not per session. If the same key
appears in multiple sessions of the same book, ingestion merges them —
the resulting book-level concept has the union of members across
sessions. The `meaning` and `note` fields must match exactly across all
declarations of the same key in the same book (the validator enforces).

Members of a concept must resolve to origins declared in the **same
session** as the concept block. To add a member from a different session,
re-declare the concept in that session.

## Relations

A typed edge between two concept keys in the same book. The `type` is a
free string; the conventional vocabulary (drawn from WordNet) includes
`antonym`, `synonym`, `hypernym`, `hyponym`, `holonym`, `meronym`,
`member_of`, `has_member`, `similar_to`, `causes`, `entails`,
`derivation`, `related_to`. Any new type is accepted.

```yaml
relations:
  - { type: antonym, between: [goodness, badness] }       # symmetric
  - { type: hyponym, from: writing, to: communication-acts } # directed
```

- `between: [A, B]` for symmetric types (antonym, synonym, similar_to).
  Ingestion materialises both directions as separate DB rows so reads
  don't need `UNION`.
- `from: A, to: B` for asymmetric types (hypernym, meronym, causes, …).
- Exactly one of the two forms must be present.
- Both endpoints must be concept keys defined somewhere in the same book.

## Validation summary

`langner validate` checks the above as warnings (not errors) so existing
notebooks that don't carry these fields continue to validate cleanly:

- Forms: `form` and `role` non-empty; no duplicate `(role, form)` on the
  same origin.
- Concepts: `key` and `meaning` non-empty; cross-session declarations of
  the same key agree on `meaning` and `note`; each member resolves to an
  origin in the same session.
- Relations: exactly one of `between` / `from`+`to`; endpoints resolve.
- `from_form`: matches a `forms[].form` OR an `english_forms` entry
  declared on the referenced origin in the same session.
