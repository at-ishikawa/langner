# Quiz UI invariants

These invariants govern the **quiz-facing UI and its request/grade contract** for every quiz mode — vocabulary (flashcard / story / definitions), grammar (live quiz + grammar Relearn), the Relearn origin family card, and any future mode. They are the surface-layer complement to [[learning-history-invariants]] (which governs how a learning log is written, read, and displayed). Where a learning record is touched, both documents apply.

There is **no standalone etymology-origin quiz**. Etymology words are ordinary definition entries, so they are quizzed through the normal vocabulary quizzes and their origin shows in vocabulary feedback. The origin family card (an origin + its meaning + the words that derive from it) now lives **only in Relearn**: when origin-bearing words are missed as vocabulary, they are grouped by origin into one family card.

Check these before touching any of:

- `frontend/src/components/RelearnGrammarPost.tsx`, `frontend/src/components/RelearnOriginPost.tsx`, `frontend/src/app/quiz/relearn/session/page.tsx` — the grammar Relearn post, the Relearn origin family card, and the single-card relearn screen
- `frontend/src/app/quiz/grammar/page.tsx`, `frontend/src/components/GrammarFeedbackCard.tsx`, `frontend/src/components/GrammarCorrectionBody.tsx`, `frontend/src/lib/grammarSegments.ts` — the live grammar quiz + shared grammar feedback
- `frontend/src/store/relearnStore.ts` (`groupIntoItems`, `rootFamilyRetry`) — how missed cards fold into grammar posts / origin family screens and how a root-family round re-queues; `internal/quiz/relearn.go` (`primaryOriginPart`) — how a missed vocabulary word becomes an origin family card; `internal/quiz/relearn_root_family.go` — which missed root families enter Relearn and how their rounds are built
- `frontend/src/components/RootFamilyRoundCard.tsx`, `frontend/src/components/RootFamilyFeedback.tsx` — the Roots round, shared by the Roots quiz and the Relearn root-family round (`relearnTargets`)
- `frontend/src/components/QuizResultCard.tsx`, `frontend/src/components/FeedbackActions.tsx`, `frontend/src/components/AnswerInput.tsx` — the shared answer/feedback surfaces and the flags they read
- backend: `internal/server/quiz_handler_grammar.go`, `internal/server/quiz_handler_relearn.go`, `internal/server/quiz_handler_batch.go` (`skippedGradeResult`), `internal/quiz/word_actions.go` (`SkipWord` / `ResumeWord`), `internal/notebook/learning_history_updater.go` (`SetSkippedAt` / `ClearSkippedAt`)

---

## U1 — "Don't know" / skip is NOT "exclude from quizzes"

A per-item **"Don't know" / skip** means *"I can't answer this right now."* The item stays **due** and remains eligible for every future session, **including Relearn**. It is recorded as a normal not-yet-learned grade (a `misunderstood` / lowest-quality attempt) on the item's canonical storage key — the same key any other attempt uses (see [[learning-history-invariants]] L1–L4) — or, in Relearn, as nothing at all (Relearn persists no state).

A skip MUST NOT write the **exclude-from-quizzes marker**. In this codebase that marker is the per-quiz-type `skipped_at` field on a learning-history expression (`SkippedAtMap`), set only through the deliberate `SkipWord` RPC (`quiz.Service.SkipWord` → `LearningHistoryUpdater.SetSkippedAt`) and cleared by `ResumeWord` / `ClearSkippedAt`. Card loaders filter out any expression whose `skipped_at` is set, so writing it **removes the word from all future quizzes and from the Relearn pool** — the opposite of what "Don't know" should do.

**Consequence:** "Exclude from quizzes" is a separate, deliberate, separately-labeled user action, offered **only in the normal quizzes** (the **Exclude / Resume** button, e.g. `GrammarFeedbackCard` / the vocabulary result cards). It is the ONLY thing that writes `skipped_at`. Never reach it from a "Don't know" / skip, from a normal wrong answer, or from *not* answering. A skipped or incorrect item must never be labeled **"Excluded"** in the UI — that word is reserved for `skipped_at`-excluded items. **Relearn has no Exclude control at all** (see the Relearn section below).

### Relearn has NO skip and NO exclude — it persists nothing

Relearn re-drills recently-missed items and **persists no state at all**. Neither of its progressive posts — the grammar Relearn post (`RelearnGrammarPost.tsx`) and the origin family card (`RelearnOriginPost.tsx`) — has a skip / "Don't know" control **or** an Exclude control. A blank / word is exactly one of two states:

- **unanswered** → on "See answers" it is graded **incorrect** (a normal miss: empty answer, `is_skipped=false`, graded wrong deterministically — for a grammar blank an empty answer can never be the correction, so no LLM call). It stays **due** (Relearn persists nothing), and it MUST NOT be labeled or recorded as skipped and MUST NOT set `skipped_at`.
- **answered** → correct / incorrect from the grader (the same recognition grader every vocabulary card uses — the origin/post is presentation only).

There is no third "Excluded" state on these posts: **nothing in Relearn calls `SkipWord` / `ResumeWord`.** Excluding a word from future quizzes is a deliberate action reserved for the **normal quizzes** (the live grammar quiz's `GrammarFeedbackCard`, the vocabulary result cards). Because a Relearn miss writes nothing, a missed item simply reappears due next session. **Within** a session it is also re-drilled: every progressive post — the grammar Relearn post (wrong blanks re-queue via `completeGrammarPost`) and the origin family card (wrong words re-queue via `completeOrigin`), like the single-card screen (`resolveFront`) — folds the items answered wrong this pass into a smaller post at the back of the queue and re-asks them until every one is answered correctly. This is **queue-only** (local React state, no RPC, no `skipped_at`), so it changes nothing about persistence: an item not answered correctly is still due next session too.

The single-card vocab/reverse Relearn screen (`FeedbackActions` inside `quiz/relearn/session/page.tsx`) also has no Exclude: it passes `showExclude={false}`. `FeedbackActions` keeps its Exclude control (default `showExclude=true`) for the normal single-card quizzes; only Relearn opts out. The live grammar quiz and this single-card Relearn screen still have their own "Don't know" skip, which U1/U2 continue to govern; the two progressive Relearn posts have **no** skip — an unanswered item is a normal miss.

### Relearn's in-session Mark-as-Correct/Incorrect override is allowed — it persists nothing

(The Relearn root-family round has the same local-only override, on its meaning verdict — see "Relearn root-family round" below.)

"Relearn persists nothing" is about the **backend/learning-history** (no log, no `skipped_at`, no RPC). It does **not** forbid an **in-session override** that only reshapes the working queue for the current session. Both the single-card Relearn screen (`session/page.tsx`, `const effective = override ?? feedback.correct; resolveFront(effective)`) and the origin family card (`RelearnOriginPost.tsx`, a per-word `overrides` map feeding `effectiveCorrect`) let the learner flip a grader verdict — e.g. mark a wrongly-✓ word as ✗ so it re-drills this session (its wrong words re-queue via `completeOrigin`), or mark a ✗ word ✓ so it drops. This is **local React state only**: it calls no RPC, sets no `is_skipped`, and writes no `skipped_at`. It is NOT skip and NOT exclude (U1/U2 untouched) — a re-drilled word is simply still due next session like any other Relearn miss. Do not "remove it as a violation": it is the intended parity between the origin card and the single-card screen.

### Relearn origin card shows a POST-ANSWER, display-only "related words" reference

The origin family card (`RelearnOriginPost.tsx`) shows, **only after the card is answered** (`remainingCount === 0`), a "Related words from this origin" section: the OTHER words sharing this origin, each as **word + short meaning**. It is pure reference — **not quizzed, no input, no grading, no RPC, no persistence** — so U1/U2 are untouched. Rules that must hold:

- **Hidden during the question state**, for BOTH recognition and reverse. Never render it while any word on the card is still being asked — in reverse a same-root sibling could hint the answer.
- **Excludes the drilled words** (they are the quiz items on this card). Deduped.
- **Does NOT filter `skipped_at`-excluded words.** This is display-only *reference*, not a quiz pool. A word the learner excluded from quizzes (they learned it and turned quizzing off) is exactly a known same-origin word worth showing — so it MUST still appear here. `skipped_at` filtering belongs ONLY to the quiz/drilled pool (excluded words are never *quizzed*), a separate code path (the card loaders / the `consider` step of `LoadRelearnPool`). The family builder must not reach for it.
- Sourced from the SAME origin resolution the card already uses: the backend groups every vocabulary word by its `primaryOriginPart` (`buildRelearnOriginFamilies` in `internal/quiz/relearn.go`), reusing the one folding rule (L2) — it does NOT fork a second origin lookup. Carried on `RelearnCard.related_words` (`OriginFamilyMember{word, meaning}`) and threaded through `relearnStore` (`RelearnOriginGroup.relatedWords`).

Do not move it into the question state, do not drop the drilled-word exclusion, and do not re-add a `skipped_at` filter here.

### Relearn root-family round — the Roots quiz's round, persisting nothing

Root families missed in the Roots quiz are re-drilled in Relearn. Rules that must hold:

- **Which families:** a quizzable family whose NEWEST `root_family_logs` row for this user is incorrect and inside the Relearn window (the same window rule as a missed word), not excluded (`root_family_skips`), in a notebook the user can see. Keyed only by `RootFamilyKey.Canonical()` (L2) — no second lookup.
- **Card shape:** the Roots quiz's own round (`RootFamilyRoundCard` with `relearnTargets`): sort into unlabeled groups, then name each root. Each missed family not yet covered anchors a round (`composeRelearnRootFamilyRounds`); its **companions** are chosen in this order, uncovered misses first within each tier: (1) the same unit, (2) the same notebook, (3) only when 1–2 found none — whether or not the family has look-alikes of its own — ONE family of **another notebook the user has played** (has a `root_family_logs` row in; visible, quizzable, not excluded). A miss is a target of exactly one round; elsewhere it, like any companion, is graded and shown but labeled "not counted" and never re-queued — a companion from another notebook is labeled with that notebook's name (`notebook_names`). Families the learner **just answered correctly** (newest log correct and inside the Relearn window) are left out of tiers 1–3 — shown again while sorting they look like Relearn re-asking roots the learner got right (the "not counted" label only appears in feedback); ONE of them is used only as the last resort, same unit first, when 1–3 find nothing. Look-alikes are added on top of the companions; a look-alike-only round is the last fallback after that. A miss with no companion anywhere and no look-alikes is counted as `undrillable_root_families` and shown on the start screen — never dropped silently. Meanings stay hidden until feedback.
- **Meaning override (Mark as correct / incorrect, Undo):** flips the MEANING verdict only — never the sort; overall = sorted AND meaning, shown with what was wrong ("Incorrect — sorting"). In the **Roots quiz** it is persisted: `OverrideRootFamilyMeaning` / `UndoRootFamilyOverride` on the result's `attempt_id` rewrite that ONE `root_family_logs` row (the user's newest of its family, else RFQ-114/115) and recompute status / quality / interval with the grading rule (`rootFamilyInterval`); the card changes only after the server confirms. In **Relearn** it is local state only, like the origin card's override — no RPC, no write, offered on targets only (a companion isn't counted) — and drives the in-session re-queue: a target that is now sorted and meaning-correct clears, otherwise it re-queues.
- **Persists nothing:** `SubmitRelearnRootFamilyRound` reuses the Roots grading (sort + lenient meaning grader) and writes NO `root_family_logs` row and no word log; there is no Exclude / Resume and no next-review date on the Relearn feedback. A miss therefore stays in Relearn until it ages out of the window or is answered correctly in the Roots quiz.
- **Stateless:** the round carries its family keys; submit re-resolves them from all the user's visible notebooks on any instance (so a companion from another notebook resolves too). A round none of whose families is still missed (max window) is `RLN-103`; an unknown family is `RFQ-103` — always a coded, visible error.
- **In-session re-drill:** queue-only, like `completeOrigin` / `completeGrammarPost`: the targets answered wrong re-queue at the back as a smaller round (`rootFamilyRetry` — wrong targets + companions + their look-alikes; if that leaves one family with nothing to sort against, the right families stay as companions) until every target is answered correctly. A retry never picks NEW companions — it only reuses the round's own families — so it applies no extra exclusion. No RPC writes.

## U2 — Skip and exclude are separate flags/paths, end to end

Keep "skip / don't-know" and "exclude" as **distinct flags and distinct code paths** at every layer: frontend action → request field → backend grade/write.

- **Skip:** a per-item request field (`is_skipped` on the submit/grade request) → the handler produces `skippedGradeResult()` (a plain wrong attempt) → written to the item's canonical key (or, in Relearn, not written at all). It is graded and displayed as a normal wrong/passed attempt.
- **Exclude:** its own RPC (`SkipWord` / `ResumeWord`) → sets/clears `skipped_at`. Nothing on the answering screen fires this.

The recurring bug is a **shared result-card / feedback component whose `isSkipped` (or similarly named) field the display and/or backend treat as "excluded from future quizzes."** Reusing that one field to also mean "the learner tapped Don't know" is what conflates the two — the item shows an "Excluded" badge / "Resume" button (and, if the write path is shared, actually gets excluded) even though the learner only meant to pass.

**Consequence:** when a result carries a skip, do NOT populate the shared "excluded" display flag from it, and do NOT route it through the exclude write path. Give "skip-for-now" its own field/label ("Don't know", "still due") separate from the exclude flag. Changing what "skip" does is then a one-path change that cannot leak into exclusion.

## U3 — Per-item feedback renders adjacent to its item and stays visible

On progressive / multi-item screens (the grammar Relearn post, the live grammar post, the etymology origin family card), the per-item feedback (Mistake / You wrote / Suggested / Why you missed it / grammar note) MUST render **adjacent to the item it concerns** and remain visible **without scrolling past the navigation controls**. Never render feedback *below* the "Next" / "See answers" button at the bottom of a long post — on a long journal entry it lands off-screen exactly when the learner needs it.

Acceptable placements: inline directly under the answered item, or a pinned/sticky panel (e.g. a `position="fixed"` bottom sheet) combined with scrolling the answered item into view. The feedback must be **associated with the correct item** (keyed by the item's id), and it opens **only when feedback is warranted** — for a wrong answer or a "Don't know" — never for a correct answer.

**Consequence:** the "Next" button must not sit above the feedback it is meant to follow. If feedback is a bottom sheet, reserve bottom padding so it never covers the item or the controls.

## U4 — A per-word affordance must reach EVERY surface the word is shown, and be gated to the revealed state

When you add a control that renders next to a displayed headword — a pronunciation (🔊) button (`PronounceButton`), a per-word menu, a copy/lookup/definition affordance, any future per-word UI — it must appear on **all** surfaces where that word is revealed, not just the shared `QuizResultCard`. The trap: the **relearn single-card session screen** (`frontend/src/app/quiz/relearn/session/page.tsx`) builds its **own** layout and does **NOT** reuse `QuizResultCard`, so editing `QuizResultCard` alone silently misses it — the learner sees the affordance in a normal quiz result but not while relearning the same word. That screen renders the word itself in two places: the recognition **prompt heading** (`promptText` when not reverse) and the post-answer **feedback block** (`current.entry`).

Before shipping a per-word affordance, cover **every** word-display surface below — this is the checklist, not a sample. "Vocabulary quiz" spans ALL of these (etymology words are ordinary vocabulary — there is no standalone etymology quiz, see the top of this doc — so the etymology **origin family relearn card counts as a vocabulary-quiz surface** and MUST be covered whenever the vocabulary quiz is in scope). Grep for the headword-rendering strings (`item.entry`, `current.entry`, `word.entry`, `selectedWord.entry`, `m.word`, `card.entry`, `lookup.word`, the `relearn-prompt` heading) and cover each:

- **`QuizResultCard`** — the batch feedback card shared by the standard / reverse / freeform vocab quizzes (via `BatchFeedback`) AND batch relearn. (revealed)
- **Standard (recognition) quiz prompt** — `app/quiz/vocabulary/page.tsx` (the one vocabulary session: Standard, Reverse, or both), the Standard card's `current.card.entry` heading (word = the question). A Reverse card's prompt shows the meaning — no button.
- **Word → Sentence** — the sentence card's prompt in the same page (only the word is shown — never its meaning, which appears in feedback — so the word is never a hidden answer) and `SentenceFeedback` (its result card and the Relearn single card).
- **Relearn single-card screen** — `app/quiz/relearn/session/page.tsx`: the recognition prompt heading AND the post-answer feedback block (`current.entry`).
- **Relearn etymology ORIGIN family card** — `RelearnOriginPost.tsx`, THREE revealed spots: the review sheet (`selectedWord.entry`), the recognition per-word prompt (`word.entry`), and the "Related words from this origin" reference (`m.word`). NOT the reverse per-word question state (the word is the hidden answer).
- **`WordLookupPopup`** (the reader's tap-a-word lookup) and **`WordDetailView`**.
- Any grammar/origin post that renders a headword.

Gate every such affordance to the **revealed** state only, reusing the reverse-hiding rule (see U1 and the origin-card reference rules): never render it on a reverse quiz's question/front state, where the word is the hidden answer — pronouncing or echoing it leaks the answer. On the relearn single-card screen that means: recognition prompt (word = the question) ✓, post-answer feedback (word revealed) ✓, reverse question state ✗.

**Consequence:** a per-word feature is NOT "done" when `QuizResultCard` shows it. Cover each surface, and add a test that the affordance is **absent while a reverse word is still hidden** and **present once feedback reveals it** (e.g. the `PronounceButton` regression test in `quiz/relearn/session/page.test.tsx`).

**SSR trap:** such affordances are client-only (they read `window` / `speechSynthesis`). Do NOT branch on `typeof window` **during render** — the server renders nothing and the client renders the control, a hydration mismatch that leaves it **missing on the live SSR'd app** even though jsdom tests (which never SSR) show it. Resolve the client-only capability with `useSyncExternalStore(subscribe, clientSnapshot, () => false)` (server snapshot `false`) so the server and first client render agree and the control reveals after hydration. A green jsdom test is not proof the control appears in the running app.

---

*The historical PR-by-PR worked examples (the #37/#38/#41 iterations that removed the standalone etymology-origin quiz, removed skip/Exclude from Relearn, moved feedback into a pinned sheet, fixed horizontal overflow, and added in-session re-drill of wrong grammar blanks) previously lived here. They have been dropped as changelog — that narrative belongs in git history. U1–U3 above are the current contract; when they change, update them here rather than appending another PR note.*
