"use client";

import { useEffect, useMemo, useRef } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { Box, Button, Heading, Text, VStack } from "@chakra-ui/react";
import { PageShell } from "@/components/PageShell";

// Today as YYYY-MM-DD in the browser's local zone. The backend buckets
// learning records by the time's stored zone (server-local), so using
// toISOString() here — which is UTC — would point a westward user at
// tomorrow and they'd see an empty Day Detail.
function localTodayYYYYMMDD(): string {
  const d = new Date();
  const m = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");
  return `${d.getFullYear()}-${m}-${day}`;
}
import { useQuizStore } from "@/store/quizStore";
import { type ResultItem } from "@/components/QuizResultCard";
import { QuizResultsGroupedList } from "@/components/QuizResultsGroupedList";
import {
  standardResultToItem,
  reverseResultToItem,
  freeformResultToItem,
  sentenceResultToItem,
} from "@/lib/quizResultItems";
import { useQuizResultActions } from "@/lib/useQuizResultActions";
import { useRootFamilyStore } from "@/store/rootFamilyStore";
import RootFamilyFeedback from "@/components/RootFamilyFeedback";

export default function SessionCompletePage() {
  const router = useRouter();
  const results = useQuizStore((s) => s.results);
  const reverseResults = useQuizStore((s) => s.reverseResults);
  const freeformResults = useQuizStore((s) => s.freeformResults);
  const sentenceResults = useQuizStore((s) => s.sentenceResults);
  const quizType = useQuizStore((s) => s.quizType);
  const reset = useQuizStore((s) => s.reset);
  const rootResults = useRootFamilyStore((s) => s.results);
  const updateRootResult = useRootFamilyStore((s) => s.updateResult);
  const resetRoots = useRootFamilyStore((s) => s.reset);

  // A Notebook words session can hold Standard, Reverse and Sentence results;
  // list them by kind, in the block order (lib/sessionMix blockSession).
  const allResults = useMemo(
    (): ResultItem[] => [
      ...reverseResults.map(reverseResultToItem),
      ...results.map(standardResultToItem),
      ...sentenceResults.map(sentenceResultToItem),
      ...freeformResults.map(freeformResultToItem),
    ],
    [results, reverseResults, sentenceResults, freeformResults],
  );

  // When the page loads with no results (e.g. navigated here directly), bounce
  // home. But NOT when the user clicks "Done": that handler calls
  // reset() — which empties allResults — and then pushes to /quiz. Without this
  // guard the empty-results effect races that push and can win, landing the user
  // on "/" instead of /quiz (flaky on slow deploys; a real wrong-destination bug).
  const leavingToQuiz = useRef(false);

  // The Roots rounds' saved families, each counted like a word answer; a
  // round's companions are shown with their round but not counted.
  const rootFamilies = rootResults.flatMap((r) => r.families).filter((f) => f.counted);
  const empty = allResults.length === 0 && rootResults.length === 0;

  useEffect(() => {
    if (empty && !leavingToQuiz.current) {
      router.push("/");
    }
  }, [empty, router]);

  const { handleOverride, handleUndo, handleSkip, handleResume } = useQuizResultActions();

  if (empty) {
    return null;
  }

  const notSavedCount = allResults.filter((r) => r.saveError).length;
  const correctCount =
    allResults.filter((r) => !r.saveError && r.correct && !r.isSkipped).length +
    rootFamilies.filter((f) => f.correct).length;
  const incorrectCount =
    allResults.filter((r) => !r.saveError && !r.correct && !r.isSkipped).length +
    rootFamilies.filter((f) => !f.correct).length;
  // Results are labeled with their kind when the session mixed kinds.
  const kindCount = new Set([...allResults.map((r) => r.quizType), ...(rootFamilies.length > 0 ? ["roots"] : [])]).size;
  const labelKinds = quizType === "combined" || kindCount > 1;

  const handleBackToStart = () => {
    leavingToQuiz.current = true;
    reset();
    resetRoots();
    router.push("/quiz");
  };

  return (
    <PageShell title="Session summary" maxW="xl" stickyFooter>
      <VStack align="stretch" gap={3} mb={6}>
        <Text fontWeight="bold">
          {rootFamilies.length === 0
            ? `Answered: ${allResults.length} words`
            : `Answered: ${allResults.length + rootFamilies.length} (${allResults.length} ${allResults.length === 1 ? "word" : "words"}, ${rootFamilies.length} root ${rootFamilies.length === 1 ? "family" : "families"})`}
        </Text>
        <Text color="green.fg" fontWeight="bold">
          Correct: {correctCount}
        </Text>
        <Text color="red.fg" fontWeight="bold">
          Incorrect: {incorrectCount}
        </Text>
        {notSavedCount > 0 && (
          <Text color="orange.fg" fontWeight="bold">
            Not saved: {notSavedCount}
          </Text>
        )}
      </VStack>

      <QuizResultsGroupedList
        items={allResults}
        showQuizType={labelKinds}
        onOverride={handleOverride}
        onUndo={handleUndo}
        onSkip={handleSkip}
        onResume={handleResume}
      />

      {rootResults.length > 0 && (
        <Box mb={6} data-testid="root-family-results">
          <Heading size="md" mb={2}>
            Roots
          </Heading>
          <VStack align="stretch" gap={4}>
            {rootResults.map((r, ri) => (
              <RootFamilyFeedback
                key={ri}
                result={r}
                onChange={(update) => updateRootResult(ri, update)}
              />
            ))}
          </VStack>
        </Box>
      )}

      <Box
        position="sticky"
        bottom={0}
        bg="bg"
        borderTopWidth="1px"
        borderTopColor="border"
        mx={-4}
        px={4}
        py={3}
        mt={6}
      >
        <Button w="full" colorPalette="brand" onClick={handleBackToStart}>
          Done
        </Button>
        {incorrectCount > 0 && (
          <Box mt={2} textAlign="center">
            <Link
              href={`/history/${localTodayYYYYMMDD()}`}
              data-testid="review-wrong-link"
            >
              <Text fontSize="sm" color="brand.fg">
                Review what you got wrong today →
              </Text>
            </Link>
          </Box>
        )}
      </Box>
    </PageShell>
  );
}
