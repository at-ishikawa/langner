import { expect, type Locator, type Page } from "@playwright/test";
import { createBdd } from "playwright-bdd";

const { Given, When, Then } = createBdd();

// Chakra v3 wraps Switch.Root and Checkbox.Root in a real <label> tagged with
// data-scope/data-part. That gives us a stable hook even when the visible
// label text appears elsewhere on the page (e.g., the "Turn on Include
// unstudied words" hint shown when the notebook list is empty).
function switchLabel(page: Page, text: string): Locator {
  return page
    .locator('label[data-scope="switch"][data-part="root"]')
    .filter({ hasText: text });
}

function checkboxLabel(page: Page, text: string): Locator {
  return page
    .locator('label[data-scope="checkbox"][data-part="root"]')
    .filter({ hasText: text });
}

// Standard, Reverse and Roots are the parts of the "Notebook words" option:
// checkboxes inside its card. Matched by their descriptions, which no notebook
// name contains.
const DIRECTION_DESCRIPTIONS: Record<string, string> = {
  Standard: "See a word, type its meaning",
  Reverse: "See a meaning, type the word",
  Sentence: "See a word and its meaning, write a sentence that uses it",
  Roots: "Sort words by their root and name it",
};

// chooseDirections opens "Notebook words" and ticks exactly `wanted`.
async function chooseDirections(page: Page, wanted: string[]) {
  const standard = checkboxLabel(page, DIRECTION_DESCRIPTIONS.Standard);
  if (!(await standard.isVisible())) {
    await page.getByText("Notebook words", { exact: true }).click();
  }
  // Tick the wanted ones first so at least one stays ticked throughout.
  const ordered = Object.keys(DIRECTION_DESCRIPTIONS).sort(
    (a, b) => Number(wanted.includes(b)) - Number(wanted.includes(a)),
  );
  for (const name of ordered) {
    const label = checkboxLabel(page, DIRECTION_DESCRIPTIONS[name]);
    if ((await label.locator("input").isChecked()) !== wanted.includes(name)) {
      await label.click();
    }
  }
}

When("I choose the {string} quiz mode", async ({ page }, mode: string) => {
  if (mode in DIRECTION_DESCRIPTIONS) {
    await chooseDirections(page, [mode]);
    return;
  }
  // Each mode card is a clickable Box whose title is the first <Text>.
  await page.getByText(mode, { exact: true }).first().click();
});

When("I choose the Standard and Reverse quiz directions", async ({ page }) => {
  await chooseDirections(page, ["Standard", "Reverse"]);
});

When("I include unstudied words", async ({ page }) => {
  await switchLabel(page, "Include unstudied words").click();
});

// The "Questions per feedback screen" number input is the only number-typed
// input on the quiz hub. Setting it to 1 makes every submitted answer trigger
// a BatchFeedback (batch boundary fires on every card) — useful for tests
// that need a flushBatch call on the very first submission.
When(
  "I set the feedback interval to {int}",
  async ({ page }, value: number) => {
    const input = page.getByPlaceholder("10").first();
    await input.fill(String(value));
  },
);

// Generic Chakra v3 Switch toggle for any labeled switch on /quiz (currently
// used by "List words missing context" on Reverse mode).
When("I enable {string}", async ({ page }, label: string) => {
  await switchLabel(page, label).click();
});

// Clicking the Chakra v3 Checkbox.Root <label> toggles the hidden input. We
// match the label by its visible text (notebook name + review count) using
// `filter`, which avoids accessible-name flakiness from nested <Text> nodes.
When("I select the {string} notebook", async ({ page }, name: string) => {
  await checkboxLabel(page, name).click();
});

// Starting a quiz navigates to /quiz/vocabulary (Standard, Reverse or both)
// or /quiz/freeform. The old /quiz/standard and /quiz/reverse URLs redirect to
// /quiz/vocabulary.
When("I start the quiz", async ({ page }) => {
  await page.getByRole("button", { name: /^start$/i }).click();
});

When("I type the answer {string}", async ({ page }, answer: string) => {
  // AnswerInput renders a single <Input> with placeholder "Type your answer"
  // (standard) or "Type the word" (reverse). The "answer" placeholder isn't
  // shared, so we fall back to the only visible textbox.
  const input = page.getByRole("textbox").first();
  await input.fill(answer);
});

// Freeform vocabulary mode has TWO separate fields: an <Input> for the word
// and a <Textarea> for the meaning. The labels are <Text>, not <label>
// elements, so we scope by the example placeholders that each page hard-codes
// for those inputs.
When("I type the word {string}", async ({ page }, word: string) => {
  await page.getByPlaceholder(/e\.g\., hit the hay/i).fill(word);
});

When("I type the meaning {string}", async ({ page }, meaning: string) => {
  // Vocabulary freeform's "Meaning" input (placeholder "e.g., to go to bed;
  // to sleep").
  await page.getByPlaceholder(/e\.g\., to go to bed/i).first().fill(meaning);
});

When("I submit my answer", async ({ page }) => {
  // The submit button is rendered as "Submit" (AnswerInput) or "Check answer"
  // (vocabulary freeform). Match either one.
  await page
    .getByRole("button", { name: /^(submit|check answer)$/i })
    .first()
    .click();
});

// AnswerInput renders a secondary "Don't Know" button next to Submit when its
// onSkip handler is wired (Standard and Reverse vocabulary quizzes).
When("I skip the card", async ({ page }) => {
  await page.getByRole("button", { name: /^don'?t know$/i }).first().click();
});

// Fail the next BatchSubmitAnswers RPC exactly once so the Standard quiz
// surfaces its "Retry grading" button. Subsequent calls go through as normal,
// letting the test resume after the retry.
//
// route.fulfill with a 500 response is more reliable than route.abort —
// connect-rpc-web converts HTTP errors into client errors that the page's
// `try/catch` around `quizClient.batchSubmitAnswers` actually surfaces.
Given(
  "the next answer submission will fail once",
  async ({ page }) => {
    let failed = false;
    await page.route("**/BatchSubmitAnswers", async (route) => {
      if (!failed) {
        failed = true;
        await route.fulfill({
          status: 500,
          contentType: "application/json",
          body: JSON.stringify({
            code: "internal",
            message: "Mock transient failure",
          }),
        });
        return;
      }
      await route.continue();
    });
  },
);

When("I retry grading", async ({ page }) => {
  await page.getByRole("button", { name: /^retry grading$/i }).first().click();
});

// QuizResultCard renders "Mark as correct"/"Mark as incorrect" depending on
// the card's current state. The standard quiz's mock grader marks every
// non-empty answer correct, so the first such button is always "Mark as
// Incorrect" right after submitting valid answers.
When("I override the first answer", async ({ page }) => {
  await page
    .getByRole("button", { name: /^Mark as (correct|incorrect)$/ })
    .first()
    .click();
});

// QuizResultCard renders an "Exclude" outline button next to the override
// toggle. Clicking it marks the result as skipped on the summary view.
When("I exclude the first answer", async ({ page }) => {
  await page.getByRole("button", { name: /^exclude$/i }).first().click();
});

// Locates the result-card section containing the given entry text. Works
// both for BatchFeedback (multiple QuizResultCards) and FeedbackActions
// (single per-answer feedback in the freeform quiz pages).
//
// Match the entry as a *prefix* rather than an exact text — QuizResultCard
// appends " (overridden)" when the result is overridden, and freeform pages
// inline pronunciation/partOfSpeech in the same <p>. A prefix match still
// uniquely identifies which card we mean while tolerating those suffixes.
function cardSection(page: Page, entry: string): Locator {
  const escaped = entry.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return page
    .getByText(new RegExp("^" + escaped))
    .first()
    .locator(
      "xpath=ancestor::div[" +
        ".//*[" +
        "  normalize-space(.) = 'Exclude'" +
        "  or normalize-space(.) = 'Exclude from quizzes'" +
        "  or normalize-space(.) = 'Resume'" +
        "  or starts-with(normalize-space(.), 'Mark as')" +
        "  or starts-with(normalize-space(.), 'Undo')" +
        "]" +
        "][1]",
    );
}

When(
  "I mark {string} as correct",
  async ({ page }, entry: string) => {
    await cardSection(page, entry)
      .getByRole("button", { name: /^Mark as correct$/ })
      .click();
  },
);

When(
  "I mark {string} as incorrect",
  async ({ page }, entry: string) => {
    await cardSection(page, entry)
      .getByRole("button", { name: /^Mark as incorrect$/ })
      .click();
  },
);

// QuizResultCard uses "Undo override" as a <button>; FeedbackActions uses
// just "Undo" rendered as a clickable <span>. getByText matches both.
When(
  "I undo the override for {string}",
  async ({ page }, entry: string) => {
    await cardSection(page, entry)
      .getByText(/^Undo( override)?$/)
      .first()
      .click();
  },
);

// QuizResultCard uses "Exclude"; FeedbackActions uses "Exclude from quizzes".
When(
  "I exclude {string}",
  async ({ page }, entry: string) => {
    await cardSection(page, entry)
      .getByRole("button", { name: /^Exclude( from Quizzes)?$/ })
      .click();
  },
);

// QuizResultCard renders a "Resume" button once a card is marked skipped.
// Used to clean up state at the end of scenarios that Exclude so later
// scenarios still see the card.
When(
  "I resume {string}",
  async ({ page }, entry: string) => {
    await cardSection(page, entry)
      .getByRole("button", { name: /^Resume$/ })
      .click();
  },
);

When("I resume the first answer", async ({ page }) => {
  await page.getByRole("button", { name: /^resume$/i }).first().click();
});

// Between non-final cards the quiz pages auto-advance — there's no button to
// click. At a batch boundary or the final card, BatchFeedback shows a
// "Continue" or "See summary" button after async grading finishes. Wait for
// either to appear (up to 5s) before deciding it's a non-final card.
When("I continue to the next card", async ({ page }) => {
  const button = page
    .getByRole("button", { name: /^(continue|see summary)$/i })
    .first();
  try {
    await button.waitFor({ state: "visible", timeout: 5000 });
    await button.click();
  } catch {
    // No BatchFeedback button appeared within 5s — non-final card auto-advanced.
  }
});

// "Finish the quiz" should navigate to /quiz/complete. The end-of-session
// control reads "See summary" on the final batch and a quiet "Finish" when
// stopping early; either one routes to the summary. Match both.
When("I finish the quiz", async ({ page }) => {
  await page.getByRole("button", { name: /^(see summary|finish)$/i }).first().click();
});

Then("I see the quiz mode {string}", async ({ page }, mode: string) => {
  await expect(page.getByText(mode, { exact: true }).first()).toBeVisible();
});

Then("I see the card {string}", async ({ page }, entry: string) => {
  // The active card heading is rendered as <Heading size="xl">{card.entry}</Heading>.
  await expect(page.getByRole("heading", { name: entry }).first()).toBeVisible();
});

Then("I see a meaning prompt", async ({ page }) => {
  // Reverse vocabulary shows the meaning in a Heading and asks for the word.
  // The "Word" hint above the input is unique to this view.
  await expect(page.getByPlaceholder(/type the word/i)).toBeVisible();
});

// In a Standard + Reverse session each card names its direction, and each
// result card on the feedback and summary screens is labeled with it.
// The features name the directions Standard / Reverse; the screen shows them
// as Word → Meaning / Meaning → Word.
const DIRECTION_LABELS: Record<string, string> = { Standard: "Word → Meaning", Reverse: "Meaning → Word" };

Then("the question is a {string} question", async ({ page }, direction: string) => {
  await expect(page.getByTestId("quiz-direction")).toContainText(DIRECTION_LABELS[direction]);
});

Then(
  "the results list {int} Standard and {int} Reverse answers",
  async ({ page }, standard: number, reverse: number) => {
    const labels = page.getByTestId("result-quiz-type");
    await expect(labels.filter({ hasText: /^Word → Meaning$/ })).toHaveCount(standard);
    await expect(labels.filter({ hasText: /^Meaning → Word$/ })).toHaveCount(reverse);
  },
);

Then("I should be on the vocabulary quiz page", async ({ page }) => {
  await expect(page).toHaveURL(/\/quiz\/vocabulary$/);
});

Then("I see a freeform answer form", async ({ page }) => {
  await expect(page.getByPlaceholder(/e\.g\., hit the hay/i)).toBeVisible();
  await expect(page.getByPlaceholder(/e\.g\., to go to bed/i)).toBeVisible();
});

Then(
  "the summary shows {int} total words",
  async ({ page }, count: number) => {
    await expect(
      page.getByText(new RegExp(`Answered:\\s*${count}\\s*words?`)),
    ).toBeVisible();
  },
);

// The Quiz Complete summary renders the count next to a fixed "Correct:" /
// "Incorrect:" label. BatchFeedback uses identical labels mid-quiz, so the
// regex is anchored to the exact label.
Then(
  "the summary shows {int} correct {word}",
  async ({ page }, count: number) => {
    await expect(
      page.getByText(new RegExp(`Correct:\\s*${count}\\b`)),
    ).toBeVisible();
  },
);

Then(
  "the summary shows {int} incorrect {word}",
  async ({ page }, count: number) => {
    await expect(
      page.getByText(new RegExp(`Incorrect:\\s*${count}\\b`)),
    ).toBeVisible();
  },
);

// QuizResultCard renders a "your answer · "<text>"" chip when the result has
// a userAnswer set. The etymology branch previously gated this on incorrect
// answers only, so correct etymology cards hid what the user typed. The
// chip's outer <Text> contains both the label and the answer text, so a
// single regex pins them as one element — avoids matching the meaning
// "(writing)" rendered elsewhere on the same card.
Then(
  "I see my answer {string} on the card for {string}",
  async ({ page }, answer: string, entry: string) => {
    const escaped = answer.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    await expect(
      cardSection(page, entry).getByText(
        new RegExp(`your answer.*${escaped}`, "i"),
      ),
    ).toBeVisible();
  },
);

// covers routes: /quiz/standard and /quiz/reverse, the old per-direction
// session URLs that now redirect to /quiz/vocabulary, and /quiz/root-family,
// the old Roots quiz URL that now redirects to /quiz?tab=roots.
Given("I open {string}", async ({ page }, path: string) => {
  await page.goto(path);
});

Then("I should be on the home page", async ({ page }) => {
  await expect(page).toHaveURL(/^https?:\/\/[^/]+\/$/);
});

Then("only the {string} part is ticked", async ({ page }, part: string) => {
  for (const [name, description] of Object.entries(DIRECTION_DESCRIPTIONS)) {
    const input = checkboxLabel(page, description).locator("input");
    if (name === part) await expect(input).toBeChecked();
    else await expect(input).not.toBeChecked();
  }
});

// A combined session mixes its directions in a random order: answer the
// question on screen with the answer for its direction, checking its prompt.
When(
  "I answer whichever question comes: Reverse {string} with {string}, Standard {string} with {string}",
  async ({ page }, reversePrompt: string, reverseAnswer: string, standardPrompt: string, standardAnswer: string) => {
    const direction = page.getByTestId("quiz-direction");
    await expect(direction).toBeVisible();
    const isReverse = (await direction.textContent())?.includes(DIRECTION_LABELS.Reverse) ?? false;
    await expect(page.getByRole("heading", { name: isReverse ? reversePrompt : standardPrompt })).toBeVisible();
    await page.getByRole("textbox").first().fill(isReverse ? reverseAnswer : standardAnswer);
    await page.getByRole("button", { name: /^submit$/i }).first().click();
  },
);
