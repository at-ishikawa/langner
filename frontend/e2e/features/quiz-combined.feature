Feature: Standard and Reverse in one vocabulary session
  "Notebook words" asks the Standard direction, the Reverse direction, or both
  in one session (/quiz/vocabulary). With both ticked, the questions of both
  directions come in a random order, and a word due in both directions is
  asked once, in Standard — a Standard card shows the word, which is the
  Reverse answer.

  Scenario: A word due both ways is asked once, in Standard
    Given I am on the Quiz page
    When I choose the Standard and Reverse quiz directions
    And I include unstudied words
    And I select the "Idioms" notebook
    And I start the quiz

    Then I should be on the vocabulary quiz page
    And the question is a "Standard" question
    And I see the card "break the ice"
    When I type the answer "a way to start a conversation"
    And I submit my answer
    And I continue to the next card

    Then the question is a "Standard" question
    And I see the card "lose one's temper"
    When I type the answer "to become angry"
    And I submit my answer
    Then the results list 2 Standard and 0 Reverse answers
    When I continue to the next card

    Then I should be on the Quiz Complete page
    And the summary shows 2 total words
    And the results list 2 Standard and 0 Reverse answers

  # Learning "break the ice" in Standard leaves it due only in Reverse, so the
  # next combined session asks it in Reverse and "lose one's temper" in
  # Standard, in either order. Each answer goes to its own direction's grader.
  Scenario: One session asks both directions and labels each result
    Given I am on the Quiz page
    When I choose the "Standard" quiz mode
    And I include unstudied words
    And I select the "Idioms" notebook
    And I set the feedback interval to 1
    And I start the quiz
    Then I see the card "break the ice"
    When I type the answer "a way to start a conversation"
    And I submit my answer
    Then I see the heading "Feedback"

    Given I am on the Quiz page
    When I choose the Standard and Reverse quiz directions
    And I include unstudied words
    And I select the "Idioms" notebook
    And I start the quiz

    When I answer whichever question comes: Reverse "a way to start a conversation in a social setting" with "break the ice", Standard "lose one's temper" with "to become angry"
    And I continue to the next card
    And I answer whichever question comes: Reverse "a way to start a conversation in a social setting" with "break the ice", Standard "lose one's temper" with "to become angry"
    Then the results list 1 Standard and 1 Reverse answers
    When I mark "break the ice" as incorrect
    And I continue to the next card

    Then I should be on the Quiz Complete page
    And the summary shows 2 total words
    And the summary shows 1 correct answers
    And the summary shows 1 incorrect answers
    And the results list 1 Standard and 1 Reverse answers

  # The old per-direction URLs still work: they lead to /quiz/vocabulary, which
  # (with no session started) sends the learner home. The old Roots quiz URL
  # leads to /quiz with Notebook words open and only Roots ticked.
  Scenario: The old Standard, Reverse and Roots quiz URLs redirect
    Given I open "/quiz/standard"
    Then I should be on the home page
    Given I open "/quiz/reverse"
    Then I should be on the home page
    Given I open "/quiz/root-family"
    Then only the "Roots" part is ticked
