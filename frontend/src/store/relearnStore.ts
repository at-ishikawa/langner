import { create } from "zustand";
import {
  QuizType,
  type RelearnCard,
  type RelearnRootFamilyRound,
  type RootFamilyKey,
  type RootFamilyLookAlikeResult,
  type RootFamilyResult,
  type RootFamilyRound,
} from "@/lib/client";
import { rootFamilyKeyId } from "@/lib/rootFamily";

// The Relearn Quiz is a client-driven loop over a working queue. The existing
// quiz store advances a fixed list with a monotonically increasing index and
// has no requeue primitive, so the loop lives in this dedicated store.
//
// A queue entry is one SCREEN, not one card:
//
//   - a vocab / etymology / reverse card is one screen (RelearnItem "card"),
//   - a journal post's due grammar corrections are ONE screen (RelearnItem
//     "post") holding every due blank of that post, so relearn presents the
//     post once and drills all its blanks progressively — exactly like the
//     live grammar quiz — instead of re-showing the whole post per blank.
//
// Loop rule for a card: the front card is the current one; a correct answer
// removes it (and increments clearedCount), a wrong or skipped answer moves it
// to the back so it comes around again later in the same session. An origin
// family screen mirrors this at the GROUP level (completeOrigin): the words
// answered correctly clear, and the words answered wrong re-queue as a smaller
// family screen at the back so they come around again this session — the origin
// loop only ends once every word in it is answered correctly. A grammar post
// mirrors this too (completeGrammarPost): the blanks answered correctly clear,
// and the blanks answered wrong re-queue as a smaller post — same post text,
// only the still-missed blanks — at the back, so they are re-drilled this
// session until every blank of the post is answered correctly. The session ends
// when the queue is empty. totalAnswers counts every answer (it exceeds
// clearedCount because re-queued cards/words/blanks are answered more than once).
//
// A root-family round (RelearnItem "roots") is a Roots quiz round of recently
// missed root families (its targets) plus, when needed, companion families that
// keep the sort meaningful. It mirrors the loop too (completeRootFamilyRound):
// the targets answered correctly clear, the wrong ones re-queue at the back as a
// smaller round (rootFamilyRetry) until each is answered correctly. A
// companion's result is never counted.
//
// Relearn persists nothing regardless: re-queuing only reshapes this session's
// working queue (no backend write, no skip/exclude), so a blank not answered
// correctly is still due next session too.

// RelearnPostGroup is one journal post shown once, with its due corrections as
// inline blanks answered progressively. Every blank of a post carries the same
// full post text (RelearnCard.content), so content is the group key.
export interface RelearnPostGroup {
  content: string;
  blanks: RelearnCard[];
  // attempt counts how many times this post has been (re-)queued: 0 on first
  // appearance, +1 each time its still-wrong blanks re-queue. It is not shown —
  // it only makes the React key of a re-queued post unique so the grammar post
  // remounts fresh (a post whose wrong blanks are the SAME set would otherwise
  // keep the same key, and its per-blank grading state, on retry). Mirrors
  // RelearnOriginGroup.attempt.
  attempt: number;
}

// RelearnOriginGroup is one etymology origin shown once, with the missed words
// that share it listed as a family. Every card of the group carries the same
// originText + originMeaning (the grouping key); type/language head the origin.
// Presentation only — each word still grades through its own SubmitRelearnAnswer
// call keyed by its note_id, exactly like a recognition card.
export interface RelearnOriginGroup {
  originText: string;
  originMeaning: string;
  type: string;
  language: string;
  // englishForms are the origin's English combining-form spellings (e.g. the
  // Latin root "liber" → ["lib", "liv"]). A per-origin value, so it is taken
  // from the first card of the group and shown on the origin header.
  englishForms: string[];
  // relatedWords are the OTHER words sharing this origin that are NOT drilled on
  // this card — display-only reference (word + short meaning) shown AFTER
  // answering. A per-origin value taken from the first card of the group; the
  // backend already excludes the drilled words and any excluded sibling.
  relatedWords: RelearnCard["relatedWords"];
  words: RelearnCard[];
  // attempt counts how many times this origin family has been (re-)queued: 0 on
  // first appearance, +1 each time its still-wrong words re-queue. It is not
  // shown — it only makes the React key of a re-queued family unique so the
  // origin screen remounts fresh (a family whose wrong words are the SAME set
  // would otherwise keep the same key, and its per-word grading state, on retry).
  attempt: number;
}

// RelearnRootFamilyItem is one Relearn root-family round: the round to sort
// and name, and which of its families are being relearned (targets; the other
// families are companions). attempt makes a re-queued round's React key unique
// (mirrors RelearnOriginGroup.attempt).
export interface RelearnRootFamilyItem {
  round: RootFamilyRound;
  targets: RootFamilyKey[];
  // notebookNames names the notebook of every family in the round (a
  // companion may come from another notebook).
  notebookNames: Record<string, string>;
  attempt: number;
}

export type RelearnItem =
  | { kind: "card"; card: RelearnCard }
  | { kind: "post"; post: RelearnPostGroup }
  | { kind: "origin"; group: RelearnOriginGroup }
  | { kind: "roots"; roots: RelearnRootFamilyItem };

// rootFamilyRetry is the smaller round the wrongly answered targets of a graded
// round re-queue as, or null when every target was right. It keeps the wrong
// targets and the companions with their words, and the look-alikes of the kept
// families; the targets answered right drop out — unless that would leave a
// single family with nothing to sort against, in which case every family stays
// (the right ones now as companions) — the original round, whose companions
// already came from the server's companion pool, so it stays sortable. The
// round's words are reused, so the server resolves it exactly like the
// original.
export function rootFamilyRetry(
  item: RelearnRootFamilyItem,
  result: { families: RootFamilyResult[]; lookAlikes: RootFamilyLookAlikeResult[] },
): RelearnRootFamilyItem | null {
  const targetIds = new Set(item.targets.map(rootFamilyKeyId));
  const wrong = new Set(
    result.families.filter((f) => targetIds.has(rootFamilyKeyId(f.key)) && !f.correct).map((f) => rootFamilyKeyId(f.key)),
  );
  if (wrong.size === 0) return null;
  const familyOfWord = new Map<string, string>();
  for (const f of result.families) {
    for (const m of f.members) if (m.inRound) familyOfWord.set(m.word, rootFamilyKeyId(f.key));
  }
  const lookAlikeOf = new Map(result.lookAlikes.map((la) => [la.word, la.looksLike]));
  const build = (families: RootFamilyKey[]) => {
    const ids = new Set(families.map(rootFamilyKeyId));
    const origins = new Set(families.map((k) => k.origin));
    const words = item.round.words.filter((w) =>
      lookAlikeOf.has(w) ? origins.has(lookAlikeOf.get(w) ?? "") : ids.has(familyOfWord.get(w) ?? ""),
    );
    const hasLookAlikes = words.some((w) => lookAlikeOf.has(w));
    return { families, words, hasLookAlikes };
  };
  let kept = build(
    item.round.families.filter((k) => wrong.has(rootFamilyKeyId(k)) || !targetIds.has(rootFamilyKeyId(k))),
  );
  if (kept.families.length < 2 && !kept.hasLookAlikes) kept = build(item.round.families);
  return {
    round: { ...item.round, families: kept.families, words: kept.words, hasNotRelatedGroup: kept.hasLookAlikes },
    targets: item.targets.filter((k) => wrong.has(rootFamilyKeyId(k))),
    notebookNames: item.notebookNames,
    attempt: item.attempt + 1,
  };
}

// relearnCountLabel names what is left to relearn, e.g. "2 words",
// "1 root family", "2 words and 1 root family".
export function relearnCountLabel(words: number, families: number): string {
  const w = `${words} ${words === 1 ? "word" : "words"}`;
  const f = `${families} ${families === 1 ? "root family" : "root families"}`;
  if (families === 0) return w;
  if (words === 0) return f;
  return `${w} and ${f}`;
}

interface RelearnState {
  queue: RelearnItem[];
  // clearedCount counts cleared words; clearedFamilies cleared root families.
  clearedCount: number;
  clearedFamilies: number;
  totalAnswers: number;
  seedQueue: (cards: RelearnCard[], rootFamilyRounds?: RelearnRootFamilyRound[]) => void;
  resolveFront: (correct: boolean) => void;
  completeGrammarPost: (wrongBlanks: RelearnCard[], correctCount: number) => void;
  completeOrigin: (wrongWords: RelearnCard[], correctCount: number) => void;
  completeRootFamilyRound: (retry: RelearnRootFamilyItem | null, correctCount: number) => void;
  reset: () => void;
}

// groupIntoItems turns the flat pool the server returns into per-screen items:
// recognition/reverse cards stay one-per-screen; grammar corrections that share
// a post fold into a single post screen; etymology-origin cards that share an
// origin fold into a single origin family screen — all in first-seen order.
function groupIntoItems(cards: RelearnCard[]): RelearnItem[] {
  const items: RelearnItem[] = [];
  const postByContent = new Map<string, RelearnPostGroup>();
  const originByKey = new Map<string, RelearnOriginGroup>();
  for (const card of cards) {
    if (card.sourceQuizType === QuizType.GRAMMAR) {
      const existing = postByContent.get(card.content);
      if (existing) {
        existing.blanks.push(card);
        continue;
      }
      const post: RelearnPostGroup = { content: card.content, blanks: [card], attempt: 0 };
      postByContent.set(card.content, post);
      items.push({ kind: "post", post });
      continue;
    }
    if (card.sourceQuizType === QuizType.ETYMOLOGY_ORIGIN) {
      const key = `${card.originText} ${card.originMeaning}`;
      const existing = originByKey.get(key);
      if (existing) {
        existing.words.push(card);
        continue;
      }
      const group: RelearnOriginGroup = {
        originText: card.originText,
        originMeaning: card.originMeaning,
        type: card.type,
        language: card.language,
        englishForms: card.englishForms ?? [],
        relatedWords: card.relatedWords ?? [],
        words: [card],
        attempt: 0,
      };
      originByKey.set(key, group);
      items.push({ kind: "origin", group });
      continue;
    }
    items.push({ kind: "card", card });
  }
  return items;
}

const initialState = {
  queue: [] as RelearnItem[],
  clearedCount: 0,
  clearedFamilies: 0,
  totalAnswers: 0,
};

// rootFamilyItems turns the server's root-family rounds into queue items; they
// follow the word screens.
function rootFamilyItems(rounds: RelearnRootFamilyRound[]): RelearnItem[] {
  return rounds.flatMap((r) =>
    r.round
      ? [{ kind: "roots" as const, roots: { round: r.round, targets: r.targets, notebookNames: r.notebookNames, attempt: 0 } }]
      : [],
  );
}

export const useRelearnStore = create<RelearnState>((set) => ({
  ...initialState,
  seedQueue: (cards, rootFamilyRounds = []) =>
    set({
      queue: [...groupIntoItems(cards), ...rootFamilyItems(rootFamilyRounds)],
      clearedCount: 0,
      clearedFamilies: 0,
      totalAnswers: 0,
    }),
  resolveFront: (correct) =>
    set((state) => {
      if (state.queue.length === 0) {
        return {};
      }
      const [front, ...rest] = state.queue;
      if (correct) {
        return {
          queue: rest,
          clearedCount: state.clearedCount + 1,
          totalAnswers: state.totalAnswers + 1,
        };
      }
      return {
        queue: [...rest, front],
        totalAnswers: state.totalAnswers + 1,
      };
    }),
  // completeGrammarPost ends one pass over the front grammar post. Every blank
  // was answered this pass, so it counts as many attempts as the post has blanks
  // (totalAnswers) and clears the ones answered correctly this pass
  // (clearedCount). The still-wrong blanks re-queue as a smaller post at the BACK
  // — same post text, only the missed blanks — so they come around again this
  // session and each blank clears exactly once, when it is finally right (mirrors
  // completeOrigin at the post level). When every blank was correct there is
  // nothing to re-queue and the post is dropped.
  completeGrammarPost: (wrongBlanks, correctCount) =>
    set((state) => {
      const [front, ...rest] = state.queue;
      if (!front || front.kind !== "post") {
        return {};
      }
      const counts = {
        clearedCount: state.clearedCount + correctCount,
        totalAnswers: state.totalAnswers + front.post.blanks.length,
      };
      if (wrongBlanks.length === 0) {
        return { ...counts, queue: rest };
      }
      const retry: RelearnItem = {
        kind: "post",
        post: { ...front.post, blanks: wrongBlanks, attempt: front.post.attempt + 1 },
      };
      return { ...counts, queue: [...rest, retry] };
    }),
  // completeOrigin ends one pass over the front origin family. Every word in the
  // family was answered this pass, so it counts as many attempts as the family
  // has words (totalAnswers) and clears the ones answered correctly this pass
  // (clearedCount). The still-wrong words re-queue as a smaller family screen at
  // the BACK — same origin header, only the missed words — so they come around
  // again this session and each word clears exactly once, when it is finally
  // right (mirrors resolveFront's card loop, at the group level). When every
  // word was correct there is nothing to re-queue and the family is dropped.
  completeOrigin: (wrongWords, correctCount) =>
    set((state) => {
      const [front, ...rest] = state.queue;
      if (!front || front.kind !== "origin") {
        return {};
      }
      const counts = {
        clearedCount: state.clearedCount + correctCount,
        totalAnswers: state.totalAnswers + front.group.words.length,
      };
      if (wrongWords.length === 0) {
        return { ...counts, queue: rest };
      }
      const retry: RelearnItem = {
        kind: "origin",
        group: { ...front.group, words: wrongWords, attempt: front.group.attempt + 1 },
      };
      return { ...counts, queue: [...rest, retry] };
    }),
  // completeRootFamilyRound ends one pass over the front root-family round:
  // each target was answered once (totalAnswers), the right ones clear
  // (clearedFamilies), and retry — the wrong targets' smaller round, see
  // rootFamilyRetry — re-queues at the BACK. A null retry drops the round.
  completeRootFamilyRound: (retry, correctCount) =>
    set((state) => {
      const [front, ...rest] = state.queue;
      if (!front || front.kind !== "roots") {
        return {};
      }
      const counts = {
        clearedFamilies: state.clearedFamilies + correctCount,
        totalAnswers: state.totalAnswers + front.roots.targets.length,
      };
      if (!retry) {
        return { ...counts, queue: rest };
      }
      return { ...counts, queue: [...rest, { kind: "roots", roots: retry }] };
    }),
  reset: () => set(initialState),
}));
