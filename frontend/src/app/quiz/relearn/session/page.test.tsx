import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, within, fireEvent, waitFor } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import RelearnSessionPage from "./page";
import { useRelearnStore } from "@/store/relearnStore";
import type { RelearnCard } from "@/lib/client";

const submitRelearnAnswer = vi.fn();
const skipWord = vi.fn();
vi.mock("@/lib/client", () => ({
  quizClient: {
    submitRelearnAnswer: (...args: unknown[]) => submitRelearnAnswer(...args),
    skipWord: (...args: unknown[]) => skipWord(...args),
  },
  QuizType: { QUIZ_TYPE_UNSPECIFIED: 0, STANDARD: 1, REVERSE: 2, FREEFORM: 3, ETYMOLOGY_ORIGIN: 4, RELEARN: 7, GRAMMAR: 8, SENTENCE: 9 },
  messageForRpcError: (_err: unknown, fallback: string) => fallback,
  messageForActionError: (err: unknown, fallback: string) =>
    err instanceof Error && /\(Error [A-Z]+-\d+\)$/.test(err.message) ? err.message : fallback,
}));

const pushMock = vi.fn();
vi.mock("next/navigation", () => ({ useRouter: () => ({ push: pushMock }) }));

// Isolate the loop from the context block.
vi.mock("@/components/RelearnContext", () => ({ default: () => <div data-testid="ctx" /> }));

function renderPage() {
  return render(
    <ChakraProvider value={defaultSystem}>
      <RelearnSessionPage />
    </ChakraProvider>,
  );
}

const card = (entry: string): RelearnCard =>
  ({ entry, noteId: BigInt(entry.length), sourceQuizType: 1, meaning: `${entry}-meaning`, examples: [], contexts: [] }) as RelearnCard;

// A reverse-format card: shown meaning, asks for the word.
const reverseCard = (entry: string, meaning: string): RelearnCard =>
  ({ entry, noteId: BigInt(entry.length), sourceQuizType: 2, meaning, examples: [], contexts: [] }) as RelearnCard;

// An etymology-origin card: a missed vocabulary word (shown, asks its meaning)
// that carries an origin. Cards sharing an origin group into ONE family screen.
const etymologyCard = (entry: string, noteId: number, originText: string, originMeaning: string): RelearnCard =>
  ({
    entry,
    noteId: BigInt(noteId),
    sourceQuizType: 4,
    meaning: `${entry}-meaning`,
    examples: [],
    contexts: [],
    type: "root",
    language: "Latin",
    originText,
    originMeaning,
  }) as RelearnCard;

// A grammar-format card: one due correction within a journal post. All
// corrections of a post carry the SAME full post text (content); each has its
// own note_id and mistaken span (incorrect).
const grammarCard = (content: string, incorrect: string, noteId: number): RelearnCard =>
  ({
    entry: incorrect,
    noteId: BigInt(noteId),
    sourceQuizType: 8,
    meaning: "",
    examples: [],
    contexts: [],
    content,
    incorrect,
  }) as RelearnCard;

// entries reads the single-card screens' entries; post screens map to undefined.
const entries = () =>
  useRelearnStore
    .getState()
    .queue.map((it) => (it.kind === "card" ? it.card.entry : undefined));

describe("RelearnSessionPage", () => {
  beforeEach(() => {
    submitRelearnAnswer.mockReset();
    skipWord.mockReset();
    skipWord.mockResolvedValue({});
    pushMock.mockReset();
    useRelearnStore.getState().reset();
  });

  it("lets the learner override a wrong grade to correct, clearing the word", async () => {
    useRelearnStore.getState().seedQueue([card("alpha"), card("beta")]);
    submitRelearnAnswer.mockResolvedValue({ correct: false, meaning: "the first", reason: "grader was wrong" });
    renderPage();

    fireEvent.change(screen.getByPlaceholderText("Type the meaning"), { target: { value: "knowing all stuff" } });
    fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    expect(await screen.findByText("✗ Incorrect")).toBeInTheDocument();

    // Override to correct: banner flips, and Next clears the word.
    fireEvent.click(screen.getByRole("button", { name: "Mark as correct" }));
    expect(screen.getByText("✓ Correct")).toBeInTheDocument();
    expect(screen.getByText("(overridden)")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    // The override reshapes only the working queue — relearn persists nothing,
    // so no RPC is involved. alpha clears despite the wrong grade; beta is next.
    await waitFor(() =>
      expect(entries()).toEqual(["beta"]),
    );
    expect(useRelearnStore.getState().clearedCount).toBe(1);
  });

  // Relearn persists nothing, so the single-card feedback offers no Exclude:
  // FeedbackActions is rendered with showExclude={false}, so neither the
  // "Exclude from quizzes" button nor an "Excluded" label appears, and skipWord
  // is never called.
  it("shows no Exclude control in the single-card feedback", async () => {
    useRelearnStore.getState().seedQueue([card("alpha")]);
    submitRelearnAnswer.mockResolvedValue({ correct: false, meaning: "the first", reason: "nope" });
    renderPage();

    fireEvent.change(screen.getByPlaceholderText("Type the meaning"), { target: { value: "x" } });
    fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    expect(await screen.findByText("✗ Incorrect")).toBeInTheDocument();
    // The override control stays; the exclude control does not.
    expect(screen.getByRole("button", { name: "Mark as correct" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /exclude/i })).not.toBeInTheDocument();
    expect(screen.queryByText(/excluded from quizzes/i)).not.toBeInTheDocument();
    expect(skipWord).not.toHaveBeenCalled();
  });

  it("redirects to start when the queue is empty and nothing was answered", async () => {
    renderPage();
    await waitFor(() => expect(pushMock).toHaveBeenCalledWith("/quiz?tab=relearn"));
  });

  it("shows the current card and the words-left counter", () => {
    useRelearnStore.getState().seedQueue([card("alpha"), card("beta")]);
    renderPage();
    expect(screen.getByText("alpha")).toBeInTheDocument();
    expect(screen.getByText("2 words left")).toBeInTheDocument();
    expect(screen.getByText(/Word → Meaning — recall the meaning/)).toBeInTheDocument();
  });

  it("renders a reverse-format card as meaning-to-word", () => {
    useRelearnStore.getState().seedQueue([reverseCard("delta", "a change or difference")]);
    renderPage();
    // The meaning is the prompt; the word is NOT shown.
    expect(screen.getByTestId("relearn-prompt")).toHaveTextContent("a change or difference");
    expect(screen.queryByText("delta")).not.toBeInTheDocument();
    expect(screen.getByText(/Meaning → Word/)).toBeInTheDocument();
    expect(screen.getByText("The word")).toBeInTheDocument();
  });

  it("shows only masked hints on a reverse card, never the raw context", () => {
    useRelearnStore.getState().seedQueue([
      {
        ...reverseCard("break the ice", "to start a conversation"),
        contexts: [
          { context: "He broke the ice with a joke.", maskedContext: "He ______ with a joke." },
          { context: "She broke the ice at the party.", maskedContext: "" },
        ],
      } as RelearnCard,
    ]);
    renderPage();
    expect(screen.getByText("He ______ with a joke.")).toBeInTheDocument();
    expect(screen.queryByText(/broke the ice/)).not.toBeInTheDocument();
  });

  it("submits a correct answer, shows feedback, and clears the word on Next", async () => {
    useRelearnStore.getState().seedQueue([card("alpha"), card("beta")]);
    submitRelearnAnswer.mockResolvedValue({ correct: true, meaning: "the first", reason: "ok" });
    renderPage();

    fireEvent.change(screen.getByPlaceholderText("Type the meaning"), { target: { value: "the first" } });
    fireEvent.click(screen.getByRole("button", { name: "Submit" }));

    expect(await screen.findByText("✓ Correct")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));

    // alpha cleared, beta now current.
    expect(entries()).toEqual(["beta"]);
    expect(useRelearnStore.getState().clearedCount).toBe(1);
    expect(screen.getByText("beta")).toBeInTheDocument();
  });

  it("requeues a wrong answer to the back", async () => {
    useRelearnStore.getState().seedQueue([card("alpha"), card("beta")]);
    submitRelearnAnswer.mockResolvedValue({ correct: false, meaning: "the first", reason: "nope" });
    renderPage();

    fireEvent.change(screen.getByPlaceholderText("Type the meaning"), { target: { value: "bad guess" } });
    fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    const mark = await screen.findByText("✗ Incorrect");
    // The mark first, then the expected answer (the meaning, when
    // recognizing), the word, and the learner's own answer — the feedback
    // order of every quiz.
    expect(screen.getByText("Meaning:")).toBeInTheDocument();
    expect(screen.getByText("the first")).toBeInTheDocument();
    const yours = screen.getByTestId("result-your-answer");
    expect(yours).not.toHaveTextContent("Incorrect");
    expect(yours).toHaveTextContent("your answer · “bad guess”");
    const word = screen.getAllByText("alpha").at(-1)!;
    const meaning = screen.getByText("the first");
    expect(mark.compareDocumentPosition(meaning) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(meaning.compareDocumentPosition(word) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(word.compareDocumentPosition(yours) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));

    expect(entries()).toEqual(["beta", "alpha"]);
    expect(useRelearnStore.getState().clearedCount).toBe(0);
  });

  it("skips a card as not-correct but still shows the answer", async () => {
    useRelearnStore.getState().seedQueue([card("alpha")]);
    submitRelearnAnswer.mockResolvedValue({ correct: false, meaning: "the first", reason: "skipped by user" });
    renderPage();

    fireEvent.click(screen.getByRole("button", { name: "Don't Know" }));
    expect(await screen.findByText("✗ Incorrect")).toBeInTheDocument();
    expect(submitRelearnAnswer).toHaveBeenCalledWith(expect.objectContaining({ isSkipped: true }));
  });

  // A reverse card hides the word (the prompt is the meaning), so the pronounce
  // button must NOT appear while answering — it would leak the answer — but must
  // appear beside the revealed word once feedback is shown.
  it("shows the pronounce button only after a reverse word is revealed", async () => {
    // jsdom has no speechSynthesis; provide a stub so PronounceButton renders
    // (it returns null when the API is unavailable).
    vi.stubGlobal("speechSynthesis", {
      speak: vi.fn(),
      cancel: vi.fn(),
      getVoices: () => [],
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    });
    try {
      useRelearnStore.getState().seedQueue([reverseCard("nimble", "quick and light in movement")]);
      submitRelearnAnswer.mockResolvedValue({ correct: false, meaning: "quick and light in movement", reason: "nope" });
      renderPage();

      // Answering phase: the word is hidden, so no pronounce control.
      expect(screen.queryByLabelText(/Play pronunciation/)).not.toBeInTheDocument();

      fireEvent.click(screen.getByRole("button", { name: "Don't Know" }));
      await screen.findByText("✗ Incorrect");

      // Feedback phase: the word is revealed, so it can be pronounced. The
      // button mounts after its support-check effect, so await it.
      expect(await screen.findByLabelText("Play pronunciation of nimble")).toBeInTheDocument();
      // A reverse card expects the word, so the word leads the feedback, then
      // its meaning, then the learner's answer.
      const word = screen.getByTestId("relearn-answer");
      const meaning = screen.getAllByText("quick and light in movement").at(-1)!;
      expect(word).toHaveTextContent("nimble");
      expect(word.compareDocumentPosition(meaning) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
      expect(meaning.compareDocumentPosition(screen.getByTestId("result-your-answer")) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  // A Word → Sentence miss is re-drilled on the single card: the word (with its
  // pronunciation) and its meaning, a sentence to write, then the sentence
  // feedback in the quiz's order. Wrong re-queues it; the override is local.
  it("re-drills a Word → Sentence miss with the quiz's prompt and feedback", async () => {
    vi.stubGlobal("speechSynthesis", {
      speak: vi.fn(), cancel: vi.fn(), getVoices: () => [], addEventListener: vi.fn(), removeEventListener: vi.fn(),
    });
    try {
      const sentence = {
        entry: "break the ice", noteId: BigInt(77), sourceQuizType: 9, meaning: "to make people feel relaxed",
        examples: [{ text: "He told a joke to break the ice.", speaker: "", highlight: "break the ice" }], contexts: [],
      } as unknown as RelearnCard;
      useRelearnStore.getState().seedQueue([sentence]);
      submitRelearnAnswer.mockResolvedValue({
        correct: false, meaning: "to make people feel relaxed", reason: "You only quote the idiom.",
        correctedSentence: "\"Break the ice\" is fun.", grammarNote: "Capitalize the first word.",
      });
      renderPage();

      expect(screen.getByText("Word → Sentence — use the word in a sentence")).toBeInTheDocument();
      expect(screen.getByTestId("relearn-prompt")).toHaveTextContent("break the ice");
      // The meaning stays hidden while the learner writes.
      expect(screen.queryByText("to make people feel relaxed")).not.toBeInTheDocument();
      expect(await screen.findByLabelText("Play pronunciation of break the ice")).toBeInTheDocument();
      expect(screen.queryByText("He told a joke to break the ice.")).not.toBeInTheDocument();

      fireEvent.change(screen.getByPlaceholderText("Write a sentence that uses the word"), { target: { value: "\"break the ice\" is fun" } });
      fireEvent.click(screen.getByRole("button", { name: "Submit" }));
      const banner = await screen.findByText("✗ Incorrect");
      expect(submitRelearnAnswer).toHaveBeenCalledWith(expect.objectContaining({ noteId: BigInt(77), answer: "\"break the ice\" is fun" }));

      const word = screen.getByTestId("sentence-word");
      const yours = screen.getByTestId("sentence-yours");
      const model = screen.getByTestId("sentence-model");
      const follows = (a: Element, b: Element) => !!(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);
      expect(follows(banner, word) && follows(word, yours) && follows(yours, model)).toBe(true);
      expect(within(yours).getByText("Corrected")).toBeInTheDocument();
      expect(within(yours).getByTestId("sentence-reason")).toHaveTextContent("You only quote the idiom.");
      expect(model).toHaveTextContent("He told a joke to break the ice.");
      // No Exclude in Relearn; the override only reshapes this session.
      expect(screen.queryByRole("button", { name: /Exclude/ })).not.toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "Continue" }));
      expect(useRelearnStore.getState().queue).toHaveLength(1);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("navigates to complete when the last word is cleared", async () => {
    useRelearnStore.getState().seedQueue([card("alpha")]);
    submitRelearnAnswer.mockResolvedValue({ correct: true, meaning: "the first", reason: "ok" });
    renderPage();

    fireEvent.change(screen.getByPlaceholderText("Type the meaning"), { target: { value: "the first" } });
    fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    await screen.findByText("✓ Correct");
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));

    await waitFor(() => expect(pushMock).toHaveBeenCalledWith("/quiz/relearn/complete"));
  });

  it("surfaces a grading error and returns to answering", async () => {
    useRelearnStore.getState().seedQueue([card("alpha")]);
    submitRelearnAnswer.mockRejectedValue(new Error("boom"));
    renderPage();

    fireEvent.change(screen.getByPlaceholderText("Type the meaning"), { target: { value: "x" } });
    fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Grading failed");
  });

  // A journal post's due grammar corrections must be presented like the LIVE
  // grammar quiz: the whole entry shown ONCE, every due blank drilled in place,
  // each graded progressively (per-blank feedback the moment it is committed),
  // then a single Next to advance — not one-blank-per-card with the whole post
  // repeated, and not a single submit-then-reveal.
  it("presents a post once and drills its due blanks progressively", async () => {
    const post = "Yesterday the John called me and then I go home.";
    useRelearnStore
      .getState()
      .seedQueue([grammarCard(post, "the John", 1), grammarCard(post, "go", 2)]);
    submitRelearnAnswer.mockImplementation(async (req: { noteId: bigint }) =>
      req.noteId === BigInt(1)
        ? { correct: true, correctAnswer: "John", category: "article", grammarNote: "No article before a personal name.", reason: "" }
        : { correct: true, correctAnswer: "went", category: "tense", grammarNote: "Past tense for a past event.", reason: "" },
    );
    renderPage();

    // The whole post is shown once, as a single screen, with an inline box per
    // due correction — not a plain word/meaning prompt.
    const postBox = screen.getByTestId("relearn-grammar-post");
    expect(postBox).toHaveTextContent("Yesterday");
    expect(postBox).toHaveTextContent("called me and then");
    const firstInput = screen.getByLabelText('Correction for "the John"');
    const secondInput = screen.getByLabelText('Correction for "go"');
    expect(screen.getByText(/Grammar/)).toBeInTheDocument();

    // Commit the first blank → it is graded on its own and turns into a pill in
    // place, while the second blank is still an open textbox (progressive).
    fireEvent.change(firstInput, { target: { value: "John" } });
    fireEvent.blur(firstInput);
    const firstPill = await screen.findByRole("button", { name: /the John — correct/ });
    expect(submitRelearnAnswer).toHaveBeenCalledWith(expect.objectContaining({ noteId: BigInt(1), answer: "John" }));
    expect(screen.getByLabelText('Correction for "go"')).toBeInTheDocument();

    // Commit the second blank → now all blanks are graded and Next appears.
    fireEvent.change(secondInput, { target: { value: "went" } });
    fireEvent.blur(secondInput);
    await screen.findByRole("button", { name: /go — correct/ });
    expect(submitRelearnAnswer).toHaveBeenCalledWith(expect.objectContaining({ noteId: BigInt(2), answer: "went" }));

    // Tapping a graded correction shows the live grammar quiz's labelled
    // feedback body (Mistake / Suggested / grammar note).
    fireEvent.click(firstPill);
    expect(screen.getByText("Mistake")).toBeInTheDocument();
    expect(screen.getByText("Suggested")).toBeInTheDocument();
    expect(screen.getByText("No article before a personal name.")).toBeInTheDocument();

    // One Next advances past the whole post; with nothing left, the session ends.
    fireEvent.click(screen.getByTestId("relearn-grammar-next"));
    await waitFor(() => expect(pushMock).toHaveBeenCalledWith("/quiz/relearn/complete"));
    expect(useRelearnStore.getState().clearedCount).toBe(2);
    expect(useRelearnStore.getState().totalAnswers).toBe(2);
  });

  // Relearn re-drills missed items and persists nothing: the grammar post has
  // NO skip / "Don't know" control AND NO Exclude control (see
  // quiz-ui-invariants). Exclusion is offered only in the normal quizzes.
  it("has no Don't know / skip and no Exclude control on a grammar blank", () => {
    const post = "Yesterday the John called me.";
    useRelearnStore.getState().seedQueue([grammarCard(post, "the John", 1)]);
    renderPage();
    expect(screen.queryByRole("button", { name: /don't know/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /exclude/i })).not.toBeInTheDocument();
    expect(skipWord).not.toHaveBeenCalled();
  });

  // "See answers" grades every UNANSWERED blank as INCORRECT (a normal miss —
  // empty answer, is_skipped=false), never a skip. Answered blanks keep their
  // grade; excluded blanks are left alone.
  it("See answers marks unanswered blanks incorrect, not skipped", async () => {
    const post = "Yesterday the John called me and then I go home.";
    useRelearnStore
      .getState()
      .seedQueue([grammarCard(post, "the John", 1), grammarCard(post, "go", 2)]);
    submitRelearnAnswer.mockImplementation(async (req: { noteId: bigint; answer: string }) =>
      req.noteId === BigInt(1)
        ? { correct: true, correctAnswer: "John", category: "article", grammarNote: "No article.", reason: "" }
        : { correct: false, correctAnswer: "went", category: "tense", grammarNote: "Past tense.", reason: "no answer" },
    );
    renderPage();

    // Answer the first blank correctly, leave the second unanswered.
    fireEvent.change(screen.getByLabelText('Correction for "the John"'), { target: { value: "John" } });
    fireEvent.blur(screen.getByLabelText('Correction for "the John"'));
    await screen.findByRole("button", { name: /the John — correct/ });

    // Reveal the rest: the unanswered blank is graded with an EMPTY answer and
    // is_skipped=false (an incorrect miss), never is_skipped=true.
    fireEvent.click(screen.getByRole("button", { name: /See answers/ }));
    await screen.findByRole("button", { name: /go — incorrect/ });
    expect(submitRelearnAnswer).toHaveBeenCalledWith(
      expect.objectContaining({ noteId: BigInt(2), answer: "", isSkipped: false }),
    );
    // No submission in this flow ever sets is_skipped=true.
    for (const call of submitRelearnAnswer.mock.calls) {
      expect(call[0].isSkipped).toBe(false);
    }

    // The answered blank keeps its correct grade; the revealed one is incorrect.
    expect(screen.getByRole("button", { name: /the John — correct/ })).toBeInTheDocument();
    const sheet = await screen.findByTestId("relearn-grammar-feedback");
    expect(sheet).toHaveTextContent("✗ Incorrect");
    expect(sheet).not.toHaveTextContent(/Excluded/i);
  });

  // Relearn persists nothing, so the grammar post never excludes a correction:
  // there is no Exclude control anywhere on the post (ungraded blank, graded
  // pill, or pinned feedback sheet), and skipWord is never called from Relearn.
  it("never excludes a grammar correction (no Exclude control, no skipWord)", async () => {
    const post = "Yesterday the John called me and then I go home.";
    useRelearnStore
      .getState()
      .seedQueue([grammarCard(post, "the John", 1), grammarCard(post, "go", 2)]);
    submitRelearnAnswer.mockResolvedValue({
      correct: false,
      correctAnswer: "John",
      category: "article",
      grammarNote: "No article.",
      reason: "no",
    });
    renderPage();

    // No Exclude control on the ungraded post; the denominator stays at 2.
    expect(screen.getByText(/0 \/ 2 correct/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /exclude/i })).not.toBeInTheDocument();

    // Grading a blank wrong opens the pinned feedback — which also has no
    // Exclude control.
    fireEvent.change(screen.getByLabelText('Correction for "the John"'), { target: { value: "wrong" } });
    fireEvent.blur(screen.getByLabelText('Correction for "the John"'));
    const sheet = await screen.findByTestId("relearn-grammar-feedback");
    expect(sheet).not.toHaveTextContent(/exclude/i);
    expect(sheet).not.toHaveTextContent(/excluded/i);
    expect(skipWord).not.toHaveBeenCalled();
  });

  // A wrong answer auto-reveals its feedback in the pinned sheet (associated
  // with the blank just graded); a correct answer reveals nothing.
  it("auto-reveals feedback for a wrong blank but not a correct one", async () => {
    const post = "Yesterday the John called me and then I go home.";
    useRelearnStore
      .getState()
      .seedQueue([grammarCard(post, "the John", 1), grammarCard(post, "go", 2)]);
    submitRelearnAnswer.mockImplementation(async (req: { noteId: bigint }) =>
      req.noteId === BigInt(1)
        ? { correct: true, correctAnswer: "John", category: "article", grammarNote: "No article.", reason: "" }
        : { correct: false, correctAnswer: "went", category: "tense", grammarNote: "Past tense.", reason: "not past tense" },
    );
    renderPage();

    // Correct blank → graded, but no feedback sheet auto-opens.
    fireEvent.change(screen.getByLabelText('Correction for "the John"'), { target: { value: "John" } });
    fireEvent.blur(screen.getByLabelText('Correction for "the John"'));
    await screen.findByRole("button", { name: /the John — correct/ });
    expect(screen.queryByTestId("relearn-grammar-feedback")).not.toBeInTheDocument();

    // Wrong blank → feedback sheet auto-opens for THAT blank.
    fireEvent.change(screen.getByLabelText('Correction for "go"'), { target: { value: "gone" } });
    fireEvent.blur(screen.getByLabelText('Correction for "go"'));
    const sheet = await screen.findByTestId("relearn-grammar-feedback");
    expect(sheet).toHaveTextContent("✗ Incorrect");
    expect(sheet).toHaveTextContent("went"); // the suggested fix for the go blank
  });

  // Missed origin-bearing words group into ONE origin family screen (origin
  // header + each missed word), and each word's feedback shows the origin roots
  // with their meanings and the literal gloss — like the etymology family quiz.
  it("groups missed origin words into a family card and shows origin details on feedback", async () => {
    useRelearnStore.getState().seedQueue([
      etymologyCard("describe", 1, "scribo", "to write"),
      etymologyCard("inscribe", 2, "scribo", "to write"),
    ]);
    submitRelearnAnswer.mockResolvedValue({
      correct: false,
      meaning: "to represent in words",
      reason: "not quite",
      literal: 'de "down" + scribo "write" = "write down"',
      wordDetail: {
        originParts: [
          { origin: "scribo", meaning: "to write", language: "Latin", type: "root" },
        ],
      },
    });
    renderPage();

    // One family screen: the origin header (scribo · to write) over the words.
    const post = screen.getByTestId("relearn-origin-post");
    expect(post).toHaveTextContent("scribo");
    expect(post).toHaveTextContent("to write");
    expect(post).toHaveTextContent("describe");
    expect(post).toHaveTextContent("inscribe");
    expect(screen.getByText(/Etymology/)).toBeInTheDocument();

    // Answer one word wrong → its pinned feedback shows the origin breakdown +
    // literal gloss (the etymology feedback), keyed to that word.
    const input = screen.getByLabelText('Meaning for "describe"');
    fireEvent.change(input, { target: { value: "wrong guess" } });
    fireEvent.blur(input);
    const sheet = await screen.findByTestId("relearn-origin-feedback");
    expect(sheet).toHaveTextContent("✗ Incorrect");
    expect(sheet).toHaveTextContent("scribo");
    expect(sheet).toHaveTextContent("to write");
    expect(sheet).toHaveTextContent('de "down" + scribo "write" = "write down"');
    expect(submitRelearnAnswer).toHaveBeenCalledWith(
      expect.objectContaining({ noteId: BigInt(1), answer: "wrong guess", isSkipped: false }),
    );
  });

  // An example's source is shown only once the answer is revealed: never on the
  // answering screen.
  it("lists the card's sources behind a collapsed Sources control, only after the answer", async () => {
    const source = { sourceId: "beta", name: "Beta Sentences", license: "CC BY 2.0 FR", link: "https://beta.example.org/s/1" };
    const meaningSource = { sourceId: "alpha", name: "Alpha Dictionary", license: "CC BY-SA 4.0", link: "https://alpha.example.org/wiki/alpha" };
    useRelearnStore.getState().seedQueue([
      { ...card("alpha"), notebookName: "open-words", examples: [{ text: "The alpha came first.", speaker: "", highlight: "", source }] } as RelearnCard,
    ]);
    submitRelearnAnswer.mockResolvedValue({ correct: true, meaning: "alpha-meaning", reason: "", wordDetail: { fieldSources: { meaning: meaningSource } } });
    renderPage();

    expect(screen.getByText("The alpha came first.")).toBeInTheDocument();
    expect(screen.queryByTestId("feedback-sources")).not.toBeInTheDocument();

    fireEvent.change(screen.getByPlaceholderText("Type the meaning"), { target: { value: "alpha-meaning" } });
    fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    expect(await screen.findByText("✓ Correct")).toBeInTheDocument();
    expect(screen.queryByText(/Beta Sentences/)).not.toBeInTheDocument();
    const control = screen.getByRole("button", { name: /Sources/ });
    expect(control).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(control);
    const list = screen.getByTestId("feedback-sources-list");
    expect(within(list).getAllByRole("listitem").map((li) => li.textContent)).toEqual([
      "Meaning — Alpha Dictionary ↗",
      "Example 1 — Beta Sentences ↗",
      "Licenses: see the notebook ›",
    ]);
    expect(list).not.toHaveTextContent("CC BY");
    expect(within(list).getByRole("link", { name: "Licenses: see the notebook ›" })).toHaveAttribute("href", "/notebooks/open-words?word=alpha");
  });

  it("shows no Sources control when nothing on the card is sourced", async () => {
    useRelearnStore.getState().seedQueue([card("alpha")]);
    submitRelearnAnswer.mockResolvedValue({ correct: true, meaning: "alpha-meaning", reason: "" });
    renderPage();
    fireEvent.change(screen.getByPlaceholderText("Type the meaning"), { target: { value: "alpha-meaning" } });
    fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    expect(await screen.findByText("✓ Correct")).toBeInTheDocument();
    expect(screen.queryByTestId("feedback-sources")).not.toBeInTheDocument();
  });

  it("lists a recognition origin word's sources in its feedback sheet, not while asking", async () => {
    const source = { sourceId: "beta", name: "Beta Novels", license: "Public domain", link: "" };
    useRelearnStore.getState().seedQueue([
      { ...etymologyCard("describe", 1, "scribo", "to write"), notebookName: "open-words", examples: [{ text: "Describe the harbour.", speaker: "", highlight: "", source }] } as RelearnCard,
      etymologyCard("inscribe", 2, "scribo", "to write"),
    ]);
    submitRelearnAnswer.mockResolvedValue({ correct: false, meaning: "to represent in words", reason: "" });
    renderPage();

    expect(screen.getByText("Describe the harbour.")).toBeInTheDocument();
    expect(screen.queryByTestId("feedback-sources")).not.toBeInTheDocument();

    const input = screen.getByLabelText('Meaning for "describe"');
    fireEvent.change(input, { target: { value: "wrong guess" } });
    fireEvent.blur(input);
    const sheet = await screen.findByTestId("relearn-origin-feedback");
    fireEvent.click(within(sheet).getByRole("button", { name: /Sources/ }));
    const list = within(sheet).getByTestId("feedback-sources-list");
    expect(list).toHaveTextContent("Example 1 — Beta Novels");
    expect(list).not.toHaveTextContent("Public domain");
    expect(within(list).getByRole("link", { name: "Licenses: see the notebook ›" })).toHaveAttribute("href", "/notebooks/open-words?word=describe");
  });

  // Relearn persists nothing, so the origin family card never excludes a word:
  // there is no Exclude control anywhere (ungraded row or pinned feedback
  // sheet), and skipWord is never called from Relearn.
  it("never excludes an origin word (no Exclude control, no skipWord)", async () => {
    useRelearnStore.getState().seedQueue([
      etymologyCard("describe", 1, "scribo", "to write"),
      etymologyCard("inscribe", 2, "scribo", "to write"),
    ]);
    submitRelearnAnswer.mockResolvedValue({
      correct: false,
      meaning: "to represent in words",
      reason: "not quite",
    });
    renderPage();
    expect(screen.getByTestId("relearn-origin-post")).toBeInTheDocument();

    // No Exclude control on the ungraded family card.
    expect(screen.queryByRole("button", { name: /exclude/i })).not.toBeInTheDocument();

    // Grading a word wrong opens the pinned feedback — which also has no Exclude.
    const input = screen.getByLabelText('Meaning for "describe"');
    fireEvent.change(input, { target: { value: "wrong guess" } });
    fireEvent.blur(input);
    const sheet = await screen.findByTestId("relearn-origin-feedback");
    expect(sheet).not.toHaveTextContent(/exclude/i);
    expect(skipWord).not.toHaveBeenCalled();
  });

  // A plain vocabulary relearn card must NOT render the etymology origin block
  // (no literal, no Origin header).
  it("does not show the etymology origin block for a vocab card", async () => {
    useRelearnStore.getState().seedQueue([card("alpha")]);
    submitRelearnAnswer.mockResolvedValue({ correct: false, meaning: "the first", reason: "nope" });
    renderPage();

    fireEvent.change(screen.getByPlaceholderText("Type the meaning"), { target: { value: "x" } });
    fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    expect(await screen.findByText("✗ Incorrect")).toBeInTheDocument();
    expect(screen.queryByText("Origin")).not.toBeInTheDocument();
  });

  it("still renders non-grammar relearn cards one per screen", () => {
    useRelearnStore
      .getState()
      .seedQueue([card("alpha"), grammarCard("A the John post.", "the John", 3)]);
    renderPage();
    // The vocab card is its own screen and comes first; the post is a separate
    // screen behind it (not merged into the vocab card).
    expect(screen.getByTestId("relearn-prompt")).toHaveTextContent("alpha");
    expect(screen.queryByTestId("relearn-grammar-post")).not.toBeInTheDocument();
    expect(screen.getByText("2 words left")).toBeInTheDocument();
  });
});
