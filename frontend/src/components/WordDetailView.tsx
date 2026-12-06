"use client";

import { Box, Text, VStack } from "@chakra-ui/react";
import { FormsTable } from "@/components/FormsTable";
import { RootPronounceButton, isSpokenPart } from "@/components/RootPronounceButton";
import type { WordDetail } from "@/store/quizStore";

interface WordDetailViewProps {
  wordDetail?: WordDetail | null;
}

// WordDetailView renders the body fields of a WordDetail: origin (prose),
// origin parts (structured etymology), synonyms, antonyms, and memo. Each
// section is only rendered when its field has content. Renders nothing when
// wordDetail is null/undefined or when all fields are empty.
//
// Note: pronunciation and partOfSpeech are intentionally NOT rendered here —
// quiz feedback pages show them inline in the word header, not as a section.
export function WordDetailView({ wordDetail }: WordDetailViewProps) {
  if (!wordDetail) return null;

  const origin = wordDetail.origin?.trim();
  const originParts = wordDetail.originParts ?? [];
  const synonyms = wordDetail.synonyms ?? [];
  const antonyms = wordDetail.antonyms ?? [];
  const memo = wordDetail.memo?.trim();

  const hasAny =
    !!origin ||
    originParts.length > 0 ||
    synonyms.length > 0 ||
    antonyms.length > 0 ||
    !!memo;

  if (!hasAny) return null;

  return (
    <VStack align="stretch" gap={3}>
      {origin && (
        <Box>
          <Text fontWeight="bold" fontSize="sm">
            Origin
          </Text>
          <Text whiteSpace="pre-wrap" fontSize="sm" color="fg.muted">
            {origin}
          </Text>
        </Box>
      )}

      {originParts.length > 0 && (
        <Box>
          <Text fontWeight="bold" fontSize="sm">
            Etymology
          </Text>
          <Box display="flex" gap={2} alignItems="center" flexWrap="wrap">
            {originParts.map((p, i) => (
              <Box key={i} display="flex" alignItems="center" gap={1}>
                {i > 0 && <Text color="fg.muted">+</Text>}
                <Text
                  color="brand.fg"
                  fontFamily="mono"
                  fontWeight="medium"
                  fontSize="sm"
                >
                  {p.origin}
                </Text>
                {isSpokenPart(p.type) && <RootPronounceButton text={p.origin} language={p.language} size="2xs" />}
                <Text fontSize="sm" color="fg.muted">
                  ({p.meaning})
                </Text>
                {p.language && (
                  <Box
                    px={1.5}
                    py={0}
                    borderRadius="full"
                    bg="bg.muted"
                  >
                    <Text
                      fontSize="xs"
                      color="fg.muted"
                    >
                      {p.language}
                    </Text>
                  </Box>
                )}
              </Box>
            ))}
          </Box>
          {originParts.some((p) => p.forms && p.forms.length > 0) && (
            <VStack align="stretch" gap={2} mt={2}>
              {originParts.map((p, i) =>
                p.forms && p.forms.length > 0 ? (
                  <Box key={`forms-${i}`}>
                    <Text fontSize="xs" color="fg.muted">
                      <Text as="span" fontFamily="mono">
                        {p.origin}
                      </Text>{" "}
                      ({p.language}) — forms:
                    </Text>
                    <FormsTable forms={p.forms} highlightForm={p.fromForm} />
                  </Box>
                ) : null,
              )}
            </VStack>
          )}
        </Box>
      )}

      {synonyms.length > 0 && (
        <Box>
          <Text fontWeight="bold" fontSize="sm">
            Synonyms
          </Text>
          <Text fontSize="sm" color="fg.muted">
            {synonyms.join(", ")}
          </Text>
        </Box>
      )}

      {antonyms.length > 0 && (
        <Box>
          <Text fontWeight="bold" fontSize="sm">
            Antonyms
          </Text>
          <Text fontSize="sm" color="fg.muted">
            {antonyms.join(", ")}
          </Text>
        </Box>
      )}

      {memo && (
        <Box>
          <Text fontWeight="bold" fontSize="sm">
            Note
          </Text>
          <Text whiteSpace="pre-wrap" fontSize="sm" color="fg.muted">
            {memo}
          </Text>
        </Box>
      )}
    </VStack>
  );
}
