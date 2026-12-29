import { describe, it, expect, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import { QuizResultCard, type ResultItem } from "./QuizResultCard";

function renderCard(item: ResultItem, showQuizType = false) {
  render(
    <ChakraProvider value={defaultSystem}>
      <QuizResultCard
        item={item}
        showQuizType={showQuizType}
        onOverride={vi.fn()}
        onUndo={vi.fn()}
        onSkip={vi.fn()}
        onResume={vi.fn()}
      />
    </ChakraProvider>,
  );
}

const base: ResultItem = {
  index: 0,
  key: "1",
  entry: "break the ice",
  meaning: "to start a friendly conversation",
  correct: true,
  originalCorrect: true,
  userAnswer: "start a conversation",
};

// follows reports whether b comes after a in the document.
const follows = (a: HTMLElement, b: HTMLElement) =>
  Boolean(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);

describe("QuizResultCard", () => {
  it.each([
    { quizType: "standard" as const, label: "Word → Meaning", userAnswer: "start a conversation" },
    { quizType: "reverse" as const, label: "Meaning → Word", userAnswer: "break the ice" },
  ])("shows the mark, then the expected answer, the other side and the typed answer ($label)", ({ quizType, label, userAnswer }) => {
    renderCard({ ...base, quizType, userAnswer }, true);
    const status = screen.getByTestId("result-status");
    const word = screen.getByTestId("result-word");
    const meaning = screen.getByTestId("result-meaning");
    const answer = screen.getByTestId("result-your-answer");

    expect(word).toHaveTextContent("break the ice");
    expect(meaning).toHaveTextContent("to start a friendly conversation");
    expect(answer).toHaveTextContent(`your answer · “${userAnswer}”`);
    // The expected answer leads: the meaning for Word → Meaning, the word for
    // Meaning → Word.
    const [expected, other] = quizType === "standard" ? [meaning, word] : [word, meaning];
    expect(follows(status, expected)).toBe(true);
    expect(follows(expected, other)).toBe(true);
    expect(follows(other, answer)).toBe(true);
    // The mark is at the top of the box, in one place only.
    expect(within(status).getByText("Correct")).toBeInTheDocument();
    expect(screen.getAllByText("Correct")).toHaveLength(1);
    expect(screen.getByTestId("result-quiz-type")).toHaveTextContent(label);
  });

  it("has no Sources control when nothing on the card is sourced", () => {
    renderCard({ ...base, quizType: "standard", contexts: ['"Nobody broke the ice."'], notebookId: "idioms" });
    expect(screen.queryByTestId("feedback-sources")).not.toBeInTheDocument();
  });

  it.each([
    { quizType: "standard" as const },
    { quizType: "reverse" as const },
  ])("lists the card's sources behind one collapsed Sources control, without licenses ($quizType)", async ({ quizType }) => {
    const user = userEvent.setup();
    renderCard({
      ...base,
      quizType,
      notebookId: "open-words",
      contexts: ['"We broke the ice with a joke."', '"Nobody broke the ice."'],
      contextSources: quizType === "standard" ? [{ name: "Beta Sentences", license: "CC BY 2.0 FR", link: "https://beta.example.org/s/7" }, undefined] : undefined,
      wordDetail: { fieldSources: { meaning: { name: "Alpha Dictionary", license: "CC BY-SA 4.0", link: "https://alpha.example.org/wiki/break%20the%20ice" } } },
      originBreakdown: [{ origin: "glorbare", type: "root", meaning: "to gleam", fieldSources: { meaning: { name: "Alpha Dictionary", license: "CC BY-SA 4.0", link: "https://alpha.example.org/wiki/glorbare" } } }],
    });
    const control = screen.getByRole("button", { name: /Sources/ });
    expect(control).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByTestId("feedback-sources-list")).not.toBeInTheDocument();
    // No inline attribution anywhere on the card.
    expect(screen.queryByText(/Alpha Dictionary/)).not.toBeInTheDocument();

    await user.click(control);
    const list = screen.getByTestId("feedback-sources-list");
    const items = within(list).getAllByRole("listitem").map((li) => li.textContent);
    expect(items).toEqual([
      "Meaning — Alpha Dictionary ↗",
      ...(quizType === "standard" ? ["Example 1 — Beta Sentences ↗"] : []),
      "Root glorbare — Alpha Dictionary ↗",
      "Licenses: see the notebook ›",
    ]);
    expect(list).not.toHaveTextContent(/CC BY/);
    expect(within(list).getByRole("link", { name: "Licenses: see the notebook ›" })).toHaveAttribute("href", "/notebooks/open-words?word=break%20the%20ice");
    expect(within(list).getAllByRole("link", { name: "Alpha Dictionary ↗" })[0]).toHaveAttribute("href", "https://alpha.example.org/wiki/break%20the%20ice");
    // It sits after the card's content, before the card's actions.
    expect(follows(screen.getByText(/Nobody broke/), control)).toBe(true);
  });

  it("lists the model sentence's source in Word → Sentence feedback", async () => {
    const user = userEvent.setup();
    renderCard({
      ...base,
      quizType: "sentence",
      notebookId: "idioms",
      modelSentence: { text: "They broke the ice.", source: { name: "Gamma Novels", license: "Public domain", link: "" } },
    });
    await user.click(screen.getByRole("button", { name: /Sources/ }));
    expect(screen.getByTestId("feedback-sources-list")).toHaveTextContent("Example 1 — Gamma Novels");
    expect(screen.getByTestId("feedback-sources-list")).not.toHaveTextContent("Public domain");
  });

  it("marks a wrong typed meaning, not the word", () => {
    renderCard({ ...base, quizType: "standard", correct: false, originalCorrect: false, userAnswer: "to break something" });
    const status = screen.getByTestId("result-status");
    expect(within(status).getByText("✗")).toBeInTheDocument();
    expect(within(status).getByText("Incorrect")).toBeInTheDocument();
    expect(screen.getByTestId("result-your-answer")).toHaveTextContent("“to break something”");
    expect(within(screen.getByTestId("result-word")).queryByText("Incorrect")).not.toBeInTheDocument();
  });

  it("says an empty answer is no answer, and an overridden one is overridden", () => {
    renderCard({ ...base, quizType: "reverse", userAnswer: "", correct: true, originalCorrect: false, isOverridden: true });
    const answer = screen.getByTestId("result-your-answer");
    expect(answer).toHaveTextContent("(no answer)");
    expect(answer).toHaveTextContent("(overridden)");
  });

  it("marks an unsaved answer Not saved", () => {
    renderCard({ ...base, quizType: "standard", saveError: "Couldn't save this answer. (Error QZ-101)" });
    expect(within(screen.getByTestId("result-status")).getByText("Not saved")).toBeInTheDocument();
  });

  it("bolds an idiom's words in its examples, around the words filling a placeholder", () => {
    renderCard({
      ...base,
      entry: "kick someone out",
      quizType: "standard",
      contexts: ['"They kicked the noisy guests out after midnight."'],
    });
    const bold = screen.getAllByText(/^(kicked|out)$/).map((el) => el.textContent);
    expect(bold).toEqual(["kicked", "out"]);
    expect(screen.getByText(/the noisy guests/)).toBeInTheDocument();
  });

  it("says the notebook has no meaning instead of leaving the expected answer blank", () => {
    renderCard({ ...base, quizType: "standard", meaning: "", correct: false, originalCorrect: false, reason: "a different sense" });
    const meaning = screen.getByTestId("result-meaning");
    expect(meaning).toHaveTextContent("(no meaning in the notebook)");
    expect(screen.getByTestId("result-word")).toHaveTextContent("break the ice — a different sense");
    expect(follows(screen.getByTestId("result-status"), meaning)).toBe(true);
    expect(follows(meaning, screen.getByTestId("result-word"))).toBe(true);
  });

  it.each([
    { quizType: "standard" as const, bold: "result-meaning", plain: "result-word" },
    { quizType: "reverse" as const, bold: "result-word", plain: "result-meaning" },
  ])("bolds only the expected answer and puts the reason on the other side ($quizType)", ({ quizType, bold, plain }) => {
    renderCard({ ...base, quizType, reason: "close enough" });
    const expected = screen.getByTestId(bold);
    const other = screen.getByTestId(plain);
    const weight = (el: HTMLElement) => getComputedStyle(el.querySelector("p") ?? el).fontWeight;
    expect(weight(expected)).toMatch(/bold/);
    expect(weight(other)).not.toMatch(/bold/);
    expect(expected).not.toHaveTextContent("close enough");
    expect(within(other).getByTestId("result-reason")).toHaveTextContent("— close enough");
  });
});
