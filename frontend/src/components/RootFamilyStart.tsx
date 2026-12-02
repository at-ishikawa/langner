"use client";

import { useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { Box, Button, Checkbox, Spinner, Text, VStack } from "@chakra-ui/react";
import {
  quizClient,
  messageForActionError,
  type RootFamilyNotebook,
  type RootFamilySummary,
} from "@/lib/client";
import { useRootFamilyStore } from "@/store/rootFamilyStore";

// RootFamilyStart is the Roots tab: pick etymology notebooks and sort their
// words into root families. It also lists the families the learner excluded,
// each with a Resume action.
export default function RootFamilyStart() {
  const router = useRouter();
  const setRounds = useRootFamilyStore((s) => s.setRounds);
  const [notebooks, setNotebooks] = useState<RootFamilyNotebook[]>([]);
  const [excluded, setExcluded] = useState<RootFamilySummary[]>([]);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [loading, setLoading] = useState(true);
  const [starting, setStarting] = useState(false);
  const [resuming, setResuming] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [empty, setEmpty] = useState(false);
  // A failed load shows only its error: saying "no notebook has a root" would
  // claim something the server never told us.
  const [loadFailed, setLoadFailed] = useState(false);

  useEffect(() => {
    quizClient
      .getRootFamilyOptions({})
      .then((res) => {
        setNotebooks(res.notebooks ?? []);
        setExcluded(res.excludedFamilies ?? []);
      })
      .catch((e) => {
        setLoadFailed(true);
        setError(messageForActionError(e, "Couldn't load the root families."));
      })
      .finally(() => setLoading(false));
  }, []);

  const toggle = (id: string) => {
    setEmpty(false);
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const totalDue = notebooks
    .filter((n) => selected.has(n.notebookId))
    .reduce((sum, n) => sum + n.dueFamilyCount, 0);

  const handleStart = async () => {
    setStarting(true);
    setError(null);
    try {
      const res = await quizClient.startRootFamilyQuiz({ notebookIds: Array.from(selected) });
      const rounds = res.rounds ?? [];
      if (rounds.length === 0) {
        setEmpty(true);
        return;
      }
      setRounds(rounds);
      router.push("/quiz/root-family");
    } catch (e) {
      setError(messageForActionError(e, "Couldn't start the root family quiz."));
    } finally {
      setStarting(false);
    }
  };

  const familyKeyString = (f: RootFamilySummary) =>
    [f.key?.notebookId, f.key?.origin, f.key?.language, f.key?.sense].join("|");

  // Resume removes the family from this list only once the server confirmed.
  const handleResume = async (f: RootFamilySummary) => {
    const id = familyKeyString(f);
    setResuming(id);
    setError(null);
    try {
      await quizClient.resumeRootFamily({ key: f.key });
      setExcluded((prev) => prev.filter((x) => familyKeyString(x) !== id));
    } catch (e) {
      setError(messageForActionError(e, "Couldn't resume this root family."));
    } finally {
      setResuming(null);
    }
  };

  if (loading) {
    return (
      <Box textAlign="center" py={6}>
        <Spinner size="sm" />
      </Box>
    );
  }

  return (
    <Box p={4}>
      <Text fontSize="sm" color="fg.muted" mb={4}>
        Sort a mix of words into groups that share a root, then say what each
        root means. Some words only look related — put those in &quot;Not related&quot;.
      </Text>

      {loadFailed ? null : notebooks.length === 0 ? (
        <Text fontSize="sm" color="fg.muted">
          No etymology notebook has a root with two or more words yet.
        </Text>
      ) : (
        <VStack align="stretch" gap={3}>
          {notebooks.map((n) => (
            <Checkbox.Root
              key={n.notebookId}
              checked={selected.has(n.notebookId)}
              onCheckedChange={() => toggle(n.notebookId)}
            >
              <Checkbox.HiddenInput />
              <Checkbox.Control />
              <Checkbox.Label flex="1" minW={0}>
                <Box display="flex" justifyContent="space-between" gap={2} w="full">
                  <Text truncate>{n.name}</Text>
                  <Text
                    color="fg.muted"
                    fontSize="sm"
                    fontFamily="mono"
                    flexShrink={0}
                    css={{ fontVariantNumeric: "tabular-nums" }}
                  >
                    {n.dueFamilyCount}
                  </Text>
                </Box>
              </Checkbox.Label>
            </Checkbox.Root>
          ))}

          <Text fontWeight="bold" textAlign="center">
            {totalDue} root families due
          </Text>
          {empty && (
            <Text fontSize="sm" color="fg.muted" textAlign="center">
              Nothing to sort right now — every root family here is done for today.
            </Text>
          )}

          <Button
            colorPalette="brand"
            w="full"
            disabled={selected.size === 0 || starting}
            onClick={handleStart}
          >
            {starting ? <Spinner size="sm" /> : "Start"}
          </Button>
        </VStack>
      )}

      {excluded.length > 0 && (
        <Box mt={6}>
          <Text fontWeight="medium" fontSize="sm" mb={2}>
            Excluded root families
          </Text>
          <VStack align="stretch" gap={2}>
            {excluded.map((f) => {
              const id = familyKeyString(f);
              return (
                <Box
                  key={id}
                  display="flex"
                  alignItems="center"
                  justifyContent="space-between"
                  gap={2}
                  p={3}
                  bg="panel"
                  borderWidth="1px"
                  borderColor="border"
                  borderRadius="md"
                >
                  <Box minW={0}>
                    <Text fontWeight="semibold" truncate>
                      {f.key?.origin}
                    </Text>
                    <Text fontSize="xs" color="fg.muted" truncate>
                      {f.meaning} · {f.notebookName}
                    </Text>
                  </Box>
                  <Button
                    size="xs"
                    variant="outline"
                    flexShrink={0}
                    disabled={resuming !== null}
                    onClick={() => handleResume(f)}
                  >
                    {resuming === id ? <Spinner size="xs" /> : "Resume"}
                  </Button>
                </Box>
              );
            })}
          </VStack>
        </Box>
      )}

      {error && (
        <Text role="alert" color="red.fg" mt={3}>
          {error}
        </Text>
      )}
    </Box>
  );
}
