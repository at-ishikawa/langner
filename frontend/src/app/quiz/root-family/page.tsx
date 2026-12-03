"use client";

import { useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { Box, Button, Heading, Spinner, Text } from "@chakra-ui/react";
import { QuizScaffold } from "@/components/QuizScaffold";
import RootFamilyRoundCard from "@/components/RootFamilyRoundCard";
import { useRootFamilyStore } from "@/store/rootFamilyStore";

// The Root Family quiz session: the rounds from the Roots tab, one at a time.
export default function RootFamilyQuizPage() {
  const router = useRouter();
  const rounds = useRootFamilyStore((s) => s.rounds);
  const reset = useRootFamilyStore((s) => s.reset);
  const [index, setIndex] = useState(0);
  const [done, setDone] = useState(false);

  useEffect(() => {
    if (rounds.length === 0) router.replace("/quiz?tab=roots");
  }, [rounds.length, router]);

  if (rounds.length === 0) {
    return (
      <Box maxW="xl" mx="auto" p={4} textAlign="center">
        <Spinner size="lg" />
      </Box>
    );
  }

  if (done) {
    return (
      <Box maxW="xl" mx="auto" px={4} py={8} textAlign="center">
        <Heading size="lg" mb={2}>
          Session complete
        </Heading>
        <Text color="fg.muted" mb={6}>
          You sorted {rounds.length} {rounds.length === 1 ? "round" : "rounds"}. Root families you got wrong stay due for
          next time.
        </Text>
        <Button
          colorPalette="brand"
          onClick={() => {
            reset();
            router.push("/quiz?tab=roots");
          }}
        >
          Back to quizzes
        </Button>
      </Box>
    );
  }

  const isLast = index + 1 >= rounds.length;
  return (
    <QuizScaffold
      label="Root families"
      secondary={`Round ${index + 1} of ${rounds.length}`}
      progress={((index + 1) / rounds.length) * 100}
    >
      <Box pb={8}>
        <RootFamilyRoundCard
          key={index}
          round={rounds[index]}
          nextLabel={isLast ? "Finish" : "Next round"}
          onNext={() => (isLast ? setDone(true) : setIndex(index + 1))}
        />
      </Box>
    </QuizScaffold>
  );
}
