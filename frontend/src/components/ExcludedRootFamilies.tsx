"use client";

import { useEffect, useState } from "react";
import { Box, Button, Spinner, Text, VStack, type BoxProps } from "@chakra-ui/react";
import { quizClient, messageForActionError, type RootFamilySummary } from "@/lib/client";
import { RootPronounceButton } from "@/components/RootPronounceButton";

// EXCLUDED_ROOTS_PAGE_SIZE is how many excluded families one "Show more" loads.
export const EXCLUDED_ROOTS_PAGE_SIZE = 20;

const familyKeyString = (f: RootFamilySummary) =>
  [f.key?.notebookId, f.key?.origin, f.key?.language, f.key?.sense].join("|");

// ExcludedRootFamilies is the etymology notebook page's list of the root
// families the learner excluded from the Roots quiz, each with a Resume
// action — the roots counterpart of the per-word Exclude / Resume on a
// vocabulary notebook page. It loads a page at a time (ListExcludedRootFamilies)
// and shows the total; a family leaves the list only once the server confirmed
// the resume, and a failure shows its coded message.
// boxProps place the section on its page (it renders nothing when no family
// is excluded, so the page's spacing goes with it).
export default function ExcludedRootFamilies({ notebookId, ...boxProps }: { notebookId: string } & BoxProps) {
  const [families, setFamilies] = useState<RootFamilySummary[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [open, setOpen] = useState(false);
  const [resuming, setResuming] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  // A page of the list starting at offset.
  const fetchPage = (offset: number) =>
    quizClient.listExcludedRootFamilies({ notebookId, pageSize: EXCLUDED_ROOTS_PAGE_SIZE, offset });

  useEffect(() => {
    fetchPage(0)
      .then((res) => {
        setFamilies(res.families ?? []);
        setTotal(res.totalCount);
      })
      .catch((e) => setError(messageForActionError(e, "Couldn't load the excluded root families.")))
      .finally(() => setLoading(false));
    // fetchPage only depends on notebookId.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [notebookId]);

  // showMore appends the next page. Resumed families are dropped locally and
  // from the server's list alike, so the next page starts at the number of
  // families still shown.
  const showMore = async () => {
    const offset = families.length;
    setLoading(true);
    setError(null);
    try {
      const res = await fetchPage(offset);
      setFamilies((prev) => [...prev.slice(0, offset), ...(res.families ?? [])]);
      setTotal(res.totalCount);
    } catch (e) {
      setError(messageForActionError(e, "Couldn't load the excluded root families."));
    } finally {
      setLoading(false);
    }
  };

  const handleResume = async (f: RootFamilySummary) => {
    const id = familyKeyString(f);
    setResuming(id);
    setError(null);
    try {
      await quizClient.resumeRootFamily({ key: f.key });
      setFamilies((prev) => prev.filter((p) => familyKeyString(p) !== id));
      setTotal((n) => n - 1);
    } catch (e) {
      setError(messageForActionError(e, "Couldn't resume this root family."));
    } finally {
      setResuming(null);
    }
  };

  if (total === 0 && !error) return null;

  return (
    <Box data-testid="excluded-root-families" {...boxProps}>
      <Box display="flex" alignItems="center" justifyContent="space-between" gap={2}>
        <Text fontSize="xs" fontWeight="medium" color="fg.muted">
          Excluded from the Roots quiz ({total})
        </Text>
        {total > 0 && (
          <Button size="xs" variant="ghost" onClick={() => setOpen(!open)} aria-expanded={open}>
            {open ? "Hide" : "Show"}
          </Button>
        )}
      </Box>
      {open && (
        <VStack align="stretch" gap={2} mt={2}>
          {families.map((f) => {
            const id = familyKeyString(f);
            return (
              <Box
                key={id}
                data-testid="excluded-root-family"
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
                    {f.meaning}
                  </Text>
                </Box>
                <Button
                  size="xs"
                  variant="outline"
                  colorPalette="brand"
                  flexShrink={0}
                  disabled={resuming !== null}
                  onClick={() => handleResume(f)}
                >
                  {resuming === id ? <Spinner size="xs" /> : "Resume"}
                </Button>
              </Box>
            );
          })}
          {families.length < total && (
            <Button variant="outline" size="sm" w="full" disabled={loading} onClick={() => void showMore()}>
              {loading ? <Spinner size="xs" /> : `Show more (${total - families.length} left)`}
            </Button>
          )}
        </VStack>
      )}
      {error && (
        <Text role="alert" color="red.fg" fontSize="sm" mt={2}>
          {error}
        </Text>
      )}
    </Box>
  );
}
