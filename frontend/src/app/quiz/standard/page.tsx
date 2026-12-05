import { redirect } from "next/navigation";

// Standard and Reverse are one vocabulary session now (/quiz/vocabulary), which
// asks either direction or both. Keep the old URL working.
export default function LegacyVocabularyQuizPage() {
  redirect("/quiz/vocabulary");
}
