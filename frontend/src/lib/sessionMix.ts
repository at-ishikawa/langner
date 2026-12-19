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

// mixSession shuffles every item of a session with more than one quiz type
// together (Fisher–Yates), so the next item's quiz type and notebook are
// unpredictable. A Roots round is one item: it goes in whole between the word
// cards. A session of one quiz type keeps its order. rng returns [0, 1).
export function mixSession(counts: SessionCounts, rng: () => number = Math.random): SessionStep[] {
  const plan = blockSession(counts);
  const kinds = [counts.standard, counts.reverse, counts.sentence, counts.roots].filter((n) => n > 0).length;
  return kinds > 1 ? shuffle(plan, rng) : plan;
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
