import { useCallback } from "react";
import { useQuizStore, type ResultQuizType } from "@/store/quizStore";
import { quizClient, QuizType as ProtoQuizType } from "@/lib/client";
import type { ResultItem } from "@/components/QuizResultCard";

function toProtoQuizType(qt: ResultQuizType): ProtoQuizType {
  if (qt === "reverse") return ProtoQuizType.REVERSE;
  if (qt === "freeform") return ProtoQuizType.FREEFORM;
  if (qt === "sentence") return ProtoQuizType.SENTENCE;
  return ProtoQuizType.STANDARD;
}

// The handlers reject when the server can't do what was asked; the result card
// (ResultCardActions) shows that error on the card. The store — and so the
// card — changes only after the server confirms.

// itemQuizType is the quiz type the item's answer was logged under. Every
// vocabulary result item carries one (see quizResultItems); a missing type is a
// wiring bug, so fail instead of guessing a type and changing the wrong log.
function itemQuizType(item: ResultItem): ResultQuizType {
  if (!item.quizType) {
    throw new Error(`result item ${item.key} has no quiz type`);
  }
  return item.quizType;
}

export interface QuizResultActions {
  handleOverride: (item: ResultItem) => Promise<void>;
  handleUndo: (item: ResultItem) => Promise<void>;
  handleSkip: (item: ResultItem) => Promise<void>;
  handleResume: (item: ResultItem) => Promise<void>;
}

// useQuizResultActions returns the per-item result actions. Each action uses
// the item's OWN quiz type, so a combined Standard + Reverse session overrides,
// undoes, excludes and resumes every answer under the type it was logged with.
export function useQuizResultActions(): QuizResultActions {
  const results = useQuizStore((s) => s.results);
  const reverseResults = useQuizStore((s) => s.reverseResults);
  const freeformResults = useQuizStore((s) => s.freeformResults);
  const sentenceResults = useQuizStore((s) => s.sentenceResults);
  const overrideResult = useQuizStore((s) => s.overrideResult);
  const undoOverrideResult = useQuizStore((s) => s.undoOverrideResult);
  const skipResult = useQuizStore((s) => s.skipResult);
  const resumeResult = useQuizStore((s) => s.resumeResult);

  const handleOverride = useCallback(async (item: ResultItem) => {
    if (!item.noteId || !item.attemptId || !item.learnedAt) return;
    const quizType = itemQuizType(item);
    const res = await quizClient.overrideAnswer({
      noteId: item.noteId,
      senseId: item.senseId,
      quizType: toProtoQuizType(quizType),
      learnedAt: item.learnedAt,
      attemptId: item.attemptId,
      markCorrect: !item.correct,
    });
    overrideResult(item.index, quizType, res.nextReviewDate || "", {
      quality: res.originalQuality,
      status: res.originalStatus,
      intervalDays: res.originalIntervalDays,
    });
  }, [overrideResult]);

  const handleUndo = useCallback(async (item: ResultItem) => {
    if (!item.noteId || !item.attemptId || !item.learnedAt) return;
    const quizType = itemQuizType(item);
    const storeResults =
      quizType === "standard" ? results
      : quizType === "reverse" ? reverseResults
      : quizType === "sentence" ? sentenceResults
      : freeformResults;
    const original = storeResults[item.index];
    if (!original?.originalValues) throw new Error("no original answer to restore");
    const res = await quizClient.undoOverrideAnswer({
      noteId: item.noteId,
      senseId: item.senseId,
      quizType: toProtoQuizType(quizType),
      learnedAt: item.learnedAt,
      attemptId: item.attemptId,
      originalQuality: original.originalValues.quality,
      originalStatus: original.originalValues.status,
      originalIntervalDays: original.originalValues.intervalDays,
    });
    undoOverrideResult(item.index, quizType, res.correct, res.nextReviewDate || "");
  }, [results, reverseResults, freeformResults, sentenceResults, undoOverrideResult]);

  const handleSkip = useCallback(async (item: ResultItem) => {
    if (!item.noteId) return;
    const quizType = itemQuizType(item);
    await quizClient.skipWord({ noteId: item.noteId, quizTypes: [toProtoQuizType(quizType)] });
    skipResult(item.index, quizType);
  }, [skipResult]);

  const handleResume = useCallback(async (item: ResultItem) => {
    if (!item.noteId) return;
    const quizType = itemQuizType(item);
    await quizClient.resumeWord({ noteId: item.noteId, quizTypes: [toProtoQuizType(quizType)] });
    resumeResult(item.index, quizType);
  }, [resumeResult]);

  return { handleOverride, handleUndo, handleSkip, handleResume };
}
