import { describe, it, expect } from "vitest";
import { standardResultToItem } from "./quizResultItems";
import type { QuizResult } from "@/store/quizStore";

describe("standardResultToItem", () => {
  it("keeps where each origin part's meaning came from for the feedback breakdown", () => {
    const alpha = { name: "Alpha Dictionary", license: "CC BY-SA 4.0", link: "https://alpha.example.org/wiki/glorbare" };
    const item = standardResultToItem(
      {
        noteId: 1n, entry: "glorbant", meaning: "softly gleaming", correct: true, answer: "softly gleaming", reason: "",
        wordDetail: { originParts: [{ origin: "glorbare", type: "root", language: "Latin", meaning: "to gleam", fieldSources: { meaning: alpha } }] },
      } as unknown as QuizResult,
      0,
    );
    expect(item.originBreakdown).toEqual([
      { origin: "glorbare", type: "root", language: "Latin", meaning: "to gleam", fieldSources: { meaning: alpha } },
    ]);
  });
});
