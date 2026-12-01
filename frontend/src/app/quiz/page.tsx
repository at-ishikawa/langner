"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import Link from "next/link";
import {
  Box,
  Button,
  Checkbox,
  Heading,
  Input,
  Spinner,
  Switch,
  Text,
  VStack,
} from "@chakra-ui/react";
import {
  quizClient,
  messageForRpcError,
  type NotebookSummary,
  type Flashcard as ProtoFlashcard,
  type ReverseFlashcard as ProtoReverseFlashcard,
} from "@/lib/client";
import { useQuizStore } from "@/store/quizStore";
import RelearnStart from "@/components/RelearnStart";
import GrammarStart from "@/components/GrammarStart";
import RootFamilyStart from "@/components/RootFamilyStart";
import { useSession } from "@/components/SessionProvider";

type Tab = "vocabulary" | "relearn" | "grammar" | "roots";
// "words" is the notebook word quiz, asked in the Standard direction, the
// Reverse direction, or both in one session.
type VocabMode = "words" | "freeform";
type Direction = "standard" | "reverse";
// SessionKind is what a "words" session asks: one direction, or both.
type SessionKind = Direction | "combined";

const tabLabels: Record<Tab, string> = {
  vocabulary: "Vocabulary",
  relearn: "Relearn",
  grammar: "Grammar",
  roots: "Roots",
};

const vocabularyModes: { key: VocabMode; title: string; description: string }[] = [
  { key: "words", title: "Notebook words", description: "Recall words from your notebooks" },
  { key: "freeform", title: "Freeform", description: "Type any word and its meaning" },
];

const directionOptions: { key: Direction; title: string; description: string }[] = [
  { key: "standard", title: "Standard", description: "See a word, type its meaning" },
  { key: "reverse", title: "Reverse", description: "See a meaning, type the word" },
];

function toFlashcard(f: ProtoFlashcard) {
  return {
    noteId: f.noteId, entry: f.entry, originalEntry: f.originalEntry, examples: f.examples,
    conceptHead: f.conceptHead, conceptMembers: f.conceptMembers, conceptMeaning: f.conceptMeaning,
    notebookName: f.notebookName,
  };
}

function toReverseFlashcard(f: ProtoReverseFlashcard) {
  return {
    noteId: f.noteId, meaning: f.meaning, contexts: f.contexts,
    notebookName: f.notebookName, storyTitle: f.storyTitle, sceneTitle: f.sceneTitle,
    conceptHead: f.conceptHead, conceptMembers: f.conceptMembers, conceptMeaning: f.conceptMeaning,
  };
}

export default function QuizHubPage() {
  const router = useRouter();
  const { user } = useSession();
  const [tab, setTab] = useState<Tab>("vocabulary");
  const [selectedVocabMode, setSelectedVocabMode] = useState<VocabMode | null>(null);
  // directions picks what a "words" session asks; at least one is needed.
  const [directions, setDirections] = useState<Record<Direction, boolean>>({
    standard: true,
    reverse: false,
  });

  const [notebooks, setNotebooks] = useState<NotebookSummary[]>([]);
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());
  // sectionSelections holds per-notebook section title sets when the user
  // narrows a notebook to specific chapters/sessions. Absence means "all
  // sections" (the default when a notebook is checked).
  const [sectionSelections, setSectionSelections] = useState<Map<string, Set<string>>>(new Map());
  const [expandedIds, setExpandedIds] = useState<Set<string>>(new Set());
  const [includeUnstudied, setIncludeUnstudied] = useState(false);
  const [listMissingContext, setListMissingContext] = useState(false);
  const [loading, setLoading] = useState(true);
  const [starting, setStarting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // Daily session target: a soft goal for how many words to review in one
  // sitting, so a large backlog becomes a bounded, finishable session instead
  // of an impossible "review everything". Whatever isn't picked simply stays
  // due for a later day. Remembered across visits in localStorage; read in an
  // effect (not during render) to avoid an SSR hydration mismatch.
  const [sessionTarget, setSessionTarget] = useState(40);
  useEffect(() => {
    const saved = Number(window.localStorage.getItem("langner.sessionTarget"));
    if (Number.isFinite(saved) && saved > 0) setSessionTarget(saved);
  }, []);
  const chooseTarget = (n: number) => {
    setSessionTarget(n);
    window.localStorage.setItem("langner.sessionTarget", String(n));
  };

  const setFlashcards = useQuizStore((s) => s.setFlashcards);
  const setReverseFlashcards = useQuizStore((s) => s.setReverseFlashcards);
  const setWordCount = useQuizStore((s) => s.setWordCount);
  const setFreeformExpressions = useQuizStore((s) => s.setFreeformExpressions);
  const setFreeformNextReviewDates = useQuizStore((s) => s.setFreeformNextReviewDates);
  const setQuizType = useQuizStore((s) => s.setQuizType);
  const resetQuiz = useQuizStore((s) => s.reset);
  const feedbackInterval = useQuizStore((s) => s.feedbackInterval);
  const setFeedbackInterval = useQuizStore((s) => s.setFeedbackInterval);
  const [feedbackIntervalText, setFeedbackIntervalText] = useState(
    feedbackInterval.toString(),
  );

  // Re-fetch the notebook summary list whenever includeUnstudied flips
  // so per-notebook + per-section counts match what the actual quiz
  // will load. Only the FIRST fetch shows the full-page spinner; toggle-
  // driven refetches keep the current list visible and swap counts in
  // place when the response arrives — toggling the switch shouldn't feel
  // like a page reload. initialLoadRef gates that distinction.
  // Open the Relearn tab when arrived at via /quiz?tab=relearn (from the
  // relearn complete screen's "Relearn again", or a session that ended empty).
  useEffect(() => {
    const t = new URLSearchParams(window.location.search).get("tab");
    if (t === "relearn" || t === "grammar" || t === "roots") {
      setTab(t as Tab);
    }
  }, []);

  const initialLoadRef = useRef(true);
  useEffect(() => {
    if (initialLoadRef.current) {
      setLoading(true);
    }
    quizClient
      .getQuizOptions({ includeUnstudied })
      .then((res) => setNotebooks(res.notebooks ?? []))
      .catch(() => setError("Failed to load notebooks"))
      .finally(() => {
        setLoading(false);
        initialLoadRef.current = false;
      });
  }, [includeUnstudied]);

  // Deep link from the Today dashboard: ?notebook=<id> opens the vocabulary
  // planner focused on that one notebook — standard mode, the notebook
  // pre-picked and expanded to its chapters — so starting a bounded session is
  // one more tap. Applied ONCE, and only after the notebook list has loaded:
  // selecting before the fetch resolves would be wiped by the effect that
  // prunes selections not present in displayedNotebooks (empty pre-fetch).
  const appliedNotebookDeepLink = useRef(false);
  useEffect(() => {
    if (appliedNotebookDeepLink.current || notebooks.length === 0) return;
    appliedNotebookDeepLink.current = true;
    const nb = new URLSearchParams(window.location.search).get("notebook");
    if (nb && notebooks.some((n) => n.notebookId === nb)) {
      setTab("vocabulary");
      setSelectedVocabMode("words");
      setDirections({ standard: true, reverse: false });
      setSelectedIds(new Set([nb]));
      setExpandedIds(new Set([nb]));
    }
  }, [notebooks]);

  const selectedMode = selectedVocabMode;

  const isFreeformMode = tab === "vocabulary" && selectedVocabMode === "freeform";
  const sessionKind: SessionKind | null =
    directions.standard && directions.reverse
      ? "combined"
      : directions.standard
        ? "standard"
        : directions.reverse
          ? "reverse"
          : null;

  // Notebook lists. The Vocabulary tab lists a notebook iff it STRUCTURALLY
  // has vocabulary entries (vocabularyCount > 0) and isn't owned by another
  // tab — Etymology and Grammar notebooks are excluded here (etymology words
  // are quizzed as ordinary vocabulary; grammar has its own tab).
  // This structural gate is independent of studied/due state, so it runs for
  // both toggle positions: it drops grammar-only rows and definition-less
  // journals, and collapses a Journal+Grammar duplicate id (grammar carries
  // no vocabulary) to at most one row. The separate SR/due filter below still
  // governs studied-vs-unstudied among a WITH-vocabulary notebook's words —
  // vocabularyCount is never conflated with reviewCount.
  const displayedNotebooks = useMemo(() => {
    const base = notebooks.filter((n) => {
      // Vocabulary tab: exclude other tabs' kinds and empty notebooks.
      if (n.kind === "Etymology" || n.kind === "Grammar") return false;
      return n.vocabularyCount > 0;
    });
    if (includeUnstudied || isFreeformMode) return base;
    return base.filter((n) => {
      if (sessionKind === "combined") return n.combinedReviewCount > 0;
      if (sessionKind === "reverse") return n.reverseReviewCount > 0;
      return n.reviewCount > 0;
    });
  }, [notebooks, includeUnstudied, isFreeformMode, sessionKind]);

  // Drop selections that are hidden by the current filter so the user doesn't
  // accidentally start a quiz referencing notebooks they can no longer see.
  useEffect(() => {
    const displayedIds = new Set(displayedNotebooks.map((n) => n.notebookId));
    setSelectedIds((prev) => {
      const next = new Set(Array.from(prev).filter((id) => displayedIds.has(id)));
      return next.size === prev.size ? prev : next;
    });
    setSectionSelections((prev) => {
      const next = new Map<string, Set<string>>();
      for (const [id, sections] of prev.entries()) {
        if (displayedIds.has(id)) next.set(id, sections);
      }
      return next.size === prev.size ? prev : next;
    });
  }, [displayedNotebooks]);

  const allSelected =
    displayedNotebooks.length > 0 &&
    displayedNotebooks.every((n) => selectedIds.has(n.notebookId));

  const toggleNotebook = (id: string) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
    // Clearing a notebook also clears any per-section narrowing it had —
    // re-checking later starts fresh with "all sections".
    setSectionSelections((prev) => {
      if (!prev.has(id)) return prev;
      const next = new Map(prev);
      next.delete(id);
      return next;
    });
  };

  const toggleAll = () => {
    if (allSelected) {
      setSelectedIds(new Set());
      setSectionSelections(new Map());
    } else {
      setSelectedIds(new Set(displayedNotebooks.map((n) => n.notebookId)));
      // "All notebooks" implies "all sections" — drop any narrowing.
      setSectionSelections(new Map());
    }
  };

  const toggleSection = (notebook: NotebookSummary, sectionTitle: string) => {
    const id = notebook.notebookId;
    const allTitles = (notebook.sections ?? []).map((s) => s.title);
    const notebookSelected = selectedIds.has(id);
    const existing = sectionSelections.get(id);

    // Resolve the *currently displayed* set of checked sections so the
    // toggle matches what the user sees:
    //   - notebook unchecked → no sections shown checked → start empty.
    //   - notebook checked, no explicit narrowing → all sections shown
    //     checked → start with the full set.
    //   - notebook checked, explicit narrowing → start with that set.
    let current: Set<string>;
    if (!notebookSelected) {
      current = new Set();
    } else if (existing) {
      current = new Set(existing);
    } else {
      current = new Set(allTitles);
    }
    if (current.has(sectionTitle)) current.delete(sectionTitle);
    else current.add(sectionTitle);

    setSectionSelections((prev) => {
      const next = new Map(prev);
      if (current.size === 0) {
        next.delete(id);
      } else if (current.size === allTitles.length) {
        // Everything checked → drop the explicit set so we always send
        // "all sections" (resilient to future section additions).
        next.delete(id);
      } else {
        next.set(id, current);
      }
      return next;
    });

    setSelectedIds((prev) => {
      const isNowSelected = current.size > 0;
      if (isNowSelected === prev.has(id)) return prev;
      const next = new Set(prev);
      if (isNowSelected) next.add(id);
      else next.delete(id);
      return next;
    });
  };

  const isSectionChecked = (notebookId: string, sectionTitle: string): boolean => {
    if (!selectedIds.has(notebookId)) return false;
    const sel = sectionSelections.get(notebookId);
    if (!sel) return true; // notebook checked + no narrowing = all sections in
    return sel.has(sectionTitle);
  };

  const toggleExpanded = (id: string) => {
    setExpandedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  // pickModeCount maps a section/notebook count source to the selected
  // directions. Standard and Reverse are counted separately because a word can
  // be due in one direction and not the other (each tracks its own SR interval
  // and skip flag). With both selected it is the combined count: a word due
  // both ways is asked once, so it counts once — the count is what the session
  // asks.
  const pickModeCount = (counts: {
    reviewCount: number;
    reverseReviewCount: number;
    combinedReviewCount: number;
  }): number => {
    if (sessionKind === "combined") return counts.combinedReviewCount;
    if (sessionKind === "reverse") return counts.reverseReviewCount;
    return counts.reviewCount;
  };

  // totalDue sums only the words actually due across the active selection,
  // honouring per-section narrowing. When a notebook has no per-section
  // narrowing we fall back to its notebook-level count.
  const totalDue = displayedNotebooks
    .filter((n) => selectedIds.has(n.notebookId))
    .reduce((sum, n) => {
      const sel = sectionSelections.get(n.notebookId);
      if (!sel || (n.sections ?? []).length === 0) {
        return sum + pickModeCount(n);
      }
      const sectionSum = (n.sections ?? [])
        .filter((s) => sel.has(s.title))
        .reduce((acc, s) => acc + pickModeCount(s), 0);
      return sum + sectionSum;
    }, 0);

  const handleTabChange = (newTab: Tab) => {
    setTab(newTab);
    setSelectedIds(new Set());
    setSectionSelections(new Map());
    setExpandedIds(new Set());
  };

  const toggleDirection = (direction: Direction) => {
    setDirections((prev) => ({ ...prev, [direction]: !prev[direction] }));
  };

  const handleModeSelect = (mode: string) => {
    const m = mode as VocabMode;
    setSelectedVocabMode(selectedVocabMode === m ? null : m);
    setSelectedIds(new Set());
    setSectionSelections(new Map());
    setExpandedIds(new Set());
  };

  // buildNotebookSections turns the local selection state into the
  // NotebookSection list the backend expects. A notebook with no per-section
  // narrowing is sent with an empty section_titles list ("all sections").
  const buildNotebookSections = (): { notebookId: string; sectionTitles: string[] }[] => {
    return Array.from(selectedIds).map((id) => {
      const sel = sectionSelections.get(id);
      return { notebookId: id, sectionTitles: sel ? Array.from(sel) : [] };
    });
  };

  const showNotebookSelection =
    selectedMode !== null && !isFreeformMode && sessionKind !== null;

  const showFeedbackInterval = selectedMode !== null && !isFreeformMode;

  // startWords loads a "words" session. Both directions load together for a
  // combined session (the Reverse half without the words the Standard half
  // asks); if either fails the session does not start and the failure is shown,
  // rather than silently running only the other direction.
  const startWords = async (kind: SessionKind, feedbackEvery: number) => {
    const notebookSections = buildNotebookSections();
    const [standardRes, reverseRes] = await Promise.allSettled([
      kind === "reverse"
        ? Promise.resolve({ flashcards: [] as ProtoFlashcard[] })
        : quizClient.startQuiz({ notebookSections, includeUnstudied }),
      kind === "standard"
        ? Promise.resolve({ flashcards: [] as ProtoReverseFlashcard[] })
        : quizClient.startReverseQuiz({
            notebookSections,
            includeUnstudied,
            listMissingContext: kind === "reverse" && listMissingContext,
            excludeStandardDue: kind === "combined",
          }),
    ]);
    const failures: string[] = [];
    for (const [label, res] of [["Standard", standardRes], ["Reverse", reverseRes]] as const) {
      if (res.status === "rejected") {
        const message = messageForRpcError(res.reason, "Couldn't load the words. Try again.");
        failures.push(kind === "combined" ? `Couldn't start the ${label} part: ${message}` : message);
      }
    }
    if (standardRes.status === "rejected" || reverseRes.status === "rejected") {
      setError(failures.join(" "));
      return;
    }
    const standardCards = standardRes.value.flashcards ?? [];
    const reverseCards = reverseRes.value.flashcards ?? [];
    if (standardCards.length + reverseCards.length === 0) {
      setError("No words are due in this selection.");
      return;
    }
    resetQuiz();
    setFeedbackInterval(feedbackEvery);
    setQuizType(kind);
    setFlashcards(standardCards.map(toFlashcard));
    setReverseFlashcards(reverseCards.map(toReverseFlashcard));
    router.push("/quiz/vocabulary");
  };

  const startFreeform = async () => {
    try {
      const res = await quizClient.startFreeformQuiz({});
      resetQuiz();
      setQuizType("freeform");
      setWordCount(res.wordCount);
      setFreeformExpressions(res.expressions ?? []);
      setFreeformNextReviewDates(res.expressionNextReviewDate ?? {});
      router.push("/quiz/freeform");
    } catch (err) {
      setError(messageForRpcError(err, "Couldn't start the quiz. Try again."));
    }
  };

  const handleStart = async () => {
    setError(null);
    if (isFreeformMode) {
      setStarting(true);
      await startFreeform();
      setStarting(false);
      return;
    }
    if (sessionKind === null) return;
    const parsed = parseInt(feedbackIntervalText, 10);
    if (!Number.isFinite(parsed) || parsed < 1) {
      setError("Feedback interval must be a positive number");
      return;
    }
    setStarting(true);
    await startWords(sessionKind, parsed);
    setStarting(false);
  };

  const modes = vocabularyModes;

  if (loading) {
    return (
      <Box maxW="xl" mx="auto" p={4} textAlign="center">
        <Spinner size="lg" />
      </Box>
    );
  }

  return (
    <Box maxW="xl" mx="auto">
      {/* Header — left-aligned editorial title, consistent with every other
          content page (Today / Analytics / Books / History / Settings). */}
      <Box px={4} pt={6} pb={3}>
        <Heading size="lg">Quiz</Heading>
      </Box>

      {/* No API key yet: grading will fail until the user registers one, so
          prompt them to Settings before they start a quiz. */}
      {user && !user.hasApiKey && (
        <Box
          role="alert"
          mx={4}
          mt={3}
          borderWidth="1px"
          borderColor="orange.emphasized"
          bg="orange.subtle"
          color="orange.fg"
          borderRadius="md"
          px={4}
          py={3}
          fontSize="sm"
        >
          You haven&apos;t added an LLM API key yet, so grading won&apos;t work.{" "}
          <Link href="/settings">
            <Text as="span" textDecoration="underline" fontWeight="semibold">
              Add one in Settings
            </Text>
          </Link>
          .
        </Box>
      )}

      {/* Tabs — Vocabulary switches mode cards in place; Relearn, Grammar and Roots are
          cross-quiz-type flows whose tabs navigate to their own start screens. */}
      <Box bg="bg" borderBottomWidth="1px" borderColor="border" display="flex">
        {(["vocabulary", "relearn", "grammar", "roots"] as Tab[]).map((t) => (
          <Box
            key={t}
            flex={1}
            textAlign="center"
            py={2}
            cursor="pointer"
            onClick={() => handleTabChange(t)}
            position="relative"
          >
            <Text
              fontSize="sm"
              fontWeight={tab === t ? "semibold" : "normal"}
              color={tab === t ? "brand.fg" : "fg.muted"}
            >
              {tabLabels[t]}
            </Text>
            {tab === t && (
              <Box
                position="absolute"
                bottom={0}
                left="50%"
                transform="translateX(-50%)"
                w="60%"
                h="3px"
                borderRadius="full"
                bg="brand.solid"
              />
            )}
          </Box>
        ))}
      </Box>

      {/* Content: the Relearn tab renders its start screen inline (so it stays
          within the tabbed hub); the other tabs show mode cards + notebooks. */}
      {tab === "relearn" ? (
        <RelearnStart />
      ) : tab === "grammar" ? (
        <GrammarStart />
      ) : tab === "roots" ? (
        <RootFamilyStart />
      ) : (
      <Box p={4} display="flex" flexDirection="column" gap={3}>
        {modes.map((mode) => {
          const isSelected = selectedMode === mode.key;
          return (
            <Box
              key={mode.key}
              p={4}
              bg="panel"
              borderWidth={isSelected ? "2px" : "1px"}
              borderColor={isSelected ? "brand.solid" : "border"}
              borderRadius="lg"
              cursor="pointer"
              onClick={() => handleModeSelect(mode.key)}
            >
              <Box display="flex" alignItems="center" justifyContent="space-between">
                <Box>
                  <Text fontWeight="semibold" fontSize="md">{mode.title}</Text>
                  <Text fontSize="xs" color="fg.muted">{mode.description}</Text>
                </Box>
                {!isSelected && (
                  <Text fontSize="sm" color="fg.muted" flexShrink={0}>&rsaquo;</Text>
                )}
              </Box>
              {/* Directions: Standard, Reverse, or both in one session. The
                  click is kept inside so ticking a box doesn't deselect the card. */}
              {isSelected && mode.key === "words" && (
                <VStack
                  align="stretch"
                  gap={2}
                  mt={3}
                  pt={3}
                  borderTopWidth="1px"
                  borderColor="border"
                  cursor="default"
                  onClick={(e) => e.stopPropagation()}
                >
                  {directionOptions.map((d) => (
                    <Checkbox.Root
                      key={d.key}
                      checked={directions[d.key]}
                      onCheckedChange={() => toggleDirection(d.key)}
                      alignItems="flex-start"
                    >
                      <Checkbox.HiddenInput />
                      <Checkbox.Control mt={0.5} />
                      <Checkbox.Label>
                        <Text as="span" display="block" fontWeight="medium">{d.title}</Text>
                        <Text as="span" display="block" fontSize="xs" color="fg.muted" fontWeight="normal">
                          {d.description}
                        </Text>
                      </Checkbox.Label>
                    </Checkbox.Root>
                  ))}
                  <Text fontSize="xs" color={sessionKind === null ? "red.fg" : "fg.muted"}>
                    {sessionKind === null
                      ? "Choose Standard, Reverse, or both."
                      : sessionKind === "combined"
                        ? "One session asks both. A word due both ways is asked once, in Standard."
                        : "Tick both to ask Standard and Reverse in one session."}
                  </Text>
                </VStack>
              )}
            </Box>
          );
        })}

        {/* Quiz options (shown above the notebook picker so filters apply) */}
        {selectedMode !== null && (
          <VStack align="stretch" gap={3} mt={1}>
            {showNotebookSelection && !isFreeformMode && (
              <Switch.Root
                checked={includeUnstudied}
                onCheckedChange={(e) => setIncludeUnstudied(e.checked)}
              >
                <Switch.HiddenInput />
                <Switch.Control />
                <Switch.Label>Include unstudied words</Switch.Label>
              </Switch.Root>
            )}

            {sessionKind === "reverse" && showNotebookSelection && (
              <Switch.Root
                checked={listMissingContext}
                onCheckedChange={(e) => setListMissingContext(e.checked)}
              >
                <Switch.HiddenInput />
                <Switch.Control />
                <Switch.Label>List words missing context</Switch.Label>
              </Switch.Root>
            )}

            {showFeedbackInterval && (
              <Box>
                <Text fontWeight="medium" fontSize="sm" mb={1}>
                  Questions per feedback screen
                </Text>
                <Input
                  type="number"
                  min={1}
                  value={feedbackIntervalText}
                  onChange={(e) => setFeedbackIntervalText(e.target.value)}
                  placeholder="10"
                />
                <Text fontSize="xs" color="fg.muted" mt={1}>
                  See feedback for multiple answers at once. Default: 10.
                </Text>
              </Box>
            )}
          </VStack>
        )}

        {/* Notebook selection (filtered by selected options) */}
        {showNotebookSelection && (
          <Box mt={1}>
            <Text fontWeight="medium" fontSize="sm" mb={1}>
              Select notebooks
            </Text>

            {/* Daily session target — a soft, bounded goal so a big backlog
                becomes a finishable session. Drives the guidance below the
                picker; the rest always stays due for a later day. */}
            <Box display="flex" alignItems="center" gap={2} mb={3} flexWrap="wrap">
              <Text fontSize="xs" color="fg.muted">
                Session target
              </Text>
              {[20, 40, 60].map((n) => {
                const active = sessionTarget === n;
                return (
                  <Box
                    as="button"
                    key={n}
                    onClick={() => chooseTarget(n)}
                    px={3}
                    py={1}
                    borderRadius="full"
                    borderWidth="1px"
                    fontSize="xs"
                    fontFamily="mono"
                    cursor="pointer"
                    bg={active ? "brand.solid" : "transparent"}
                    color={active ? "brand.contrast" : "fg.muted"}
                    borderColor={active ? "brand.solid" : "border"}
                    css={{ fontVariantNumeric: "tabular-nums" }}
                    aria-pressed={active}
                  >
                    {n}
                  </Box>
                );
              })}
            </Box>

            {displayedNotebooks.length === 0 ? (
              <Text fontSize="sm" color="fg.muted" mt={2}>
                {isFreeformMode ? (
                  "No notebooks available for this mode."
                ) : (
                  <>
                    No notebooks have words due for this mode. Turn on{" "}
                    <Text as="span" fontWeight="medium">Include unstudied words</Text>{" "}
                    to see more.
                  </>
                )}
              </Text>
            ) : (
              <VStack align="stretch" gap={3}>
                <Checkbox.Root checked={allSelected} onCheckedChange={toggleAll}>
                  <Checkbox.HiddenInput />
                  <Checkbox.Control />
                  <Checkbox.Label fontWeight="bold">All notebooks</Checkbox.Label>
                </Checkbox.Root>

                {displayedNotebooks.map((notebook) => {
                  const sections = notebook.sections ?? [];
                  const expanded = expandedIds.has(notebook.notebookId);
                  const sel = sectionSelections.get(notebook.notebookId);
                  const partial =
                    selectedIds.has(notebook.notebookId) && sel !== undefined && sel.size < sections.length;
                  return (
                    <Box key={notebook.notebookId}>
                      <Box display="flex" alignItems="center" gap={2}>
                        <Checkbox.Root
                          checked={selectedIds.has(notebook.notebookId)}
                          onCheckedChange={() => toggleNotebook(notebook.notebookId)}
                          flex="1"
                        >
                          <Checkbox.HiddenInput />
                          <Checkbox.Control />
                          <Checkbox.Label flex="1">
                            <Box display="flex" justifyContent="space-between" w="full">
                              <Text>
                                {notebook.name}
                                {partial && (
                                  <Text as="span" color="fg.muted" fontSize="xs" ml={1}>
                                    ({sel!.size}/{sections.length})
                                  </Text>
                                )}
                              </Text>
                              <Text
                                color="fg.muted"
                                fontSize="sm"
                                fontFamily="mono"
                                css={{ fontVariantNumeric: "tabular-nums" }}
                              >
                                {pickModeCount(notebook)}
                              </Text>
                            </Box>
                          </Checkbox.Label>
                        </Checkbox.Root>
                        {sections.length > 0 && (
                          <Box
                            as="button"
                            onClick={() => toggleExpanded(notebook.notebookId)}
                            fontSize="xs"
                            color="brand.fg"
                            cursor="pointer"
                            px={2}
                            aria-label={expanded ? "Hide sections" : "Show sections"}
                          >
                            {expanded ? "▲" : "▼"}
                          </Box>
                        )}
                      </Box>
                      {expanded && sections.length > 0 && (
                        <VStack align="stretch" gap={1} pl={6} mt={1} mb={1}>
                          {sections.map((section) => (
                            <Checkbox.Root
                              key={section.title}
                              checked={isSectionChecked(notebook.notebookId, section.title)}
                              onCheckedChange={() => toggleSection(notebook, section.title)}
                              size="sm"
                            >
                              <Checkbox.HiddenInput />
                              <Checkbox.Control />
                              <Checkbox.Label fontSize="sm" color="fg" flex="1">
                                <Box display="flex" justifyContent="space-between" w="full">
                                  <Text as="span" truncate>{section.title}</Text>
                                  <Text
                                    as="span"
                                    color="fg.muted"
                                    fontSize="xs"
                                    ml={2}
                                    fontFamily="mono"
                                    css={{ fontVariantNumeric: "tabular-nums" }}
                                  >
                                    {pickModeCount(section)}
                                  </Text>
                                </Box>
                              </Checkbox.Label>
                            </Checkbox.Root>
                          ))}
                        </VStack>
                      )}
                    </Box>
                  );
                })}
              </VStack>
            )}

            {displayedNotebooks.length > 0 && (
              <Box mt={4} textAlign="center">
                <Text fontWeight="bold">{totalDue} words selected</Text>
                <Text fontSize="xs" color="fg.muted" mt={1}>
                  {totalDue === 0
                    ? `Pick a notebook or a few chapters — aim for about ${sessionTarget}.`
                    : totalDue <= sessionTarget
                      ? "A good session — whatever you don't pick stays due for a later day."
                      : `More than today's target of ${sessionTarget}. Fewer chapters is fine; the rest stays due for later.`}
                </Text>
              </Box>
            )}
          </Box>
        )}

        {/* Freeform vocab -- no notebook selection needed */}
        {tab === "vocabulary" && selectedVocabMode === "freeform" && (
          <Text color="fg.muted" textAlign="center">
            {notebooks.reduce((sum, n) => sum + n.reviewCount, 0)} words
            available across all notebooks
          </Text>
        )}

        {/* Start button -- only show when a mode is selected */}
        {selectedMode !== null && (
          <Button
            mt={2}
            w="full"
            colorPalette="brand"
            disabled={
              (!isFreeformMode && sessionKind === null) ||
              (showNotebookSelection && selectedIds.size === 0) ||
              starting
            }
            onClick={handleStart}
          >
            {starting ? <Spinner size="sm" /> : "Start"}
          </Button>
        )}

        {error && (
          <Text role="alert" color="red.fg" mt={2}>{error}</Text>
        )}
      </Box>
      )}
    </Box>
  );
}
