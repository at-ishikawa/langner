import { describe, it, expect, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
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
  ])("shows the word, its meaning, then the typed answer with its mark ($label)", ({ quizType, label, userAnswer }) => {
    renderCard({ ...base, quizType, userAnswer }, true);
    const word = screen.getByTestId("result-word");
    const meaning = screen.getByTestId("result-meaning");
    const answer = screen.getByTestId("result-your-answer");

    expect(word).toHaveTextContent("break the ice");
    expect(meaning).toHaveTextContent("to start a friendly conversation");
    expect(answer).toHaveTextContent(`your answer · “${userAnswer}”`);
    expect(follows(word, meaning)).toBe(true);
    expect(follows(meaning, answer)).toBe(true);
    // The mark is on the typed answer, never on the word.
    expect(within(answer).getByText("Correct")).toBeInTheDocument();
    expect(within(word).queryByText("Correct")).not.toBeInTheDocument();
    expect(screen.getByTestId("result-quiz-type")).toHaveTextContent(label);
  });

  it("marks a wrong typed meaning, not the word", () => {
    renderCard({ ...base, quizType: "standard", correct: false, originalCorrect: false, userAnswer: "to break something" });
    const answer = screen.getByTestId("result-your-answer");
    expect(within(answer).getByText("✗")).toBeInTheDocument();
    expect(within(answer).getByText("Incorrect")).toBeInTheDocument();
    expect(answer).toHaveTextContent("“to break something”");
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
    expect(within(screen.getByTestId("result-your-answer")).getByText("Not saved")).toBeInTheDocument();
  });
});
