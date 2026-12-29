import type {
  QuizResult,
  ReverseQuizResult,
  FreeformResult,
  SentenceResult,
  WordDetail,
} from "@/store/quizStore";
import type { OriginPartDisplay, ResultItem } from "@/components/QuizResultCard";

function buildOriginBreakdown(detail?: WordDetail): OriginPartDisplay[] | undefined {
  return detail?.originParts?.map((p) => ({
    origin: p.origin,
    meaning: p.meaning,
    language: p.language,
    type: p.type,
    fieldSources: p.fieldSources,
  }));
}

export function standardResultToItem(r: QuizResult, index: number): ResultItem {
  return {
    index,
    key: `standard-${r.noteId.toString()}`,
    quizType: "standard",
    notebookId: r.notebookName,
    entry: r.entry,
    meaning: r.meaning,
    correct: r.correct,
    contexts: r.contexts,
    contextSources: r.contextSources,
    noteId: r.noteId,
    senseId: r.senseId,
    learnedAt: r.learnedAt,
    attemptId: r.attemptId,
    isOverridden: r.isOverridden,
    isSkipped: r.isSkipped,
    originalCorrect: r.isOverridden ? !r.correct : r.correct,
    images: r.images,
    userAnswer: r.answer,
    reason: r.reason,
    pronunciation: r.wordDetail?.pronunciation,
    partOfSpeech: r.wordDetail?.partOfSpeech,
    originBreakdown: buildOriginBreakdown(r.wordDetail),
    wordDetail: r.wordDetail,
    saveError: r.saveError,
  };
}

export function reverseResultToItem(r: ReverseQuizResult, index: number): ResultItem {
  return {
    index,
    key: `reverse-${r.noteId.toString()}`,
    quizType: "reverse",
    notebookId: r.notebookName,
    entry: r.expression,
    meaning: r.meaning,
    correct: r.correct,
    contexts: r.contexts,
    noteId: r.noteId,
    senseId: r.senseId,
    learnedAt: r.learnedAt,
    attemptId: r.attemptId,
    isOverridden: r.isOverridden,
    isSkipped: r.isSkipped,
    originalCorrect: r.isOverridden ? !r.correct : r.correct,
    images: r.images,
    userAnswer: r.answer,
    reason: r.reason,
    pronunciation: r.wordDetail?.pronunciation,
    partOfSpeech: r.wordDetail?.partOfSpeech,
    originBreakdown: buildOriginBreakdown(r.wordDetail),
    wordDetail: r.wordDetail,
    saveError: r.saveError,
  };
}

export function freeformResultToItem(r: FreeformResult, index: number): ResultItem {
  return {
    index,
    key: r.noteId ? `freeform-${r.noteId.toString()}-${index}` : `freeform-${index}`,
    quizType: "freeform",
    notebookId: r.notebookName,
    entry: r.word,
    meaning: r.meaning,
    correct: r.correct,
    contexts: r.contexts,
    noteId: r.noteId,
    senseId: r.senseId,
    learnedAt: r.learnedAt,
    attemptId: r.attemptId,
    isOverridden: r.isOverridden,
    isSkipped: r.isSkipped,
    originalCorrect: r.isOverridden ? !r.correct : r.correct,
    images: r.images,
    userAnswer: r.answer,
    reason: r.reason,
    pronunciation: r.wordDetail?.pronunciation,
    partOfSpeech: r.wordDetail?.partOfSpeech,
    originBreakdown: buildOriginBreakdown(r.wordDetail),
    wordDetail: r.wordDetail,
  };
}

// sentenceResultToItem shows a Word → Sentence answer: its first notebook
// example is the model sentence (the card shows no other contexts).
export function sentenceResultToItem(r: SentenceResult, index: number): ResultItem {
  const model = r.examples[0];
  return {
    index,
    key: `sentence-${r.noteId.toString()}`,
    quizType: "sentence",
    notebookId: r.notebookName,
    entry: r.entry,
    originalEntry: r.originalEntry,
    meaning: r.meaning,
    correct: r.correct,
    noteId: r.noteId,
    senseId: r.senseId,
    learnedAt: r.learnedAt,
    attemptId: r.attemptId,
    isOverridden: r.isOverridden,
    isSkipped: r.isSkipped,
    originalCorrect: r.isOverridden ? !r.correct : r.correct,
    userAnswer: r.answer,
    reason: r.reason,
    correctedSentence: r.correctedSentence,
    grammarNote: r.grammarNote,
    modelSentence: model ? { text: model.text, speaker: model.speaker, highlight: model.highlight, source: model.source } : undefined,
    pronunciation: r.wordDetail?.pronunciation,
    partOfSpeech: r.wordDetail?.partOfSpeech,
    originBreakdown: buildOriginBreakdown(r.wordDetail),
    wordDetail: r.wordDetail,
    saveError: r.saveError,
  };
}
