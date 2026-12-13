Feature: Root Family Quiz
  The Root Family quiz (Roots, a part of the Notebook words session on /quiz)
  mixes the words of a few
  etymological roots, plus look-alike decoys, and asks the learner to sort them
  into unlabeled groups and name each group's root meaning. The Word Stems
  fixture has two roots with two words each (scribo: describe, inscribe; dico:
  dictate, predict) and one look-alike (dicey), so its only round is fully
  known. The mock grader marks any meaning starting with "wrong" incorrect.
  #
  # Routes exercised: /quiz (Notebook words with only Roots ticked),
  # /quiz/vocabulary (the rounds), /quiz/complete (the summary) and
  # /notebooks/etymology/[id] (where an excluded root is resumed).

  Scenario: Sort a round of root families on a phone and see every family's words
    Given I use a phone-width screen
    And I am on the Quiz page
    When I choose the "Roots" quiz mode
    And I select the "Word Stems" notebook
    And I start the quiz
    Then I should be on the Notebook words session page
    And I am asked to sort the words into 2 groups
    And the page does not scroll sideways
    When I sort the root family words
    And I go on to name the groups
    And I name the root of the group with "describe" as "write"
    And I name the root of the group with "dictate" as "say"
    And I check the root family answers
    Then the root family "scribo" is sorted and named correctly
    And the root family "dico" is sorted and named correctly
    And the feedback lists the words "describe, inscribe, dictate, predict"
    And the feedback shows the note of "describe" as 'Link: writing down → putting something into words. From L. scribo, "I write."'
    And the look-alike "dicey" is shown as not related
    And the page does not scroll sideways
    When I finish the root family session
    Then I see the root family session summary

  Scenario: Going back to sorting after naming re-grades the changed sort
    Given I am on the Quiz page
    When I choose the "Roots" quiz mode
    And I select the "Word Stems" notebook
    And I start the quiz
    And I sort the root family words
    And I go on to name the groups
    And I name the root of the group with "describe" as "write"
    And I name the root of the group with "dictate" as "say"
    And I go back to sorting
    And I move "inscribe" to "Group 2"
    And I go on to name the groups
    Then the group "Group 2" to name lists "dictate, inscribe, predict"
    And the group "Group 1" to name lists "describe"
    When I check the root family answers
    Then the root family "scribo" is not sorted correctly
    And the feedback says "inscribe" was put in "Group 2" but belongs to "scribo"
    And the root family "dico" is named correctly

  Scenario: Play a root's pronunciation from the Roots feedback
    The first play generates the root's audio (the mock speaker returns a
    short silent clip) and stores it for every user; the button reports when
    the browser starts playing it.
    Given I am on the Quiz page
    When I choose the "Roots" quiz mode
    And I select the "Word Stems" notebook
    And I start the quiz
    And I sort the root family words
    And I go on to name the groups
    And I name the root of the group with "describe" as "write"
    And I name the root of the group with "dictate" as "say"
    And I check the root family answers
    And I play the pronunciation of the root "scribo"
    Then the root "scribo" is pronounced without an error

  Scenario: Resume an excluded root from its etymology notebook page
    The quiz start screen lists no excluded roots; they are resumed on the
    page of the etymology notebook they belong to.
    Given I am on the Quiz page
    When I choose the "Roots" quiz mode
    And I select the "Word Stems" notebook
    And I start the quiz
    And I sort the root family words
    And I go on to name the groups
    And I name the root of the group with "describe" as "write"
    And I name the root of the group with "dictate" as "say"
    And I check the root family answers
    And I exclude the root family "scribo" from the quiz
    Given I am on the Quiz page
    When I choose the "Roots" quiz mode
    Then the quiz start screen lists no excluded roots
    Given I am on the "Word Stems" etymology notebook page
    Then the notebook lists 1 root excluded from the Roots quiz
    When I resume the excluded root "scribo"
    Then the notebook lists no root excluded from the Roots quiz
