import { describe, it, expect } from "vitest";
import { blockSession, mixSession, roundSlotAfterFeedback, shuffle, type SessionStep } from "./sessionMix";

// seededRng is a small deterministic generator (mulberry32).
function seededRng(seed: number): () => number {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

const counts = { standard: 6, reverse: 5, sentence: 0, roots: 3 };

// runs is how many blocks of one kind the order has (3 for a block order).
const runs = (plan: SessionStep[]) => plan.filter((s, i) => i === 0 || s.kind !== plan[i - 1].kind).length;

const sorted = (plan: SessionStep[]) =>
  plan.map((s) => `${s.kind}:${s.index}`).sort();

describe("mixSession", () => {
  it("keeps every item exactly once (the counts are unchanged)", () => {
    for (let seed = 1; seed <= 50; seed++) {
      const plan = mixSession(counts, seededRng(seed));
      expect(sorted(plan)).toEqual(sorted(blockSession(counts)));
    }
  });

  it("does not group the items by quiz type", () => {
    const plan = mixSession(counts, seededRng(7));
    expect(runs(blockSession(counts))).toBe(3);
    expect(runs(plan)).toBeGreaterThan(3);

    // Over many sessions every kind leads, and the kinds switch often.
    const firstKinds = new Set<string>();
    let totalRuns = 0;
    for (let seed = 1; seed <= 200; seed++) {
      const p = mixSession(counts, seededRng(seed));
      firstKinds.add(p[0].kind);
      totalRuns += runs(p);
    }
    expect(firstKinds).toEqual(new Set(["standard", "reverse", "roots"]));
    expect(totalRuns / 200).toBeGreaterThan(6);
  });

  it("keeps each quiz type's own order (the server's missed-first order)", () => {
    for (let seed = 1; seed <= 100; seed++) {
      const plan = mixSession(counts, seededRng(seed));
      for (const kind of ["standard", "reverse", "roots"] as const) {
        const indexes = plan.filter((s) => s.kind === kind).map((s) => s.index);
        expect(indexes).toEqual([...Array(counts[kind]).keys()]);
      }
    }
  });

  it("interleaves the quiz types rather than putting one after another", () => {
    // Ten items of each of three kinds: a mix switches kinds far more often
    // than the three runs of the block order.
    let interleaved = 0;
    for (let seed = 1; seed <= 100; seed++) {
      const plan = mixSession({ standard: 10, reverse: 10, sentence: 10, roots: 0 }, seededRng(seed));
      if (runs(plan) > 10) interleaved++;
    }
    expect(interleaved).toBeGreaterThan(90);
  });

  it("keeps the order of a session of one quiz type", () => {
    expect(mixSession({ standard: 3, reverse: 0, sentence: 0, roots: 0 }, seededRng(1))).toEqual(
      blockSession({ standard: 3, reverse: 0, sentence: 0, roots: 0 }),
    );
  });
});

describe("Word → Sentence in a session", () => {
  const withSentences = { standard: 2, reverse: 2, sentence: 3, roots: 1 };

  it("asks every sentence card once, mixed in with the other kinds", () => {
    const kinds = new Set<string>();
    for (let seed = 1; seed <= 100; seed++) {
      const plan = mixSession(withSentences, seededRng(seed));
      expect(sorted(plan)).toEqual(sorted(blockSession(withSentences)));
      kinds.add(plan[0].kind);
    }
    expect(kinds).toEqual(new Set(["standard", "reverse", "sentence", "roots"]));
  });

  it("puts the sentence cards after the two directions without mixing", () => {
    expect(blockSession(withSentences).map((s) => s.kind)).toEqual([
      "reverse", "reverse", "standard", "standard", "sentence", "sentence", "sentence", "roots",
    ]);
  });

  it("keeps the order of a Word → Sentence-only session", () => {
    const only = { standard: 0, reverse: 0, sentence: 3, roots: 0 };
    expect(mixSession(only, seededRng(3))).toEqual(blockSession(only));
  });
});

describe("shuffle", () => {
  it("returns a permutation and leaves its input alone", () => {
    const items = [1, 2, 3, 4, 5];
    const out = shuffle(items, seededRng(11));
    expect([...out].sort()).toEqual(items);
    expect(items).toEqual([1, 2, 3, 4, 5]);
  });
});

describe("roundSlotAfterFeedback", () => {
  it("moves a round to the next feedback screen", () => {
    // 10 questions per feedback screen, 100 word cards.
    expect(roundSlotAfterFeedback(3, 10, 100)).toBe(10);
    expect(roundSlotAfterFeedback(10, 10, 100)).toBe(10);
    expect(roundSlotAfterFeedback(11, 10, 100)).toBe(20);
    expect(roundSlotAfterFeedback(57, 10, 100)).toBe(60);
  });

  it("never opens the session with a round: the first one follows the first feedback screen", () => {
    expect(roundSlotAfterFeedback(0, 10, 100)).toBe(10);
  });

  it("puts a round after the last card when no full batch is left", () => {
    expect(roundSlotAfterFeedback(95, 10, 98)).toBe(98);
    expect(roundSlotAfterFeedback(0, 10, 4)).toBe(4);
  });

  it("keeps the rounds of a session without word cards at the start", () => {
    expect(roundSlotAfterFeedback(0, 10, 0)).toBe(0);
  });
});
