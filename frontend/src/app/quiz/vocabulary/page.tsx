"use client";

import React, { useEffect, useMemo, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import {
  Box,
  Button,
  Heading,
  Spinner,
  Text,
  VStack,
} from "@chakra-ui/react";
import {
  quizClient,
  messageForActionError,
  messageForRpcError,
  type SubmitAnswerResponse,
  type SubmitReverseAnswerResponse,
  type SubmitSentenceAnswerResponse,
} from "@/lib/client";
import { useQuizStore, type Flashcard, type ReverseFlashcard, type SentenceFlashcard } from "@/store/quizStore";
import { useRootFamilyStore } from "@/store/rootFamilyStore";
import RootFamilyRoundCard from "@/components/RootFamilyRoundCard";
import { QuizScaffold } from "@/components/QuizScaffold";
import { AnswerInput } from "@/components/AnswerInput";
import { BatchFeedback } from "@/components/BatchFeedback";
import { PronounceButton } from "@/components/PronounceButton";
import type { ResultItem } from "@/components/QuizResultCard";
import { standardResultToItem, reverseResultToItem, sentenceResultToItem } from "@/lib/quizResultItems";
import { useQuizResultActions } from "@/lib/useQuizResultActions";
import { responseTimeSince } from "@/lib/responseTime";
import { highlightExpression } from "@/lib/highlight";
import { MEANING_TO_WORD, WORD_TO_MEANING, WORD_TO_SENTENCE } from "@/lib/quizTypeLabels";
import { blockSession, roundSlotAfterFeedback } from "@/lib/sessionMix";

// The Notebook words session: Standard cards (see a word, type its meaning),
// Reverse cards (see a meaning, type the word), Sentence cards (see a word and
// its meaning, write a sentence that uses it) and Roots rounds (sort words by
// their root, name it), any mix in one session. Each answer goes to its own
// part's RPC and is logged under its own quiz type (Roots per root family).
//
// The cards and rounds come in the order the start screen mixed
// (quizStore.sessionPlan, lib/sessionMix): Standard, Reverse and Sentence
// cards interleaved, each part keeping the server's order (missed cards
// first). A word due both ways is still asked once (the backend asks it in
// Standard only). A Roots round goes in whole right after a feedback screen:
// each round moves from its mixed position to the next feedback screen
// (roundSlotAfterFeedback), so a round never cuts a feedback batch short and
// rounds landing on the same screen are asked one after another. Without a
// plan (an empty sessionPlan) the session runs in blocks: Reverse, then
// Standard, then Roots.

type QuizPhase =
  | "answering"
  | "grading"
  | "grading-failed"
  | "synonym-retry"
  | "retry-grading"
  | "batch-feedback"
  | "roots";

type SessionCard =
  | { direction: "standard"; card: Flashcard }
  | { direction: "reverse"; card: ReverseFlashcard }
  | { direction: "sentence"; card: SentenceFlashcard };

interface AnswerFields {
  answer: string;
  displayAnswer: string;
  responseTimeMs: bigint;
  isSkipped?: boolean;
}

type StandardAnswer = AnswerFields & { direction: "standard"; card: Flashcard };
type ReverseAnswer = AnswerFields & { direction: "reverse"; card: ReverseFlashcard };
type SentenceAnswer = AnswerFields & { direction: "sentence"; card: SentenceFlashcard };
type BufferedAnswer = StandardAnswer | ReverseAnswer | SentenceAnswer;

// PendingBatch is one feedback batch on its way to the server. A direction's
// responses are kept as soon as its RPC succeeds, so retrying after a partial
// failure resubmits only the direction that failed and never saves an answer
// twice. Nothing reaches the store until every answer in the batch is graded.
interface PendingBatch {
  answers: BufferedAnswer[];
  standard?: SubmitAnswerResponse[];
  reverse?: SubmitReverseAnswerResponse[];
  sentence?: SubmitSentenceAnswerResponse[];
}

interface RetrySlot {
  reverseIndex: number; // index into the batch's reverse answers
  originalAnswer: string;
}

interface BatchRef {
  quizType: "standard" | "reverse" | "sentence";
  index: number; // into results / reverseResults
}

const isStandard = (a: BufferedAnswer): a is StandardAnswer => a.direction === "standard";
const isReverse = (a: BufferedAnswer): a is ReverseAnswer => a.direction === "reverse";
const isSentence = (a: BufferedAnswer): a is SentenceAnswer => a.direction === "sentence";

function standardRequest(a: StandardAnswer) {
  return {
    noteId: a.card.noteId,
    answer: a.answer,
    responseTimeMs: a.responseTimeMs,
    isSkipped: a.isSkipped ?? false,
    // Echo the quizzed notebook so a word shared across notebooks (one
    // sense_id) resolves its feedback card to the right notebook.
    notebookName: a.card.notebookName,
  };
}

function reverseRequest(a: ReverseAnswer) {
  return {
    noteId: a.card.noteId,
    answer: a.answer,
    responseTimeMs: a.responseTimeMs,
    isSkipped: a.isSkipped ?? false,
    notebookName: a.card.notebookName,
  };
}

function sentenceRequest(a: SentenceAnswer) {
  return {
    noteId: a.card.noteId,
    sentence: a.answer,
    responseTimeMs: a.responseTimeMs,
    isSkipped: a.isSkipped ?? false,
    notebookName: a.card.notebookName,
  };
}

// expectAll fails a batch whose response doesn't answer every request, so a
// short reply is reported instead of leaving answers silently ungraded.
function expectAll<T>(responses: T[], sent: number): T[] {
  if (responses.length !== sent) {
    throw new Error(`expected ${sent} graded answers, got ${responses.length}`);
  }
  return responses;
}

export default function VocabularyQuizPage() {
  const router = useRouter();
  const flashcards = useQuizStore((s) => s.flashcards);
  const reverseFlashcards = useQuizStore((s) => s.reverseFlashcards);
  const sentenceFlashcards = useQuizStore((s) => s.sentenceFlashcards);
  const quizType = useQuizStore((s) => s.quizType);
  const currentIndex = useQuizStore((s) => s.currentIndex);
  const results = useQuizStore((s) => s.results);
  const reverseResults = useQuizStore((s) => s.reverseResults);
  const sentenceResults = useQuizStore((s) => s.sentenceResults);
  const feedbackInterval = useQuizStore((s) => s.feedbackInterval);
  const submitResult = useQuizStore((s) => s.submitResult);
  const submitReverseResult = useQuizStore((s) => s.submitReverseResult);
  const submitSentenceResult = useQuizStore((s) => s.submitSentenceResult);
  const nextCard = useQuizStore((s) => s.nextCard);
  const sessionPlan = useQuizStore((s) => s.sessionPlan);
  const rounds = useRootFamilyStore((s) => s.rounds);
  const addRootResult = useRootFamilyStore((s) => s.addResult);

  const combined = quizType === "combined";
  // The session order: the word cards in the order they are asked, and the
  // Roots rounds in theirs, each with how many cards come before it (slot).
  const { cards, roundOrder, roundSlots } = useMemo(() => {
    const standard = quizType === "standard" || combined ? flashcards : [];
    const reverse = quizType === "reverse" || combined ? reverseFlashcards : [];
    const sentence = sentenceFlashcards;
    const counts = { standard: standard.length, reverse: reverse.length, sentence: sentence.length, roots: rounds.length };
    const plan =
      sessionPlan.length === counts.standard + counts.reverse + counts.sentence + counts.roots ? sessionPlan : blockSession(counts);
    const order: SessionCard[] = [];
    const roundIdx: number[] = [];
    const slots: number[] = [];
    for (const step of plan) {
      if (step.kind === "roots") {
        roundIdx.push(step.index);
        slots.push(order.length);
      } else if (step.kind === "standard") {
        order.push({ direction: "standard", card: standard[step.index] });
      } else if (step.kind === "sentence") {
        order.push({ direction: "sentence", card: sentence[step.index] });
      } else {
        order.push({ direction: "reverse", card: reverse[step.index] });
      }
    }
    return {
      cards: order,
      roundOrder: roundIdx,
      roundSlots: slots.map((slot) => roundSlotAfterFeedback(slot, feedbackInterval, order.length)),
    };
  }, [quizType, combined, flashcards, reverseFlashcards, sentenceFlashcards, rounds.length, sessionPlan, feedbackInterval]);

  // A session that opens with a Roots round starts on it.
  const [phase, setPhase] = useState<QuizPhase>(() => (roundSlots[0] === 0 ? "roots" : "answering"));
  const [answer, setAnswer] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [retryQueueIdx, setRetryQueueIdx] = useState(0);
  const [batchRefs, setBatchRefs] = useState<BatchRef[]>([]);
  const [roundIndex, setRoundIndex] = useState(0);

  const bufferRef = useRef<BufferedAnswer[]>([]);
  const pendingRef = useRef<PendingBatch | null>(null);
  const retrySlotsRef = useRef<RetrySlot[]>([]);
  const retryAnswersRef = useRef<Record<number, ReverseAnswer>>({});
  const startTimeRef = useRef<number>(0);
  const inputRef = useRef<HTMLInputElement>(null);

  const { handleOverride, handleUndo, handleSkip: handleItemSkip, handleResume } =
    useQuizResultActions();


  useEffect(() => {
    if (cards.length === 0 && rounds.length === 0) {
      router.push("/");
    }
  }, [cards, rounds, router]);

  useEffect(() => {
    startTimeRef.current = Date.now();
    setAnswer("");
    if (phase === "answering" || phase === "synonym-retry") {
      setTimeout(() => inputRef.current?.focus(), 50);
    }
  }, [currentIndex, phase, retryQueueIdx]);

  const batchItems = useMemo(
    (): ResultItem[] =>
      batchRefs.map((ref) =>
        ref.quizType === "standard"
          ? standardResultToItem(results[ref.index], ref.index)
          : ref.quizType === "sentence"
            ? sentenceResultToItem(sentenceResults[ref.index], ref.index)
            : reverseResultToItem(reverseResults[ref.index], ref.index),
      ),
    [batchRefs, results, reverseResults, sentenceResults],
  );

  if (cards.length === 0 && rounds.length === 0) return null;

  // A session with no word cards is all Roots rounds.
  const activePhase: QuizPhase = cards.length === 0 ? "roots" : phase;
  const total = cards.length + rounds.length;
  // roundDueAt reports whether the next Roots round comes after slot cards.
  const roundDueAt = (slot: number) => roundIndex < roundSlots.length && roundSlots[roundIndex] === slot;
  const position = (activePhase === "roots" ? roundSlots[roundIndex] : currentIndex) + roundIndex + 1;
  const progress = (position / total) * 100;
  const current = cards[currentIndex];
  const isFinalCard = currentIndex + 1 >= cards.length;
  // Results are labeled with their kind when the session mixes kinds.
  const kindCount = new Set([...cards.map((c) => c.direction), ...(rounds.length > 0 ? ["roots"] : [])]).size;
  const labelKinds = combined || kindCount > 1;

  const commitBatch = (batch: PendingBatch) => {
    const refs: BatchRef[] = [];
    let s = 0;
    let r = 0;
    let w = 0;
    for (const a of batch.answers) {
      if (isSentence(a)) {
        const res = batch.sentence![w++];
        refs.push({ quizType: "sentence", index: useQuizStore.getState().sentenceResults.length });
        submitSentenceResult({
          noteId: a.card.noteId,
          notebookName: a.card.notebookName,
          // An unsaved answer's response carries no card, so show the word the
          // learner was asked to use.
          entry: res.error ? a.card.entry : res.entry,
          originalEntry: a.card.originalEntry,
          meaning: res.error ? a.card.meaning : res.meaning,
          answer: a.answer,
          correct: res.correct,
          reason: res.reason,
          correctedSentence: res.correctedSentence,
          grammarNote: res.grammarNote,
          examples: res.error ? a.card.examples : res.examples,
          wordDetail: res.wordDetail,
          learnedAt: res.learnedAt || undefined,
          attemptId: res.attemptId || undefined,
          senseId: res.senseId || undefined,
          saveError: res.error || undefined,
        });
      } else if (isStandard(a)) {
        const res = batch.standard![s++];
        refs.push({ quizType: "standard", index: useQuizStore.getState().results.length });
        submitResult({
          noteId: a.card.noteId,
          notebookName: a.card.notebookName,
          entry: a.card.entry,
          answer: a.displayAnswer,
          correct: res.correct,
          meaning: res.meaning,
          reason: res.reason,
          contexts: a.card.examples.map((ex) => (ex.speaker ? `${ex.speaker}: "${ex.text}"` : `"${ex.text}"`)),
          contextSources: a.card.examples.map((ex) => ex.source),
          wordDetail: res.wordDetail,
          learnedAt: res.learnedAt || undefined,
          attemptId: res.attemptId || undefined,
          senseId: res.senseId || undefined,
          images: res.images.length > 0 ? res.images : undefined,
          saveError: res.error || undefined,
        });
      } else {
        const res = batch.reverse![r];
        const retry = retryAnswersRef.current[r];
        r++;
        refs.push({ quizType: "reverse", index: useQuizStore.getState().reverseResults.length });
        submitReverseResult({
          noteId: a.card.noteId,
          notebookName: a.card.notebookName,
          answer: retry ? `${a.displayAnswer} -> ${retry.displayAnswer}` : a.displayAnswer,
          correct: res.correct,
          expression: res.expression,
          // An unsaved answer's response carries no card, so show the meaning
          // the learner was asked about.
          meaning: res.error ? a.card.meaning : res.meaning,
          reason: res.reason,
          contexts: res.contexts ?? [],
          wordDetail: res.wordDetail,
          learnedAt: res.learnedAt || undefined,
          attemptId: res.attemptId || undefined,
          senseId: res.senseId || undefined,
          images: res.images.length > 0 ? res.images : undefined,
          saveError: res.error || undefined,
        });
      }
    }
    pendingRef.current = null;
    retrySlotsRef.current = [];
    retryAnswersRef.current = {};
    setBatchRefs(refs);
    setPhase("batch-feedback");
  };

  // startSynonymRetry asks again for every Reverse answer the grader called a
  // synonym of the word (a valid word, but not the one asked for).
  const startSynonymRetry = (batch: PendingBatch) => {
    const reverseAnswers = batch.answers.filter(isReverse);
    const slots: RetrySlot[] = [];
    (batch.reverse ?? []).forEach((res, i) => {
      if (res.classification === "synonym") {
        slots.push({ reverseIndex: i, originalAnswer: reverseAnswers[i].displayAnswer });
      }
    });
    if (slots.length === 0) {
      commitBatch(batch);
      return;
    }
    retrySlotsRef.current = slots;
    retryAnswersRef.current = {};
    setRetryQueueIdx(0);
    setPhase("synonym-retry");
  };

  const gradePending = async () => {
    const batch = pendingRef.current;
    if (!batch) return;
    setPhase("grading");
    setError(null);
    const standardAnswers = batch.answers.filter(isStandard);
    const reverseAnswers = batch.answers.filter(isReverse);
    const sentenceAnswers = batch.answers.filter(isSentence);
    // A direction with no answers in this batch (or already graded) sends nothing.
    const [standardRes, reverseRes, sentenceRes] = await Promise.allSettled([
      batch.standard || standardAnswers.length === 0
        ? Promise.resolve(batch.standard ?? [])
        : quizClient
            .batchSubmitAnswers({ answers: standardAnswers.map(standardRequest) })
            .then((res) => expectAll(res.responses, standardAnswers.length)),
      batch.reverse || reverseAnswers.length === 0
        ? Promise.resolve(batch.reverse ?? [])
        : quizClient
            .batchSubmitReverseAnswers({ answers: reverseAnswers.map(reverseRequest) })
            .then((res) => expectAll(res.responses, reverseAnswers.length)),
      batch.sentence || sentenceAnswers.length === 0
        ? Promise.resolve(batch.sentence ?? [])
        : quizClient
            .batchSubmitSentenceAnswers({ answers: sentenceAnswers.map(sentenceRequest) })
            .then((res) => expectAll(res.responses, sentenceAnswers.length)),
    ]);
    if (standardRes.status === "fulfilled") batch.standard = standardRes.value;
    if (reverseRes.status === "fulfilled") batch.reverse = reverseRes.value;
    if (sentenceRes.status === "fulfilled") batch.sentence = sentenceRes.value;

    const failures: string[] = [];
    for (const [label, res] of [
      [WORD_TO_MEANING, standardRes],
      [MEANING_TO_WORD, reverseRes],
      [WORD_TO_SENTENCE, sentenceRes],
    ] as const) {
      if (res.status === "rejected") {
        // A Word → Sentence failure comes with its error code (SNT-1xx), shown as is.
        const message = messageForActionError(res.reason, messageForRpcError(res.reason, "Couldn't grade your answers. Try again."));
        failures.push(labelKinds ? `${label}: ${message}` : message);
      }
    }
    if (failures.length > 0) {
      setError(failures.join(" "));
      setPhase("grading-failed");
      return;
    }
    startSynonymRetry(batch);
  };

  const gradeRetries = async () => {
    const batch = pendingRef.current;
    if (!batch?.reverse) return;
    setPhase("retry-grading");
    setError(null);
    const slots = retrySlotsRef.current;
    const firstAnswers = batch.answers.filter(isReverse);
    try {
      const res = await quizClient.batchSubmitReverseAnswers({
        answers: slots.map((slot) => ({
          ...reverseRequest(retryAnswersRef.current[slot.reverseIndex]),
          acceptSynonymAsCorrect: true,
          // The first answer, the one graded a synonym, is recorded with the retry.
          synonymAnswer: firstAnswers[slot.reverseIndex].answer,
        })),
      });
      const responses = expectAll(res.responses, slots.length);
      slots.forEach((slot, j) => {
        const retryRes = responses[j];
        const initial = batch.reverse![slot.reverseIndex];
        // An accepted-on-retry synonym is saved by the backend; carry the
        // retry's attempt (attemptId / learnedAt / nextReviewDate) through — it
        // is the saved attempt the feedback card's override button rewrites.
        // Graded otherwise, or not saved (retryRes.error), the retry's response
        // replaces the first one.
        batch.reverse![slot.reverseIndex] =
          retryRes.classification === "synonym"
            ? {
                ...initial,
                correct: true,
                reason: retryRes.reason + " (accepted on retry)",
                learnedAt: retryRes.learnedAt,
                nextReviewDate: retryRes.nextReviewDate,
                attemptId: retryRes.attemptId,
              }
            : retryRes;
      });
      commitBatch(batch);
    } catch (err) {
      setError(messageForRpcError(err, "Couldn't grade your retries. Try again."));
      setPhase("synonym-retry");
    }
  };

  const recordAndAdvance = (entry: BufferedAnswer) => {
    bufferRef.current = [...bufferRef.current, entry];
    const isBatchBoundary = (currentIndex + 1) % feedbackInterval === 0;
    if (isFinalCard || isBatchBoundary || roundDueAt(currentIndex + 1)) {
      pendingRef.current = { answers: bufferRef.current };
      bufferRef.current = [];
      void gradePending();
    } else {
      nextCard();
    }
  };

  const recordCurrent = (fields: AnswerFields) => {
    recordAndAdvance(
      current.direction === "standard"
        ? { ...fields, direction: "standard", card: current.card }
        : current.direction === "sentence"
          ? { ...fields, direction: "sentence", card: current.card }
          : { ...fields, direction: "reverse", card: current.card },
    );
  };

  const handleSubmit = () => {
    if (phase !== "answering" || !answer.trim()) return;
    const userAnswer = answer.trim();
    recordCurrent({
      answer: userAnswer,
      displayAnswer: userAnswer,
      responseTimeMs: responseTimeSince(startTimeRef.current),
    });
  };

  // "Don't know" is a normal wrong attempt (is_skipped), never an exclusion.
  const handleSkip = () => {
    if (phase !== "answering") return;
    recordCurrent({
      answer: "",
      displayAnswer: "(skipped)",
      responseTimeMs: responseTimeSince(startTimeRef.current),
      isSkipped: true,
    });
  };

  const currentRetrySlot =
    phase === "synonym-retry" && retryQueueIdx < retrySlotsRef.current.length
      ? retrySlotsRef.current[retryQueueIdx]
      : null;
  const retryCard = currentRetrySlot
    ? pendingRef.current?.answers.filter(isReverse)[currentRetrySlot.reverseIndex]?.card
    : undefined;

  const recordRetryAndAdvance = (fields: AnswerFields) => {
    if (!currentRetrySlot || !retryCard) return;
    retryAnswersRef.current[currentRetrySlot.reverseIndex] = {
      ...fields,
      direction: "reverse",
      card: retryCard,
    };
    if (retryQueueIdx + 1 >= retrySlotsRef.current.length) {
      void gradeRetries();
    } else {
      setRetryQueueIdx(retryQueueIdx + 1);
    }
  };

  const handleRetrySubmit = () => {
    if (phase !== "synonym-retry" || !answer.trim()) return;
    const userAnswer = answer.trim();
    recordRetryAndAdvance({
      answer: userAnswer,
      displayAnswer: userAnswer,
      responseTimeMs: responseTimeSince(startTimeRef.current),
    });
  };

  // is_skipped tells the backend to grade the retry wrong without the LLM, so
  // the synonym answer is replaced with an incorrect one.
  const handleRetrySkip = () => {
    if (phase !== "synonym-retry") return;
    recordRetryAndAdvance({
      answer: "",
      displayAnswer: "(skipped)",
      responseTimeMs: responseTimeSince(startTimeRef.current),
      isSkipped: true,
    });
  };

  const handleContinue = () => {
    if (roundDueAt(currentIndex + 1)) {
      setPhase("roots");
    } else if (isFinalCard) {
      router.push("/quiz/complete");
    } else {
      setPhase("answering");
      nextCard();
    }
  };

  // finishRound moves on from a Roots round: to the next round when it comes
  // right after, else to the next card, else to the summary.
  const finishRound = () => {
    const slot = roundSlots[roundIndex];
    const next = roundIndex + 1;
    if (next >= roundSlots.length && slot >= cards.length) {
      router.push("/quiz/complete");
      return;
    }
    setRoundIndex(next);
    if (next < roundSlots.length && roundSlots[next] === slot) return;
    // The card at slot is the next one; currentIndex still points at the card
    // answered before the round (none when the session opened with it).
    if (slot > 0) nextCard();
    setPhase("answering");
  };
  const isLastStep = roundIndex + 1 >= rounds.length && roundSlots[roundIndex] >= cards.length;
  const roundNextLabel = isLastStep
    ? "Finish"
    : roundSlots[roundIndex + 1] === roundSlots[roundIndex]
      ? "Next round"
      : "Continue";

  const handleSeeResults = () => router.push("/quiz/complete");

  const handleKeyDown = (e: React.KeyboardEvent) => {
    if (e.key !== "Enter") return;
    if (phase === "answering") handleSubmit();
    else if (phase === "synonym-retry") handleRetrySubmit();
  };

  const renderContexts = (card: ReverseFlashcard) =>
    card.contexts.length > 0 && (
      <VStack align="stretch" gap={2}>
        {card.contexts.map((ctx, i) => (
          <Text key={i} fontSize="md" color="fg.muted" fontStyle="italic">
            {ctx.maskedContext}
          </Text>
        ))}
      </VStack>
    );

  return (
    <QuizScaffold label={`${position} / ${total}`} progress={progress}>
      {activePhase === "roots" ? (
        <VStack align="stretch" gap={4} pb={8}>
          {labelKinds && (
            <Text
              fontSize="xs"
              color="fg.muted"
              textTransform="uppercase"
              letterSpacing="wider"
              textAlign="center"
              data-testid="quiz-direction"
            >
              Roots · round {roundIndex + 1} of {rounds.length}
            </Text>
          )}
          <RootFamilyRoundCard
            key={roundIndex}
            round={rounds[roundOrder[roundIndex]]}
            nextLabel={roundNextLabel}
            onNext={(result) => {
              addRootResult(result);
              finishRound();
            }}
          />
        </VStack>
      ) : phase === "batch-feedback" ? (
        <BatchFeedback
          items={batchItems}
          showQuizType={labelKinds}
          isFinal={isFinalCard && roundIndex >= rounds.length}
          onContinue={handleContinue}
          onSeeResults={handleSeeResults}
          onOverride={handleOverride}
          onUndo={handleUndo}
          onSkip={handleItemSkip}
          onResume={handleResume}
        />
      ) : phase === "grading" || phase === "retry-grading" ? (
        <Box textAlign="center" py={8}>
          <Spinner size="lg" mb={4} />
          <Text>{phase === "grading" ? "Checking your answers..." : "Checking retries..."}</Text>
        </Box>
      ) : phase === "grading-failed" ? (
        <VStack align="stretch" gap={3} py={4}>
          <Text role="alert" color="red.fg">{error}</Text>
          <Button w="full" colorPalette="brand" variant="outline" onClick={() => void gradePending()}>
            Retry grading
          </Button>
        </VStack>
      ) : phase === "synonym-retry" && retryCard && currentRetrySlot ? (
        <VStack align="stretch" gap={4}>
          <Text fontSize="sm" color="fg.muted">
            Retry {retryQueueIdx + 1} / {retrySlotsRef.current.length}
          </Text>
          <Heading size="xl" textAlign="center" color="brand.fg">
            {retryCard.meaning}
          </Heading>

          <Box p={3} borderRadius="md" bg="orange.subtle" color="orange.fg">
            <Text fontWeight="bold">
              That&apos;s a valid synonym! But we&apos;re looking for a specific word.
            </Text>
            <Text fontSize="sm" mt={1}>
              Your word &quot;{currentRetrySlot.originalAnswer}&quot; means the same thing. Try the exact word.
            </Text>
          </Box>

          {renderContexts(retryCard)}

          <AnswerInput
            ref={inputRef}
            label="Word"
            value={answer}
            onChange={setAnswer}
            onKeyDown={handleKeyDown}
            onSubmit={handleRetrySubmit}
            onSkip={handleRetrySkip}
            placeholder="Try again..."
          />
          {error && (
            <VStack align="stretch" gap={2}>
              <Text role="alert" color="red.fg">{error}</Text>
              <Button w="full" colorPalette="brand" variant="outline" onClick={() => void gradeRetries()}>
                Retry grading
              </Button>
            </VStack>
          )}
        </VStack>
      ) : (
        <VStack align="stretch" gap={4}>
          {labelKinds && (
            <Text
              fontSize="xs"
              color="fg.muted"
              textTransform="uppercase"
              letterSpacing="wider"
              textAlign="center"
              data-testid="quiz-direction"
            >
              {current.direction === "standard"
                ? `${WORD_TO_MEANING} · type the meaning`
                : current.direction === "sentence"
                  ? `${WORD_TO_SENTENCE} · write a sentence`
                  : `${MEANING_TO_WORD} · type the word`}
            </Text>
          )}
          {current.direction === "sentence" ? (
            <>
              {/* Word → Sentence shows only the word: the learner recalls
                  its meaning and writes a sentence that uses it in that sense,
                  so hearing the word leaks nothing. The meaning and the model
                  sentences stay hidden until feedback. */}
              <Box display="flex" alignItems="center" justifyContent="center" gap={2}>
                <Heading size="xl" textAlign="center" data-testid="sentence-prompt-word">
                  {current.card.entry}
                </Heading>
                <PronounceButton text={current.card.entry} size="sm" />
              </Box>
            </>
          ) : current.direction === "standard" ? (
            <>
              {/* Standard is a recognition card: the word is the prompt, so
                  hearing it leaks nothing (on a Reverse card the word is the
                  hidden answer, so it gets no pronounce button). */}
              <Box display="flex" alignItems="center" justifyContent="center" gap={2}>
                <Heading size="xl" textAlign="center">
                  {current.card.entry}
                </Heading>
                <PronounceButton text={current.card.entry} size="sm" />
              </Box>

              {current.card.conceptHead && current.card.conceptMembers && current.card.conceptMembers.length > 1 && (
                <Text
                  fontSize="sm"
                  color="fg.muted"
                  textAlign="center"
                  data-testid="concept-family-chip"
                >
                  Family: {current.card.conceptMembers.join(", ")}
                </Text>
              )}

              {current.card.examples.length > 0 && (
                <VStack align="stretch" gap={2}>
                  {current.card.examples.map((ex, i) => (
                    <Text key={i} fontSize="md" color="fg.muted">
                      {ex.speaker && <>{ex.speaker}: &ldquo;</>}
                      {!ex.speaker && <>&ldquo;</>}
                      {highlightExpression(
                        ex.text,
                        [current.card.originalEntry, current.card.entry],
                        ex.highlight,
                      )}
                      &rdquo;
                    </Text>
                  ))}
                </VStack>
              )}
            </>
          ) : (
            <>
              <Heading size="xl" textAlign="center" color="brand.fg">
                {current.card.meaning}
              </Heading>
              {renderContexts(current.card)}
            </>
          )}

          <AnswerInput
            ref={inputRef}
            label={
              current.direction === "standard" ? "Meaning" : current.direction === "sentence" ? "Your sentence" : "Word"
            }
            value={answer}
            onChange={setAnswer}
            onKeyDown={handleKeyDown}
            onSubmit={handleSubmit}
            onSkip={handleSkip}
            placeholder={
              current.direction === "standard"
                ? "Type your answer"
                : current.direction === "sentence"
                  ? "Write a sentence that uses the word"
                  : "Type the word"
            }
          />
        </VStack>
      )}
    </QuizScaffold>
  );
}
