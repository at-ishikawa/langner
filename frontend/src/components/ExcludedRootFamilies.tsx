"use client";

import { useState } from "react";
import { Box, Button, Spinner, Text, VStack } from "@chakra-ui/react";
import { quizClient, messageForActionError, type RootFamilySummary } from "@/lib/client";
import { RootPronounceButton } from "@/components/RootPronounceButton";

const familyKeyString = (f: RootFamilySummary) =>
  [f.key?.notebookId, f.key?.origin, f.key?.language, f.key?.sense].join("|");

// ExcludedRootFamilies lists the root families the learner excluded from the
// Roots quiz, each with a Resume action. A family leaves the list only once
// the server confirmed the resume; a failure shows its coded message.
export default function ExcludedRootFamilies({ families }: { families: RootFamilySummary[] }) {
  const [resumed, setResumed] = useState<Set<string>>(new Set());
  const [resuming, setResuming] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const handleResume = async (f: RootFamilySummary) => {
    const id = familyKeyString(f);
    setResuming(id);
    setError(null);
    try {
      await quizClient.resumeRootFamily({ key: f.key });
      setResumed((prev) => new Set(prev).add(id));
    } catch (e) {
      setError(messageForActionError(e, "Couldn't resume this root family."));
    } finally {
      setResuming(null);
    }
  };

  const shown = families.filter((f) => !resumed.has(familyKeyString(f)));
  if (shown.length === 0 && !error) return null;

  return (
    <Box>
      <Text fontWeight="medium" fontSize="sm" mb={2}>
        Excluded root families
      </Text>
      <VStack align="stretch" gap={2}>
        {shown.map((f) => {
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
                <Box display="flex" alignItems="center" gap={1} minW={0}>
                  <Text fontWeight="semibold" truncate>
                    {f.key?.origin}
                  </Text>
                  {f.key?.origin && <RootPronounceButton text={f.key.origin} language={f.key.language} />}
                </Box>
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
      {error && (
        <Text role="alert" color="red.fg" fontSize="sm" mt={2}>
          {error}
        </Text>
      )}
    </Box>
  );
}
