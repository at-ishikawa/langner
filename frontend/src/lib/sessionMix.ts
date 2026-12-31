// A Notebook words session asks Word → Meaning cards ("standard"), Meaning →
// Word cards ("reverse"), Word → Sentence cards ("sentence") and Roots rounds
// ("roots"). SessionStep is one item of the session's order: its kind and its
// index into that kind's list (the flashcards, the reverse flashcards, the
// sentence cards or the rounds).
export type SessionKind = "standard" | "reverse" | "sentence" | "roots";
export interface SessionStep {
  kind: SessionKind;
  index: number;
}

export interface SessionCounts {
  standard: number;
  reverse: number;
  sentence: number;
  roots: number;
}

function steps(kind: SessionKind, count: number): SessionStep[] {
  return Array.from({ length: count }, (_, index) => ({ kind, index }));
}

// blockSession is the order without mixing: every Meaning → Word card, then
// every Word → Meaning card, then every Word → Sentence card, then the Roots
// rounds.
export function blockSession(counts: SessionCounts): SessionStep[] {
  return [
    ...steps("reverse", counts.reverse),
    ...steps("standard", counts.standard),
    ...steps("sentence", counts.sentence),
    ...steps("roots", counts.roots),
  ];
}

// mixSession interleaves the items of a session with more than one quiz type,
// so the next item's quiz type is unpredictable, while each quiz type keeps its
// own order: the server puts the cards a learner missed first, and the session
// must not shuffle them back in with the rest. Each step picks a quiz type at
// random, weighted by how many of its items are left, and takes that type's
// next item. A Roots round is one item: it goes in whole between the word
// cards. A session of one quiz type keeps its order. rng returns [0, 1).
export function mixSession(counts: SessionCounts, rng: () => number = Math.random): SessionStep[] {
  const kinds: SessionKind[] = ["standard", "reverse", "sentence", "roots"];
  if (kinds.filter((k) => counts[k] > 0).length < 2) return blockSession(counts);
  const next: SessionCounts = { standard: 0, reverse: 0, sentence: 0, roots: 0 };
  const plan: SessionStep[] = [];
  for (let left = kinds.reduce((n, k) => n + counts[k], 0); left > 0; left--) {
    let pick = Math.floor(rng() * left);
    const kind = kinds.find((k) => {
      pick -= counts[k] - next[k];
      return pick < 0;
    })!;
    plan.push({ kind, index: next[kind] });
    next[kind]++;
  }
  return plan;
}

// shuffle returns a shuffled copy of items (Fisher–Yates). rng returns [0, 1).
export function shuffle<T>(items: T[], rng: () => number = Math.random): T[] {
  const out = [...items];
  for (let i = out.length - 1; i > 0; i--) {
    const j = Math.floor(rng() * (i + 1));
    [out[i], out[j]] = [out[j], out[i]];
  }
  return out;
}

// roundSlotAfterFeedback moves a Roots round to the next feedback screen. slot
// is how many word cards come before the round in the mixed order; the round
// is asked once the word answers up to the next multiple of feedbackEvery
// (or the last card) are graded and their feedback shown. So a round never
// interrupts a feedback batch, and the session's first round comes after its
// first feedback screen. Rounds that land on the same screen are asked one
// after another. A session with no word cards keeps its rounds at 0.
export function roundSlotAfterFeedback(slot: number, feedbackEvery: number, cardCount: number): number {
  if (cardCount === 0) return 0;
  const batches = Math.max(1, Math.ceil(slot / feedbackEvery));
  return Math.min(batches * feedbackEvery, cardCount);
}
