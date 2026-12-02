import { useCallback } from "react";
import { useQuizStore, type QuizType } from "@/store/quizStore";
import { quizClient, QuizType as ProtoQuizType } from "@/lib/client";
import type { ResultItem } from "@/components/QuizResultCard";

function toProtoQuizType(qt: QuizType): ProtoQuizType {
  if (qt === "reverse") return ProtoQuizType.REVERSE;
  if (qt === "freeform") return ProtoQuizType.FREEFORM;
  return ProtoQuizType.STANDARD;
}

// The handlers reject when the server can't do what was asked; the result card
// (ResultCardActions) shows that error on the card. The store — and so the
// card — changes only after the server confirms.
export interface QuizResultActions {
  handleOverride: (item: ResultItem) => Promise<void>;
  handleUndo: (item: ResultItem) => Promise<void>;
  handleSkip: (item: ResultItem) => Promise<void>;
  handleResume: (item: ResultItem) => Promise<void>;
}

export function useQuizResultActions(quizType: QuizType): QuizResultActions {
  const results = useQuizStore((s) => s.results);
  const reverseResults = useQuizStore((s) => s.reverseResults);
  const freeformResults = useQuizStore((s) => s.freeformResults);
  const overrideResult = useQuizStore((s) => s.overrideResult);
  const undoOverrideResult = useQuizStore((s) => s.undoOverrideResult);
  const skipResult = useQuizStore((s) => s.skipResult);
  const resumeResult = useQuizStore((s) => s.resumeResult);

  const protoQt = toProtoQuizType(quizType);

  const handleOverride = useCallback(async (item: ResultItem) => {
    if (!item.noteId || !item.attemptId || !item.learnedAt) return;
    const res = await quizClient.overrideAnswer({
      noteId: item.noteId,
      senseId: item.senseId,
      quizType: protoQt,
      learnedAt: item.learnedAt,
      attemptId: item.attemptId,
      markCorrect: !item.correct,
    });
    overrideResult(item.index, quizType, res.nextReviewDate || "", {
      quality: res.originalQuality,
      status: res.originalStatus,
      intervalDays: res.originalIntervalDays,
    });
  }, [protoQt, quizType, overrideResult]);

  const handleUndo = useCallback(async (item: ResultItem) => {
    if (!item.noteId || !item.attemptId || !item.learnedAt) return;
    const storeResults =
      quizType === "standard" ? results
      : quizType === "reverse" ? reverseResults
      : freeformResults;
    const original = storeResults[item.index];
    if (!original?.originalValues) throw new Error("no original answer to restore");
    const res = await quizClient.undoOverrideAnswer({
      noteId: item.noteId,
      senseId: item.senseId,
      quizType: protoQt,
      learnedAt: item.learnedAt,
      attemptId: item.attemptId,
      originalQuality: original.originalValues.quality,
      originalStatus: original.originalValues.status,
      originalIntervalDays: original.originalValues.intervalDays,
    });
    undoOverrideResult(item.index, quizType, res.correct, res.nextReviewDate || "");
  }, [protoQt, quizType, results, reverseResults, freeformResults, undoOverrideResult]);

  const handleSkip = useCallback(async (item: ResultItem) => {
    if (!item.noteId) return;
    await quizClient.skipWord({ noteId: item.noteId, quizTypes: [protoQt] });
    skipResult(item.index, quizType);
  }, [protoQt, quizType, skipResult]);

  const handleResume = useCallback(async (item: ResultItem) => {
    if (!item.noteId) return;
    await quizClient.resumeWord({ noteId: item.noteId, quizTypes: [protoQt] });
    resumeResult(item.index, quizType);
  }, [protoQt, quizType, resumeResult]);

  return { handleOverride, handleUndo, handleSkip, handleResume };
}
