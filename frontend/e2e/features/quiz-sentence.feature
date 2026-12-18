Feature: Word → Sentence
  "Notebook words" can ask Word → Sentence: the learner sees a word they
  already answered correctly in Word → Meaning, with its meaning, and writes a
  sentence that uses it. The usage decides correct or incorrect; grammar
  mistakes elsewhere are corrected but don't fail the answer. A miss comes back
  in Relearn. (The e2e mock grader accepts a sentence of at least four words
  that contains the word or a regular form of it, rejects a sentence about the
  word, and capitalizes and ends every sentence as its grammar correction.)

  Scenario: Write sentences with words learned in Word → Meaning, then relearn a miss
    Given I am on the Quiz page
    When I choose the "Standard" quiz mode
    And I include unstudied words
    And I select the "Idioms" notebook
    And I start the quiz
    Then I see the card "break the ice"
    When I type the answer "a way to start a conversation"
    And I submit my answer
    And I continue to the next card
    Then I see the card "lose one's temper"
    When I type the answer "to become angry"
    And I submit my answer
    And I continue to the next card
    Then I should be on the Quiz Complete page

    Given I am on the Quiz page
    When I choose the "Sentence" quiz mode
    Then the feedback interval shows 5
    When I select the "Idioms" notebook
    And I start the quiz

    Then I should be on the vocabulary quiz page
    And I am asked to use "break the ice" meaning "a way to start a conversation in a social setting"
    When I type the answer "she told a funny story to break the ice at the party"
    And I submit my answer
    Then I am asked to use "lose one's temper" meaning "to become angry"
    When I type the answer "I learned the word lose one's temper today."
    And I submit my answer

    Then I see the heading "Feedback"
    And the sentence feedback for "break the ice" is "Correct" with the corrected sentence "She told a funny story to break the ice at the party."
    And the sentence feedback for "break the ice" shows the mark, the word, my sentence and the example in that order
    And the sentence feedback for "lose one's temper" is "Incorrect" with the corrected sentence ""
    When I continue to the next card
    Then I should be on the Quiz Complete page
    And the summary shows 1 correct answers
    And the summary shows 1 incorrect answers

    When I open the Relearn Quiz
    Then I see "1 word" to relearn
    When I tick only the relearn quiz types "Sentence"
    And I start the relearn session
    Then the relearn card asks for a sentence with "lose one's temper"
    When I type the answer "my brother loses his temper when he is tired"
    And I submit my answer
    Then the relearn sentence is "Correct" with the corrected sentence "My brother loses his temper when he is tired."
    When I continue to the next card
    Then I should be on the Relearn Complete page
