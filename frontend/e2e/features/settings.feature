Feature: Settings
  The /settings page lets a signed-in user register their OWN LLM provider keys
  used for quiz grading. A user can set a key per provider; one is the primary
  and the other is the automatic rate-limit/quota fallback. Keys are write-only
  and never displayed back.

  # covers route: /settings
  Scenario: Open the Settings page
    Given I am on the Settings page
    Then I see the heading "Settings"
    And I see the text "No API key configured yet."

  Scenario: Register two providers, choose the primary, then remove one
    Given I am on the Settings page
    Then I see the text "No API key configured yet."
    When I enter the "openai" API key "sk-openai-e2e"
    And I save the "openai" key
    Then I see the text "Saved."
    When I enter the "gemini" API key "gm-gemini-e2e"
    And I save the "gemini" key
    Then I see the text "Saved."
    When I make "gemini" the primary provider
    Then I see the text "Saved."
    When I remove the "openai" key
    Then I see the text "No key set."

  Scenario: Change only the model of a saved key, without re-entering the key
    Given I am on the Settings page
    When I enter the "openai" API key "sk-openai-e2e"
    And I save the "openai" key
    Then I see the text "Saved."
    And the "openai" model shown is "gpt-4o-mini (default)"
    When I set the "openai" model to "gpt-6-luna"
    And I save the "openai" model
    Then the "openai" model shown is "gpt-6-luna"
    When I set the "openai" model to ""
    And I save the "openai" model
    Then the "openai" model shown is "gpt-4o-mini (default)"

  # The delete itself is covered by the backend's live-Postgres tests: deleting
  # here would remove the shared e2e account the other scenarios use.
  Scenario: Delete account asks for the username before it deletes anything
    Given I am on the Settings page
    When I start deleting my account
    Then the "Delete my account" button is disabled
    When I type my username to confirm
    Then the "Delete my account" button is enabled
    When I cancel deleting my account
    Then I see the "Delete account…" button

  # Owners start a transfer with the langner CLI; Settings is where the
  # receiver answers it. The e2e account has none pending.
  Scenario: Settings lists notebook transfers waiting for an answer
    Given I am on the Settings page
    Then I see the text "Notebook transfers"
    And I see the text "No notebook transfers."
