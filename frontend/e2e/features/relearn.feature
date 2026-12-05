Feature: Relearn Quiz
  The Relearn Quiz gathers words the learner recently got wrong across all quiz
  types into one looping recognition session that writes nothing to learning
  history. This scenario first seeds a fresh "misunderstood" log by answering a
  Standard card wrong (the mock grader marks any answer starting with "wrong"
  incorrect), then relearns it.
  #
  # Routes exercised: /quiz/relearn (start), /quiz/relearn/session (the loop),
  # and /quiz/relearn/complete (summary). The pool order is server-side map
  # order, so the scenario asserts on counts and routes rather than a specific
  # first card.

  Scenario: Relearn a word missed moments ago in a Standard quiz
    Given I am on the Quiz page
    When I choose the "Standard" quiz mode
    And I include unstudied words
    And I select the "Idioms" notebook
    And I start the quiz

    Then I see the card "break the ice"
    When I type the answer "wrong on purpose"
    And I submit my answer
    And I continue to the next card

    Then I see the card "lose one's temper"
    When I type the answer "to become angry"
    And I submit my answer
    And I continue to the next card
    Then I should be on the Quiz Complete page

    When I open the Relearn Quiz
    Then I see words to relearn
    When I start the relearn session
    Then I see a relearn card
    When I clear every remaining relearn card
    Then I should be on the Relearn Complete page

  # A grammar miss must resurface in Relearn presented like the LIVE Grammar
  # quiz: the whole journal post shown ONCE, its due blanks drilled in place and
  # graded progressively (per-blank feedback the moment each is committed) — not
  # one-blank-per-card with the whole post repeated, and not a plain-text
  # word/meaning fallback. Only the DUE correction is asked ("suggested to go"
  # was missed; "the John" was fixed, so it stays plain text in the post). See
  # docs/content/proposals/relearn-quiz and
  # .claude/rules/learning-history-invariants.md (grammar's storage key, the
  # correction's stable id, is unchanged end to end — grouping is presentation).
  Scenario: Relearn a grammar correction missed moments ago
    Given I open the Grammar quiz
    And I select the "Travel Diary" notebook
    And I start the grammar quiz
    Then I see the grammar correction input for "the John"

    When I correct "the John" with "John"
    And I correct "suggested to go" with "wrong on purpose"
    Then the graded post marks "the John" as correct
    And the graded post marks "suggested to go" as incorrect

    When I finish the grammar post
    Then I should be on the Grammar Complete page

    When I open the Relearn Quiz
    Then I see words to relearn
    When I start the relearn session
    # The pool may also hold leftover words from earlier scenarios in this
    # window, so this finds the grammar card wherever it falls in the queue
    # (skipping past any other-format card first), fixes it correctly, and
    # then drains whatever else remains.
    When I find and fix the grammar relearn card for "suggested to go" with "suggested going"
    And I clear every remaining relearn card
    Then I should be on the Relearn Complete page

  # There is NO skip / "Don't know" on a grammar relearn blank. An unanswered
  # blank revealed via "See answers" is marked INCORRECT (a normal miss): its
  # feedback opens inline (never buried below Continue on a long post) and the
  # correction stays DUE. It must NOT be labelled or recorded as skipped and
  # must NOT be excluded. This pins the final model in
  # .claude/rules/quiz-ui-invariants.md (see also
  # .claude/rules/learning-history-invariants.md).
  Scenario: An unanswered grammar relearn blank is marked incorrect, not excluded
    Given I open the Grammar quiz
    And I select the "Cooking Notes" notebook
    And I start the grammar quiz
    Then I see the grammar correction input for "the John"

    When I correct "the John" with "wrong on purpose"
    And I correct "suggested to go" with "wrong on purpose"
    Then the graded post marks "the John" as incorrect

    When I finish the grammar post
    Then I should be on the Grammar Complete page

    When I open the Relearn Quiz
    Then I see words to relearn
    When I start the relearn session
    And I open the grammar relearn post for "the John"
    And I tap See answers on the grammar relearn post
    Then the grammar relearn feedback shows "the John" is incorrect and not excluded
    And the grammar relearn post has no Exclude control
    And I capture a desktop screenshot "relearn-grammar-feedback"

  # A root family missed in the Roots quiz comes back in Relearn as a Roots
  # round (sort, then name each root). Relearn saves nothing and has no
  # Exclude; a family named wrong again re-queues later in the same session,
  # and the session ends only once it is answered correctly. The round pairs
  # the missed root (scribo) with a companion (dico) so there is something to
  # sort against.
  # Going back to sorting after naming a Relearn round grades the changed sort.
  Scenario: A Relearn root round re-sorted after naming is graded as re-sorted
    Given I am on the Quiz page
    When I choose the "Roots" quiz mode
    And I select the "Word Stems" notebook
    And I start the quiz
    And I sort the root family words
    And I go on to name the groups
    And I name the root of the group with "describe" as "wrong on purpose"
    And I name the root of the group with "dictate" as "say"
    And I check the root family answers
    When I finish the root family session

    When I open the Relearn Quiz
    And I start the relearn session
    And I reach the root family relearn round
    And I answer the root family relearn round, then go back and move "inscribe" to the other root
    Then the root family "scribo" is not sorted correctly
    And the feedback flags "inscribe" as put in another group than "scribo"
    And the root family "scribo" comes back later in the session

  Scenario: Relearn a root family missed in the Roots quiz
    Given I use a phone-width screen
    And I am on the Quiz page
    When I choose the "Roots" quiz mode
    And I select the "Word Stems" notebook
    And I start the quiz
    And I sort the root family words
    And I go on to name the groups
    And I name the root of the group with "describe" as "wrong on purpose"
    And I name the root of the group with "dictate" as "say"
    And I check the root family answers
    Then the root family "scribo" is named incorrectly
    When I finish the root family session

    When I open the Relearn Quiz
    Then I see "1 root family" to relearn
    When I start the relearn session
    And I reach the root family relearn round
    Then the page does not scroll sideways
    When I answer the root family relearn round naming "scribo" wrong
    Then the root family "scribo" comes back later in the session
    And the root family relearn feedback has no Exclude control
    When I continue past the root family relearn feedback
    And I reach the root family relearn round
    And I answer the root family relearn round correctly
    Then the root family "scribo" is relearned
    When I continue past the root family relearn feedback
    And I clear every remaining relearn card
    Then I should be on the Relearn Complete page

  # Relearn can be narrowed to the quiz types the misses came from, like the
  # Notebook words parts. Other scenarios share this learner, so the counts
  # are checked by kind, not by number.
  Scenario: Relearn only the quiz types I pick
    Given I am on the Quiz page
    When I choose the "Roots" quiz mode
    And I select the "Word Stems" notebook
    And I start the quiz
    And I sort the root family words
    And I go on to name the groups
    And I name the root of the group with "describe" as "wrong on purpose"
    And I name the root of the group with "dictate" as "say"
    And I check the root family answers
    When I finish the root family session

    When I open the Relearn Quiz
    Then every relearn quiz type is ticked
    When I tick only the relearn quiz types "Roots"
    Then the relearn count is only root families
    When I start the relearn session
    And I reach the root family relearn round
    When I open the Relearn Quiz
    Then only the relearn quiz types "Roots" are ticked
    When I tick only the relearn quiz types "Standard, Reverse, Grammar"
    Then the relearn count has no root families

  # The quiz types are always shown — even with nothing to relearn — so they
  # can be picked before a session has anything in them.
  Scenario: The quiz types can be picked with nothing to relearn
    When I open the Relearn Quiz
    Then I see nothing to relearn
    And every relearn quiz type is ticked
    When I tick only the relearn quiz types "Reverse"
    Then only the relearn quiz types "Reverse" are ticked
