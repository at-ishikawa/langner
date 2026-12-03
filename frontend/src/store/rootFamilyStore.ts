import { create } from "zustand";
import type { RootFamilyRound } from "@/lib/client";

// The Root Family quiz session: the rounds StartRootFamilyQuiz returned. Each
// round is sorted, named and submitted on the quiz page; the server keeps no
// session, so the rounds live here between the start screen and the page.
interface RootFamilyState {
  rounds: RootFamilyRound[];
  setRounds: (rounds: RootFamilyRound[]) => void;
  reset: () => void;
}

export const useRootFamilyStore = create<RootFamilyState>((set) => ({
  rounds: [],
  setRounds: (rounds) => set({ rounds: [...rounds] }),
  reset: () => set({ rounds: [] }),
}));
