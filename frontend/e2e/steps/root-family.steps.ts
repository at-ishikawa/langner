import { expect, type Page } from "@playwright/test";
import { createBdd } from "playwright-bdd";

const { Given, When, Then } = createBdd();

// The Word Stems fixture's answer key: each word's group ("Group 1" for
// scribo, "Group 2" for dico) or "Not related" for the look-alike. The groups
// are unlabeled, so any consistent assignment is a correct sort.
const wordStemsGroups: Record<string, string> = {
  describe: "Group 1",
  inscribe: "Group 1",
  dictate: "Group 2",
  predict: "Group 2",
  dicey: "Not related",
};

Given("I use a phone-width screen", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
});

// The Roots rounds run in the Notebook words session.
Then("I should be on the Notebook words session page", async ({ page }) => {
  await expect(page).toHaveURL(/\/quiz\/vocabulary/);
});

Then("I am asked to sort the words into {int} groups", async ({ page }, n: number) => {
  await expect(page.getByText(`Sort these words into ${n} groups`)).toBeVisible();
});

Then("the page does not scroll sideways", async ({ page }) => {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  );
  expect(overflow).toBeLessThanOrEqual(0);
});

// Tap a word, then tap its group — the phone interaction.
When("I sort the root family words", async ({ page }) => {
  for (const [word, group] of Object.entries(wordStemsGroups)) {
    await page.getByRole("button", { name: word, exact: true }).click();
    await page.getByRole("group", { name: group, exact: true }).click();
    await expect(page.getByRole("group", { name: group, exact: true }).getByText(word, { exact: true })).toBeVisible();
  }
});

When("I go on to name the groups", async ({ page }) => {
  await page.getByRole("button", { name: "Next: name the groups" }).click();
});

When(
  "I name the root of the group with {string} as {string}",
  async ({ page }, word: string, meaning: string) => {
    const group = wordStemsGroups[word];
    await page.getByLabel(`What does the shared root of ${group} mean?`).fill(meaning);
  },
);

When("I go back to sorting", async ({ page }) => {
  await page.getByRole("button", { name: "Back to sorting" }).click();
});

When("I move {string} to {string}", async ({ page }, word: string, group: string) => {
  await page.getByRole("button", { name: word, exact: true }).click();
  await page.getByRole("group", { name: group, exact: true }).click();
  await expect(page.getByRole("group", { name: group, exact: true }).getByText(word, { exact: true })).toBeVisible();
});

// The naming step lists each group's words (in the round's word order).
Then("the group {string} to name lists {string}", async ({ page }, group: string, words: string) => {
  const box = page.getByText(group, { exact: true }).locator("..");
  const shown = (await box.locator("p").nth(1).innerText()).split(",").map((w) => w.trim()).sort();
  expect(shown).toEqual(words.split(",").map((w) => w.trim()).sort());
});

When("I check the root family answers", async ({ page }) => {
  await page.getByRole("button", { name: "Check answers" }).click();
});

function familyCard(page: Page, origin: string) {
  return page.getByTestId("root-family-feedback").filter({ hasText: origin });
}

Then("the root family {string} is sorted and named correctly", async ({ page }, origin: string) => {
  const card = familyCard(page, origin);
  await expect(card.getByText("✓ Sorted")).toBeVisible();
  await expect(card.getByText("✓ Meaning")).toBeVisible();
});

Then("the root family {string} is not sorted correctly", async ({ page }, origin: string) => {
  await expect(familyCard(page, origin).getByText("✗ Sorted")).toBeVisible();
});

Then("the root family {string} is named correctly", async ({ page }, origin: string) => {
  await expect(familyCard(page, origin).getByText("✓ Meaning")).toBeVisible();
});

Then(
  "the feedback says {string} was put in {string} but belongs to {string}",
  async ({ page }, word: string, group: string, origin: string) => {
    await expect(
      familyCard(page, origin).getByText(`You put it in ${group}; it belongs to ${origin}.`),
    ).toBeVisible();
    await expect(familyCard(page, origin).locator('[data-misplaced="true"]').getByText(word, { exact: true })).toBeVisible();
  },
);

Then(
  "the feedback flags {string} as put in another group than {string}",
  async ({ page }, word: string, origin: string) => {
    const card = familyCard(page, origin);
    await expect(card.locator('[data-misplaced="true"]').getByText(word, { exact: true })).toBeVisible();
    await expect(card.getByText(new RegExp(`^You put it in Group \\d+; it belongs to ${origin}\\.$`))).toBeVisible();
  },
);

Then("the root family {string} is named incorrectly", async ({ page }, origin: string) => {
  await expect(familyCard(page, origin).getByText("✗ Meaning")).toBeVisible();
});

Then("the feedback lists the words {string}", async ({ page }, words: string) => {
  for (const word of words.split(",").map((w) => w.trim())) {
    await expect(page.getByTestId("root-family-feedback").getByText(word, { exact: true })).toBeVisible();
  }
});

Then("the feedback shows the note of {string} as {string}", async ({ page }, word: string, note: string) => {
  const member = page.getByTestId("root-family-feedback").getByText(word, { exact: true }).locator("xpath=../..");
  await expect(member.getByTestId("root-family-member-note")).toHaveText(note);
});

Then("the look-alike {string} is shown as not related", async ({ page }, word: string) => {
  await expect(page.getByText(word, { exact: true })).toBeVisible();
  await expect(page.getByText("✓ Not related")).toBeVisible();
});

When("I finish the root family session", async ({ page }) => {
  await page.getByRole("button", { name: "Finish" }).click();
});

// The session summary (/quiz/complete) lists the Roots results under "Roots".
Then("I see the root family session summary", async ({ page }) => {
  await expect(page).toHaveURL(/\/quiz\/complete/);
  await expect(page.getByRole("heading", { name: "Roots" })).toBeVisible();
  await expect(page.getByTestId("root-family-results").getByTestId("root-family-feedback").first()).toBeVisible();
});

// The family card's header 🔊 (the first one on the card — the words' root
// parts follow it).
function rootPronounceButton(page: Page, origin: string) {
  return familyCard(page, origin).getByRole("button", { name: `Play Latin pronunciation of ${origin}` }).first();
}

When("I play the pronunciation of the root {string}", async ({ page }, origin: string) => {
  await rootPronounceButton(page, origin).click();
});

// data-state turns "playing" when the browser fires `playing` (then "played"
// at the end of the clip); "error" would show a coded alert instead.
Then("the root {string} is pronounced without an error", async ({ page }, origin: string) => {
  await expect(rootPronounceButton(page, origin)).toHaveAttribute("data-state", /^(playing|played)$/);
  await expect(familyCard(page, origin).getByRole("alert")).toHaveCount(0);
});

When("I exclude the root family {string} from the quiz", async ({ page }, origin: string) => {
  await familyCard(page, origin).getByRole("button", { name: "Exclude from quiz" }).click();
  await expect(familyCard(page, origin).getByText("Excluded — this root family won't be quizzed.")).toBeVisible();
});

// The etymology notebook page's "Excluded from the Roots quiz" section.
function excludedRoots(page: Page) {
  return page.getByTestId("excluded-root-families");
}

Then("the notebook lists {int} root excluded from the Roots quiz", async ({ page }, n: number) => {
  await expect(excludedRoots(page).getByText(`Excluded from the Roots quiz (${n})`)).toBeVisible();
});

When("I resume the excluded root {string}", async ({ page }, origin: string) => {
  await excludedRoots(page).getByRole("button", { name: "Show" }).click();
  const row = excludedRoots(page).getByTestId("excluded-root-family").filter({ hasText: origin });
  await row.getByRole("button", { name: "Resume" }).click();
});

Then("the notebook lists no root excluded from the Roots quiz", async ({ page }) => {
  await expect(excludedRoots(page)).toHaveCount(0);
});

Then("the quiz start screen lists no excluded roots", async ({ page }) => {
  await expect(page.getByRole("checkbox", { name: /^Roots/ })).toBeChecked();
  // The root families have loaded (Roots is ticked) before checking.
  await page.waitForLoadState("networkidle");
  await expect(page.getByText(/Excluded/)).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Resume" })).toHaveCount(0);
});
