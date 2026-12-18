"use client";

import { Box, Text, Wrap, WrapItem } from "@chakra-ui/react";
import type { ReactNode } from "react";
import type { RelearnContextScene } from "@/lib/client";
import type { GraphPrompt } from "@/gen-protos/api/v1/quiz_pb";
import { RelationGraph } from "./RelationGraph";
import { highlightExpression } from "@/lib/highlight";

interface RelearnContextProps {
  entry: string;
  scenes: RelearnContextScene[];
  exampleWords: string[];
  graphContext?: GraphPrompt;
}

// highlightEntry bolds the expression in a context line so the learner's eye
// lands on the word, with the same matching every example uses (see
// highlightExpression: exact first, then an idiom's placeholders and regular
// inflections).
export function highlightEntry(text: string, entry: string): ReactNode[] {
  return highlightExpression(text, [entry]);
}

// RelearnContext renders the Learn-page context that accompanies a Relearn
// answer: the scenes the word appears in, its related words, and the etymology
// relation graph. Every sub-section is omitted when empty, so a word with no
// context or no etymology renders nothing extra.
export default function RelearnContext({ entry, scenes, exampleWords, graphContext }: RelearnContextProps) {
  const hasScenes = scenes.some((s) => s.statements.length > 0 || s.conversations.length > 0);
  const hasExamples = exampleWords.length > 0;
  if (!hasScenes && !hasExamples && !graphContext) {
    return null;
  }

  return (
    <Box mt={4} display="flex" flexDirection="column" gap={4}>
      {hasScenes && (
        <Box>
          <Text fontSize="xs" fontWeight="semibold" color="fg.muted" mb={1}>
            Where it appears
          </Text>
          <Box display="flex" flexDirection="column" gap={2}>
            {scenes.map((scene, si) => (
              <Box key={si} bg="bg.subtle" borderRadius="md" p={3}>
                {scene.sceneTitle && (
                  <Text fontSize="xs" color="fg.muted" mb={1}>
                    {scene.sceneTitle}
                  </Text>
                )}
                {scene.statements.map((stmt, i) => (
                  <Text key={`s${i}`} fontSize="sm">
                    {highlightEntry(stmt, entry)}
                  </Text>
                ))}
                {scene.conversations.map((conv, i) => (
                  <Text key={`c${i}`} fontSize="sm">
                    {conv.speaker && (
                      <Text as="span" fontWeight="semibold">
                        {conv.speaker}:{" "}
                      </Text>
                    )}
                    {highlightEntry(conv.quote, entry)}
                  </Text>
                ))}
              </Box>
            ))}
          </Box>
        </Box>
      )}

      {hasExamples && (
        <Box>
          <Text fontSize="xs" fontWeight="semibold" color="fg.muted" mb={1}>
            Related words
          </Text>
          <Wrap>
            {exampleWords.map((w) => (
              <WrapItem key={w}>
                <Box
                  px={2}
                  py={0.5}
                  bg="brand.subtle"
                  color="brand.fg"
                  borderRadius="full"
                  fontSize="sm"
                >
                  {w}
                </Box>
              </WrapItem>
            ))}
          </Wrap>
        </Box>
      )}

      {graphContext && (
        <Box>
          <Text fontSize="xs" fontWeight="semibold" color="fg.muted" mb={1}>
            Origin
          </Text>
          <RelationGraph prompt={graphContext} value="" onValueChange={() => {}} disabled compact />
        </Box>
      )}
    </Box>
  );
}
