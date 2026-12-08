import { describe, it, expect, vi } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import { BatchFeedback } from "./BatchFeedback";
import type { ResultItem } from "./QuizResultCard";

const mockItems: ResultItem[] = [
  {
    index: 0,
    key: "1",
    entry: "break the ice",
    meaning: "to initiate conversation",
    correct: true,
    originalCorrect: true,
    userAnswer: "start a conversation",
    noteId: BigInt(1),
    learnedAt: "2026-03-16T00:00:00Z",
    attemptId: BigInt(1),
  },
  {
    index: 1,
    key: "2",
    entry: "lose one's temper",
    meaning: "to become angry",
    correct: false,
    originalCorrect: false,
    userAnswer: "to become happy",
    noteId: BigInt(2),
    learnedAt: "2026-03-16T00:00:00Z",
    attemptId: BigInt(2),
  },
];

function renderComponent(props: Partial<Parameters<typeof BatchFeedback>[0]> = {}) {
  const defaults: Parameters<typeof BatchFeedback>[0] = {
    items: mockItems,
    isFinal: false,
    onContinue: vi.fn(),
    onSeeResults: vi.fn(),
    onOverride: vi.fn(),
    onUndo: vi.fn(),
    onSkip: vi.fn(),
    onResume: vi.fn(),
    ...props,
  };
  return render(
    <ChakraProvider value={defaultSystem}>
      <BatchFeedback {...defaults} />
    </ChakraProvider>
  );
}

describe("BatchFeedback", () => {
  it("shows Feedback heading", () => {
    renderComponent({ isFinal: false });
    expect(screen.getByText("Feedback")).toBeInTheDocument();
  });

  it("shows correct and incorrect counts", () => {
    renderComponent();
    expect(screen.getByText("Correct: 1")).toBeInTheDocument();
    expect(screen.getByText("Incorrect: 1")).toBeInTheDocument();
  });

  it("renders each result entry", () => {
    renderComponent();
    expect(screen.getByText("break the ice")).toBeInTheDocument();
    expect(screen.getByText("lose one's temper")).toBeInTheDocument();
  });

  it("shows Continue button when not final", () => {
    renderComponent({ isFinal: false });
    expect(screen.getByRole("button", { name: "Continue" })).toBeInTheDocument();
  });

  it("shows a single See summary button when final (primary)", () => {
    renderComponent({ isFinal: true });
    const buttons = screen.getAllByRole("button", { name: "See summary" });
    expect(buttons).toHaveLength(1);
  });

  it("shows Continue plus a quiet Finish when not final", () => {
    renderComponent({ isFinal: false });
    expect(screen.getByRole("button", { name: "Continue" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Finish" })).toBeInTheDocument();
  });

  it("calls onContinue when Continue clicked", () => {
    const onContinue = vi.fn();
    renderComponent({ onContinue });
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    expect(onContinue).toHaveBeenCalledTimes(1);
  });

  it("calls onSeeResults when See summary clicked (final)", () => {
    const onSeeResults = vi.fn();
    renderComponent({ isFinal: true, onSeeResults });
    fireEvent.click(screen.getByRole("button", { name: "See summary" }));
    expect(onSeeResults).toHaveBeenCalledTimes(1);
  });

  it("calls onSeeResults when the quiet Finish is clicked (not final)", () => {
    const onSeeResults = vi.fn();
    renderComponent({ isFinal: false, onSeeResults });
    fireEvent.click(screen.getByRole("button", { name: "Finish" }));
    expect(onSeeResults).toHaveBeenCalledTimes(1);
  });

  it("renders empty state when no items", () => {
    renderComponent({ items: [] });
    expect(screen.getByText("Correct: 0")).toBeInTheDocument();
    expect(screen.getByText("Incorrect: 0")).toBeInTheDocument();
  });
});

describe("BatchFeedback feedback screen", () => {
  it("shows a word's own note, as written, under its origin breakdown", () => {
    const note = 'Link: carrying → moving things between places. From L. vexanare, "to carry."';
    const parts = [{ origin: "vexanare", type: "root", language: "Latin", meaning: "to carry" }];
    renderComponent({
      items: [
        { ...mockItems[0], entry: "vexanate", originBreakdown: parts, wordDetail: { originParts: parts, note } },
        { ...mockItems[1], entry: "vexantry", originBreakdown: parts, wordDetail: { originParts: parts } },
      ],
    });
    expect(screen.getByText(note)).toBeInTheDocument();
    expect(screen.getAllByTestId("word-note")).toHaveLength(1);
  });

  it("renders the root-level Mark as correct and Exclude buttons", () => {
    renderComponent({ items: mockItems });
    expect(screen.getAllByRole("button", { name: /^Mark as (correct|incorrect)$/ }).length).toBeGreaterThan(0);
    expect(screen.getAllByRole("button", { name: "Exclude" }).length).toBeGreaterThan(0);
  });
});
