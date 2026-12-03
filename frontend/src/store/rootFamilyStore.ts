import { create } from "zustand";
import type { RootFamilyResult, RootFamilyRound } from "@/lib/client";
import type { RootFamilyRoundResult } from "@/components/RootFamilyFeedback";

// The Roots part of a Notebook words session: the rounds StartRootFamilyQuiz
// returned and the graded results of the rounds answered so far. The server
// keeps no session, so the rounds live here between the start screen and the
// session page, and the results until the summary.
interface RootFamilyState {
  rounds: RootFamilyRound[];
  results: RootFamilyRoundResult[];
  setRounds: (rounds: RootFamilyRound[]) => void;
  addResult: (result: RootFamilyRoundResult) => void;
  // updateFamily replaces one family result (after Mark as correct / Undo /
  // Exclude / Resume on the summary).
  updateFamily: (roundIndex: number, familyIndex: number, family: RootFamilyResult) => void;
  reset: () => void;
}

export const useRootFamilyStore = create<RootFamilyState>((set) => ({
  rounds: [],
  results: [],
  setRounds: (rounds) => set({ rounds: [...rounds], results: [] }),
  addResult: (result) => set((s) => ({ results: [...s.results, result] })),
  updateFamily: (roundIndex, familyIndex, family) =>
    set((s) => ({
      results: s.results.map((r, i) =>
        i === roundIndex ? { ...r, families: r.families.map((f, j) => (j === familyIndex ? family : f)) } : r,
      ),
    })),
  reset: () => set({ rounds: [], results: [] }),
}));
