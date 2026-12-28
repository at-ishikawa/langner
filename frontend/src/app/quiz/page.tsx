"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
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
  messageForActionError,
  messageForRpcError,
  type NotebookSummary,
  type RootFamilyNotebook,
  type RootFamilyRound,
  type Flashcard as ProtoFlashcard,
  type ReverseFlashcard as ProtoReverseFlashcard,
  type SentenceCard as ProtoSentenceCard,
  type SentenceReviewCounts,
} from "@/lib/client";
import { useQuizStore } from "@/store/quizStore";
import { useRootFamilyStore } from "@/store/rootFamilyStore";
import RelearnStart from "@/components/RelearnStart";
import GrammarStart from "@/components/GrammarStart";
import { useSession } from "@/components/SessionProvider";
import { FREE_PRACTICE, MEANING_TO_WORD, WORD_TO_MEANING, WORD_TO_SENTENCE } from "@/lib/quizTypeLabels";
import { mixSession } from "@/lib/sessionMix";

type Tab = "vocabulary" | "relearn" | "grammar";
// "words" is the Notebook words session: Standard cards, Reverse cards,
// Sentence cards and Roots rounds over the same notebooks, any mix of them in
// one session.
type VocabMode = "words" | "freeform";
// Part is one kind of question a Notebook words session can ask.
type Part = "standard" | "reverse" | "sentence" | "roots";
// SessionKind is the word part of a session: one direction, or both.
type SessionKind = "standard" | "reverse" | "combined";

const tabLabels: Record<Tab, string> = {
  vocabulary: "Vocabulary",
  relearn: "Relearn",
  grammar: "Grammar",
};

// PickerSection / PickerRow are one row of the notebook picker: a notebook's
// (or section's) words due for the ticked directions and root families due
// for Roots. A notebook's words and root families share its id (a definitions
// notebook and the etymology notebook it pairs with), and root families are
// matched to sections by title.
interface PickerSection {
  title: string;
  words: number;
  roots: number;
}
interface PickerRow {
  notebookId: string;
  name: string;
  words: number;
  roots: number;
  sections: PickerSection[];
  // The notebook has notebook words (it is sent to the Standard / Reverse
  // starts) and due root families (it is sent to the Roots start).
  wordSections?: Set<string>;
  rootSections?: Set<string>;
}

interface RootOptions {
  notebooks: RootFamilyNotebook[];
}

// PartSelection is the notebook_sections a part's start RPC is sent.
type PartSelection = { notebookId: string; sectionTitles: string[] }[];

const vocabularyModes: { key: VocabMode; title: string; description: string }[] = [
  { key: "words", title: "Notebook words", description: "Recall words from your notebooks" },
  { key: "freeform", title: FREE_PRACTICE, description: "Type any word and its meaning" },
];

const partOptions: { key: Part; title: string; description: string }[] = [
  { key: "standard", title: WORD_TO_MEANING, description: "See a word, type its meaning" },
  { key: "reverse", title: MEANING_TO_WORD, description: "See a meaning, type the word" },
  {
    key: "sentence",
    title: WORD_TO_SENTENCE,
    description: "See a word and its meaning, write a sentence that uses it",
  },
  { key: "roots", title: "Roots", description: "Sort words by their root and name it" },
];

// partOrder is the order the parts are named in; a session interleaves their
// items at random, each part keeping its own order (lib/sessionMix).
const partOrder: Part[] = ["standard", "reverse", "sentence", "roots"];
const partTitle: Record<Part, string> = {
  standard: WORD_TO_MEANING,
  reverse: MEANING_TO_WORD,
  sentence: WORD_TO_SENTENCE,
  roots: "Roots",
};

// The questions per feedback screen a session starts with: writing sentences
// takes longer, so a Word → Sentence-only session shows feedback sooner.
const DEFAULT_FEEDBACK_INTERVAL = 10;
const SENTENCE_FEEDBACK_INTERVAL = 5;

// countText is a picker row's count: one total of what the ticked parts ask
// (words for the directions plus root families for Roots). The line above
// Start breaks the total down by kind.
function countText(words: number, roots: number, wordsOn: boolean, rootsOn: boolean): string {
  return String((wordsOn ? words : 0) + (rootsOn ? roots : 0));
}

function plural(n: number, one: string, many: string): string {
  return `${n} ${n === 1 ? one : many}`;
}

// selectionText is the line above Start: the total selected, broken down by
// kind when the session mixes words and root families.
function selectionText(words: number, roots: number, wordsOn: boolean, rootsOn: boolean): string {
  if (wordsOn && rootsOn) {
    return `${plural(words + roots, "item", "items")} selected (${plural(words, "word", "words")}, ${plural(roots, "root family", "root families")})`;
  }
  if (rootsOn) return `${plural(roots, "root family", "root families")} selected`;
  return `${plural(words, "word", "words")} selected`;
}

// partsHint says what the ticked parts ask, in session order.
function partsHint(parts: Record<Part, boolean>): string {
  const ticked = partOrder.filter((p) => parts[p]).map((p) => partTitle[p]);
  if (ticked.length === 0) return `Choose at least one: ${WORD_TO_MEANING}, ${MEANING_TO_WORD}, ${WORD_TO_SENTENCE} or Roots.`;
  if (ticked.length === 1) return "Tick more to ask them in one session.";
  const both = parts.standard && parts.reverse ? ` A word due both ways is asked once, as ${WORD_TO_MEANING}.` : "";
  const sentence =
    parts.sentence && (parts.standard || parts.reverse) ? ` ${WORD_TO_SENTENCE} asks only the words no other part asks.` : "";
  const names = `${ticked.slice(0, -1).join(", ")} and ${ticked[ticked.length - 1]}`;
  return `One session mixes ${names} in a random order.${both}${sentence}`;
}

function toFlashcard(f: ProtoFlashcard) {
  return {
    noteId: f.noteId, entry: f.entry, originalEntry: f.originalEntry, examples: f.examples,
    conceptHead: f.conceptHead, conceptMembers: f.conceptMembers, conceptMeaning: f.conceptMeaning,
    notebookName: f.notebookName,
  };
}

function toSentenceFlashcard(c: ProtoSentenceCard) {
  return {
    noteId: c.noteId, entry: c.entry, originalEntry: c.originalEntry, meaning: c.meaning, examples: c.examples,
    notebookName: c.notebookName, conceptHead: c.conceptHead, conceptMembers: c.conceptMembers,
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
  // parts picks what a "words" session asks; at least one is needed. A
  // session asks Word → Meaning, Meaning → Word and Roots unless the learner
  // unticks some; Word → Sentence (slower: a whole sentence per word) is
  // ticked when wanted.
  const [parts, setParts] = useState<Record<Part, boolean>>({
    standard: true,
    reverse: true,
    sentence: false,
    roots: true,
  });
  // rootOptions is GetRootFamilyOptions, loaded once Roots is ticked;
  // rootError is its coded failure, which blocks a session with Roots.
  const [rootOptions, setRootOptions] = useState<RootOptions | null>(null);
  const [rootError, setRootError] = useState<string | null>(null);
  const rootOptionsRequested = useRef(false);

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

  const setFlashcards = useQuizStore((s) => s.setFlashcards);
  const setReverseFlashcards = useQuizStore((s) => s.setReverseFlashcards);
  const setSentenceFlashcards = useQuizStore((s) => s.setSentenceFlashcards);
  const setWordCount = useQuizStore((s) => s.setWordCount);
  const setFreeformExpressions = useQuizStore((s) => s.setFreeformExpressions);
  const setFreeformNextReviewDates = useQuizStore((s) => s.setFreeformNextReviewDates);
  const setQuizType = useQuizStore((s) => s.setQuizType);
  const resetQuiz = useQuizStore((s) => s.reset);
  const setRootRounds = useRootFamilyStore((s) => s.setRounds);
  const resetRoots = useRootFamilyStore((s) => s.reset);
  const feedbackInterval = useQuizStore((s) => s.feedbackInterval);
  const setFeedbackInterval = useQuizStore((s) => s.setFeedbackInterval);
  const setSessionPlan = useQuizStore((s) => s.setSessionPlan);
  // feedbackIntervalText is what the learner typed; null shows the default.
  const [feedbackIntervalText, setFeedbackIntervalText] = useState<string | null>(null);

  // Fetch the root families once, while Roots is ticked: a learner who
  // unticks Roots before it loads never needs them.
  useEffect(() => {
    if (!parts.roots || rootOptionsRequested.current) return;
    rootOptionsRequested.current = true;
    quizClient
      .getRootFamilyOptions({})
      .then((res) => setRootOptions({ notebooks: res.notebooks ?? [] }))
      .catch((e) => setRootError(messageForActionError(e, "Couldn't load the root families.")));
  }, [parts.roots]);

  // Open the Relearn tab when arrived at via /quiz?tab=relearn (from the
  // relearn complete screen's "Relearn again", or a session that ended empty).
  // ?tab=roots is the old Roots tab: it opens Notebook words with only Roots
  // ticked.
  useEffect(() => {
    const t = new URLSearchParams(window.location.search).get("tab");
    if (t === "relearn" || t === "grammar") {
      setTab(t);
    } else if (t === "roots") {
      setSelectedVocabMode("words");
      setParts({ standard: false, reverse: false, sentence: false, roots: true });
    }
  }, []);

  // Re-fetch the notebook summary list whenever includeUnstudied flips
  // so per-notebook + per-section counts match what the actual quiz
  // will load. Only the FIRST fetch shows the full-page spinner; toggle-
  // driven refetches keep the current list visible and swap counts in
  // place when the response arrives — toggling the switch shouldn't feel
  // like a page reload. initialLoadRef gates that distinction.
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
  // planner focused on that one notebook — Standard only (the words due the
  // Today page counted for it), the notebook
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
      setParts({ standard: true, reverse: false, sentence: false, roots: false });
      setSelectedIds(new Set([nb]));
      setExpandedIds(new Set([nb]));
    }
  }, [notebooks]);

  const selectedMode = selectedVocabMode;

  const isFreeformMode = tab === "vocabulary" && selectedVocabMode === "freeform";
  const sessionKind: SessionKind | null =
    parts.standard && parts.reverse
      ? "combined"
      : parts.standard
        ? "standard"
        : parts.reverse
          ? "reverse"
          : null;
  const sentenceOn = parts.sentence;
  const wordsOn = sessionKind !== null || sentenceOn;
  const rootsOn = parts.roots;
  const anyPart = wordsOn || rootsOn;
  const sentenceOnly = sentenceOn && sessionKind === null && !rootsOn;
  const defaultFeedbackInterval = sentenceOnly ? SENTENCE_FEEDBACK_INTERVAL : feedbackInterval;
  const feedbackIntervalValue = feedbackIntervalText ?? String(defaultFeedbackInterval);

  // pickModeCount maps a section/notebook count source to the selected
  // word parts. Standard and Reverse are counted separately because a word can
  // be due in one direction and not the other (each tracks its own SR interval
  // and skip flag). With both selected it is the combined count: a word due
  // both ways is asked once, so it counts once. Word → Sentence adds the words
  // due there that the ticked directions don't ask — the count is what the
  // session asks.
  const pickModeCount = useCallback(
    (counts: {
      reviewCount: number;
      reverseReviewCount: number;
      combinedReviewCount: number;
      sentenceReviewCounts?: SentenceReviewCounts;
    }): number => {
      const directions =
        sessionKind === "combined"
          ? counts.combinedReviewCount
          : sessionKind === "reverse"
            ? counts.reverseReviewCount
            : sessionKind === "standard"
              ? counts.reviewCount
              : 0;
      const sc = counts.sentenceReviewCounts;
      if (!sentenceOn || !sc) return directions;
      const sentences =
        sessionKind === "combined"
          ? sc.withoutBoth
          : sessionKind === "reverse"
            ? sc.withoutReverse
            : sessionKind === "standard"
              ? sc.withoutStandard
              : sc.due;
      return directions + sentences;
    },
    [sessionKind, sentenceOn],
  );

  // The picker's rows. Words: a notebook is listed iff it STRUCTURALLY has
  // vocabulary entries (vocabularyCount > 0) and isn't owned by another tab —
  // Etymology and Grammar rows are excluded (etymology words are quizzed as
  // ordinary vocabulary; grammar has its own tab). This structural gate is
  // independent of studied/due state, so it drops grammar-only rows and
  // definition-less journals, and collapses a Journal+Grammar duplicate id
  // (grammar carries no vocabulary) to at most one row. The SR/due filter then
  // keeps, without "Include unstudied words", only notebooks with words due.
  // Roots: every notebook with root families due (unstudied families are
  // always due). A notebook with both is one row with both counts.
  const displayedNotebooks = useMemo((): PickerRow[] => {
    const rows = new Map<string, PickerRow>();
    const rowFor = (id: string, name: string) => {
      let row = rows.get(id);
      if (!row) {
        row = { notebookId: id, name, words: 0, roots: 0, sections: [] };
        rows.set(id, row);
      }
      return row;
    };
    if (wordsOn) {
      for (const n of notebooks) {
        if (n.kind === "Etymology" || n.kind === "Grammar" || n.vocabularyCount === 0) continue;
        if (!includeUnstudied && pickModeCount(n) === 0) continue;
        const row = rowFor(n.notebookId, n.name);
        row.words = pickModeCount(n);
        row.wordSections = new Set((n.sections ?? []).map((sec) => sec.title));
        row.sections = (n.sections ?? []).map((sec) => ({ title: sec.title, words: pickModeCount(sec), roots: 0 }));
      }
    }
    if (rootsOn) {
      for (const n of rootOptions?.notebooks ?? []) {
        if (n.dueFamilyCount === 0) continue;
        const row = rowFor(n.notebookId, n.name);
        row.roots = n.dueFamilyCount;
        row.rootSections = new Set((n.sections ?? []).map((sec) => sec.title));
        for (const sec of n.sections ?? []) {
          const match = row.sections.find((x) => x.title === sec.title);
          if (match) match.roots = sec.dueFamilyCount;
          else row.sections.push({ title: sec.title, words: 0, roots: sec.dueFamilyCount });
        }
      }
    }
    // One order whichever parts are ticked: the quiz options' order (most
    // recently studied first), which lists etymology notebooks too. A notebook
    // missing from it goes last.
    const rank = new Map<string, number>();
    notebooks.forEach((n, i) => {
      if (!rank.has(n.notebookId)) rank.set(n.notebookId, i);
    });
    const at = (id: string) => rank.get(id) ?? notebooks.length;
    return Array.from(rows.values()).sort((a, b) => at(a.notebookId) - at(b.notebookId));
  }, [notebooks, rootOptions, includeUnstudied, wordsOn, rootsOn, pickModeCount]);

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

  const toggleSection = (notebook: PickerRow, sectionTitle: string) => {
    const id = notebook.notebookId;
    const allTitles = notebook.sections.map((s) => s.title);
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

  // The selection's totals, honouring per-section narrowing: a notebook with
  // no narrowing counts its notebook-level numbers.
  const selectedTotals = displayedNotebooks
    .filter((n) => selectedIds.has(n.notebookId))
    .reduce(
      (sum, n) => {
        const sel = sectionSelections.get(n.notebookId);
        if (!sel || n.sections.length === 0) {
          return { words: sum.words + n.words, roots: sum.roots + n.roots };
        }
        const picked = n.sections.filter((s) => sel.has(s.title));
        return {
          words: sum.words + picked.reduce((acc, s) => acc + s.words, 0),
          roots: sum.roots + picked.reduce((acc, s) => acc + s.roots, 0),
        };
      },
      { words: 0, roots: 0 },
    );
  const selectedText = selectionText(selectedTotals.words, selectedTotals.roots, wordsOn, rootsOn);

  const handleTabChange = (newTab: Tab) => {
    setTab(newTab);
    setSelectedIds(new Set());
    setSectionSelections(new Map());
    setExpandedIds(new Set());
  };

  const togglePart = (part: Part) => {
    setParts((prev) => ({ ...prev, [part]: !prev[part] }));
  };

  const handleModeSelect = (mode: string) => {
    const m = mode as VocabMode;
    setSelectedVocabMode(selectedVocabMode === m ? null : m);
    setSelectedIds(new Set());
    setSectionSelections(new Map());
    setExpandedIds(new Set());
  };

  // partSelection turns the local selection state into the NotebookSection
  // list one part's start RPC expects: the selected notebooks that have
  // something for that part. A notebook with no per-section narrowing is sent
  // with an empty section_titles list ("all sections"); a narrowed one with
  // the part's own section titles, and not at all when none is the part's.
  const partSelection = (part: "words" | "roots"): PartSelection => {
    const out: PartSelection = [];
    for (const row of displayedNotebooks) {
      if (!selectedIds.has(row.notebookId)) continue;
      const titles = part === "words" ? row.wordSections : row.rootSections;
      if (!titles) continue;
      const sel = sectionSelections.get(row.notebookId);
      if (!sel) {
        out.push({ notebookId: row.notebookId, sectionTitles: [] });
        continue;
      }
      const own = Array.from(sel).filter((t) => titles.has(t));
      if (own.length > 0) out.push({ notebookId: row.notebookId, sectionTitles: own });
    }
    return out;
  };

  // Roots can't start until its options loaded; a failed load blocks Start.
  const rootsReady = !rootsOn || rootOptions !== null;
  const unsortable = (rootOptions?.notebooks ?? []).reduce((sum, n) => sum + n.unsortableFamilyCount, 0);

  const showNotebookSelection =
    selectedMode !== null && !isFreeformMode && anyPart && rootsReady;

  const showFeedbackInterval = selectedMode !== null && !isFreeformMode;

  // startSession loads a Notebook words session: every ticked part starts
  // together (the Reverse half without the words the Standard half asks). If
  // any part fails, the session does not start and each failure is shown with
  // the part it belongs to, rather than silently running the other parts.
  const startSession = async (feedbackEvery: number) => {
    const words = wordsOn ? partSelection("words") : [];
    const roots = rootsOn ? partSelection("roots") : [];
    const askStandard = (sessionKind === "standard" || sessionKind === "combined") && words.length > 0;
    const askReverse = (sessionKind === "reverse" || sessionKind === "combined") && words.length > 0;
    const askSentence = sentenceOn && words.length > 0;
    const [standardRes, reverseRes, sentenceRes, rootsRes] = await Promise.allSettled([
      askStandard
        ? quizClient.startQuiz({ notebookSections: words, includeUnstudied })
        : Promise.resolve({ flashcards: [] as ProtoFlashcard[] }),
      askReverse
        ? quizClient.startReverseQuiz({
            notebookSections: words,
            includeUnstudied,
            listMissingContext: sessionKind === "reverse" && !rootsOn && listMissingContext,
            excludeStandardDue: sessionKind === "combined",
          })
        : Promise.resolve({ flashcards: [] as ProtoReverseFlashcard[] }),
      // Word → Sentence leaves out the words the other word parts ask.
      askSentence
        ? quizClient.startSentenceQuiz({
            notebookSections: words,
            includeUnstudied,
            excludeStandardDue: askStandard,
            excludeReverseDue: askReverse,
          })
        : Promise.resolve({ cards: [] as ProtoSentenceCard[] }),
      roots.length > 0
        ? quizClient.startRootFamilyQuiz({
            notebookIds: roots.map((r) => r.notebookId),
            notebookSections: roots.filter((r) => r.sectionTitles.length > 0),
          })
        : Promise.resolve({ rounds: [] as RootFamilyRound[] }),
    ]);
    const multiPart = Number(parts.standard) + Number(parts.reverse) + Number(parts.sentence) + Number(parts.roots) > 1;
    const failures: string[] = [];
    const results = [
      [WORD_TO_MEANING, standardRes],
      [MEANING_TO_WORD, reverseRes],
      [WORD_TO_SENTENCE, sentenceRes],
      ["Roots", rootsRes],
    ] as const;
    for (const [label, res] of results) {
      if (res.status === "rejected") {
        const message =
          label === "Roots"
            ? messageForActionError(res.reason, "Couldn't start the root family quiz.")
            : label === WORD_TO_SENTENCE
              ? messageForActionError(res.reason, "Couldn't load the words. Try again.")
              : messageForRpcError(res.reason, "Couldn't load the words. Try again.");
        failures.push(multiPart ? `Couldn't start the ${label} part: ${message}` : message);
      }
    }
    if (
      standardRes.status === "rejected" ||
      reverseRes.status === "rejected" ||
      sentenceRes.status === "rejected" ||
      rootsRes.status === "rejected"
    ) {
      setError(failures.join(" "));
      return;
    }
    const standardCards = standardRes.value.flashcards ?? [];
    const reverseCards = reverseRes.value.flashcards ?? [];
    const sentenceCards = sentenceRes.value.cards ?? [];
    const rounds = rootsRes.value.rounds ?? [];
    // Every Roots round has a target (a due family it saves); a round without
    // one comes from a server older than this app, which would save and
    // count the session's roots wrongly.
    if (rounds.some((r) => (r.targets ?? []).length === 0)) {
      setError(
        "The server is older than this app, so it can't save the Roots part correctly. Update the server and start again. (Error RFQ-119)",
      );
      return;
    }
    if (standardCards.length + reverseCards.length + sentenceCards.length + rounds.length === 0) {
      setError(rootsOn ? "Nothing is due in this selection." : "No words are due in this selection.");
      return;
    }
    resetQuiz();
    setFeedbackInterval(feedbackEvery);
    // A Roots-only session has no word cards; its word part stays the default.
    if (sessionKind !== null) setQuizType(sessionKind);
    else if (sentenceOn) setQuizType("sentence");
    setFlashcards(standardCards.map(toFlashcard));
    setReverseFlashcards(reverseCards.map(toReverseFlashcard));
    setSentenceFlashcards(sentenceCards.map(toSentenceFlashcard));
    setRootRounds(rounds);
    // The parts are asked mixed, not one block after another; each keeps the
    // server's order, so the cards missed last time come early.
    setSessionPlan(
      mixSession({
        standard: standardCards.length,
        reverse: reverseCards.length,
        sentence: sentenceCards.length,
        roots: rounds.length,
      }),
    );
    router.push("/quiz/vocabulary");
  };

  const startFreeform = async () => {
    try {
      const res = await quizClient.startFreeformQuiz({});
      resetQuiz();
      resetRoots();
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
    if (!anyPart) return;
    const parsed = parseInt(feedbackIntervalValue, 10);
    if (!Number.isFinite(parsed) || parsed < 1) {
      setError("Feedback interval must be a positive number");
      return;
    }
    setStarting(true);
    await startSession(parsed);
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

      {/* Tabs — Vocabulary switches mode cards in place; Relearn and Grammar are
          cross-quiz-type flows whose tabs navigate to their own start screens. */}
      <Box bg="bg" borderBottomWidth="1px" borderColor="border" display="flex">
        {(["vocabulary", "relearn", "grammar"] as Tab[]).map((t) => (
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
              {/* Parts: Standard, Reverse and Roots, any mix in one session.
                  The click is kept inside so ticking a box doesn't deselect the
                  card. */}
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
                  {partOptions.map((d) => (
                    <Checkbox.Root
                      key={d.key}
                      checked={parts[d.key]}
                      onCheckedChange={() => togglePart(d.key)}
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
                  <Text fontSize="xs" color={anyPart ? "fg.muted" : "red.fg"}>
                    {partsHint(parts)}
                  </Text>
                  {rootsOn && rootError && (
                    <Text role="alert" fontSize="sm" color="red.fg">
                      {rootError}
                    </Text>
                  )}
                  {rootsOn && unsortable > 0 && (
                    <Text fontSize="xs" color="fg.muted" role="status">
                      {unsortable} due root {unsortable === 1 ? "family" : "families"} can&apos;t be asked yet: there is
                      no other root family or look-alike to sort {unsortable === 1 ? "it" : "them"} against.
                    </Text>
                  )}
                </VStack>
              )}
            </Box>
          );
        })}

        {/* Quiz options (shown above the notebook picker so filters apply) */}
        {selectedMode !== null && (
          <VStack align="stretch" gap={3} mt={1}>
            {showNotebookSelection && sessionKind !== null && (
              <Switch.Root
                checked={includeUnstudied}
                onCheckedChange={(e) => setIncludeUnstudied(e.checked)}
              >
                <Switch.HiddenInput />
                <Switch.Control />
                <Switch.Label>Include unstudied words</Switch.Label>
              </Switch.Root>
            )}

            {sessionKind === "reverse" && !rootsOn && showNotebookSelection && (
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
                  value={feedbackIntervalValue}
                  onChange={(e) => setFeedbackIntervalText(e.target.value)}
                  placeholder={String(defaultFeedbackInterval)}
                />
                <Text fontSize="xs" color="fg.muted" mt={1}>
                  See feedback for multiple answers at once. Default:{" "}
                  {sentenceOnly ? `${SENTENCE_FEEDBACK_INTERVAL} for ${WORD_TO_SENTENCE} alone, else ` : ""}
                  {DEFAULT_FEEDBACK_INTERVAL}.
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

            {displayedNotebooks.length === 0 ? (
              <Text fontSize="sm" color="fg.muted" mt={2}>
                {isFreeformMode ? (
                  "No notebooks available for this mode."
                ) : sentenceOn && sessionKind === null && !rootsOn ? (
                  `No notebooks have words due in ${WORD_TO_SENTENCE}. A word comes here once you answer it correctly in ${WORD_TO_MEANING}.`
                ) : wordsOn ? (
                  <>
                    No notebooks have words due for this mode. Turn on{" "}
                    <Text as="span" fontWeight="medium">Include unstudied words</Text>{" "}
                    to see more.
                  </>
                ) : (
                  "No notebook has root families due."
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
                  const sections = notebook.sections;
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
                                {countText(notebook.words, notebook.roots, wordsOn, rootsOn)}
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
                                    {countText(section.words, section.roots, wordsOn, rootsOn)}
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
                <Text fontWeight="bold">{selectedText}</Text>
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
              (!isFreeformMode && (!anyPart || !rootsReady)) ||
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
