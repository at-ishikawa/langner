"use client";

import { useEffect, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import { Box, Button, Heading, Spinner, Text } from "@chakra-ui/react";
import {
  quizClient,
  QuizType,
  messageForActionError,
  messageForRpcError,
  type SubmitRelearnAnswerResponse,
} from "@/lib/client";
import type { RootFamilyRoundResult } from "@/components/RootFamilyFeedback";
import { AnswerInput } from "@/components/AnswerInput";
import { QuizScaffold } from "@/components/QuizScaffold";
import { FeedbackActions } from "@/components/FeedbackActions";
import { PronounceButton } from "@/components/PronounceButton";
import { RelearnGrammarPost } from "@/components/RelearnGrammarPost";
import { RelearnOriginPost } from "@/components/RelearnOriginPost";
import RootFamilyRoundCard from "@/components/RootFamilyRoundCard";
import { YourAnswer } from "@/components/YourAnswer";
import { SentenceFeedback } from "@/components/SentenceFeedback";
import { FeedbackSources, notebookPageHref, sourceEntries } from "@/components/FeedbackSources";
import { relearnCountLabel, rootFamilyRetryItems, useRelearnStore } from "@/store/relearnStore";
import { rootFamilyKeyId } from "@/lib/rootFamily";
import RelearnContext from "@/components/RelearnContext";
import { MEANING_TO_WORD, WORD_TO_MEANING, WORD_TO_SENTENCE } from "@/lib/quizTypeLabels";

// sourceLabel names which quiz produced the wrong answer that pooled this card —
// and, now that relearn mirrors that quiz, which format it is presented in.
function sourceLabel(source: QuizType): string {
  switch (source) {
    case QuizType.REVERSE:
      return `${MEANING_TO_WORD} — recall the word`;
    case QuizType.SENTENCE:
      return `${WORD_TO_SENTENCE} — use the word in a sentence`;
    default:
      return `${WORD_TO_MEANING} — recall the meaning`;
  }
}

type Phase = "answering" | "feedback";

export default function RelearnSessionPage() {
  const router = useRouter();
  const queue = useRelearnStore((s) => s.queue);
  const totalAnswers = useRelearnStore((s) => s.totalAnswers);
  const resolveFront = useRelearnStore((s) => s.resolveFront);
  const completeGrammarPost = useRelearnStore((s) => s.completeGrammarPost);
  const completeOrigin = useRelearnStore((s) => s.completeOrigin);
  const completeRootFamilyRound = useRelearnStore((s) => s.completeRootFamilyRound);
  const windowHours = useRelearnStore((s) => s.windowHours);
  const relearnedFamilies = useRelearnStore((s) => s.relearnedFamilies);
  const lastRootFamilies = useRelearnStore((s) => s.lastRootFamilies);
  const resolveRootsRetry = useRelearnStore((s) => s.resolveRootsRetry);
  // The rootsRetry item at the front waits for its rounds; a failed request
  // shows retryError with "Try again" (retryAttempt re-runs it).
  const [retryError, setRetryError] = useState<string | null>(null);
  const [retryAttempt, setRetryAttempt] = useState(0);

  const front = queue[0];
  const [phase, setPhase] = useState<Phase>("answering");
  const [answer, setAnswer] = useState("");
  const [feedback, setFeedback] = useState<SubmitRelearnAnswerResponse | null>(null);
  // override holds the learner's overriding verdict for the current card, or
  // null when they accept the grader's. It only affects this session's working
  // queue — relearn persists nothing, so there is no learning history, and no
  // relearn-local state, to reconcile.
  const [override, setOverride] = useState<boolean | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const startRef = useRef<number>(Date.now());

  // Words left across every remaining screen: a card is one word, a grammar
  // post contributes one per due blank, an origin family one per missed word.
  // Root-family rounds count their target families separately.
  let wordsLeft = 0;
  let familiesLeft = 0;
  for (const item of queue) {
    if (item.kind === "card") wordsLeft += 1;
    else if (item.kind === "post") wordsLeft += item.post.blanks.length;
    else if (item.kind === "origin") wordsLeft += item.group.words.length;
    else if (item.kind === "roots") familiesLeft += item.roots.targets.length;
    else familiesLeft += item.targets.length;
  }
  const itemsLeft = wordsLeft + familiesLeft;

  // Shared header values so every relearn screen (single card, grammar post,
  // origin family, root-family round) shows the identical progress chrome the
  // other quiz modes do.
  const relearnLabel = `${relearnCountLabel(wordsLeft, familiesLeft)} left`;
  const relearnProgress =
    totalAnswers + itemsLeft > 0 ? (totalAnswers / (totalAnswers + itemsLeft)) * 100 : 0;

  // Leaving the queue empty ends the session. A direct visit with no answers
  // yet bounces back to the start screen instead of a hollow complete page.
  useEffect(() => {
    if (queue.length === 0) {
      router.push(totalAnswers > 0 ? "/quiz/relearn/complete" : "/quiz?tab=relearn");
    }
  }, [queue.length, totalAnswers, router]);

  // The root families answered wrong in a pass come back as fresh rounds the
  // server composes, mixing them with each other (RetryRelearnRootFamilies);
  // the families just sorted and those relearned are companions only as a
  // last resort.
  const retryTargets = front?.kind === "rootsRetry" ? front : null;
  useEffect(() => {
    if (!retryTargets) return;
    let cancelled = false;
    setRetryError(null);
    quizClient
      .retryRelearnRootFamilies({
        targets: retryTargets.targets,
        avoid: [...lastRootFamilies, ...relearnedFamilies],
        windowHours,
      })
      .then((res) => {
        if (!cancelled) resolveRootsRetry(rootFamilyRetryItems(res.rounds, retryTargets.attempt));
      })
      .catch((e) => {
        if (!cancelled) setRetryError(messageForActionError(e, "Couldn't set up the next roots round."));
      });
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- re-run only for a new retry item or "Try again"
  }, [retryTargets, retryAttempt]);

  // Reset the per-card timer whenever a new screen reaches the front.
  useEffect(() => {
    startRef.current = Date.now();
  }, [front]);

  if (!front) {
    return null;
  }

  // A grammar post is presented once with all its due blanks, drilled
  // progressively like the live grammar quiz (see RelearnGrammarPost). Blanks
  // answered wrong re-queue as a smaller post (completeGrammarPost) so they are
  // re-drilled this session until answered correctly; when all are correct the
  // post is dropped. The key includes post.attempt so a re-queued post remounts
  // fresh even when its wrong blanks are the same set (mirrors the origin card).
  if (front.kind === "post") {
    return (
      <QuizScaffold label={relearnLabel} progress={relearnProgress}>
        <RelearnGrammarPost
          key={`${front.post.content} #${front.post.attempt}`}
          content={front.post.content}
          blanks={front.post.blanks}
          onComplete={(wrongBlanks, correctCount) => completeGrammarPost(wrongBlanks, correctCount)}
        />
      </QuizScaffold>
    );
  }

  // An etymology origin is presented once with the missed words that share it,
  // drilled progressively like the etymology family card (see RelearnOriginPost).
  // Words answered wrong re-queue as a smaller family screen (completeOrigin) so
  // they are re-drilled this session until answered correctly; when all are
  // correct the family is dropped. The key includes group.attempt so a re-queued
  // family remounts fresh even when its wrong words are the same set.
  if (front.kind === "origin") {
    return (
      <QuizScaffold label={relearnLabel} progress={relearnProgress}>
        <RelearnOriginPost
          key={`${front.group.originText} ${front.group.originMeaning} #${front.group.attempt}`}
          originText={front.group.originText}
          originMeaning={front.group.originMeaning}
          type={front.group.type}
          language={front.group.language}
          englishForms={front.group.englishForms}
          relatedWords={front.group.relatedWords}
          words={front.group.words}
          onComplete={(wrongWords, correctCount) => completeOrigin(wrongWords, correctCount)}
        />
      </QuizScaffold>
    );
  }

  if (front.kind === "rootsRetry") {
    return (
      <QuizScaffold label={relearnLabel} progress={relearnProgress}>
        {retryError ? (
          <Box>
            <Text role="alert" color="red.fg" mb={3}>
              {retryError}
            </Text>
            <Button colorPalette="brand" onClick={() => setRetryAttempt((n) => n + 1)}>
              Try again
            </Button>
          </Box>
        ) : (
          <Spinner />
        )}
      </QuizScaffold>
    );
  }

  // A root-family round re-drills recently missed root families with the
  // Roots quiz's round (sort, then name each group); it is graded without
  // saving anything. Its targets answered wrong come back after the pass over
  // the Roots rounds, in fresh rounds that mix them with each other (the
  // rootsRetry item above), until each is right; the key includes attempt so
  // a re-queued round remounts fresh.
  if (front.kind === "roots") {
    const { round, targets, notebookNames, attempt } = front.roots;
    const finishRound = (result: RootFamilyRoundResult) => {
      const targetIds = new Set(targets.map(rootFamilyKeyId));
      const graded = result.families.filter((f) => f.key && targetIds.has(rootFamilyKeyId(f.key)));
      completeRootFamilyRound(
        graded.filter((f) => f.correct).map((f) => f.key!),
        graded.filter((f) => !f.correct).map((f) => f.key!),
      );
    };
    return (
      <QuizScaffold label={relearnLabel} progress={relearnProgress}>
        <Box pb={8}>
          <Text fontSize="xs" color="brand.fg" fontWeight="medium" mb={3}>
            Root families — sort by root, then name each root
          </Text>
          <RootFamilyRoundCard
            key={`${targets.map(rootFamilyKeyId).join(",")} #${attempt}`}
            round={round}
            relearnTargets={targets}
            relearnNotebookNames={notebookNames}
            nextLabel="Continue"
            onNext={finishRound}
          />
        </Box>
      </QuizScaffold>
    );
  }

  const current = front.card;

  // Each single card mirrors the quiz type it was failed in: reverse produces
  // the word from the meaning; recognition recalls the meaning from the word;
  // sentence shows only the word and asks for a sentence using it in its sense.
  // (Etymology-origin misses are grouped into origin family posts above.)
  const isReverse = current.sourceQuizType === QuizType.REVERSE;
  const isSentence = current.sourceQuizType === QuizType.SENTENCE;
  const promptText = isReverse ? current.meaning : current.entry;
  const answerLabel = isReverse ? "The word" : isSentence ? "Your sentence" : "Your meaning";
  const answerPlaceholder = isReverse
    ? "Type the word"
    : isSentence
      ? "Write a sentence that uses the word"
      : "Type the meaning";

  const submit = async (isSkipped: boolean) => {
    setSubmitting(true);
    setError(null);
    setPhase("feedback");
    try {
      const res = await quizClient.submitRelearnAnswer({
        noteId: current.noteId,
        answer: isSkipped ? "" : answer,
        isSkipped,
        responseTimeMs: BigInt(Date.now() - startRef.current),
      });
      setFeedback(res);
    } catch (err) {
      // A Word → Sentence failure comes with its error code (SNT-1xx), shown as is.
      setError(messageForActionError(err, messageForRpcError(err, "Grading failed. Please try again.")));
      setPhase("answering");
    } finally {
      setSubmitting(false);
    }
  };

  const handleNext = () => {
    const effective = override ?? feedback?.correct ?? false;
    // The override only reshapes this session's working queue — relearn writes
    // no state, so there is nothing to reconcile with the backend.
    setAnswer("");
    setFeedback(null);
    setOverride(null);
    setPhase("answering");
    resolveFront(effective);
  };

  return (
    <QuizScaffold label={relearnLabel} progress={relearnProgress}>
      {/* Prompt card — mirrors the source quiz's format. */}
      <Box bg="panel" borderRadius="lg" borderWidth="1px" borderColor="border" p={5} mb={4}>
        <Text fontSize="xs" color="brand.fg" fontWeight="medium" mb={2}>
          {sourceLabel(current.sourceQuizType)}
        </Text>

        <Box display="flex" alignItems="center" justifyContent="center" gap={2}>
          <Heading size="lg" textAlign="center" data-testid="relearn-prompt">
            {promptText}
          </Heading>
          {/* Recognition shows the word as the prompt, so pronouncing it is safe.
              Reverse hides the word (the prompt is the meaning) — never render it
              here, or it would leak the answer. */}
          {!isReverse && <PronounceButton text={current.entry} />}
        </Box>

        {/* Sentence shows only the word: its meaning and its examples (the
            model sentences) appear only in feedback. */}
        {/* Hints: examples for recognition, masked contexts for reverse. */}
        {!isReverse && !isSentence && current.examples.length > 0 && (
          <Box mt={3} display="flex" flexDirection="column" gap={1}>
            {current.examples.map((ex, i) => (
              <Text key={i} fontSize="sm" color="fg.muted">
                {ex.speaker ? `${ex.speaker}: ` : ""}
                {ex.text}
              </Text>
            ))}
          </Box>
        )}
        {/* Reverse shows ONLY masked hints: the raw context contains the answer,
            so a context without a masked form is skipped, never shown. */}
        {isReverse && current.contexts.some((c) => c.maskedContext) && (
          <Box mt={3} display="flex" flexDirection="column" gap={1}>
            {current.contexts
              .filter((c) => c.maskedContext)
              .map((c, i) => (
                <Text key={i} fontSize="sm" color="fg.muted">
                  {c.maskedContext}
                </Text>
              ))}
          </Box>
        )}
      </Box>

      {phase === "answering" ? (
        <Box display="flex" flexDirection="column" gap={3}>
          <AnswerInput
            label={answerLabel}
            value={answer}
            onChange={setAnswer}
            onSubmit={() => void submit(false)}
            onSkip={() => void submit(true)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && answer.trim()) void submit(false);
            }}
            placeholder={answerPlaceholder}
          />
          {error && (
            <Text color="red.fg" fontSize="sm" role="alert">
              {error}
            </Text>
          )}
        </Box>
      ) : (
        <Box display="flex" flexDirection="column" gap={3}>
          {submitting || !feedback ? (
            <Box textAlign="center" py={6}>
              <Spinner />
            </Box>
          ) : (
            // Same feedback actions (banner + Mark-as-Correct/Incorrect + Next)
            // the other quizzes use, so the UI is consistent. The override here
            // is session-only — see handleNext (it persists nothing).
            <FeedbackActions
              isCorrect={override ?? feedback.correct}
              noteId={current.noteId}
              isOverridden={override !== null}
              isSkipped={false}
              showExclude={false}
              nextLabel="Continue"
              onNext={() => void handleNext()}
              onOverride={() => setOverride(!feedback.correct)}
              onUndo={() => setOverride(null)}
            >
              {isSentence ? (
                // The Word → Sentence feedback of the quiz (see
                // QuizResultCard): the word and its meaning, the sentence with
                // its grammar corrections and the usage reason, a model sentence.
                <SentenceFeedback
                  entry={current.entry}
                  meaning={feedback.meaning || current.meaning}
                  pronunciation={feedback.wordDetail?.pronunciation}
                  sentence={answer}
                  correctedSentence={feedback.correctedSentence}
                  grammarNote={feedback.grammarNote}
                  reason={feedback.reason}
                  correct={override ?? feedback.correct}
                  modelSentence={current.examples[0]}
                />
              ) : (
                <>
                  {/* The vocabulary feedback order of every quiz (see
                      QuizResultCard): the expected answer — the meaning when
                      recognizing, the word when recalling — then the other side,
                      then what the learner typed. */}
                  <FeedbackLines
                    isReverse={isReverse}
                    entry={current.entry}
                    meaning={feedback.meaning || current.meaning}
                    pronunciation={feedback.wordDetail?.pronunciation}
                    answer={answer}
                  />
                  {feedback.reason && (
                    <Text fontSize="sm" fontStyle="italic" color="fg.muted">
                      {feedback.reason}
                    </Text>
                  )}
                </>
              )}
              <RelearnContext
                entry={current.entry}
                scenes={feedback.contextScenes ?? []}
                exampleWords={[]}
              />
              {/* Where the card's sourced content came from (the server sends
                  no example source on a Meaning → Word card). */}
              <FeedbackSources
                entries={sourceEntries({
                  fieldSources: feedback.wordDetail?.fieldSources,
                  examples: current.examples.map((ex) => ex.source),
                  parts: feedback.wordDetail?.originParts,
                })}
                notebookHref={current.notebookName ? notebookPageHref(current.notebookName, current.entry) : "/learn"}
              />
            </FeedbackActions>
          )}
        </Box>
      )}
    </QuizScaffold>
  );
}

// FeedbackLines is the single-card feedback in the order every quiz uses: the
// expected answer first and in bold — the meaning when recognizing, the word
// when recalling — then the other side, then what the learner typed.
function FeedbackLines({
  isReverse,
  entry,
  meaning,
  pronunciation,
  answer,
}: {
  isReverse: boolean;
  entry: string;
  meaning: string;
  pronunciation?: string;
  answer: string;
}) {
  // The word is revealed in feedback (for both reverse and recognition), so
  // pronouncing it here leaks nothing.
  const wordRow = (
    <Box display="flex" alignItems="center" gap={2}>
      <Text fontWeight={isReverse ? "bold" : "normal"} data-testid={isReverse ? "relearn-answer" : undefined}>
        {entry}
      </Text>
      {pronunciation && (
        <Text fontSize="sm" color="fg.muted" fontFamily="mono">/{pronunciation}/</Text>
      )}
      <PronounceButton text={entry} />
    </Box>
  );
  const meaningRow = (
    <Text fontSize="sm" color="fg">
      <Text as="span" fontWeight="semibold">Meaning: </Text>
      <Text as="span" fontWeight={isReverse ? "normal" : "bold"} data-testid={isReverse ? undefined : "relearn-answer"}>
        {meaning.trim() || <Text as="span" color="fg.muted">(no meaning in the notebook)</Text>}
      </Text>
    </Text>
  );
  return (
    <Box display="flex" flexDirection="column" gap={1}>
      {isReverse ? wordRow : meaningRow}
      {isReverse ? meaningRow : wordRow}
      <YourAnswer answer={answer} />
    </Box>
  );
}
