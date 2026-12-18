# E2E coverage matrix

This file is the authoritative record of what's covered by `.feature` scenarios.
Update it whenever you add a new route, a new user interaction, or a new
feature file. The route table is enforced by `scripts/check-feature-coverage.ts`
(Layer 2) and by `e2e/reporters/coverage-reporter.ts` (Layer 3, traces every
actual navigation).

## Routes × scenarios

| Route                               | Feature           | Scenario                                                |
| ----------------------------------- | ----------------- | ------------------------------------------------------- |
| `/`                                 | home-navigation   | Open the Learn hub from home                            |
| `/`                                 | home-navigation   | Open the Quiz hub from home                             |
| `/learn`                            | home-navigation   | Open the Learn hub from home                            |
| `/learn`                            | learn-vocabulary  | Open the Idioms flashcard notebook from the Learn hub   |
| `/learn`                            | learn-etymology   | Open the Word Roots etymology notebook                  |
| `/learn/[id]`                       | learn-vocabulary  | Open the Short Tales story reader                       |
| `/notebooks/[id]`                   | learn-vocabulary  | Open the Idioms flashcard notebook from the Learn hub   |
| `/notebooks/[id]`                   | learn-vocabulary  | Expand a flashcard word card to see its meaning         |
| `/notebooks/[id]`                   | learn-vocabulary  | Filter Idioms words by Misunderstood learning status    |
| `/notebooks/[id]`                   | learn-vocabulary  | Toggle a per-quiz-type skip on a word card              |
| `/notebooks/etymology/[id]`         | learn-etymology   | Open the Word Roots etymology notebook                  |
| `/notebooks/etymology/[id]`         | learn-etymology   | Open the mindmap for an origin                          |
| `/notebooks/etymology/[id]`         | quiz-root-family  | Resume an excluded root from its etymology notebook page |
| `/notebooks/etymology/[id]/mindmap` | learn-etymology   | Open the mindmap for an origin                          |
| `/quiz`                             | home-navigation   | Open the Quiz hub from home                             |
| `/quiz`                             | quiz-standard     | Finish a Standard quiz across two cards                 |
| `/quiz`                             | quiz-standard     | Skip a Standard quiz card with "Don't Know"             |
| `/quiz`                             | quiz-standard     | Override an answer on the BatchFeedback view            |
| `/quiz`                             | quiz-standard     | Override, exclude, then restart from the summary        |
| `/quiz`                             | quiz-standard     | Retry grading after a transient failure                 |
| `/quiz`                             | quiz-reverse      | Finish a Reverse quiz across two cards                  |
| `/quiz`                             | quiz-reverse      | Reverse quiz with the "List words missing context" filter |
| `/quiz`                             | quiz-freeform     | Submit one freeform answer and finish                   |
| `/quiz`                             | quiz-etymology    | Start the Etymology Origin quiz and see an origin prompt |
| `/quiz/vocabulary`                  | quiz-standard     | (all standard scenarios)                                |
| `/quiz/vocabulary`                  | quiz-reverse      | (all reverse scenarios)                                 |
| `/quiz/vocabulary`                  | quiz-combined     | A word due both ways is asked once, in Standard         |
| `/quiz/vocabulary`                  | quiz-combined     | One session asks both directions and labels each result |
| `/quiz`                             | quiz-sentence     | Write sentences with words learned in Word → Meaning, then relearn a miss |
| `/quiz/vocabulary`                  | quiz-sentence     | Write sentences with words learned in Word → Meaning, then relearn a miss |
| `/quiz/complete`                    | quiz-sentence     | Write sentences with words learned in Word → Meaning, then relearn a miss |
| `/quiz/relearn/session`             | quiz-sentence     | Write sentences with words learned in Word → Meaning, then relearn a miss |
| `/quiz/relearn/complete`            | quiz-sentence     | Write sentences with words learned in Word → Meaning, then relearn a miss |
| `/quiz/standard`                    | quiz-combined     | The old Standard, Reverse and Roots quiz URLs redirect  |
| `/quiz/reverse`                     | quiz-combined     | The old Standard, Reverse and Roots quiz URLs redirect  |
| `/quiz/freeform`                    | quiz-freeform     | Submit one freeform answer and finish                   |
| `/quiz/etymology-origin`            | quiz-etymology    | Start the Etymology Origin quiz and see an origin prompt |
| `/quiz/complete`                    | quiz-standard     | (all 5 standard scenarios reach it)                     |
| `/quiz/complete`                    | quiz-reverse      | (both reverse scenarios reach it)                       |
| `/quiz/complete`                    | quiz-freeform     | Submit one freeform answer and finish                   |
| `/quiz/complete`                    | quiz-etymology    | Finish the Etymology Origin quiz by skipping each origin |
| `/quiz`                             | quiz-root-family  | Sort a round of root families on a phone and see every family's words |
| `/quiz/vocabulary`                  | quiz-root-family  | Sort a round of root families on a phone and see every family's words |
| `/quiz/vocabulary`                  | quiz-root-family  | Play a root's pronunciation from the Roots feedback |
| `/quiz/complete`                    | quiz-root-family  | Sort a round of root families on a phone and see every family's words |
| `/quiz/root-family`                 | quiz-combined     | The old Standard, Reverse and Roots quiz URLs redirect  |
| `/quiz/relearn/session`             | relearn           | Relearn a word missed moments ago in a Standard quiz    |
| `/quiz/relearn/complete`            | relearn           | Relearn a word missed moments ago in a Standard quiz    |
| `/analytics`                        | analytics         | Open the Analytics Day List from home                   |
| `/analytics/[date]`                 | analytics         | Open a Day Detail page with seeded wrong words          |
| `/login`                            | login             | The login page offers Google sign-in                    |
| `/auth/callback`                    | login             | Sign in with Google from the login page                 |
| `/auth/device`                      | login             | Approve a CLI device login in the browser               |

## Interactions per page

These are the user-visible inputs and outputs that a scenario should exercise.
Tick the box when at least one scenario hits the interaction.

### `/login`, `/auth/callback`, `/auth/device` (sign-in)

Run against the e2e mock OAuth provider (`e2e/mock-oauth-server.mjs`) in place
of Google, with the API on a different host than the frontend (as in production).

- [x] Click "Sign in with Google" → OAuth round-trip → `/auth/callback` → signed in on `/`
- [x] `langner login` → enter the printed code on `/auth/device` → Approve → "Approved", CLI logged in

### `/` (home)

- [x] Click Learn link → navigate to `/learn`
- [x] Click Quiz link → navigate to `/quiz`

### `/learn`

- [x] See vocabulary notebook in Vocabulary tab (default)
- [x] Switch to Etymology tab
- [x] See etymology notebook in Etymology tab
- [x] Click a flashcard notebook → navigate to `/notebooks/[id]`
- [x] Click an etymology notebook → navigate to `/notebooks/etymology/[id]`

### `/learn/[id]` (story reader)

- [x] Navigate to a story notebook's reader
- [x] See the notebook heading (e.g. "Short Tales")
- [x] See prose / dialogue text from the seeded story

### `/notebooks/[id]` (flashcard or story-list view)

- [x] See notebook heading (e.g. "Idioms")
- [x] Click a story row → see its word cards (e.g. "Common Idioms" → cards)
- [x] See expression text on each word card ("break the ice", "lose one's temper")
- [x] Click a word card → see expanded card with example sentence
- [x] Filter words by learning status via the `<select>` dropdown
- [x] Toggle a per-quiz-type "Skip from quiz" checkbox (Standard / Reverse / Freeform / All)

### `/notebooks/etymology/[id]`

- [x] See literal "Etymology" page heading (the notebook name is shown in
      the breadcrumb, not in a heading)
- [x] See origin entries ("graph", "tele")
- [x] Click an origin card → URL gains `?origin=<name>` and the origin detail panel opens
- [x] Click "View Mindmap" → navigate to `/notebooks/etymology/[id]/mindmap`
- [x] "Excluded from the Roots quiz (N)" section: Show → Resume an excluded root (paged list)

### `/notebooks/etymology/[id]/mindmap`

- [x] See the focused origin's ReactFlow node ("graph")

> **Out of scope:** pan / zoom is handled internally by ReactFlow. Driving
> wheel/drag events from Playwright and asserting that the viewport math
> changed would be testing the third-party library, not our app, so it is
> not part of this matrix.

### `/quiz` (quiz hub)

- [x] See the default Vocabulary tab with quiz modes listed
- [x] Switch to the Etymology tab
- [x] Choose a quiz mode (Notebook words / Freeform)
- [x] Tick the Notebook words directions: Standard, Reverse, or both (quiz-combined.feature)
- [x] Toggle "Include unstudied words" switch (used by Standard/Reverse)
- [x] Toggle "List words missing context" switch (Reverse-only, see quiz-reverse.feature)
- [x] Select a notebook via the Checkbox.Root label
- [x] Click "Start" → navigate to `/quiz/vocabulary` or `/quiz/freeform`

### `/quiz/vocabulary` — Standard cards

- [x] See the current card's expression as a heading
- [x] Type into the single answer input
- [x] Click "Submit" (auto-advance between cards; BatchFeedback only on the final card)
- [x] Click "Don't Know" to skip a card
- [x] Click "Retry grading" after a transient grading-RPC failure
- [x] Override (Mark Correct/Incorrect) on the BatchFeedback view
- [x] Reach `/quiz/complete` and see "Total: 2 words"

### `/quiz/vocabulary` — Reverse cards

- [x] See the meaning prompt + "Type the word" input
- [x] Type a word and click Submit, twice (across two cards)
- [x] Honor the "List words missing context" filter (one matching card runs end-to-end)
- [x] Reach `/quiz/complete` and see "Total: N words"

### `/quiz/vocabulary` — Standard + Reverse

- [x] Reverse questions first, then Standard; each labeled with its direction
- [x] A word due both ways is asked once, in Standard
- [x] Results labeled per direction; Mark as incorrect on a Reverse result
- [x] `/quiz/standard` and `/quiz/reverse` redirect to `/quiz/vocabulary`

### `/quiz/vocabulary` — Word → Sentence cards

- [x] Tick only Word → Sentence: "Questions per feedback screen" defaults to 5
- [x] See the word and its meaning, type a sentence, Submit (twice)
- [x] Feedback: mark, the word and meaning, your sentence with its correction, the example — in that order
- [x] A sentence about the word (not using it) is marked incorrect
- [x] The miss comes back in Relearn (tick only Word → Sentence) and is graded the same way

### `/quiz/freeform`

- [x] See both the freeform Word and Meaning inputs
- [x] Type a word, type a meaning, click Submit
- [x] Click "See Results" → navigate to `/quiz/complete`

### `/quiz/etymology-origin`

- [x] See the origin header and one "type the meaning..." input per derived family word
- [x] Skip an origin screen with "Don't Know" and continue
- [x] Reach `/quiz/complete`

### Roots rounds (in `/quiz/vocabulary`)

- [x] On `/quiz`, open Notebook words, tick only Roots, select a notebook, click "Start"
- [x] See "Sort these words into N groups" with unlabeled groups and "Not related"
- [x] Tap a word, then tap a group (at 375px width, no sideways scroll)
- [x] Type each group's root meaning and click "Check answers"
- [x] See ✓ Sorted / ✓ Meaning per root, every word of the root, the look-alike's note
- [x] Tap 🔊 beside a root in the feedback → its pronunciation plays (mock speaker)
- [x] Click "Finish" → the summary on `/quiz/complete` lists the roots under "Roots"
- [x] `/quiz/root-family` (old URL) opens `/quiz` with only Roots ticked

### `/quiz/complete`

- [x] See "Total: N words" summary
- [x] Override (Mark Correct/Incorrect) on a result card
- [x] Click "Exclude" to mark a result as skipped
- [x] Click "Back to Start" → navigate back to `/quiz`

### `/analytics`

- [x] Open from the home Analytics tile
- [x] Day list renders with no "Failed to load analytics:" banner (DB-backed)

### `/analytics/[date]`

- [x] Open `/analytics/{YYYY-MM-DD}?range=0` directly
- [x] Page renders with no "Failed to load day:" banner (DB-backed; catches
      MySQL-only bugs like `only_full_group_by`)
- [x] At least one seeded wrong word is visible

## Add a row when you...

- Add a new page → add the route to the route table and a feature scenario
  that visits it. The Layer 2 script will fail CI until it's referenced.
- Add a new user input (button, form, link) → add a row under the relevant
  page's interactions list.
- Add a new feature file → add its scenarios to the route table.
