"use client";

import { Suspense, useEffect, useMemo, useState, useCallback } from "react";
import { useParams, useRouter, useSearchParams } from "next/navigation";
import Link from "next/link";
import {
  Box,
  Button,
  Heading,
  Input,
  Spinner,
  Text,
  VStack,
} from "@chakra-ui/react";
import {
  notebookClient,
  quizClient,
  type EtymologyOriginPart,
  type EtymologyDefinition,
  type EtymologyMeaningGroup,
  type SemanticConcept,
} from "@/lib/client";
import { ExampleAttribution, FieldSource, SourcesFooter, type NotebookSourceInfo } from "@/components/Attribution";

// NotebookLicenseInfo is the notebook's own license and declared sources, for
// the attribution footer every viewer sees.
interface NotebookLicenseInfo {
  license: string;
  licenseUrl: string;
  sources: NotebookSourceInfo[];
}

// ETYMOLOGY_ORIGIN_SKIP_TYPE is the quiz-type string the backend writes into
// EtymologyDefinition.skipped_quiz_types when a word is excluded from the
// etymology-origin quiz (mirrors NotebookWord.skipped_quiz_types).
const ETYMOLOGY_ORIGIN_SKIP_TYPE = "etymology_origin";

// EtymologyWordExclude is the deliberate per-word "Exclude from quizzes" /
// "Resume" control — the ONLY writer of the etymology-origin skip marker on
// the browse page (quiz-ui-invariants U1/U2). It calls ExcludeEtymologyWord /
// ResumeEtymologyWord, keyed by the word's stable (notebookName, expression) —
// the same skipped_at write path every card uses, needing NO DB note id, so it
// works for YAML-only notebooks (where def.noteId is always 0n). `excluded` is
// optimistic and reverts on failure.
function EtymologyWordExclude({ def }: { def: EtymologyDefinition }) {
  const [excluded, setExcluded] = useState(
    def.isSkipped || (def.skippedQuizTypes ?? []).includes(ETYMOLOGY_ORIGIN_SKIP_TYPE),
  );
  const [busy, setBusy] = useState(false);

  // notebookName (the word's home definitions-book id) + expression are always
  // present, so the control renders for every word. Without a home book there
  // is no key to write, so hide it (defensive; shouldn't happen).
  if (!def.notebookName || !def.expression) return null;

  async function toggle() {
    if (busy) return;
    const next = !excluded;
    setExcluded(next);
    setBusy(true);
    try {
      if (next) {
        await quizClient.excludeEtymologyWord({
          notebookId: def.notebookName,
          expression: def.expression,
        });
      } else {
        await quizClient.resumeEtymologyWord({
          notebookId: def.notebookName,
          expression: def.expression,
        });
      }
    } catch {
      setExcluded(!next); // revert on failure
    } finally {
      setBusy(false);
    }
  }

  return (
    <Box mt={2} display="flex" alignItems="center" gap={2} flexWrap="wrap">
      {excluded && (
        <Box bg="bg.muted" px={2} py={0.5} borderRadius="full">
          <Text fontSize="xs" fontWeight="medium" color="fg.muted">
            Excluded
          </Text>
        </Box>
      )}
      {excluded ? (
        <Button size="xs" variant="outline" colorPalette="brand" onClick={toggle} disabled={busy}>
          Resume
        </Button>
      ) : (
        <Button size="xs" variant="outline" colorPalette="gray" onClick={toggle} disabled={busy}>
          Exclude from quizzes
        </Button>
      )}
    </Box>
  );
}
import { FormsTable } from "@/components/FormsTable";
import { ConceptCard } from "@/components/ConceptCard";
import ExcludedRootFamilies from "@/components/ExcludedRootFamilies";
import { RootPronounceButton, isSpokenPart } from "@/components/RootPronounceButton";

type Tab = "origins" | "meanings";

const typeBadgeColors: Record<string, { bg: string; darkBg: string; color: string; darkColor: string }> = {
  root: { bg: "blue.100", darkBg: "blue.900", color: "blue.800", darkColor: "blue.200" },
  prefix: { bg: "yellow.100", darkBg: "yellow.900", color: "yellow.800", darkColor: "yellow.200" },
  suffix: { bg: "green.100", darkBg: "green.900", color: "green.800", darkColor: "green.200" },
};

function TypeBadge({ type }: { type: string }) {
  const colors = typeBadgeColors[type.toLowerCase()] ?? {
    bg: "gray.100",
    darkBg: "gray.700",
    color: "gray.700",
    darkColor: "gray.300",
  };
  return (
    <Box
      as="span"
      display="inline-block"
      px={2}
      py={0.5}
      borderRadius="full"
      fontSize="xs"
      fontWeight="medium"
      bg={colors.bg}
      color={colors.color}
      _dark={{ bg: colors.darkBg, color: colors.darkColor }}
    >
      {type}
    </Box>
  );
}

function LanguageBadge({ language }: { language: string }) {
  if (!language) return null;
  return (
    <Box
      as="span"
      display="inline-block"
      px={2}
      py={0.5}
      borderRadius="full"
      fontSize="xs"
      bg="bg.muted"
      color="fg.muted"
    >
      {language}
    </Box>
  );
}

function OriginCard({
  origin,
  onClick,
}: {
  origin: EtymologyOriginPart;
  onClick: () => void;
}) {
  return (
    <Box
      p={4}
      borderWidth="1px"
      borderColor="border"
      borderRadius="12px"
      bg="panel"
      _hover={{ bg: "bg.subtle" }}
      cursor="pointer"
      onClick={onClick}
    >
      <Box
        display="flex"
        alignItems="center"
        justifyContent="space-between"
        mb={1}
      >
        <Box display="flex" alignItems="center" gap={2} flexWrap="wrap">
          <Text
            fontSize="md"
            fontWeight="semibold"
            fontFamily="mono"
            color="brand.fg"
          >
            {origin.origin}
          </Text>
          {isSpokenPart(origin.type) && <RootPronounceButton text={origin.origin} language={origin.language} />}
          {origin.type && <TypeBadge type={origin.type} />}
          <LanguageBadge language={origin.language} />
        </Box>
        <Text fontSize="xs" color="fg.muted" flexShrink={0}>
          {origin.wordCount} {origin.wordCount === 1 ? "word" : "words"}
        </Text>
      </Box>
      <Text fontSize="sm" color="fg.muted">
        {origin.meaning}
      </Text>
      {origin.conceptKeys && origin.conceptKeys.length > 0 && (
        <Box display="flex" gap={1} flexWrap="wrap" mt={1}>
          {origin.conceptKeys.map((key) => (
            <Box
              key={key}
              px={1.5}
              py={0}
              borderRadius="full"
              bg="purple.100"
              _dark={{ bg: "purple.900" }}
            >
              <Text fontSize="2xs" color="purple.800" _dark={{ color: "purple.200" }}>
                {key}
              </Text>
            </Box>
          ))}
        </Box>
      )}
    </Box>
  );
}

function OriginDetailView({
  selectedOrigin,
  origins,
  definitions,
  notebookId,
  onBack,
  onSelectOrigin,
  licenseInfo,
}: {
  selectedOrigin: string;
  origins: EtymologyOriginPart[];
  definitions: EtymologyDefinition[];
  notebookId: string;
  onBack: () => void;
  onSelectOrigin: (origin: string) => void;
  licenseInfo: NotebookLicenseInfo;
}) {
  const originData = origins.find((o) => o.origin === selectedOrigin);
  const relatedDefs = definitions.filter((d) =>
    d.originParts.some((p) => p.origin === selectedOrigin),
  );

  return (
    <Box maxW="sm" mx="auto" bg="bg" minH="100vh">
      {/* Header */}
      <Box bg="panel" borderBottomWidth="1px" borderColor="border">
        <Box px={4} pt={2}>
          <Text
            color="brand.fg"
            fontSize="xs"
            cursor="pointer"
            onClick={onBack}
            _hover={{ textDecoration: "underline" }}
          >
            &lt; Origin List
          </Text>
        </Box>
        <Box px={4} pb={3} textAlign="center">
          <Heading size="md">Origin Detail</Heading>
        </Box>
      </Box>

      <Box p={4}>
        {/* Origin info card */}
        {originData && (
          <Box
            p={4}
            borderWidth="1px"
            borderRadius="lg"
            mb={4}
            bg="panel"
            borderColor="border"
          >
            <Box display="flex" alignItems="center" gap={1} mb={2} flexWrap="wrap">
              <Heading size="lg">{originData.origin}</Heading>
              {isSpokenPart(originData.type) && (
                <RootPronounceButton text={originData.origin} language={originData.language} size="sm" />
              )}
            </Box>
            <Box display="flex" alignItems="center" gap={2} mb={2}>
              {originData.type && <TypeBadge type={originData.type} />}
              <LanguageBadge language={originData.language} />
            </Box>
            <Text color="fg.muted">{originData.meaning}</Text>
            <FieldSource source={originData.fieldSources?.["meaning"]} />
            {originData.forms && originData.forms.length > 0 && (
              <FormsTable forms={originData.forms} />
            )}
            <Link href={`/notebooks/etymology/${notebookId}/mindmap?origin=${encodeURIComponent(selectedOrigin)}`}>
              <Box
                mt={3}
                px={4}
                py={2}
                bg="brand.solid"
                color="brand.contrast"
                borderRadius="md"
                textAlign="center"
                fontSize="sm"
                fontWeight="medium"
                _hover={{ opacity: 0.9 }}
              >
                View Mindmap
              </Box>
            </Link>
          </Box>
        )}

        {/* Words section */}
        <Text fontSize="sm" fontWeight="medium" color="fg.muted" mb={3}>
          Words using this origin ({relatedDefs.length})
        </Text>

        <VStack align="stretch" gap={2}>
          {relatedDefs.map((def, i) => (
            <Box
              key={i}
              p={3}
              borderWidth="1px"
              borderRadius="lg"
              bg="panel"
              borderColor="border"
            >
              <Text fontSize="md" fontWeight="semibold" mb={1}>
                {def.expression}
              </Text>
              <Box mb={2}>
                <Text fontSize="sm" color="fg.muted">
                  {def.meaning}
                </Text>
                <FieldSource source={def.fieldSources?.["meaning"]} />
              </Box>
              {def.note && (
                <Text fontSize="xs" color="fg.muted" mb={2} fontStyle="italic">
                  {def.note}
                </Text>
              )}
              {def.examples && def.examples.length > 0 && (
                <Box mb={2} pl={3} borderLeftWidth="2px" borderColor="border">
                  {def.examples.map((ex, k) => (
                    <Box key={k}>
                      <Text fontSize="xs" color="fg.muted" fontStyle="italic">
                        {ex}
                      </Text>
                      <ExampleAttribution source={def.exampleDetails?.[k]?.source} />
                    </Box>
                  ))}
                </Box>
              )}
              {def.contexts && def.contexts.length > 0 && (
                <Box mb={2} pl={3} borderLeftWidth="2px" borderColor="brand.emphasized">
                  {def.contexts.map((ctx, k) => (
                    <Text key={k} fontSize="xs" color="fg.muted">
                      {ctx}
                    </Text>
                  ))}
                </Box>
              )}
              <Box display="flex" alignItems="center" gap={1} flexWrap="wrap">
                {def.originParts.map((part, j) => (
                  <Box key={j} display="flex" alignItems="center" gap={1}>
                    {j > 0 && (
                      <Text fontSize="sm" color="fg.muted">
                        +
                      </Text>
                    )}
                    {part.origin === selectedOrigin ? (
                      <Box
                        px={2}
                        py={0.5}
                        borderRadius="sm"
                        borderWidth="1px"
                        borderColor="brand.solid"
                        bg="brand.subtle"
                      >
                        <Text
                          fontSize="sm"
                          color="brand.fg"
                          fontFamily="mono"
                          fontWeight="semibold"
                        >
                          {part.origin}
                        </Text>
                      </Box>
                    ) : (
                      <Text
                        fontSize="sm"
                        color="brand.fg"
                        fontFamily="mono"
                        fontWeight="medium"
                        cursor="pointer"
                        _hover={{ textDecoration: "underline" }}
                        onClick={() => onSelectOrigin(part.origin)}
                      >
                        {part.origin}
                      </Text>
                    )}
                    {part.origin !== selectedOrigin && isSpokenPart(part.type) && (
                      <RootPronounceButton text={part.origin} language={part.language} size="2xs" />
                    )}
                    {part.origin === selectedOrigin && (
                      <Text fontSize="xs" color="fg.muted">
                        (current)
                      </Text>
                    )}
                  </Box>
                ))}
              </Box>
              <EtymologyWordExclude def={def} />
            </Box>
          ))}
        </VStack>

        {relatedDefs.length > 0 && (
          <Text
            fontSize="xs"
            color="fg.muted"
            textAlign="center"
            mt={4}
          >
            Tap a highlighted origin to navigate to its page
          </Text>
        )}
        <SourcesFooter {...licenseInfo} />
      </Box>
    </Box>
  );
}

function ByMeaningView({
  meaningGroups,
  search,
  onSelectOrigin,
}: {
  meaningGroups: EtymologyMeaningGroup[];
  search: string;
  onSelectOrigin: (origin: string) => void;
}) {
  const filtered = useMemo(() => {
    if (!search.trim()) return meaningGroups;
    const lower = search.toLowerCase();
    return meaningGroups.filter(
      (g) =>
        g.meaning.toLowerCase().includes(lower) ||
        g.origins.some((o) => o.origin.toLowerCase().includes(lower)),
    );
  }, [meaningGroups, search]);

  return (
    <VStack align="stretch" gap={2}>
      {filtered.map((group, i) => (
        <Box
          key={i}
          p={4}
          borderWidth="1px"
          borderRadius="12px"
          bg="panel"
          borderColor="border"
        >
          <Text fontSize="md" fontWeight="semibold" mb={2}>
            &ldquo;{group.meaning}&rdquo;
          </Text>
          <VStack align="stretch" gap={1}>
            {group.origins.map((origin, j) => (
              <Box
                key={j}
                display="flex"
                alignItems="center"
                gap={2}
                cursor="pointer"
                onClick={() => onSelectOrigin(origin.origin)}
              >
                <Text
                  fontSize="sm"
                  color="brand.fg"
                  fontFamily="mono"
                  fontWeight="medium"
                  _hover={{ textDecoration: "underline" }}
                >
                  {origin.origin}
                </Text>
                {isSpokenPart(origin.type) && <RootPronounceButton text={origin.origin} language={origin.language} size="2xs" />}
                <LanguageBadge language={origin.language} />
                <Text fontSize="xs" color="fg.muted">
                  {origin.wordCount}{" "}
                  {origin.wordCount === 1 ? "word" : "words"}
                </Text>
              </Box>
            ))}
          </VStack>
        </Box>
      ))}
      {filtered.length === 0 && (
        <Text color="fg.muted" textAlign="center">
          No meaning groups match your search.
        </Text>
      )}
    </VStack>
  );
}

export default function EtymologyNotebookPageWrapper() {
  return (
    <Suspense fallback={<Box p={4} maxW="sm" mx="auto" textAlign="center"><Spinner size="lg" /></Box>}>
      <EtymologyNotebookPage />
    </Suspense>
  );
}

function EtymologyNotebookPage() {
  const params = useParams();
  const router = useRouter();
  const searchParams = useSearchParams();
  const id = params.id as string;
  const selectedOrigin = searchParams.get("origin");

  const [origins, setOrigins] = useState<EtymologyOriginPart[]>([]);
  const [definitions, setDefinitions] = useState<EtymologyDefinition[]>([]);
  const [meaningGroups, setMeaningGroups] = useState<EtymologyMeaningGroup[]>(
    [],
  );
  const [concepts, setConcepts] = useState<SemanticConcept[]>([]);
  const [originCount, setOriginCount] = useState(0);
  const [definitionCount, setDefinitionCount] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [search, setSearch] = useState("");
  const [tab, setTab] = useState<Tab>("origins");
  const [licenseInfo, setLicenseInfo] = useState<NotebookLicenseInfo>({ license: "", licenseUrl: "", sources: [] });

  const selectOrigin = useCallback(
    (origin: string) => {
      router.push(`/notebooks/etymology/${id}?origin=${encodeURIComponent(origin)}`);
    },
    [router, id],
  );

  const clearOrigin = useCallback(() => {
    router.push(`/notebooks/etymology/${id}`);
  }, [router, id]);

  useEffect(() => {
    notebookClient
      .getEtymologyNotebook({ notebookId: id })
      .then((res) => {
        setOrigins(res.origins ?? []);
        setDefinitions(res.definitions ?? []);
        setMeaningGroups(res.meaningGroups ?? []);
        setConcepts(res.concepts ?? []);
        setOriginCount(res.originCount);
        setDefinitionCount(res.definitionCount);
        setLicenseInfo({ license: res.license ?? "", licenseUrl: res.licenseUrl ?? "", sources: res.sources ?? [] });
      })
      .catch(() => setError("Failed to load etymology notebook"))
      .finally(() => setLoading(false));
  }, [id]);

  const filteredOrigins = useMemo(() => {
    if (!search.trim()) return origins;
    const lower = search.toLowerCase();
    return origins.filter(
      (o) =>
        o.origin.toLowerCase().includes(lower) ||
        o.meaning.toLowerCase().includes(lower),
    );
  }, [origins, search]);

  // Group the (filtered) origins under their source-book section
  // (sessionTitle / chapter), preserving the source declaration order of both
  // sections and of origins within a section. A search that empties a section
  // drops it. When no origin carries a section, everything falls into one
  // untitled bucket so the list still renders.
  const originSections = useMemo(() => {
    const order: string[] = [];
    const bySection = new Map<string, EtymologyOriginPart[]>();
    for (const o of filteredOrigins) {
      const section = o.sessionTitle ?? "";
      if (!bySection.has(section)) {
        bySection.set(section, []);
        order.push(section);
      }
      bySection.get(section)!.push(o);
    }
    return order.map((section) => ({ section, origins: bySection.get(section)! }));
  }, [filteredOrigins]);

  if (loading) {
    return (
      <Box p={4} maxW="sm" mx="auto" textAlign="center">
        <Spinner size="lg" />
      </Box>
    );
  }

  if (error) {
    return (
      <Box p={4} maxW="sm" mx="auto">
        <Text color="red.500">{error}</Text>
      </Box>
    );
  }

  // Origin detail view
  if (selectedOrigin) {
    return (
      <OriginDetailView
        selectedOrigin={selectedOrigin}
        origins={origins}
        definitions={definitions}
        notebookId={id}
        onBack={clearOrigin}
        onSelectOrigin={selectOrigin}
        licenseInfo={licenseInfo}
      />
    );
  }

  // Origin list view
  return (
    <Box maxW="sm" mx="auto" bg="bg" minH="100vh">
      {/* Header */}
      <Box bg="panel" borderBottomWidth="1px" borderColor="border">
        <Box px={4} pt={2}>
          <Link href="/learn">
            <Text color="brand.fg" fontSize="xs">
              &lt; Learn
            </Text>
          </Link>
        </Box>
        <Box px={4} pb={3} textAlign="center">
          <Heading size="md">Etymology</Heading>
        </Box>
      </Box>

      {/* Search bar */}
      <Box px={4} pt={3}>
        <Input
          placeholder="Search origins or meanings..."
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          borderRadius="lg"
          bg="panel"
          borderColor="border"
        />
      </Box>

      {/* The roots excluded from the Roots quiz, to resume (paged). */}
      <ExcludedRootFamilies notebookId={id} px={4} pt={3} />

      {/* Concepts section */}
      {concepts.length > 0 && (
        <Box px={4} pt={3}>
          <Text fontSize="xs" fontWeight="medium" color="fg.muted" mb={2}>
            Concepts ({concepts.length})
          </Text>
          <VStack align="stretch" gap={2}>
            {concepts.map((c) => {
              const meaningsByKey: Record<string, string> = {};
              for (const other of concepts) {
                meaningsByKey[other.conceptKey] = other.meaning || other.conceptKey;
              }
              return (
                <ConceptCard
                  key={c.conceptKey}
                  concept={c}
                  meaningsByKey={meaningsByKey}
                />
              );
            })}
          </VStack>
        </Box>
      )}

      {/* Tabs */}
      <Box
        bg="panel"
        mt={3}
        borderBottomWidth="1px"
        borderColor="border"
        display="flex"
      >
        <Box
          flex={1}
          textAlign="center"
          py={2}
          cursor="pointer"
          onClick={() => setTab("origins")}
          position="relative"
        >
          <Text
            fontSize="sm"
            fontWeight={tab === "origins" ? "semibold" : "normal"}
            color={tab === "origins" ? "brand.fg" : "fg.muted"}
          >
            All Origins
          </Text>
          {tab === "origins" && (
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
        <Box
          flex={1}
          textAlign="center"
          py={2}
          cursor="pointer"
          onClick={() => setTab("meanings")}
          position="relative"
        >
          <Text
            fontSize="sm"
            fontWeight={tab === "meanings" ? "semibold" : "normal"}
            color={tab === "meanings" ? "brand.fg" : "fg.muted"}
          >
            By Meaning
          </Text>
          {tab === "meanings" && (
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
      </Box>

      {/* Content */}
      <Box p={4}>
        {tab === "origins" ? (
          <VStack align="stretch" gap={5}>
            {originSections.map(({ section, origins: sectionOrigins }) => (
              <Box key={section || "__unsectioned__"}>
                {section && (
                  <Heading size="sm" mb={2} color="fg.muted">
                    {section} &middot; {sectionOrigins.length}
                  </Heading>
                )}
                <VStack align="stretch" gap={2}>
                  {sectionOrigins.map((origin, i) => (
                    <OriginCard
                      key={`${section}-${origin.origin}-${i}`}
                      origin={origin}
                      onClick={() => selectOrigin(origin.origin)}
                    />
                  ))}
                </VStack>
              </Box>
            ))}
            {originSections.length === 0 && (
              <Text color="fg.muted" textAlign="center">
                No origins match your search.
              </Text>
            )}
          </VStack>
        ) : (
          <ByMeaningView
            meaningGroups={meaningGroups}
            search={search}
            onSelectOrigin={selectOrigin}
          />
        )}
      </Box>

      <Box px={4} pb={4}>
        <SourcesFooter {...licenseInfo} />
      </Box>

      {/* Summary footer */}
      <Box
        bg="panel"
        borderTopWidth="1px"
        borderColor="border"
        py={3}
        textAlign="center"
      >
        <Text fontSize="sm" color="fg.muted">
          {originCount} origins &middot; {definitionCount} words
        </Text>
      </Box>
    </Box>
  );
}
