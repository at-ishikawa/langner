Feature: Home navigation
  From the home page, the user can reach the Learn hub or the Quiz hub.

  Scenario: Open the Learn hub from home
    Given I am on the home page
    When I follow the "Words" link
    Then I should be on the Learn page
    And I see the notebook "Idioms"

  Scenario: Open the Quiz hub from home
    Given I am on the home page
    When I follow the "Quiz" link
    Then I should be on the Quiz page
    And I see the quiz mode "Notebook words"

  # covers route: /history — the day-by-day History list linked from the home
  # page. The Analytics scenarios open Day Detail (/history/[date]) directly, so
  # this is the only scenario that lands on the bare /history list route.
  Scenario: Open the History list from home
    Given I am on the home page
    When I follow the "History" link
    Then I should be on the History page
    And I see the heading "History"
