import { redirect } from "next/navigation";

// Roots is part of the Notebook words session now (/quiz/vocabulary, started
// from the Quiz hub with Roots ticked). Keep the old URL working.
export default function LegacyRootFamilyQuizPage() {
  redirect("/quiz?tab=roots");
}
