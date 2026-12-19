---
name: ui-consistency
description: Keep the langner web UI consistent across screens. Use whenever you add or change frontend UI under frontend/src (pages in app/, components/) — buttons and action rows, quiz prompts, answer inputs, feedback/result cards, summaries, start screens, Relearn screens, notebook pages — and before shipping a change to one quiz mode, so every screen with the same role (Word → Meaning, Meaning → Word, Roots, grammar, Relearn) keeps the same button placement and the same content order.
---

# Keep the UI consistent

A learner moves between quiz modes many times a session. The same kind of
screen must look and behave the same way in every mode: the main action in the
same place, the same content in the same order. A change to one screen is not
done until every screen with the same role agrees with it.

Read with [.claude/rules/quiz-ui-invariants.md](../../rules/quiz-ui-invariants.md)
(skip vs. exclude, feedback placement U3, per-word affordances U4).

## Rule 1 — Button placement

**Horizontal row** (buttons side by side):

- The **primary action** (Next, Continue, Check answers, Submit, Start, Save,
  Resume, …) is the **leftmost** button.
- **Secondary / back / cancel** commands (Back, Back to sorting, Cancel,
  Don't know, Close) go to its **right**.

```tsx
// Good
<Box display="flex" gap={2}>
  <Button colorPalette="brand" flex={1} onClick={submit}>Check answers</Button>
  <Button variant="outline" flex={1} onClick={back}>Back to sorting</Button>
</Box>

// Bad — the primary action on the right
<Box display="flex" gap={2}>
  <Button variant="outline" flex={1} onClick={back}>Back to sorting</Button>
  <Button colorPalette="brand" flex={1} onClick={submit}>Check answers</Button>
</Box>
```

**Vertical stack** (full-width buttons, the usual phone layout): the primary
action is on **top**; secondary actions follow; a quiet exit (`variant="ghost"`
"Finish" / "Done") is last.

**Style says the role**: exactly one primary per row/stack
(`colorPalette="brand"`, solid); secondaries are `variant="outline"`; a quiet
exit is `variant="ghost"`. A per-item command on a card (Exclude / Resume,
Mark as correct) is a small secondary placed after the content it acts on.

Icon-only navigation (‹ › previous/next item, ✕ close) in a sheet header is
not an action row; keep it as it is (arrows left, close right).

## Rule 2 — The same role uses the same layout

Screens that play the same role in different modes must render the same
content in the same order. Prefer one shared component over two copies.

| Role | Shared component / screens to compare |
|---|---|
| Session chrome (progress header, column width) | `QuizScaffold` (wraps `PageShell`) on every quiz session page |
| Answer box + Submit / Don't know | `AnswerInput` |
| Single-card feedback (banner, Next, Mark as correct, Exclude) | `FeedbackActions` |
| Batch feedback + summary card | `BatchFeedback` → `QuizResultCard` (+ `ResultCardActions`); summary: `app/quiz/complete/page.tsx` via `QuizResultsGroupedList` |
| Relearn single card | `app/quiz/relearn/session/page.tsx` (its own layout — compare it by hand) |
| Roots round (sort → name → feedback) | `RootFamilyRoundCard` + `RootFamilyFeedback`, used by `app/quiz/vocabulary/page.tsx` AND Relearn (`app/quiz/relearn/session/page.tsx`) |
| Progressive posts | `RelearnGrammarPost`, `RelearnOriginPost`, `app/quiz/grammar/page.tsx` |
| Grammar feedback | `GrammarFeedbackCard`, `GrammarCorrectionBody` |
| Start screens | `app/quiz/page.tsx` (Notebook words, Relearn via `RelearnStart`, Grammar via `GrammarStart`) |
| Excluded-item management | `app/notebooks/[id]/page.tsx` (words), `app/notebooks/etymology/[id]/page.tsx` (roots), `app/journals/[id]/page.tsx` (grammar) |
| Bolding a word inside an example sentence | `highlightExpression` in `lib/highlight.tsx` (exact match, then an idiom's placeholders and regular inflections) — used by the quiz prompt, result-card examples, the notebook page and Relearn context. Never write another highlighter. |

### The vocabulary feedback order (both directions)

Word → Meaning, Meaning → Word, freeform, the summary, the Relearn single card
and the origin card's review sheet all show, top to bottom:

1. the **correct / incorrect mark**, first, at the top of the box, so it is the
   first thing the learner sees (`StatusChip` in `data-testid="result-status"`
   on `QuizResultCard`; the `FeedbackActions` banner on the Relearn single card;
   the sheet header on the origin card),
2. the **expected answer** — what the learner was asked to produce: the
   **meaning** for Word → Meaning, the **word** for Meaning → Word (and
   freeform). It is the **only bold line**, and nothing else is appended to
   it,
3. the **complementary information** — the other side of the card: the word
   for Word → Meaning, the meaning for Meaning → Word — in normal weight. The
   grader's reason follows this line (" — reason", italic muted), never the
   expected answer,
4. **the learner's answer** (`data-testid="result-your-answer"`), without a
   second mark.

Word → Sentence (`SentenceFeedback`, used by `QuizResultCard` and the Relearn
single card) keeps the same shape: the mark first, then what the learner was
asked to use — the **word** (bold) and its meaning — then the learner's
sentence with its grammar corrections (`GrammarCorrectionBody` without a
Mistake line) and the usage reason, then a model sentence from the notebook
(`highlightExpression`).

So the rule is "expected answer first", not "word first": the two directions
put the word and the meaning in opposite places on purpose, so the learner
compares what they typed with the right answer straight away. The mark judges
what the learner typed and appears once. Test the order for **both**
directions.

## How to check a change

1. **Find every screen with the same role** before editing one:
   ```bash
   cd frontend/src
   # every button — look for two or more side by side in one flex row
   grep -rn '<Button' app components | grep -v '\.test\.'
   # who renders a shared component
   grep -rln 'RootFamilyRoundCard\|FeedbackActions\|QuizResultCard\|AnswerInput' app components
   # word-display surfaces (see quiz-ui-invariants U4)
   grep -rn 'item.entry\|current.entry\|word.entry\|selectedWord.entry\|card.entry' app components
   ```
2. **Compare** the screens side by side: button order (Rule 1) and content
   order (Rule 2). Fix every one that differs, not just the one you were asked
   about — or say which ones you left and why.
3. **Reuse** the shared component instead of copying its markup. If two
   screens need the same layout, extract or reuse a component.
4. **Test the order**, not just presence. In vitest, read the rendered
   buttons / sections in DOM order:
   ```ts
   const names = screen.getAllByRole("button").map((b) => b.textContent);
   expect(names.indexOf("Check answers")).toBeLessThan(names.indexOf("Back to sorting"));
   // content order
   expect(word.compareDocumentPosition(answer) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
   ```
   Cover both quiz directions when the screen is shared.
5. Update e2e steps that depend on the old layout (`frontend/e2e/steps`).

## Examples to keep in mind

Use generic examples in code, tests and docs ("break the ice", "lose one's
temper", invented roots) — never a user's notebook content.
