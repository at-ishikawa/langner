import { expect, type Page } from "@playwright/test";
import { createBdd } from "playwright-bdd";

const { Then } = createBdd();

Then("the feedback interval shows {int}", async ({ page }, value: number) => {
  await expect(page.getByRole("spinbutton").first()).toHaveValue(String(value));
});

// A Word → Sentence question shows the word (with its pronunciation) and its
// meaning, and asks for a sentence.
Then(
  "I am asked to use {string} meaning {string}",
  async ({ page }, word: string, meaning: string) => {
    await expect(page.getByTestId("sentence-prompt-word")).toHaveText(word);
    await expect(page.getByTestId("sentence-prompt-meaning")).toHaveText(meaning);
    await expect(page.getByPlaceholder("Write a sentence that uses the word")).toBeVisible();
  },
);

function sentenceCard(page: Page, word: string) {
  return page
    .getByTestId("quiz-result-card")
    .filter({ has: page.getByTestId("sentence-word").filter({ hasText: word }) });
}

// corrected "" means no correction is shown (none was needed, or the sentence
// was a miss whose grammar was fine).
Then(
  "the sentence feedback for {string} is {string} with the corrected sentence {string}",
  async ({ page }, word: string, mark: string, corrected: string) => {
    const card = sentenceCard(page, word);
    await expect(card.getByTestId("result-status")).toContainText(mark);
    await expect(card.getByTestId("sentence-meaning")).toBeVisible();
    await expect(card.getByTestId("sentence-reason")).toBeVisible();
    const correctedLine = card.getByText("Corrected", { exact: true });
    if (corrected === "") {
      await expect(correctedLine).toHaveCount(0);
    } else {
      await expect(correctedLine).toBeVisible();
      await expect(card.getByTestId("sentence-yours")).toContainText(corrected);
    }
  },
);

Then(
  "the sentence feedback for {string} shows the mark, the word, my sentence and the example in that order",
  async ({ page }, word: string) => {
    const card = sentenceCard(page, word);
    const order = await card.evaluate((el) =>
      ["result-status", "sentence-word", "sentence-yours", "sentence-model"].map((id) => {
        const node = el.querySelector(`[data-testid="${id}"]`);
        return node ? Array.from(el.querySelectorAll("*")).indexOf(node) : -1;
      }),
    );
    expect(order.every((i) => i >= 0)).toBe(true);
    expect([...order].sort((a, b) => a - b)).toEqual(order);
  },
);

Then("the relearn card asks for a sentence with {string}", async ({ page }, word: string) => {
  await expect(page.getByText("Word → Sentence — use the word in a sentence")).toBeVisible();
  await expect(page.getByTestId("relearn-prompt")).toHaveText(word);
  await expect(page.getByTestId("relearn-sentence-meaning")).toBeVisible();
});

Then(
  "the relearn sentence is {string} with the corrected sentence {string}",
  async ({ page }, mark: string, corrected: string) => {
    const glyph = mark === "Correct" ? "✓ Correct" : "✗ Incorrect";
    await expect(page.getByText(glyph)).toBeVisible();
    await expect(page.getByTestId("sentence-yours")).toBeVisible();
    await expect(page.getByText("Corrected", { exact: true })).toBeVisible();
    await expect(page.getByTestId("sentence-yours")).toContainText(corrected);
  },
);
