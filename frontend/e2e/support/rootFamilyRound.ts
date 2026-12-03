import { expect, type Page } from "@playwright/test";

// The Word Stems fixture's roots: each word's root ("" for the look-alike) and
// each root's meaning. Groups are unlabeled, so a round is solved by giving
// each root its own group in the order the roots are met.
const wordStemsRoots: Record<string, string> = {
  describe: "scribo",
  inscribe: "scribo",
  dictate: "dico",
  predict: "dico",
  dicey: "",
};
const wordStemsMeanings: Record<string, string> = { scribo: "write", dico: "say" };

// isRootFamilyRound reports whether the screen is a root-family sort step.
export async function isRootFamilyRound(page: Page): Promise<boolean> {
  return page
    .getByText(/Sort these words into \d+ groups?/)
    .isVisible()
    .catch(() => false);
}

// solveRootFamilyRound sorts a Word Stems round by root, names each group
// (wrongRoot's group as "wrong on purpose", which the mock grader marks
// incorrect) and checks the answers. It returns once the feedback is shown.
//
// moveAfterNaming re-sorts after naming: it goes back to sorting, moves that
// word into the group of the OTHER root, and names the groups again.
export async function solveRootFamilyRound(page: Page, wrongRoot = "", moveAfterNaming = ""): Promise<void> {
  const pool = page.getByRole("group", { name: "Words to sort", exact: true });
  const words = (await pool.getByRole("button").allTextContents()).map((w) => w.trim());
  const groupOf = new Map<string, number>();
  for (const word of words) {
    const root = wordStemsRoots[word];
    expect(root, `unknown root-family word ${word}`).not.toBeUndefined();
    let target = "Not related";
    if (root) {
      if (!groupOf.has(root)) groupOf.set(root, groupOf.size + 1);
      target = `Group ${groupOf.get(root)}`;
    }
    await page.getByRole("button", { name: word, exact: true }).click();
    await page.getByRole("group", { name: target, exact: true }).click();
  }
  await page.getByRole("button", { name: "Next: name the groups" }).click();
  for (const [root, group] of groupOf) {
    const meaning = root === wrongRoot ? "wrong on purpose" : wordStemsMeanings[root];
    await page.getByLabel(`What does the shared root of Group ${group} mean?`).fill(meaning);
  }
  if (moveAfterNaming) {
    await page.getByRole("button", { name: "Back to sorting" }).click();
    const own = groupOf.get(wordStemsRoots[moveAfterNaming]);
    const other = [...groupOf.values()].find((g) => g !== own);
    await page.getByRole("button", { name: moveAfterNaming, exact: true }).click();
    await page.getByRole("group", { name: `Group ${other}`, exact: true }).click();
    await page.getByRole("button", { name: "Next: name the groups" }).click();
    await expect(page.getByText(new RegExp(`\\b${moveAfterNaming}\\b`)).first()).toBeVisible();
  }
  await page.getByRole("button", { name: "Check answers" }).click();
  await expect(page.getByTestId("root-family-feedback").first()).toBeVisible();
}
