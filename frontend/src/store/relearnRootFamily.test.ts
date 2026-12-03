import { beforeEach, describe, expect, it } from "vitest";
import {
  relearnCountLabel,
  rootFamilyRetryItems,
  useRelearnStore,
  type RelearnRootFamilyItem,
} from "./relearnStore";
import type {
  RelearnCard,
  RelearnRootFamilyRound,
  RootFamilyKey,
  RootFamilyLookAlikeResult,
  RootFamilyResult,
  RootFamilyRound,
} from "@/lib/client";

// Invented roots and words only.
const key = (origin: string) => ({ notebookId: "nb", origin, language: "Latin", sense: "" }) as RootFamilyKey;
const glorb = key("glorbare");
const vexan = key("vexanare");
const plimt = key("plimtor");

const wordsOf: Record<string, string[]> = {
  glorbare: ["glorbify", "glorpish"],
  vexanare: ["vexanate", "vexantry"],
  plimtor: ["plimtic", "plimtomania"],
};

function item(families: RootFamilyKey[], targets: RootFamilyKey[], lookAlikes: string[] = []): RelearnRootFamilyItem {
  const words = [...families.flatMap((k) => wordsOf[k.origin]), ...lookAlikes];
  return {
    round: { families, words, hasNotRelatedGroup: lookAlikes.length > 0 } as unknown as RootFamilyRound,
    targets,
    notebookNames: { nb: "Invented Roots" },
    attempt: 0,
  };
}

function result(correct: Record<string, boolean>, lookAlikes: { word: string; looksLike: string }[] = []) {
  return {
    families: Object.entries(correct).map(
      ([origin, ok]) =>
        ({
          key: key(origin),
          origin,
          correct: ok,
          members: wordsOf[origin].map((word) => ({ word, inRound: true })),
        }) as unknown as RootFamilyResult,
    ),
    lookAlikes: lookAlikes as unknown as RootFamilyLookAlikeResult[],
  };
}

describe("rootFamilyRetryItems", () => {
  it("queues the server's retry rounds one attempt later", () => {
    const fresh = item([glorb, plimt], [glorb]);
    const items = rootFamilyRetryItems(
      [{ round: fresh.round, targets: [glorb], notebookNames: fresh.notebookNames } as unknown as RelearnRootFamilyRound],
      2,
    );
    expect(items).toEqual([{ round: fresh.round, targets: [glorb], notebookNames: { nb: "Invented Roots" }, attempt: 3 }]);
  });
});

describe("completeRootFamilyRound", () => {
  beforeEach(() => useRelearnStore.getState().reset());

  const serverRound = (it: RelearnRootFamilyItem) =>
    ({ round: it.round, targets: it.targets, notebookNames: it.notebookNames }) as unknown as RelearnRootFamilyRound;

  it("seeds root-family rounds after the word screens", () => {
    useRelearnStore.getState().seedQueue([{ entry: "a" } as RelearnCard], [serverRound(item([glorb, vexan], [glorb]))]);
    expect(useRelearnStore.getState().queue.map((q) => q.kind)).toEqual(["card", "roots"]);
  });

  it("re-queues the retry rounds at the back and remembers the relearned families", () => {
    const first = item([glorb, vexan], [glorb, vexan]);
    useRelearnStore.getState().seedQueue([{ entry: "a" } as RelearnCard], [serverRound(first)], 24);
    expect(useRelearnStore.getState().windowHours).toBe(24);
    useRelearnStore.getState().resolveFront(true);

    // vexanare relearned; glorbare wrong, retried with another family.
    const retry = { ...item([glorb, plimt], [glorb]), attempt: 1 };
    useRelearnStore.getState().completeRootFamilyRound([retry], [vexan]);
    let s = useRelearnStore.getState();
    expect(s.queue).toEqual([{ kind: "roots", roots: retry }]);
    expect(s.clearedFamilies).toBe(1);
    expect(s.relearnedFamilies).toEqual([vexan]);
    expect(s.totalAnswers).toBe(3);

    useRelearnStore.getState().completeRootFamilyRound([], [glorb]);
    s = useRelearnStore.getState();
    expect(s.queue).toHaveLength(0);
    expect(s.clearedFamilies).toBe(2);
    expect(s.relearnedFamilies).toEqual([vexan, glorb]);
    expect(s.clearedCount).toBe(1);
    expect(s.totalAnswers).toBe(4);
  });
});

describe("relearnCountLabel", () => {
  it("names words and root families", () => {
    expect(relearnCountLabel(2, 0)).toBe("2 words");
    expect(relearnCountLabel(0, 1)).toBe("1 root family");
    expect(relearnCountLabel(1, 2)).toBe("1 word and 2 root families");
  });
});
