import { create } from "zustand";
import type { RootFamilyRound } from "@/lib/client";
import type { RootFamilyRoundResult, RoundUpdate } from "@/components/RootFamilyFeedback";

// The Roots part of a Notebook words session: the rounds StartRootFamilyQuiz
// returned and the graded results of the rounds answered so far. The server
// keeps no session, so the rounds live here between the start screen and the
// session page, and the results until the summary.
interface RootFamilyState {
  rounds: RootFamilyRound[];
  results: RootFamilyRoundResult[];
  setRounds: (rounds: RootFamilyRound[]) => void;
  addResult: (result: RootFamilyRoundResult) => void;
  // updateResult changes one round result (Mark as correct / Undo / Exclude /
  // Resume on the summary). A result keeps its marks and exclusions, so the
  // summary shows Undo for a meaning marked during the session.
  updateResult: (roundIndex: number, update: RoundUpdate) => void;
  reset: () => void;
}

export const useRootFamilyStore = create<RootFamilyState>((set) => ({
  rounds: [],
  results: [],
  setRounds: (rounds) => set({ rounds: [...rounds], results: [] }),
  addResult: (result) => set((s) => ({ results: [...s.results, result] })),
  updateResult: (roundIndex, update) =>
    set((s) => ({ results: s.results.map((r, i) => (i === roundIndex ? update(r) : r)) })),
  reset: () => set({ rounds: [], results: [] }),
}));
