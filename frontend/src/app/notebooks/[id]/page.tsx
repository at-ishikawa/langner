"use client";

import React from "react";
import { useEffect, useMemo, useState } from "react";
import { useParams, useSearchParams } from "next/navigation";
import Link from "next/link";
import {
  Box,
  Button,
  Checkbox,
  Heading,
  Spinner,
  Text,
  VStack,
} from "@chakra-ui/react";
import {
  notebookClient,
  quizClient,
  QuizType,
  type GetNotebookDetailResponse,
  type NotebookWord,
  type StoryEntry,
  type StoryScene,
  type EtymologyOriginPart,
  type EtymologyDefinition,
} from "@/lib/client";
import { LearningStatusBadge } from "@/components/LearningStatusBadge";
import { PdfPreviewModal } from "@/components/PdfPreviewModal";
import { formatReviewDate } from "@/lib/formatReviewDate";
import { highlightExpression } from "@/lib/highlight";
import { MEANING_TO_WORD, WORD_TO_MEANING, WORD_TO_SENTENCE } from "@/lib/quizTypeLabels";
import { RootPronounceButton, isSpokenPart } from "@/components/RootPronounceButton";
import { ExampleAttribution, FieldSource, SourcesFooter } from "@/components/Attribution";

type OriginPartsMap = Map<string, { parts: EtymologyOriginPart[]; etymologyNotebookId: string }>;

type StatusFilter =
  | "all"
  | ""
  | "misunderstood"
  | "understood"
  | "usable"
  | "intuitive"
  | "skipped";

const filterOptions: { value: StatusFilter; label: string }[] = [
  { value: "all", label: "All" },
  { value: "", label: "Learning" },
  { value: "misunderstood", label: "Misunderstood" },
  { value: "understood", label: "Understood" },
  { value: "usable", label: "Usable" },
  { value: "intuitive", label: "Intuitive" },
  { value: "skipped", label: "Skipped" },
];

// SKIPPED_TYPE_LABELS maps protobuf quiz-type strings to short user-facing
// labels for the skip badges shown next to each word. The keys must match
// the values written by the backend's SkippedAtMap (notebook/quiz_type.go).
const SKIPPED_TYPE_LABELS: Record<string, string> = {
  notebook: WORD_TO_MEANING,
  reverse: MEANING_TO_WORD,
  sentence: WORD_TO_SENTENCE,
  freeform: "Freeform",
  etymology_breakdown: "Etym. Breakdown",
  etymology_assembly: "Etym. Assembly",
  etymology_freeform: "Etym. Freeform",
};

function SkippedTypeBadges({ types }: { types: string[] }) {
  // Fallback to a generic "Skipped" badge if the backend didn't supply
  // per-type info (older clients) or if every entry is unrecognised.
  const labels = (types ?? [])
    .map((t) => SKIPPED_TYPE_LABELS[t])
    .filter((l): l is string => Boolean(l));
  if (labels.length === 0) {
    return (
      <Box bg="bg.muted" px={2} py={0.5} borderRadius="sm">
        <Text fontSize="xs" color="fg.muted" fontStyle="italic">Skipped</Text>
      </Box>
    );
  }
  return (
    <Box display="flex" flexDirection="column" gap={1} alignItems="flex-end">
      {labels.map((label) => (
        <Box
          key={label}
          bg="bg.muted"
          px={2}
          py={0.5}
          borderRadius="sm"
        >
          <Text fontSize="xs" color="fg.muted" fontStyle="italic">
            Skipped: {label}
          </Text>
        </Box>
      ))}
    </Box>
  );
}

function renderQuote(quote: string) {
  const parts = quote.split(/\{\{\s*([^}]+?)\s*\}\}/);
  return parts.map((part, i) =>
    i % 2 === 1 ? (
      <Text as="span" key={i} fontWeight="bold" color="brand.fg">
        {part.trim()}
      </Text>
    ) : (
      <Text as="span" key={i}>
        {part}
      </Text>
    ),
  );
}

function matchCount(definitions: NotebookWord[], filter: StatusFilter): number {
  if (filter === "all") return definitions.length;
  if (filter === "skipped") return definitions.filter((w) => w.isSkipped).length;
  return definitions.filter((w) => w.learningStatus === filter && !w.isSkipped).length;
}

function storyMatchCount(story: StoryEntry, filter: StatusFilter): number {
  return story.scenes.reduce(
    (sum, scene) => sum + matchCount(scene.definitions, filter),
    0,
  );
}

// Flashcard notebooks have a single unnamed scene — skip that level
function isFlatStory(story: StoryEntry): boolean {
  return story.scenes.length === 1 && !story.scenes[0].title;
}

// hasReadableContent returns true when any scene carries prose or dialogue —
// i.e., the content reader at /learn/[id] has something to render.
function hasReadableContent(data: GetNotebookDetailResponse): boolean {
  return data.stories.some((story) =>
    story.scenes.some(
      (scene) =>
        scene.statements.length > 0 || scene.conversations.length > 0,
    ),
  );
}

function findProseContext(
  statements: string[],
  expression: string,
): string | null {
  const lower = expression.toLowerCase();
  for (const stmt of statements) {
    if (stmt.toLowerCase().includes(lower)) {
      const idx = stmt.toLowerCase().indexOf(lower);
      const start = Math.max(0, idx - 80);
      const end = Math.min(stmt.length, idx + expression.length + 80);
      let excerpt = stmt.slice(start, end);
      if (start > 0) excerpt = "\u2026" + excerpt;
      if (end < stmt.length) excerpt = excerpt + "\u2026";
      return excerpt;
    }
  }
  return null;
}

async function loadEtymologyData(notebookName: string): Promise<OriginPartsMap> {
  const opts = await quizClient.getQuizOptions({});
  const etymologyNotebooks = (opts.notebooks ?? []).filter(
    (n) => n.kind === "Etymology",
  );
  if (etymologyNotebooks.length === 0) return new Map();

  const results = await Promise.all(
    etymologyNotebooks.map((nb) =>
      notebookClient
        .getEtymologyNotebook({ notebookId: nb.notebookId })
        .then((res) => ({ notebookId: nb.notebookId, definitions: res.definitions ?? [] }))
        .catch(() => ({ notebookId: nb.notebookId, definitions: [] as EtymologyDefinition[] })),
    ),
  );

  const map: OriginPartsMap = new Map();
  for (const { notebookId, definitions } of results) {
    for (const def of definitions) {
      if (
        def.originParts.length > 0 &&
        def.notebookName === notebookName
      ) {
        map.set(def.expression, {
          parts: def.originParts,
          etymologyNotebookId: notebookId,
        });
      }
    }
  }
  return map;
}

export default function NotebookDetailPage() {
  const params = useParams();
  const id = params.id as string;
  const searchParams = useSearchParams();

  const [data, setData] = useState<GetNotebookDetailResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [filter, setFilter] = useState<StatusFilter>("all");
  const [pickedStory, setPickedStory] = useState<StoryEntry | null>(null);
  const [pdfOpen, setPdfOpen] = useState(false);
  const [originPartsMap, setOriginPartsMap] = useState<OriginPartsMap>(new Map());

  useEffect(() => {
    notebookClient
      .getNotebookDetail({ notebookId: id })
      .then((res) => {
        setData(res);
        // Load etymology data to show origin_parts on word cards
        loadEtymologyData(res.name).then(setOriginPartsMap).catch(() => {
          // Etymology data is optional; ignore errors
        });
      })
      .catch(() => setError("Failed to load notebook"))
      .finally(() => setLoading(false));
  }, [id]);

  // Deep-link to chapter from search params — derived without a setState effect
  const chapter = searchParams.get("chapter");
  const targetWord = searchParams.get("word") ?? "";
  const targetScene = searchParams.get("scene") ?? "";

  // Auto-pick the story that contains the target word. Analytics deep-links
  // come in as ?word=…&scene=…; resolve the scene first when present, then
  // fall back to any story that contains the expression.
  const autoStoryFromWord = useMemo<StoryEntry | null>(() => {
    if (!data || !targetWord) return null;
    for (const story of data.stories) {
      for (const scene of story.scenes) {
        if (targetScene && scene.title !== targetScene) continue;
        if (scene.definitions.some((d) => d.expression === targetWord || d.conceptHead === targetWord)) {
          return story;
        }
      }
    }
    return null;
  }, [data, targetWord, targetScene]);

  const selectedStory =
    pickedStory ??
    autoStoryFromWord ??
    (data && chapter
      ? (data.stories.find((s) => s.event === chapter) ?? null)
      : null);

  // After the WordCard for the target word renders, scroll it into view and
  // flash it briefly. Re-runs whenever the URL target changes or the story
  // selection lands so the effect fires once the matching DOM node exists.
  useEffect(() => {
    if (!targetWord || !data) return;
    const id = `word-${targetWord}`;
    const el = document.getElementById(id);
    if (!el) return;
    el.scrollIntoView({ behavior: "smooth", block: "center" });
    el.setAttribute("data-deep-link-flash", "true");
    const t = window.setTimeout(() => el.removeAttribute("data-deep-link-flash"), 1500);
    return () => window.clearTimeout(t);
  }, [targetWord, data, selectedStory]);

  if (loading) {
    return (
      <Box p={4} maxW="2xl" mx="auto" textAlign="center">
        <Spinner size="lg" />
      </Box>
    );
  }

  if (error || !data) {
    return (
      <Box p={4} maxW="2xl" mx="auto">
        <Text color="red.500">{error ?? "Notebook not found"}</Text>
      </Box>
    );
  }

  const visibleStories = data.stories.filter(
    (story) => storyMatchCount(story, filter) > 0,
  );

  // Story detail view
  if (selectedStory) {
    return (
      <Box p={4} maxW="2xl" mx="auto">
        <Box mb={2}>
          <Text
            color="brand.fg"
            fontSize="sm"
            cursor="pointer"
            onClick={() => setPickedStory(null)}
          >
            &larr; {data.name}
          </Text>
        </Box>

        <Box mb={4}>
          <Heading size="md">{selectedStory.event}</Heading>
          {selectedStory.metadata &&
            (selectedStory.metadata.series ||
              selectedStory.metadata.season > 0) && (
              <Text fontSize="xs" color="fg.muted">
                {selectedStory.metadata.series}
                {selectedStory.metadata.season > 0 &&
                  ` S${String(selectedStory.metadata.season).padStart(2, "0")}E${String(selectedStory.metadata.episode).padStart(2, "0")}`}
              </Text>
            )}
        </Box>

        <Box mb={4}>
          <select
            style={{
              width: "100%",
              padding: "0.5rem",
              border: "1px solid",
              borderRadius: "0.375rem",
              fontSize: "0.875rem",
            }}
            value={filter}
            onChange={(e) => setFilter(e.target.value as StatusFilter)}
          >
            {filterOptions.map((opt) => (
              <option key={opt.value} value={opt.value}>
                {opt.label}
              </option>
            ))}
          </select>
        </Box>

        {isFlatStory(selectedStory) ? (
          // Flashcard-style: no scene level, show words directly
          <VStack align="stretch" gap={2}>
            {groupDefinitionsByConcept(selectedStory.scenes[0].definitions)
              .filter(({ primary: w }) => filter === "all" || (filter === "skipped" ? w.isSkipped : w.learningStatus === filter && !w.isSkipped))
              .map(({ primary: word, members }, i) => (
                <WordCard key={i} word={word} conceptMembers={members} originPartsMap={originPartsMap} />
              ))}
          </VStack>
        ) : (
          // Story-style: show scenes
          <VStack align="stretch" gap={2}>
            {selectedStory.scenes
              .filter((scene) => matchCount(scene.definitions, filter) > 0)
              .map((scene, i) => (
                <SceneRow key={i} scene={scene} filter={filter} originPartsMap={originPartsMap} />
              ))}
          </VStack>
        )}
        <SourcesFooter license={data.license ?? ""} licenseUrl={data.licenseUrl ?? ""} sources={data.sources ?? []} />
      </Box>
    );
  }

  // Story list view
  return (
    <Box p={4} maxW="2xl" mx="auto">
      <Box mb={2}>
        <Link href="/learn">
          <Text color="brand.fg" fontSize="sm">
            &larr; Back to Learn
          </Text>
        </Link>
      </Box>

      <Box mb={4}>
        <Box
          display="flex"
          justifyContent="space-between"
          alignItems="flex-start"
          gap={2}
        >
          <Box flex="1">
            <Heading size="lg">{data.name}</Heading>
            <Text fontSize="sm" color="fg.muted">
              {filter === "all"
                ? `${data.totalWordCount} words`
                : `${data.stories.reduce((sum, s) => sum + storyMatchCount(s, filter), 0)} words`}
            </Text>
          </Box>
          <Box display="flex" gap={2}>
            {hasReadableContent(data) && (
              <Link href={`/learn/${id}`}>
                <Button size="sm" variant="outline">
                  Read
                </Button>
              </Link>
            )}
            <Button
              size="sm"
              colorPalette="brand"
              onClick={() => setPdfOpen(true)}
            >
              Export PDF
            </Button>
          </Box>
        </Box>
        <Box mt={3}>
          <select
            style={{
              width: "100%",
              padding: "0.5rem",
              border: "1px solid",
              borderRadius: "0.375rem",
              fontSize: "0.875rem",
            }}
            value={filter}
            onChange={(e) => setFilter(e.target.value as StatusFilter)}
          >
            {filterOptions.map((opt) => (
              <option key={opt.value} value={opt.value}>
                {opt.label}
              </option>
            ))}
          </select>
        </Box>
      </Box>

      <VStack align="stretch" gap={2}>
        {visibleStories.map((story, i) => {
          const total = storyMatchCount(story, "all");
          const matched = storyMatchCount(story, filter);
          return (
            <Box
              key={i}
              p={3}
              borderWidth="1px"
              borderColor="border"
              borderRadius="md"
              cursor="pointer"
              _hover={{ bg: "bg.muted" }}
              onClick={() => setPickedStory(story)}
              display="flex"
              justifyContent="space-between"
              alignItems="center"
              gap={2}
            >
              <Box flex="1" minW={0}>
                <Text fontWeight="medium" truncate>
                  {story.event}
                </Text>
                {story.metadata &&
                  (story.metadata.series ||
                    story.metadata.season > 0) && (
                    <Text fontSize="xs" color="fg.muted">
                      {story.metadata.series}
                      {story.metadata.season > 0 &&
                        ` S${String(story.metadata.season).padStart(2, "0")}E${String(story.metadata.episode).padStart(2, "0")}`}
                    </Text>
                  )}
              </Box>
              <Box flexShrink={0} textAlign="right">
                <Text fontSize="xs" color="fg.muted">
                  {filter === "all" ? total : matched} words
                </Text>
                <Text fontSize="xs" color="fg.muted">
                  &rsaquo;
                </Text>
              </Box>
            </Box>
          );
        })}
      </VStack>

      {visibleStories.length === 0 && (
        <Text color="fg.muted" textAlign="center" mt={4}>
          No words match the selected filter.
        </Text>
      )}

      <SourcesFooter license={data.license ?? ""} licenseUrl={data.licenseUrl ?? ""} sources={data.sources ?? []} />

      <PdfPreviewModal
        notebookId={id}
        isOpen={pdfOpen}
        onClose={() => setPdfOpen(false)}
      />
    </Box>
  );
}

function SceneRow({
  scene,
  filter,
  originPartsMap,
}: {
  scene: StoryScene;
  filter: StatusFilter;
  originPartsMap: OriginPartsMap;
}) {
  const [open, setOpen] = useState(false);
  const total = matchCount(scene.definitions, "all");
  const matched = matchCount(scene.definitions, filter);

  return (
    <Box borderWidth="1px" borderColor="border" borderRadius="md" overflow="hidden">
      <Box
        p={3}
        cursor="pointer"
        _hover={{ bg: "bg.muted" }}
        onClick={() => setOpen(!open)}
        display="flex"
        justifyContent="space-between"
        alignItems="center"
        gap={2}
      >
        <Text fontSize="sm" fontWeight="medium" flex="1" truncate>
          {scene.title ||
            scene.definitions.map((d) => d.expression).join(" · ")}
        </Text>
        <Box display="flex" alignItems="center" gap={2} flexShrink={0}>
          <Text fontSize="xs" color="fg.muted">
            {filter === "all" ? total : matched} words
          </Text>
          <Text fontSize="xs" color="fg.muted">
            {open ? "\u25B2" : "\u25BC"}
          </Text>
        </Box>
      </Box>

      {open && (
        <Box borderTopWidth="1px" p={3}>
          {scene.conversations.length > 0 && (
            <VStack align="stretch" gap={1} mb={3}>
              {scene.conversations.map((conv, i) => (
                <Text key={i} fontSize="sm" color="fg.muted">
                  <Text as="span" fontWeight="bold" color="fg">
                    {conv.speaker}:
                  </Text>{" "}
                  &ldquo;{renderQuote(conv.quote)}&rdquo;
                </Text>
              ))}
            </VStack>
          )}
          <VStack align="stretch" gap={2}>
            {groupDefinitionsByConcept(scene.definitions)
              .filter(({ primary: w }) => filter === "all" || (filter === "skipped" ? w.isSkipped : w.learningStatus === filter && !w.isSkipped))
              .map(({ primary: word, members }, i) => {
                const excerpt = findProseContext(
                  scene.statements,
                  word.expression,
                );
                return (
                  <Box key={i}>
                    {excerpt && (
                      <Box
                        borderLeftWidth="2px"
                        borderColor="brand.emphasized"
                        pl={2}
                        mb={1}
                      >
                        <Text fontSize="xs" color="fg.muted" fontStyle="italic">
                          {highlightExpression(excerpt, [word.expression])}
                        </Text>
                      </Box>
                    )}
                    <WordCard word={word} conceptMembers={members} originPartsMap={originPartsMap} />
                  </Box>
                );
              })}
          </VStack>
        </Box>
      )}
    </Box>
  );
}

// VOCAB_SKIP_TYPES is the set of vocabulary quiz-type strings (matching the
// backend's SkippedAtMap keys) that the per-type skip checkboxes manage.
// Etymology types are intentionally excluded — vocab notebook words aren't
// shown in etymology quizzes, so toggling them here would be meaningless.
const VOCAB_SKIP_TYPES: { key: string; label: string; quizType: QuizType }[] = [
  { key: "notebook", label: "Standard", quizType: QuizType.STANDARD },
  { key: "reverse", label: "Reverse", quizType: QuizType.REVERSE },
  { key: "freeform", label: "Freeform", quizType: QuizType.FREEFORM },
  { key: "sentence", label: WORD_TO_SENTENCE, quizType: QuizType.SENTENCE },
];

// groupDefinitionsByConcept collapses concept member rows into a single
// "primary" row per concept (preferring the head's NotebookWord) so the
// scene renders one card per family. Non-concept words pass through. The
// returned shape carries every member's NotebookWord so the card can list
// per-member POS + meaning underneath one shared skip control — skipping
// the head propagates to all members on the backend side.
type ConceptGroup = {
  primary: NotebookWord;
  // members is populated when primary belongs to a multi-member concept;
  // empty/undefined for standalone words. Always includes primary itself.
  members?: NotebookWord[];
};

function groupDefinitionsByConcept(defs: NotebookWord[]): ConceptGroup[] {
  const out: ConceptGroup[] = [];
  const indexByHead = new Map<string, number>();
  for (const word of defs) {
    const head = word.conceptHead;
    if (!head) {
      out.push({ primary: word });
      continue;
    }
    const idx = indexByHead.get(head);
    if (idx === undefined) {
      indexByHead.set(head, out.length);
      out.push({ primary: word, members: [word] });
      continue;
    }
    const group = out[idx];
    group.members?.push(word);
    // Upgrade to the head's row when we encounter it after a non-head
    // member — the head carries the canonical display fields.
    if (word.expression === head && group.primary.expression !== head) {
      group.primary = word;
    }
  }
  return out;
}

function WordCard({
  word,
  conceptMembers,
  originPartsMap,
}: {
  word: NotebookWord;
  // conceptMembers is set when this card represents a multi-member
  // definitions concept. All members of the same concept (including the
  // head shown in `word`) appear inside this card; skip controls apply
  // to the concept as a whole — the backend propagates a skip on the
  // head to every sibling, so the user manages the family from one
  // place instead of touching each member individually.
  conceptMembers?: NotebookWord[];
  originPartsMap: OriginPartsMap;
}) {
  const isConcept = !!word.conceptHead && (conceptMembers?.length ?? 0) > 1;
  const [open, setOpen] = useState(false);
  const [skippedTypes, setSkippedTypes] = useState<Set<string>>(
    () => new Set(word.skippedQuizTypes),
  );

  const lastLog =
    word.learnedLogs.length > 0
      ? word.learnedLogs[word.learnedLogs.length - 1]
      : null;

  const etymologyData = originPartsMap.get(word.expression);
  const hasNoteId = word.noteId !== BigInt(0);
  const isSkippedAnywhere = skippedTypes.size > 0;

  async function toggleType(quizType: QuizType, key: string, nextChecked: boolean) {
    if (!hasNoteId) return;
    setSkippedTypes((prev) => {
      const next = new Set(prev);
      if (nextChecked) next.add(key);
      else next.delete(key);
      return next;
    });
    try {
      if (nextChecked) {
        await quizClient.skipWord({ noteId: word.noteId, quizTypes: [quizType], skipUntil: "" });
      } else {
        await quizClient.resumeWord({ noteId: word.noteId, quizTypes: [quizType] });
      }
    } catch {
      setSkippedTypes((prev) => {
        const next = new Set(prev);
        if (nextChecked) next.delete(key);
        else next.add(key);
        return next;
      });
    }
  }

  async function toggleAll(nextChecked: boolean) {
    if (!hasNoteId) return;
    const targets = nextChecked
      ? VOCAB_SKIP_TYPES.filter((t) => !skippedTypes.has(t.key))
      : VOCAB_SKIP_TYPES.filter((t) => skippedTypes.has(t.key));
    if (targets.length === 0) return;
    setSkippedTypes((prev) => {
      const next = new Set(prev);
      for (const t of targets) {
        if (nextChecked) next.add(t.key);
        else next.delete(t.key);
      }
      return next;
    });
    try {
      // One batched RPC instead of fanning out per-type calls — the previous
      // Promise.all raced inside the backend's read-modify-write of the
      // notebook YAML, dropping all but one of the skips.
      const quizTypes = targets.map((t) => t.quizType);
      if (nextChecked) {
        await quizClient.skipWord({ noteId: word.noteId, quizTypes, skipUntil: "" });
      } else {
        await quizClient.resumeWord({ noteId: word.noteId, quizTypes });
      }
    } catch {
      setSkippedTypes((prev) => {
        const next = new Set(prev);
        for (const t of targets) {
          if (nextChecked) next.delete(t.key);
          else next.add(t.key);
        }
        return next;
      });
    }
  }

  const allVocabChecked = VOCAB_SKIP_TYPES.every((t) => skippedTypes.has(t.key));

  // anchorKey backs the deep-link target. Both the bare expression and the
  // concept-head form may be referenced by an analytics `?word=…` query, so
  // the WordCard exposes both as DOM ids — the analytics origin link points
  // at the concept head, the bare expression covers everything else.
  const anchorKey = isConcept && word.conceptHead ? word.conceptHead : word.expression;

  return (
    <Box
      id={`word-${anchorKey}`}
      borderWidth="1px"
      borderColor="border"
      borderRadius="md"
      overflow="hidden"
      fontSize="sm"
      opacity={isSkippedAnywhere ? 0.6 : 1}
      // The page-level effect sets data-deep-link-flash on the target card
      // for a brief moment; the ring + offset glow makes the destination
      // obvious without altering the in-document layout.
      transition="box-shadow 0.4s"
      css={{
        "&[data-deep-link-flash='true']": {
          boxShadow: "0 0 0 2px var(--chakra-colors-brand-400)",
        },
      }}
    >
      <Box
        p={3}
        cursor="pointer"
        _hover={{ bg: "bg.muted" }}
        onClick={() => setOpen(!open)}
      >
        <Box
          display="flex"
          justifyContent="space-between"
          alignItems="flex-start"
          gap={2}
        >
          <Text fontWeight="semibold" flex="1">
            {isConcept ? word.conceptHead : word.expression}
          </Text>
          {isSkippedAnywhere ? (
            <SkippedTypeBadges types={Array.from(skippedTypes)} />
          ) : (
            <LearningStatusBadge status={word.learningStatus} />
          )}
        </Box>
        <Text color="fg.muted" mt={1}>
          {isConcept ? word.conceptMeaning : (word.meaning || word.definition)}
        </Text>
        {!isConcept && <FieldSource source={word.meaning ? word.fieldSources?.["meaning"] : word.fieldSources?.["definition"]} />}
        {isConcept && (
          <Box mt={2}>
            <Text fontSize="xs" color="fg.muted" fontStyle="italic" mb={1}>
              Family ({conceptMembers!.length})
            </Text>
            <VStack align="stretch" gap={0.5} pl={2}>
              {conceptMembers!.map((m, i) => (
                <Text key={i} fontSize="xs">
                  <Text as="span" fontWeight="semibold">{m.expression}</Text>
                  {m.partOfSpeech && <Text as="span" color="fg.muted"> [{m.partOfSpeech}]</Text>}
                  {m.meaning && <Text as="span" color="fg.muted">: {m.meaning}</Text>}
                </Text>
              ))}
            </VStack>
          </Box>
        )}
        {etymologyData && (
          <Box mt={2}>
            <Text fontSize="xs" color="fg.muted" mb={1}>
              Origins:
            </Text>
            <Box display="flex" alignItems="center" gap={1} flexWrap="wrap">
              {etymologyData.parts.map((part, j) => (
                <Box key={j} display="flex" alignItems="center" gap={1}>
                  {j > 0 && (
                    <Text fontSize="xs" color="fg.muted">
                      +
                    </Text>
                  )}
                  <Link
                    href={`/notebooks/etymology/${etymologyData.etymologyNotebookId}?origin=${encodeURIComponent(part.origin)}`}
                  >
                    <Box
                      display="inline-flex"
                      alignItems="center"
                      gap={1}
                      px={2}
                      py={0.5}
                      borderRadius="full"
                      borderWidth="1px"
                      borderColor="brand.solid"
                      bg="brand.subtle"
                      cursor="pointer"
                      _hover={{ bg: "brand.muted" }}
                    >
                      <Text fontSize="xs" color="brand.fg" fontFamily="mono" fontWeight="medium">
                        {part.origin}
                      </Text>
                      {part.language && (
                        <Box
                          px={1.5}
                          py={0}
                          borderRadius="full"
                          bg="bg.muted"
                          fontSize="2xs"
                          color="fg.muted"
                        >
                          {part.language}
                        </Box>
                      )}
                    </Box>
                  </Link>
                  {/* Beside the chip, not inside its link: a tap plays the root. */}
                  {isSpokenPart(part.type) && <RootPronounceButton text={part.origin} language={part.language} size="2xs" />}
                </Box>
              ))}
            </Box>
          </Box>
        )}
        {word.nextReviewDate && (
          <Text fontSize="xs" color="fg.muted" mt={1}>
            Next review: {formatReviewDate(word.nextReviewDate)}
          </Text>
        )}
      </Box>

      {open && (
        <Box p={3} pt={0} borderTopWidth="1px" bg="bg.subtle">
          <VStack align="stretch" gap={2} fontSize="sm" pt={3}>
            {hasNoteId && (
              <Box onClick={(e) => e.stopPropagation()}>
                <Text fontWeight="bold" mb={1}>
                  Skip from quiz:
                </Text>
                <Box display="flex" gap={4} flexWrap="wrap">
                  <Checkbox.Root
                    checked={allVocabChecked}
                    onCheckedChange={(d) => toggleAll(d.checked === true)}
                  >
                    <Checkbox.HiddenInput />
                    <Checkbox.Control />
                    <Checkbox.Label>All</Checkbox.Label>
                  </Checkbox.Root>
                  {VOCAB_SKIP_TYPES.map((t) => (
                    <Checkbox.Root
                      key={t.key}
                      checked={skippedTypes.has(t.key)}
                      onCheckedChange={(d) => toggleType(t.quizType, t.key, d.checked === true)}
                    >
                      <Checkbox.HiddenInput />
                      <Checkbox.Control />
                      <Checkbox.Label>{t.label}</Checkbox.Label>
                    </Checkbox.Root>
                  ))}
                </Box>
              </Box>
            )}
            {word.partOfSpeech && (
              <Text>
                <Text as="span" fontWeight="bold">
                  Part of speech:
                </Text>{" "}
                {word.partOfSpeech}
              </Text>
            )}
            {word.pronunciation && (
              <Text>
                <Text as="span" fontWeight="bold">
                  Pronunciation:
                </Text>{" "}
                {word.pronunciation}
                <FieldSource source={word.fieldSources?.["pronunciation"]} />
              </Text>
            )}
            {word.origin && (
              <Text>
                <Text as="span" fontWeight="bold">
                  Origin:
                </Text>{" "}
                {word.origin}
                <FieldSource source={word.fieldSources?.["origin"]} />
              </Text>
            )}
            {word.examples.length > 0 && (
              <Box>
                <Text fontWeight="bold">Examples:</Text>
                {word.examples.map((ex, i) => (
                  <Box key={i} pl={2}>
                    <Text color="fg.muted">{ex}</Text>
                    <ExampleAttribution source={word.exampleDetails?.[i]?.source} />
                  </Box>
                ))}
              </Box>
            )}
            {word.synonyms.length > 0 && (
              <Text>
                <Text as="span" fontWeight="bold">
                  Synonyms:
                </Text>{" "}
                {word.synonyms.join(", ")}
                <FieldSource source={word.fieldSources?.["synonyms"]} />
              </Text>
            )}
            {word.learnedLogs.length > 0 && (
              <Box>
                <Text fontWeight="bold" mb={1}>
                  Learning History:
                </Text>
                <VStack align="stretch" gap={1}>
                  {word.learnedLogs.map((log, i) => (
                    <Box
                      key={i}
                      display="flex"
                      gap={2}
                      alignItems="center"
                      fontSize="xs"
                    >
                      <Text color="fg.muted" minW="80px">
                        {log.learnedAt || "-"}
                      </Text>
                      <LearningStatusBadge status={log.status} />
                      <Text color="fg.muted">Q:{log.quality}</Text>
                      <Text color="fg.muted">{log.intervalDays}d</Text>
                    </Box>
                  ))}
                </VStack>
              </Box>
            )}
            {lastLog && (
              <Text fontSize="xs" color="fg.muted">
                Last studied: {lastLog.learnedAt || "-"}
              </Text>
            )}
          </VStack>
        </Box>
      )}
    </Box>
  );
}
