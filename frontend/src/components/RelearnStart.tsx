"use client";

import { useCallback, useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { Box, Button, Spinner, Text, VStack } from "@chakra-ui/react";
import { quizClient, messageForActionError, type RelearnCard, type RelearnRootFamilyRound } from "@/lib/client";
import { relearnCountLabel, useRelearnStore } from "@/store/relearnStore";

const WINDOW_OPTIONS = [
  { hours: 6, label: "6 hours" },
  { hours: 12, label: "12 hours" },
  { hours: 24, label: "24 hours" },
  { hours: 48, label: "48 hours" },
];

// RelearnStart is the Relearn tab's content: pick a look-back window, see how
// many words are pooled, and start. It renders inline under the Quiz hub's tab
// row (no page chrome of its own), so the Relearn tab behaves like the
// Vocabulary / Etymology tabs. The pool holds the missed words and the root
// families missed in the Roots quiz (as Roots rounds); both are counted.
export default function RelearnStart() {
  const router = useRouter();
  const [windowHours, setWindowHours] = useState(24);
  const [cards, setCards] = useState<RelearnCard[]>([]);
  const [rootRounds, setRootRounds] = useState<RelearnRootFamilyRound[]>([]);
  const [undrillable, setUndrillable] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const seedQueue = useRelearnStore((s) => s.seedQueue);

  const loadPool = useCallback(async (hours: number) => {
    setLoading(true);
    setError(null);
    try {
      const res = await quizClient.startRelearnQuiz({ windowHours: hours });
      setCards(res.cards ?? []);
      setRootRounds(res.rootFamilyRounds ?? []);
      setUndrillable(res.undrillableRootFamilies ?? 0);
    } catch (err) {
      setError(messageForActionError(err, "Failed to load the relearn pool. Please try again."));
      setCards([]);
      setRootRounds([]);
      setUndrillable(0);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadPool(windowHours);
  }, [windowHours, loadPool]);

  const familyCount = rootRounds.reduce((n, r) => n + r.targets.length, 0);
  const empty = cards.length === 0 && familyCount === 0;

  const handleStart = () => {
    if (empty) return;
    seedQueue(cards, rootRounds);
    router.push("/quiz/relearn/session");
  };

  return (
    <Box p={4}>
      <Text fontSize="sm" color="fg.muted" mb={4}>
        Re-drill the words you recently got wrong. Nothing here is saved to your history or schedule.
      </Text>

      <Text fontSize="sm" fontWeight="semibold" mb={2}>
        Look back over the last:
      </Text>
      <VStack align="stretch" gap={2} mb={4}>
        {WINDOW_OPTIONS.map((opt) => (
          <Box
            key={opt.hours}
            as="button"
            onClick={() => setWindowHours(opt.hours)}
            textAlign="left"
            px={3}
            py={2}
            borderWidth="1px"
            borderRadius="md"
            borderColor={windowHours === opt.hours ? "brand.solid" : "border"}
            bg={windowHours === opt.hours ? "brand.subtle" : "panel"}
          >
            <Text fontSize="sm">
              {opt.label}
              {opt.hours === 24 ? "  (default)" : ""}
            </Text>
          </Box>
        ))}
      </VStack>

      {loading ? (
        <Box textAlign="center" py={4} aria-live="polite">
          <Spinner size="sm" />
        </Box>
      ) : error ? (
        <Text color="red.fg" fontSize="sm" py={2} role="alert">
          {error}
        </Text>
      ) : empty ? (
        <Box textAlign="center" py={4}>
          <Text fontSize="2xl">🎉</Text>
          <Text fontSize="sm" fontWeight="medium" mt={1}>
            Nothing to relearn.
          </Text>
          <Text fontSize="xs" color="fg.muted">
            You&apos;re all caught up for this window. Try widening it above.
          </Text>
        </Box>
      ) : (
        <Text fontSize="sm" fontWeight="medium" py={2} aria-live="polite">
          {relearnCountLabel(cards.length, familyCount)} to relearn
        </Text>
      )}
      {!loading && !error && undrillable > 0 && (
        <Text fontSize="xs" color="fg.muted" role="status">
          {undrillable} missed root {undrillable === 1 ? "family" : "families"} can&apos;t be re-drilled here: there is
          no other root family or look-alike in its notebook to sort it against.
        </Text>
      )}

      <Button
        colorPalette="brand"
        w="full"
        mt={2}
        onClick={handleStart}
        disabled={loading || empty}
      >
        Start
      </Button>
    </Box>
  );
}
