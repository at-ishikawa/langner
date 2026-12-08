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

describe("QuizResultCard", () => {
  it("leads a Word → Meaning answer with the typed meaning and its mark, then the word", () => {
    renderCard({ ...base, quizType: "standard" }, true);
    const lead = screen.getByTestId("result-typed-meaning");
    expect(lead).toHaveTextContent("✓");
    expect(lead).toHaveTextContent("“start a conversation”");
    expect(lead).not.toHaveTextContent("break the ice");
    expect(screen.getByText("for:")).toBeInTheDocument();
    expect(screen.getByText("break the ice")).toBeInTheDocument();
    expect(screen.getByText(/expected ·/)).toBeInTheDocument();
    expect(screen.queryByText(/your answer ·/)).not.toBeInTheDocument();
    expect(screen.getByTestId("result-quiz-type")).toHaveTextContent("Word → Meaning");
  });

  it("marks a wrong typed meaning, not the word", () => {
    renderCard({ ...base, quizType: "standard", correct: false, originalCorrect: false, userAnswer: "to break something" });
    const lead = screen.getByTestId("result-typed-meaning");
    expect(within(lead).getByText("✗")).toBeInTheDocument();
    expect(lead).toHaveTextContent("“to break something”");
  });

  it("keeps the word as the headline of a Meaning → Word answer, the typed word below", () => {
    renderCard({ ...base, quizType: "reverse", userAnswer: "break the ice" }, true);
    expect(screen.queryByTestId("result-typed-meaning")).not.toBeInTheDocument();
    expect(screen.getByText(/your answer ·/)).toBeInTheDocument();
    expect(screen.queryByText("for:")).not.toBeInTheDocument();
    expect(screen.getByTestId("result-quiz-type")).toHaveTextContent("Meaning → Word");
  });
});
