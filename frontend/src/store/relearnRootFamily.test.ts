import { beforeEach, describe, expect, it } from "vitest";
import {
  relearnCountLabel,
  rootFamilyRetry,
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

describe("rootFamilyRetry", () => {
  it("returns null when every target was right, even if a companion was wrong", () => {
    expect(rootFamilyRetry(item([glorb, vexan], [glorb]), result({ glorbare: true, vexanare: false }))).toBeNull();
  });

  it("keeps only the wrong targets (and their look-alikes) when that still leaves something to sort", () => {
    const retry = rootFamilyRetry(
      item([glorb, vexan, plimt], [glorb, vexan, plimt], ["glorbin"]),
      result({ glorbare: false, vexanare: true, plimtor: true }, [{ word: "glorbin", looksLike: "glorbare" }]),
    );
    expect(retry?.targets).toEqual([glorb]);
    expect(retry?.round.families).toEqual([glorb]);
    expect(retry?.round.words).toEqual(["glorbify", "glorpish", "glorbin"]);
    expect(retry?.round.hasNotRelatedGroup).toBe(true);
    expect(retry?.attempt).toBe(1);
    expect(retry?.notebookNames).toEqual({ nb: "Invented Roots" });
  });

  it("drops right targets but keeps companions", () => {
    const retry = rootFamilyRetry(
      item([glorb, vexan, plimt], [glorb, vexan]),
      result({ glorbare: false, vexanare: true, plimtor: true }),
    );
    expect(retry?.round.families).toEqual([glorb, plimt]);
    expect(retry?.round.words).toEqual(["glorbify", "glorpish", "plimtic", "plimtomania"]);
    expect(retry?.targets).toEqual([glorb]);
  });

  it("keeps every family when the wrong one alone would have nothing to sort against", () => {
    const retry = rootFamilyRetry(
      item([glorb, vexan], [glorb, vexan], ["glorbin"]),
      result({ glorbare: true, vexanare: false }, [{ word: "glorbin", looksLike: "glorbare" }]),
    );
    expect(retry?.round.families).toEqual([glorb, vexan]);
    expect(retry?.round.words).toEqual(["glorbify", "glorpish", "vexanate", "vexantry", "glorbin"]);
    expect(retry?.targets).toEqual([vexan]);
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

  it("re-queues the wrong targets at the back until they are right", () => {
    const first = item([glorb, vexan], [glorb, vexan]);
    useRelearnStore.getState().seedQueue([{ entry: "a" } as RelearnCard], [serverRound(first)]);
    useRelearnStore.getState().resolveFront(true);

    const pass1 = rootFamilyRetry(first, result({ glorbare: true, vexanare: false }));
    useRelearnStore.getState().completeRootFamilyRound(pass1, 1);
    let s = useRelearnStore.getState();
    expect(s.queue).toHaveLength(1);
    expect(s.queue[0].kind === "roots" && s.queue[0].roots.targets).toEqual([vexan]);
    expect(s.clearedFamilies).toBe(1);
    expect(s.totalAnswers).toBe(3);

    useRelearnStore.getState().completeRootFamilyRound(null, 1);
    s = useRelearnStore.getState();
    expect(s.queue).toHaveLength(0);
    expect(s.clearedFamilies).toBe(2);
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
