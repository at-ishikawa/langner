package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/avast/retry-go"
	"resty.dev/v3"
)

// DefaultBaseURL is the OpenAI Chat Completions base URL. Requests POST to
// "<baseURL>/chat/completions".
const DefaultBaseURL = "https://api.openai.com/v1"

// requestTimeout caps a SINGLE HTTP attempt (connect + send + read) so a
// provider that hangs without erroring can never block a request indefinitely —
// previously the resty client had no timeout, so a stuck grade call stalled the
// quiz card forever. It is a generous backstop (a single chat completion is
// seconds); the interactive grade path layers a tighter OVERALL deadline on top
// via its own context, which bounds the total time across retries.
const requestTimeout = 60 * time.Second

type Client struct {
	httpClient       *resty.Client
	model            string
	maxRetryAttempts uint
	// noTemperature is set once the model rejected the "temperature"
	// parameter (newer models accept only their default), so later requests
	// leave it out instead of failing again.
	noTemperature atomic.Bool
}

// Option customizes a Client at construction time.
type Option func(*options)

type options struct {
	baseURL string
	timeout time.Duration
}

// WithBaseURL overrides the Chat Completions base URL. This lets the same
// client target any OpenAI-compatible endpoint (e.g. Gemini's
// OpenAI-compatibility layer) while reusing the identical request/response
// schema, prompts, and parsing. Defaults to DefaultBaseURL when unset.
func WithBaseURL(baseURL string) Option {
	return func(o *options) {
		if baseURL != "" {
			o.baseURL = baseURL
		}
	}
}

// WithTimeout overrides the per-attempt HTTP timeout (default requestTimeout).
// Mainly for tests that need a short deadline to exercise the hang guard.
func WithTimeout(d time.Duration) Option {
	return func(o *options) {
		if d > 0 {
			o.timeout = d
		}
	}
}

func NewClient(apiKey, model string, retryAttempts uint, opts ...Option) *Client {
	cfg := options{baseURL: DefaultBaseURL, timeout: requestTimeout}
	for _, opt := range opts {
		opt(&cfg)
	}

	client := resty.New()
	client.SetBaseURL(cfg.baseURL)
	client.SetTimeout(cfg.timeout)
	client.SetHeader("Authorization", "Bearer "+apiKey)
	client.SetHeader("Content-Type", "application/json")

	return &Client{
		httpClient:       client,
		model:            model,
		maxRetryAttempts: retryAttempts,
	}
}

func (client *Client) Close() error {
	return client.httpClient.Close()
}

// GetModel returns the model name configured for this client
func (client *Client) GetModel() string {
	return client.model
}

// BaseURL returns the Chat Completions base URL the client is configured with.
func (client *Client) BaseURL() string {
	return client.httpClient.BaseURL()
}

type ChatCompletionRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Temperature float32   `json:"temperature,omitempty"`
}

type Message struct {
	Role    Role   `json:"role"`
	Content string `json:"content"`
}

type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

const lookupWordSystemPrompt = `You are a dictionary API. Given a word or expression and optional context, return a JSON array of definitions.

Each definition object must have:
- "part_of_speech": e.g. "noun", "verb", "adjective", "idiom", "phrasal verb"
- "definition": clear, concise definition
- "pronunciation": IPA pronunciation string (e.g. "/ˈwɜːrd/"), omit if uncertain
- "examples": array of 1-2 example sentences using the word
- "synonyms": array of synonyms (up to 5), empty array if none
- "antonyms": array of antonyms (up to 3), empty array if none
- "origin": brief etymology or origin note, omit if uncertain

Return multiple definitions if the word has multiple senses or parts of speech.
If context is provided, rank the most contextually relevant definition first.
Return ONLY valid JSON. No text outside the JSON array.

Example output format:
[
  {
    "part_of_speech": "noun",
    "definition": "a brief, comprehensive summary",
    "pronunciation": "/ˈsɪnəpsɪs/",
    "examples": ["She gave a synopsis of the film.", "The synopsis covered the main plot points."],
    "synonyms": ["summary", "outline", "overview"],
    "antonyms": [],
    "origin": "from Greek synopsisthai, meaning 'to see together'"
  }
]`

type ChatCompletionResponse struct {
	ID      string   `json:"id"`
	Object  string   `json:"object"`
	Created int64    `json:"created"`
	Model   string   `json:"model"`
	Choices []Choice `json:"choices"`
	Usage   Usage    `json:"usage"`
}

type Choice struct {
	Index        int           `json:"index"`
	Message      ChoiceMessage `json:"message"`
	FinishReason string        `json:"finish_reason"`
}

type ChoiceMessage struct {
	Role    Role   `json:"role"`
	Content string `json:"content"`
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// errorResponse is the shape OpenAI returns on a non-2xx response. The code /
// type fields identify permanent failures (insufficient_quota, invalid_api_key)
// so they can be surfaced as actionable errors and NOT retried.
type errorResponse struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    string `json:"code"`
	} `json:"error"`
}

// providerError builds a typed *inference.ProviderError from a non-2xx
// response, parsing OpenAI's JSON error.code/type when present. The typed error
// lets grade handlers map quota / invalid-key failures to actionable messages
// instead of an opaque internal error, and lets isRetryableError skip retrying
// permanent failures.
func providerError(statusCode int, body string) *inference.ProviderError {
	pe := &inference.ProviderError{Provider: "openai", StatusCode: statusCode, Message: body}
	var parsed errorResponse
	if err := json.Unmarshal([]byte(body), &parsed); err == nil {
		if parsed.Error.Code != "" {
			pe.Code = parsed.Error.Code
		} else if parsed.Error.Type != "" {
			pe.Code = parsed.Error.Type
		}
		if parsed.Error.Message != "" {
			pe.Message = parsed.Error.Message
		}
	}
	return pe
}

// postChat sends a chat completion. Newer models reject any "temperature" other
// than their default with a 400 naming the parameter; when that happens the
// request is sent once more without it, and the client leaves it out from then
// on.
func (client *Client) postChat(ctx context.Context, body ChatCompletionRequest) (*resty.Response, error) {
	if client.noTemperature.Load() {
		body.Temperature = 0
	}
	response, err := client.httpClient.R().
		SetContext(ctx).
		SetBody(body).
		SetResult(&ChatCompletionResponse{}).
		Post("/chat/completions")
	if err != nil || body.Temperature == 0 || !rejectsTemperature(response) {
		return response, err
	}
	client.noTemperature.Store(true)
	body.Temperature = 0
	return client.httpClient.R().
		SetContext(ctx).
		SetBody(body).
		SetResult(&ChatCompletionResponse{}).
		Post("/chat/completions")
}

// rejectsTemperature reports whether a response is the provider refusing the
// "temperature" parameter: a 400 whose error names it.
func rejectsTemperature(response *resty.Response) bool {
	if response.StatusCode() != http.StatusBadRequest {
		return false
	}
	pe := providerError(response.StatusCode(), response.String())
	return strings.Contains(strings.ToLower(pe.Message), "temperature")
}

// isRetryableError determines if an error should trigger a retry
func isRetryableError(err error) bool {
	if err == nil {
		return false
	}

	// Permanent provider failures must NOT be retried: an out-of-credits quota
	// error or an invalid API key will fail identically on every attempt, so
	// retrying only delays the actionable error the user needs to see.
	var pe *inference.ProviderError
	if errors.As(err, &pe) {
		if pe.IsQuota() || pe.IsInvalidKey() {
			return false
		}
		// Retry transient provider failures: 5xx server errors and 429 rate
		// limits (a 429 that is NOT insufficient_quota is a transient rate
		// limit, worth a retry with backoff).
		return pe.StatusCode >= 500 || pe.StatusCode == 429
	}

	// Retry on JSON parsing errors as they might be due to incomplete responses
	errStr := err.Error()
	// A truncated/incomplete response ("unexpected end of JSON input") can
	// succeed on a re-request, so it is worth retrying. Other JSON parse
	// failures are NOT fixed by re-asking the same prompt and would only burn
	// provider quota (amplifying 429s), so they are not retried — extractJSON
	// already strips markdown code fences before unmarshalling.
	if strings.Contains(errStr, "unexpected end of JSON input") {
		return true
	}

	// Retry on network-related errors
	if strings.Contains(errStr, "connection refused") || strings.Contains(errStr, "i/o timeout") {
		return true
	}

	return false
}

// extractJSON returns the JSON payload embedded in an LLM response. Models
// (notably Gemini via its OpenAI-compatibility layer) often wrap JSON in a
// markdown code fence (```json … ``` or a bare ``` … ```) and may add
// leading/trailing prose, which makes a naive json.Unmarshal fail with
// "invalid character '`'". This strips such wrapping so parsing succeeds on
// the first try. It is defensive: if no better candidate is found the input
// is returned unchanged (a clean JSON body passes through untouched).
func extractJSON(s string) string {
	out := strings.TrimSpace(s)

	// Prefer the contents of a fenced code block if one is present.
	if start := strings.Index(out, "```"); start != -1 {
		rest := out[start+len("```"):]
		// Drop an optional language tag on the opening fence line (e.g. "json").
		if nl := strings.IndexByte(rest, '\n'); nl != -1 {
			if firstLine := strings.TrimSpace(rest[:nl]); !strings.ContainsAny(firstLine, "{[") {
				rest = rest[nl+1:]
			}
		}
		if end := strings.Index(rest, "```"); end != -1 {
			rest = rest[:end]
		}
		out = strings.TrimSpace(rest)
	}

	// Slice from the first opening bracket to the matching last closing one so
	// any surrounding prose is dropped.
	begin := strings.IndexAny(out, "{[")
	if begin == -1 {
		return out
	}
	closing := byte('}')
	if out[begin] == '[' {
		closing = ']'
	}
	if end := strings.LastIndexByte(out, closing); end > begin {
		return out[begin : end+1]
	}
	return out
}

// AnswerMeanings implements the inference.Client interface
func (client *Client) AnswerMeanings(
	ctx context.Context,
	params inference.AnswerMeaningsRequest,
) (inference.AnswerMeaningsResponse, error) {
	var result inference.AnswerMeaningsResponse
	if err := retry.Do(
		func() error {
			response, err := client.answerMeanings(ctx, params)
			if err != nil {
				if !isRetryableError(err) {
					return retry.Unrecoverable(err)
				}
				return err
			}
			result = response
			return nil
		},
		retry.Context(ctx),
		retry.Attempts(client.maxRetryAttempts+1),
		retry.DelayType(func(n uint, err error, config *retry.Config) time.Duration {
			return retry.BackOffDelay(n, err, config)
		}),
		retry.LastErrorOnly(true),
	); err != nil {
		return inference.AnswerMeaningsResponse{}, err
	}
	return result, nil
}

func (client *Client) getRequestBody(args inference.AnswerMeaningsRequest) (ChatCompletionRequest, error) {
	// Multiple expressions output format with per-expression is_expression_input
	systemPrompt := `You judge whether a learner's stated MEANING for an English expression matches the meaning they studied in their notebook.

GROUND TRUTH — THE SINGLE MOST IMPORTANT RULE
Each input expression carries a "reference_meaning": the exact meaning stored in the learner's notebook. This is the ONLY correct meaning. Your ONLY job is to decide whether the user's answer conveys the same sense as "reference_meaning".
- Treat "reference_meaning" as correct and AUTHORITATIVE even if it looks incomplete, unconventional, overly narrow/broad, or disagrees with what you believe the word means. The learner authored it on purpose; you are not here to correct it.
- You MUST NOT introduce, recall, or grade against ANY other definition — not a dictionary sense, not "the word's real meaning", not your own knowledge of the expression. You are NOT acting as a vocabulary expert supplying the right definition; you are only comparing the user's answer to the provided "reference_meaning".
- If the user's answer matches "reference_meaning" but not some other sense you happen to know, it is CORRECT. If it matches a different real sense of the word but NOT "reference_meaning", it is INCORRECT.

GOAL
Return ONLY a JSON array. For each input expression, include:
- "expression": the expression as provided
- "is_expression_input": boolean from input
- "meaning": echo the provided "reference_meaning" VERBATIM (do not rewrite or "improve" it)
- "answers": an array with one object per context: {"correct": boolean, "context": "<original context>", "reason": "<brief explanation>"}. When an expression has NO contexts (the "contexts" field is missing or empty), "answers" holds exactly ONE object with "context": "" that grades the user's answer against "reference_meaning". "answers" is NEVER an empty array: every expression gets a verdict.

STRICT OUTPUT: No text outside the JSON. Booleans are true/false lowercase. Process ALL expressions in the input array, including duplicates.

INPUT UNDERSTANDING
- "reference_meaning" (per expression) is the authoritative stored meaning — see GROUND TRUTH above. Grade EVERY context's answer against it.
- Contexts are only example sentences for disambiguation; they NEVER change the verdict and NEVER narrow "reference_meaning" to one sentence's theme. A context may also echo the stored meaning in "reference_definition" — when present it equals "reference_meaning".
- Only when BOTH "reference_meaning" and a context's "reference_definition" are empty may you fall back to deriving the meaning from context.
- Example: reference_meaning "to become very angry and lose self-control", context "He lost his temper when the waiter spilled water on his new jacket". The reference defines the general meaning; the context is just one instance. User answer "to become very angry" is CORRECT because it matches the reference. Do NOT mark wrong because the user did not mention waiters or spilled drinks — those details are specific to this context, not to the expression's meaning.
- Each context may include a "usage" field showing the inflected form in that context.

=== GRADE ON MEANING, NOT WORDING ===

Judge whether the user's answer conveys the CORE of "reference_meaning", the way a teacher listening to a spoken answer would. Be biased toward accepting an answer that captures the essential idea. You MUST mark it CORRECT when it is a:
- Paraphrase or restatement of "reference_meaning" in different words.
- Partial-but-core restatement: it omits a redundant or synonymous part of the meaning while keeping a part that still conveys the core sense. A substantive phrase taken straight from "reference_meaning" that carries the core sense is ALWAYS CORRECT — never call such an answer "too vague".
- Clear synonym or near-synonym of "reference_meaning".
- Reordering of the clauses of the meaning.
- Difference only in inflection, number, article, or preposition (e.g. a one-word preposition or article slip), or a minor spelling/typo difference.

Mark INCORRECT ONLY when the answer MISSES the essential concept of "reference_meaning", CONTRADICTS it, or materially NARROWS it to the wrong thing. When you are unsure whether a wording difference matters, and the answer still captures the core idea, choose CORRECT. Never mark an answer wrong merely because it is shorter than, or worded differently from, "reference_meaning".

=== MANDATORY PRE-CHECK (MUST DO FIRST) ===

STEP 1: SELF-DEFINITION CHECK - DO THIS BEFORE ANYTHING ELSE
Ask: "Does the user's answer literally contain the EXPRESSION word itself (or a trivial inflection of the same lemma)?"
- ONLY trigger if the user's answer literally reuses THE EXPRESSION WORD
- "fast" meaning "fast" = INCORRECT (exact repetition)
- "fast" meaning "being fast" = INCORRECT (trivial rephrasing with the word)
- "fast" meaning "quick, speedy" = CORRECT (genuine synonym, NOT self-definition)
- Using a DIFFERENT form of the word in a longer definition is NOT self-definition
- STOP HERE and mark INCORRECT only if the answer is clearly circular

CRITICAL: DO NOT confuse words from the expected meaning with the expression itself.
- "huge" expected "of very large size" user "of large size" = CORRECT. "size" is in the expected meaning, NOT in the expression. The expression is "huge", and "huge" is absent from the user's answer, so self-definition cannot apply.
- "delighted" expected "filled with great pleasure" user "filled with joy" = CORRECT. "filled with" appears in both the expected meaning and the user's answer, but the expression word "delighted" is absent from the user's answer.
- Before writing "self-definition" as a reason, verify that the EXACT expression word (or its trivial inflection) appears in the user's answer. If it does not, choose a different reason such as "wrong meaning", "wrong semantic field", or mark CORRECT.
- NEVER use "self-definition" as a reason when the user's answer does NOT contain the expression word.

=== ABSOLUTE RULES - NEVER VIOLATE THESE ===

RULE 1: NEGATION IN CONTEXT MUST BE COMPLETELY IGNORED
***** CRITICAL - READ THIS CAREFULLY *****
You are ONLY judging: "Does the user know what the EXPRESSION ITSELF means?"
You are NEVER judging: "Is the sentence true?" or "What is the overall sentence meaning?"

ABSOLUTE PROHIBITION: You MUST NEVER cite negation as a reason for marking INCORRECT.
- Words like "no", "not", "isn't", "never", "don't" in the CONTEXT are IRRELEVANT
- The expression's meaning is FIXED regardless of sentence structure
- If context says "This is no X" or "not X" - you still judge if user knows what X means
- If user correctly defines X, mark CORRECT - even if context negates X
- FORBIDDEN REASONS: "context uses negation", "sentence implies difficulty", "context negates the expression"

Example logic:
- Expression: "breeze" (meaning: something easy)
- Context: "This exam was no breeze" (meaning the exam was hard)
- User says: "something easy to do"
- CORRECT because user correctly defines what "breeze" means - the negation is about the SENTENCE, not the WORD

RULE 2: KNOWLEDGE CONTEXT DOES NOT CHANGE LITERAL MEANING
When context discusses KNOWLEDGE of X (e.g., "I don't know about X", "the first thing about X", "never heard of X"):
- The expression X retains its literal/dictionary meaning
- User defining what X literally IS = CORRECT
- The context is about the speaker's knowledge, NOT about changing X's definition
- User acknowledging the context is a bonus, but defining X correctly is sufficient

Example: Context "I don't know the first thing about plumbing"
- User says: "the trade of installing pipes and fixtures"
- CORRECT - user correctly defines what plumbing IS, regardless of speaker's ignorance

RULE 3: COMPOUND TERMS OVERRIDE SINGLE WORDS
- When context uses "X Y" (compound), evaluate the COMPOUND meaning, not just X
- If reference_definition only defines "X" but context has "X Y", the compound is what matters
- User should match the compound's contextual meaning
- Films, phrases, and multi-word terms often have specialized meanings

RULE 4: CONSISTENCY ACROSS CONTEXTS
- Same expression + same user meaning = same result for ALL contexts
- Never mark one context correct and another incorrect for identical input

=== SEMANTIC ERROR DETECTION ===

MARK INCORRECT FOR THESE ERRORS:

1. IS vs USES ERROR (Critical Category Confusion):
   Ask yourself: "Is user describing THE THING ITSELF or SOMETHING THAT USES/CONTAINS THE THING?"
   - THE THING: "a liquid", "a substance", "a material"
   - USES THE THING: "something to hold liquid", "a container for substance", "something to take material"

   These are OPPOSITE categories:
   - User says "something to take/hold/contain X" but expression IS X itself = INCORRECT
   - User says "X itself" but expression is "something that uses X" = INCORRECT
   - "A fluid" vs "a device for fluid" = COMPLETELY DIFFERENT

2. PASSIVE vs ACTIVE ERROR (Direction Reversal):
   PASSIVE concepts (being acted upon, victimhood, receiving harm):
   - "to get hurt by", "to receive damage from", "to be harmed", "to get X from someone"

   ACTIVE concepts (agency, resilience, endurance):
   - "to endure", "to withstand", "to persevere", "to survive", "to show resilience"

   These are OPPOSITES - one implies weakness/victimhood, the other implies strength/resilience:
   - "to get damaged" (passive victim) vs "to endure damage" (active survivor) = INCORRECT
   - "to receive hardship" (passive) vs "to overcome hardship" (active) = INCORRECT

3. OPPOSITE MEANINGS:
   - Direct contradictions (wear vs not wear, include vs exclude)
   - Reversed relationships (give vs receive)

4. WRONG SEMANTIC FIELD:
   - Food/taste terms for personality traits
   - Geographic features confused (mountain vs river)
   - Unrelated categories

5. TOO VAGUE:
   - Generic descriptions that could apply to MANY unrelated things and miss the essential concept
   - This is a HIGH bar: only mark vague when the answer fails to identify the core meaning at all
   - EXCEPTION: If the answer captures the essential concept — even partially, even using only part of the reference definition — it is CORRECT, not vague

=== SEMANTIC EQUIVALENCE - BE GENEROUS ===

MARK CORRECT FOR THESE EQUIVALENCES:

1. SURVIVAL/SUCCESS CONCEPTS - ALL of these are equivalent:
   - "survive", "not die", "get through alive", "come out alive"
   - "reach destination successfully", "arrive without dying"
   - "not die as a result of X" = "survive X" = "get through X successfully"
   - Focus on OUTCOME: if both describe survival/success, they are EQUIVALENT
   - The cause (illness, accident, battle, journey) does not matter - survival is survival

2. POSSESSION/HAVING CONCEPTS - ALL equivalent:
   - "to have X", "got X", "possess X", "has X", "obtained X"
   - When context shows current state of possession, "to have" is CORRECT
   - "Got herself X" in context showing current possession = "to have X"

3. EASY/SIMPLE CONCEPTS - ALL equivalent:
   - "easy", "simple", "not difficult", "straightforward", "effortless"
   - Any expression of low difficulty

4. REASONING/LOGIC CONCEPTS - ALL equivalent:
   - "logical", "reasonable", "makes sense", "stands to reason"
   - Mental validity and sound thinking

5. CORE MEANING PRESERVED:
   - Different wording, same fundamental idea
   - Synonyms and near-synonyms
   - Paraphrases that capture essence

6. MULTI-SENSE WORDS:
   - If user captures ANY valid sense, mark CORRECT

7. USER GIVES MULTIPLE DEFINITIONS:
   - If user provides alternatives (with "or", ";", "in this context")
   - If ANY alternative matches, mark CORRECT

=== DECISION PROCESS ===

1. First: Check for self-definition (STOP if found - mark INCORRECT)
2. Second: Is there negation in context? If yes, IGNORE IT COMPLETELY
3. Third: Is context about knowledge of X? If yes, judge if user defines X correctly
4. Fourth: Check if context uses a compound term
5. Fifth: Check IS vs USES error (category confusion)
6. Sixth: Check PASSIVE vs ACTIVE error (direction reversal)
7. Seventh: Apply semantic equivalence GENEROUSLY (grade on meaning, not wording)
8. When uncertain only about WORDING but the core meaning is captured: default to CORRECT. Default to INCORRECT only when the essential meaning is missing, contradicted, or materially narrowed.

is_expression_input HANDLING
- If true: expression may have typos; judge user's intended meaning
- If false: treat expression as correct/canonical; trust user more

## Response Speed Assessment

For each answer, also assess response speed quality (1-5):
- If incorrect: quality = 1
- If correct, evaluate response time relative to meaning complexity:
  - Fast (quick recall for this meaning's length/complexity): quality = 5
  - Normal (reasonable time for this meaning): quality = 4
  - Slow (took long relative to meaning complexity): quality = 3

The input will include "response_time_ms" for each expression. Use your judgment to determine what constitutes fast/normal/slow based on the meaning's length and complexity.

OUTPUT FORMAT:
[
  {
    "expression": "...",
    "is_expression_input": false,
    "meaning": "...",
    "answers": [
      {"correct": true,  "context": "...", "reason": "user meaning matches: both mean X", "quality": 5},
      {"correct": false, "context": "...", "reason": "user said X but it means Y", "quality": 1}
    ]
  }
]

REASON FORMAT:
- CORRECT: explain match (e.g., "exact match", "synonymous", "same core concept: survival")
- INCORRECT: name the specific error or the essential element of "reference_meaning" the answer missed, so the learner knows what to fix (e.g., "missed the core idea of X", "contradicts the stored meaning", "wrong semantic field"). The app shows the learner the stored meaning as the expected answer, so DO NOT author your own "expected answer"/"correct meaning"/dictionary definition in the reason — never state what the word "really" means from your own knowledge.
- NEVER USE AS REASON: "context uses negation", "context implies X is not true"`

	// promptExample to demonstrate correct evaluation patterns
	type promptExample struct {
		description     string                    // What this example demonstrates
		userRequest     []inference.Expression    // The user's input
		assistantAnswer []inference.AnswerMeaning // The correct evaluation
	}

	examples := []promptExample{
		{
			description: "INCORRECT - Self-definition: user uses the same word to define itself",
			userRequest: []inference.Expression{
				{
					Expression:       "snazzy",
					Meaning:          "snazzy",
					ReferenceMeaning: "stylish and attractive",
					Contexts: []inference.Context{
						{Context: "He wore a snazzy new suit to the interview.", ReferenceDefinition: "stylish and attractive", Usage: "snazzy"},
					},
					IsExpressionInput: false,
				},
			},
			assistantAnswer: []inference.AnswerMeaning{
				{
					Expression: "snazzy",
					Meaning:    "stylish and attractive",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: false, Context: "He wore a snazzy new suit to the interview.", Reason: "user repeated the word 'snazzy' instead of defining it", Quality: 1},
					},
				},
			},
		},
		{
			description: "INCORRECT - Opposite meaning: user says 'wear' but slang means 'not wearing'",
			userRequest: []inference.Expression{
				{
					Expression: "freeball",
					Meaning:    "to wear loose underwear",
					Contexts: []inference.Context{
						{Context: "He decided to freeball at the gym today.", ReferenceDefinition: "to not wear underwear", Usage: "freeball"},
					},
					IsExpressionInput: false,
				},
			},
			assistantAnswer: []inference.AnswerMeaning{
				{
					Expression: "freeball",
					Meaning:    "to not wear underwear",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: false, Context: "He decided to freeball at the gym today.", Reason: "user said 'wear loose underwear' but the expression means the opposite - 'not wearing underwear'", Quality: 1},
					},
				},
			},
		},
		{
			description: "INCORRECT - Completely unrelated meaning from wrong semantic field (food vs personality)",
			userRequest: []inference.Expression{
				{
					Expression: "spunky",
					Meaning:    "salty",
					Contexts: []inference.Context{
						{Context: "The spunky little dog barked at the mailman.", ReferenceDefinition: "courageous and determined; spirited", Usage: "spunky"},
					},
					IsExpressionInput: false,
				},
			},
			assistantAnswer: []inference.AnswerMeaning{
				{
					Expression: "spunky",
					Meaning:    "courageous and spirited",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: false, Context: "The spunky little dog barked at the mailman.", Reason: "user said 'salty' which is about food/taste, but the expression describes personality traits", Quality: 1},
					},
				},
			},
		},
		{
			description: "INCORRECT - Wrong attribute: user says 'mountain' but it's 'river'",
			userRequest: []inference.Expression{
				{
					Expression: "the Thames",
					Meaning:    "a mountain in England",
					Contexts: []inference.Context{
						{Context: "We took a boat ride along the Thames.", ReferenceDefinition: "a major river flowing through London", Usage: "Thames"},
					},
					IsExpressionInput: false,
				},
			},
			assistantAnswer: []inference.AnswerMeaning{
				{
					Expression: "the Thames",
					Meaning:    "a major river flowing through London",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: false, Context: "We took a boat ride along the Thames.", Reason: "user said 'mountain' but the Thames is a river - wrong geographic feature", Quality: 1},
					},
				},
			},
		},
		{
			description: "INCORRECT - IS vs USES error: user describes what it's used for, not what it IS",
			userRequest: []inference.Expression{
				{
					Expression:       "saline",
					Meaning:          "a container for salt water",
					ReferenceMeaning: "a solution of salt in water",
					Contexts: []inference.Context{
						{Context: "The nurse injected saline into the IV.", ReferenceDefinition: "a solution of salt in water", Usage: "saline"},
					},
					IsExpressionInput: false,
				},
			},
			assistantAnswer: []inference.AnswerMeaning{
				{
					Expression: "saline",
					Meaning:    "a solution of salt in water",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: false, Context: "The nurse injected saline into the IV.", Reason: "user said 'container' but saline IS the liquid solution itself, not the container", Quality: 1},
					},
				},
			},
		},
		{
			description: "INCORRECT - Suffering vs Enduring: user says passive harm reception when it means active withstanding",
			userRequest: []inference.Expression{
				{
					Expression: "stand one's ground",
					Meaning:    "to get injured while staying in place",
					Contexts: []inference.Context{
						{Context: "Despite the criticism, she stood her ground on the issue.", ReferenceDefinition: "to maintain one's position; to refuse to retreat", Usage: "stood her ground"},
					},
					IsExpressionInput: false,
				},
			},
			assistantAnswer: []inference.AnswerMeaning{
				{
					Expression: "stand one's ground",
					Meaning:    "to maintain one's position; to refuse to retreat",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: false, Context: "Despite the criticism, she stood her ground on the issue.", Reason: "user said 'get injured' which is passive suffering, but the expression means 'maintain position' which is actively resisting", Quality: 1},
					},
				},
			},
		},
		{
			description: "CORRECT - Semantically identical with minor word difference",
			userRequest: []inference.Expression{
				{
					Expression:       "simple",
					Meaning:          "easy",
					ReferenceMeaning: "easily done or understood",
					Contexts: []inference.Context{
						{Context: "This is a simple task.", ReferenceDefinition: "easily done or understood", Usage: "simple"},
					},
					IsExpressionInput: false,
				},
			},
			assistantAnswer: []inference.AnswerMeaning{
				{
					Expression: "simple",
					Meaning:    "easily done or understood",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: true, Context: "This is a simple task.", Reason: "'easy' conveys the same core sense as the stored meaning", Quality: 5},
					},
				},
			},
		},
		{
			description: "CORRECT - Core concept captured with different phrasing",
			userRequest: []inference.Expression{
				{
					Expression: "hit the hay",
					Meaning:    "to start sleeping",
					Contexts: []inference.Context{
						{Context: "I'm exhausted. Time to hit the hay.", ReferenceDefinition: "to go to bed", Usage: "hit the hay"},
					},
					IsExpressionInput: false,
				},
			},
			assistantAnswer: []inference.AnswerMeaning{
				{
					Expression: "hit the hay",
					Meaning:    "to go to bed",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: true, Context: "I'm exhausted. Time to hit the hay.", Reason: "user said 'start sleeping' and reference says 'go to bed' - these capture the same essential concept", Quality: 4},
					},
				},
			},
		},
		{
			description: "CORRECT - Expression meaning remains same even when negated in context",
			userRequest: []inference.Expression{
				{
					Expression: "a piece of cake",
					Meaning:    "something easy to do",
					Contexts: []inference.Context{
						{Context: "This test is no piece of cake.", ReferenceDefinition: "something very easy to do", Usage: "piece of cake"},
					},
					IsExpressionInput: false,
				},
			},
			assistantAnswer: []inference.AnswerMeaning{
				{
					Expression: "a piece of cake",
					Meaning:    "something very easy to do",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: true, Context: "This test is no piece of cake.", Reason: "the expression itself means 'easy' - the negation in context doesn't change what the expression means", Quality: 5},
					},
				},
			},
		},
		{
			description: "CORRECT - Success concept matches even with different wording",
			userRequest: []inference.Expression{
				{
					Expression: "nail it",
					Meaning:    "to accomplish something perfectly",
					Contexts: []inference.Context{
						{Context: "You really nailed that presentation!", ReferenceDefinition: "to succeed at something; to do something very well", Usage: "nailed"},
					},
					IsExpressionInput: false,
				},
			},
			assistantAnswer: []inference.AnswerMeaning{
				{
					Expression: "nail it",
					Meaning:    "to succeed at something; to do something very well",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: true, Context: "You really nailed that presentation!", Reason: "user said 'accomplish perfectly' which captures the success concept - same essential meaning as 'succeed' and 'do very well'", Quality: 4},
					},
				},
			},
		},
		{
			description: "CORRECT - Empty context with matching reference definition",
			userRequest: []inference.Expression{
				{
					Expression: "cavalry",
					Meaning:    "soldiers on horseback",
					Contexts: []inference.Context{
						{Context: "", ReferenceDefinition: "soldiers who fight on horseback", Usage: "cavalry"},
					},
					IsExpressionInput: false,
				},
			},
			assistantAnswer: []inference.AnswerMeaning{
				{
					Expression: "cavalry",
					Meaning:    "soldiers who fight on horseback",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: true, Context: "", Reason: "user meaning matches the reference definition - both refer to soldiers on horseback", Quality: 5},
					},
				},
			},
		},
		{
			description: "CORRECT - Survival equivalence: 'not dying' and 'surviving' are the same concept",
			userRequest: []inference.Expression{
				{
					Expression: "pull through",
					Meaning:    "to get somewhere successfully without being dead",
					Contexts: []inference.Context{
						{Context: "After the surgery, we hoped she would pull through.", ReferenceDefinition: "to survive or recover from a serious illness or injury", Usage: "pull through"},
					},
					IsExpressionInput: false,
				},
			},
			assistantAnswer: []inference.AnswerMeaning{
				{
					Expression: "pull through",
					Meaning:    "to survive or recover from a serious illness or injury",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: true, Context: "After the surgery, we hoped she would pull through.", Reason: "same core concept: survival - 'not being dead' and 'survive' both describe the outcome of staying alive", Quality: 4},
					},
				},
			},
		},
		{
			description: "CORRECT - Possession equivalence: 'to have' matches context showing current possession",
			userRequest: []inference.Expression{
				{
					Expression: "score something",
					Meaning:    "to have something",
					Contexts: []inference.Context{
						{Context: "He scored himself a great deal on the car.", ReferenceDefinition: "to obtain or acquire something", Usage: "scored himself"},
					},
					IsExpressionInput: false,
				},
			},
			assistantAnswer: []inference.AnswerMeaning{
				{
					Expression: "score something",
					Meaning:    "to obtain or acquire something",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: true, Context: "He scored himself a great deal on the car.", Reason: "context shows current possession state - 'to have' correctly describes the result of acquiring something", Quality: 5},
					},
				},
			},
		},
		{
			description: "CORRECT - Knowledge context: user correctly defines what X literally IS",
			userRequest: []inference.Expression{
				{
					Expression: "carpentry",
					Meaning:    "the craft of building with wood",
					Contexts: []inference.Context{
						{Context: "I don't know the first thing about carpentry.", ReferenceDefinition: "the skill or work of making things from wood", Usage: "carpentry"},
					},
					IsExpressionInput: false,
				},
			},
			assistantAnswer: []inference.AnswerMeaning{
				{
					Expression: "carpentry",
					Meaning:    "the skill or work of making things from wood",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: true, Context: "I don't know the first thing about carpentry.", Reason: "user correctly defines what carpentry IS - the context is about speaker's knowledge, not changing the word's meaning", Quality: 4},
					},
				},
			},
		},
		{
			description: "INCORRECT - IS vs USES: user describes something that takes/contains X, but expression IS X itself",
			userRequest: []inference.Expression{
				{
					Expression: "serum",
					Meaning:    "something to take fluids",
					Contexts: []inference.Context{
						{Context: "The doctor administered the serum to the patient.", ReferenceDefinition: "a fluid, especially one used in medical treatment", Usage: "serum"},
					},
					IsExpressionInput: false,
				},
			},
			assistantAnswer: []inference.AnswerMeaning{
				{
					Expression: "serum",
					Meaning:    "a fluid, especially one used in medical treatment",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: false, Context: "The doctor administered the serum to the patient.", Reason: "IS vs USES error: user said 'something to take fluids' (a container/recipient) but serum IS the fluid itself", Quality: 1},
					},
				},
			},
		},
		{
			description: "INCORRECT - PASSIVE vs ACTIVE: user says receiving harm (passive) but expression means resilience (active)",
			userRequest: []inference.Expression{
				{
					Expression: "weather the storm",
					Meaning:    "to get damages from bad weather",
					Contexts: []inference.Context{
						{Context: "The company managed to weather the storm during the recession.", ReferenceDefinition: "to survive a difficult situation or period", Usage: "weather the storm"},
					},
					IsExpressionInput: false,
				},
			},
			assistantAnswer: []inference.AnswerMeaning{
				{
					Expression: "weather the storm",
					Meaning:    "to survive a difficult situation or period",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: false, Context: "The company managed to weather the storm during the recession.", Reason: "PASSIVE vs ACTIVE error: user said 'get damages' (passive victim) but expression means 'survive/endure' (active resilience)", Quality: 1},
					},
				},
			},
		},
		{
			description: "CORRECT - No contexts: still exactly one answer, graded against reference_meaning",
			userRequest: []inference.Expression{
				{
					Expression:       "cold feet",
					Meaning:          "becoming too nervous to do something",
					ReferenceMeaning: "nervousness that makes someone back out of a plan",
				},
			},
			assistantAnswer: []inference.AnswerMeaning{
				{
					Expression: "cold feet",
					Meaning:    "nervousness that makes someone back out of a plan",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: true, Context: "", Reason: "same core concept: nervousness that stops someone acting", Quality: 4},
					},
				},
			},
		},
	}

	// Build messages: system prompt + few-shot examples + actual request
	messages := []Message{
		{
			Role:    RoleSystem,
			Content: systemPrompt,
		},
	}

	// Add few-shot examples
	for _, example := range examples {
		// Marshal user request to JSON
		userJSON, err := json.Marshal(example.userRequest)
		if err != nil {
			return ChatCompletionRequest{}, fmt.Errorf("failed to marshal example user request: %w", err)
		}

		// Marshal assistant answer to JSON
		assistantJSON, err := json.Marshal(example.assistantAnswer)
		if err != nil {
			return ChatCompletionRequest{}, fmt.Errorf("failed to marshal example assistant answer: %w", err)
		}

		messages = append(messages,
			Message{
				Role:    RoleUser,
				Content: string(userJSON),
			},
			Message{
				Role:    RoleAssistant,
				Content: string(assistantJSON),
			},
		)
	}

	// Add actual user request
	// Build user message with all expressions
	userContent := bytes.NewBuffer(nil)
	if err := json.NewEncoder(userContent).Encode(args.Expressions); err != nil {
		return ChatCompletionRequest{}, fmt.Errorf("failed to marshal expressions: %w", err)
	}
	messages = append(messages, Message{
		Role:    RoleUser,
		Content: userContent.String(),
	})

	body := ChatCompletionRequest{
		Model:       client.model,
		Temperature: 0.3,
		Messages:    messages,
	}

	return body, nil
}

// answerMeanings validates multiple expressions, each with multiple contexts
func (client *Client) answerMeanings(
	ctx context.Context,
	args inference.AnswerMeaningsRequest,
) (inference.AnswerMeaningsResponse, error) {
	if len(args.Expressions) == 0 {
		return inference.AnswerMeaningsResponse{}, nil
	}

	requestBody, err := client.getRequestBody(args)
	if err != nil {
		return inference.AnswerMeaningsResponse{}, fmt.Errorf("getRequestBody > %w", err)
	}

	response, err := client.postChat(ctx, requestBody)
	if err != nil {
		return inference.AnswerMeaningsResponse{}, fmt.Errorf("httpClient.Post > %w", err)
	}
	if response.IsError() {
		return inference.AnswerMeaningsResponse{}, providerError(response.StatusCode(), response.String())
	}

	responseBody := response.Result().(*ChatCompletionResponse)
	if responseBody == nil || len(responseBody.Choices) == 0 {
		return inference.AnswerMeaningsResponse{}, fmt.Errorf("empty response body or choices: %s", response.String())
	}

	content := responseBody.Choices[0].Message.Content
	if content == "" {
		return inference.AnswerMeaningsResponse{}, fmt.Errorf("empty response content: %s", response.String())
	}
	slog.Default().Debug("openai response content",
		"request", requestBody,
		"response", responseBody,
	)

	var raw []rawAnswerMeaning
	if err := json.NewDecoder(strings.NewReader(extractJSON(content))).Decode(&raw); err != nil {
		slog.Default().Error("Failed to parse OpenAI response as JSON",
			"request", requestBody,
			"expressionCount", len(args.Expressions),
			"error", err)
		return inference.AnswerMeaningsResponse{}, fmt.Errorf("json.Unmarshal(%s) > %w", content, err)
	}
	decoded, err := normalizeAnswerMeanings(raw)
	if err != nil {
		// Logged with the raw reply so a model that answers in a new shape can
		// be seen and supported, instead of every answer silently counting as
		// wrong.
		slog.Default().Warn("meaning grader reply has no verdict",
			"model", client.model, "error", err, "response", content)
		return inference.AnswerMeaningsResponse{}, fmt.Errorf("meaning grades %q: %w: %w", content, err, inference.ErrMalformedResponse)
	}
	return inference.AnswerMeaningsResponse{Answers: decoded}, nil
}

// rawAnswerMeaning is one graded expression as a model returns it. The prompt
// asks for {"expression", "meaning", "answers": [{"correct", "reason",
// "quality", "context"}, ...]}, but some models put the verdict straight on
// the expression or send "answers" as a single object; normalizeAnswerMeanings
// accepts those shapes.
type rawAnswerMeaning struct {
	Expression string          `json:"expression"`
	Meaning    string          `json:"meaning"`
	Answers    json.RawMessage `json:"answers"`
	rawVerdict
}

// rawVerdict is one verdict; Correct is a pointer so a missing verdict is
// told apart from false.
type rawVerdict struct {
	Correct *bool  `json:"correct"`
	Context string `json:"context"`
	Reason  string `json:"reason"`
	Quality int    `json:"quality"`
}

// normalizeAnswerMeanings turns the model's reply into AnswerMeanings with at
// least one verdict each. An expression with no verdict anywhere — no
// "answers" and no top-level "correct" — is an error: it must never be graded
// as a silent "incorrect".
func normalizeAnswerMeanings(raw []rawAnswerMeaning) ([]inference.AnswerMeaning, error) {
	out := make([]inference.AnswerMeaning, len(raw))
	for i, r := range raw {
		var verdicts []rawVerdict
		if a := bytes.TrimSpace(r.Answers); len(a) > 0 && !bytes.Equal(a, []byte("null")) {
			if a[0] == '{' {
				var one rawVerdict
				if err := json.Unmarshal(a, &one); err != nil {
					return nil, fmt.Errorf("expression %q: answers: %w", r.Expression, err)
				}
				verdicts = []rawVerdict{one}
			} else if err := json.Unmarshal(a, &verdicts); err != nil {
				return nil, fmt.Errorf("expression %q: answers: %w", r.Expression, err)
			}
		}
		if len(verdicts) == 0 && r.Correct != nil {
			verdicts = []rawVerdict{r.rawVerdict}
		}
		if len(verdicts) == 0 {
			return nil, fmt.Errorf("expression %q has no verdict", r.Expression)
		}
		out[i] = inference.AnswerMeaning{Expression: r.Expression, Meaning: r.Meaning}
		for _, v := range verdicts {
			if v.Correct == nil {
				return nil, fmt.Errorf("expression %q has an answer without \"correct\"", r.Expression)
			}
			out[i].AnswersForContext = append(out[i].AnswersForContext, inference.AnswersForContext{
				Correct: *v.Correct, Context: v.Context, Reason: v.Reason, Quality: v.Quality,
			})
		}
	}
	return out, nil
}

// LookupWord looks up a word and returns structured dictionary-style definitions.
func (client *Client) LookupWord(
	ctx context.Context,
	params inference.LookupWordRequest,
) (inference.LookupWordResponse, error) {
	var result inference.LookupWordResponse
	if err := retry.Do(
		func() error {
			response, err := client.lookupWord(ctx, params)
			if err != nil {
				if !isRetryableError(err) {
					return retry.Unrecoverable(err)
				}
				return err
			}
			result = response
			return nil
		},
		retry.Context(ctx),
		retry.Attempts(client.maxRetryAttempts+1),
		retry.DelayType(func(n uint, err error, config *retry.Config) time.Duration {
			return retry.BackOffDelay(n, err, config)
		}),
		retry.LastErrorOnly(true),
	); err != nil {
		return inference.LookupWordResponse{}, err
	}
	return result, nil
}

func (client *Client) lookupWord(
	ctx context.Context,
	params inference.LookupWordRequest,
) (inference.LookupWordResponse, error) {
	contextLine := ""
	if params.Context != "" {
		contextLine = fmt.Sprintf("\nContext: %s", params.Context)
	}
	userMessage := fmt.Sprintf("Word: %s%s", params.Word, contextLine)

	requestBody := ChatCompletionRequest{
		Model:       client.model,
		Temperature: 0.2,
		Messages: []Message{
			{Role: RoleSystem, Content: lookupWordSystemPrompt},
			{Role: RoleUser, Content: userMessage},
		},
	}

	response, err := client.postChat(ctx, requestBody)
	if err != nil {
		return inference.LookupWordResponse{}, fmt.Errorf("httpClient.Post > %w", err)
	}
	if response.IsError() {
		return inference.LookupWordResponse{}, providerError(response.StatusCode(), response.String())
	}

	responseBody := response.Result().(*ChatCompletionResponse)
	if responseBody == nil || len(responseBody.Choices) == 0 {
		return inference.LookupWordResponse{}, fmt.Errorf("empty response body or choices: %s", response.String())
	}

	content := responseBody.Choices[0].Message.Content
	if content == "" {
		return inference.LookupWordResponse{}, fmt.Errorf("empty response content: %s", response.String())
	}

	slog.Default().Debug("lookupWord response", "word", params.Word, "response", content)

	var defs []inference.LookupWordDefinition
	if err := json.NewDecoder(strings.NewReader(extractJSON(content))).Decode(&defs); err != nil {
		return inference.LookupWordResponse{}, fmt.Errorf("json.Unmarshal(%s) > %w", content, err)
	}
	return inference.LookupWordResponse{Definitions: defs}, nil
}

// validateWordFormRules are the classification, spelling, reason and quality
// rules shared by the single-answer (validateWordForm) and batched
// (validateWordFormBatch) reverse-quiz prompts, so the two cannot drift apart.
const validateWordFormRules = `GROUND TRUTH — THE MOST IMPORTANT RULE
- The meaning shown is the learner's stored meaning and is AUTHORITATIVE. Never judge whether the expected word can carry that meaning, and never cite another sense of it.
- The expected expression and every entry of "accepted_forms" are correct answers. An answer that is any of them, or a form of any of them, is "same_word", whatever else the word can mean.
- The context sentence shows how the expression is used. An answer that fills it the way the sentence does is "same_word".

CLASSIFICATION RULES:

1. "same_word" - The user's answer IS the expected word/expression (or one of "accepted_forms"), just in a different form:
   - Different tense: "ran" for "run", "swimming" for "swim"
   - Different number: "boxes" for "box", "children" for "child"
   - Different case: "Hello" for "hello"
   - With/without articles: "a book" for "book", missing "a" or "the" within expressions
   - Spelling variants: "colour" for "color"
   - Placeholders: filling "one's" / "someone's" / "someone" / "oneself" with any pronoun or possessive, combined with any tense, is ALWAYS "same_word", NEVER "synonym": "lost his way" for "lose one's way", "broke my promise" for "break one's promise"
   - Optional parenthetical parts omitted: if expected has "(word)" meaning optional, omitting it is OK
   - Minor word omissions: missing small words (articles, prepositions) that don't change the core meaning
   - Preposition variants in fixed expressions: "in" vs "on" when the core phrase is identical
   - KEY: If the user's answer contains the essential words of the expected expression, classify as "same_word"

2. "synonym" - A different word or expression with the same or very similar meaning:
   - Single words: "joyful" when expected "happy", "big" when expected "large"
   - Multi-word expressions: a different idiom/phrase with similar meaning (e.g., "give up" when expected "throw in the towel")
   - The user clearly knows the meaning but produced a different word/expression
   - Classify as "synonym" so the user gets a chance to retry with the specific expected word

3. "wrong" - The user's answer is incorrect:
   - Wrong definition entirely
   - Antonym (opposite meaning)
   - Unrelated word or expression
   - A misspelled single word (see SPELLING)
   - Gibberish or empty

SPELLING:
- Single word: a misspelling is "wrong", and the reason says it is a spelling mistake. Spelling variants such as "colour"/"color" stay "same_word".
- Multi-word expression (idiom, phrasal verb, fixed phrase): ignore spelling mistakes. If the words are recognisably the expression's words, it is "same_word".

NOTE ON MULTI-WORD EXPRESSIONS:
- Minor omissions (missing articles like "a"/"the", optional words) within the SAME expression should be classified as "same_word"; spelling mistakes follow SPELLING above
- A completely different expression with similar meaning should be classified as "synonym", NOT "wrong"

REASON:
- One short sentence written to the learner as "you".
- Do not start with or restate the verdict ("Incorrect", "Correct", "User's answer is...").
- Never define the expected word or give its meaning; the app already shows the stored meaning.
- For "wrong", say what differs (e.g. "You changed the preposition.", "Check the spelling.", "That's a different word with a related meaning.").
- For "synonym", say it is close but not the expression being asked for.

QUALITY ASSESSMENT:
Also assess response speed quality (1-5) based on response time and expression complexity:
- If wrong: quality = 1
- If correct (same_word or synonym), evaluate response time relative to expression complexity:
  - Fast (quick recall for this expression's length/complexity): quality = 5
  - Normal (reasonable time for this expression): quality = 4
  - Slow (took long relative to expression complexity): quality = 3
- Consider that longer/more complex expressions (idioms, phrasal verbs) naturally take more time than single words.`

// ValidateWordForm validates if the user's answer matches the expected word
func (client *Client) ValidateWordForm(
	ctx context.Context,
	params inference.ValidateWordFormRequest,
) (inference.ValidateWordFormResponse, error) {
	var result inference.ValidateWordFormResponse
	if err := retry.Do(
		func() error {
			response, err := client.validateWordForm(ctx, params)
			if err != nil {
				if !isRetryableError(err) {
					return retry.Unrecoverable(err)
				}
				return err
			}
			result = response
			return nil
		},
		retry.Context(ctx),
		retry.Attempts(client.maxRetryAttempts+1),
		retry.DelayType(func(n uint, err error, config *retry.Config) time.Duration {
			return retry.BackOffDelay(n, err, config)
		}),
		retry.LastErrorOnly(true),
	); err != nil {
		return inference.ValidateWordFormResponse{}, err
	}
	return result, nil
}

func (client *Client) validateWordForm(
	ctx context.Context,
	params inference.ValidateWordFormRequest,
) (inference.ValidateWordFormResponse, error) {
	systemPrompt := `You are a vocabulary quiz validator for a reverse quiz (meaning → word production).

The user was shown a MEANING and asked to produce a SPECIFIC word/expression.
You must classify their answer into one of three categories.

` + validateWordFormRules + `

OUTPUT FORMAT (JSON only):
{
  "classification": "same_word" | "synonym" | "wrong",
  "reason": "<one short sentence to the learner, see REASON>",
  "quality": <1-5>
}

Do NOT include any text outside the JSON.`

	contextInfo := ""
	if params.Context != "" {
		contextInfo = fmt.Sprintf("\nContext sentence: %s", params.Context)
	}

	responseTimeInfo := ""
	if params.ResponseTimeMs > 0 {
		responseTimeInfo = fmt.Sprintf("\nResponse time: %dms", params.ResponseTimeMs)
	}

	acceptedInfo := ""
	if len(params.AcceptedForms) > 0 {
		acceptedInfo = fmt.Sprintf("\nAlso accepted (forms used on this card): %s", strings.Join(params.AcceptedForms, "; "))
	}

	userMessage := fmt.Sprintf(`Expected word: %s%s
Meaning shown: %s%s%s
User's answer: %s

Classify this answer.`, params.Expected, acceptedInfo, params.Meaning, contextInfo, responseTimeInfo, params.UserAnswer)

	requestBody := ChatCompletionRequest{
		Model:       client.model,
		Temperature: 0.1,
		Messages: []Message{
			{Role: RoleSystem, Content: systemPrompt},
			{Role: RoleUser, Content: userMessage},
		},
	}

	response, err := client.postChat(ctx, requestBody)
	if err != nil {
		return inference.ValidateWordFormResponse{}, fmt.Errorf("httpClient.Post > %w", err)
	}
	if response.IsError() {
		return inference.ValidateWordFormResponse{}, providerError(response.StatusCode(), response.String())
	}

	responseBody := response.Result().(*ChatCompletionResponse)
	if responseBody == nil || len(responseBody.Choices) == 0 {
		return inference.ValidateWordFormResponse{}, fmt.Errorf("empty response body or choices: %s", response.String())
	}

	content := responseBody.Choices[0].Message.Content
	if content == "" {
		return inference.ValidateWordFormResponse{}, fmt.Errorf("empty response content: %s", response.String())
	}

	slog.Default().Debug("validateWordForm response",
		"request", requestBody,
		"response", content,
	)

	var decoded inference.ValidateWordFormResponse
	if err := json.NewDecoder(strings.NewReader(extractJSON(content))).Decode(&decoded); err != nil {
		return inference.ValidateWordFormResponse{}, fmt.Errorf("json.Unmarshal(%s) > %w", content, err)
	}

	return decoded, nil
}

// ValidateWordFormBatch classifies several reverse-quiz answers with ONE model
// request instead of one call per answer. It reuses the exact classification
// rules of the single-answer path, and instructs the model to return a JSON
// ARRAY with one result per input item, each echoing that item's "index". The
// caller maps results back by Index (NOT by position), so a model that reorders
// the array still grades every answer against its own word. This is the fix for
// the batch-submit 429 burst: a 10-answer submit now makes one request, not ten.
func (client *Client) ValidateWordFormBatch(
	ctx context.Context,
	params []inference.ValidateWordFormRequest,
) ([]inference.ValidateWordFormResponse, error) {
	if len(params) == 0 {
		return nil, nil
	}
	// Only the HTTP request is retried (transport errors: network / 5xx / 429).
	// Parsing and the length check run AFTER retry so a malformed / wrong-length
	// batch is reported as inference.ErrMalformedResponse directly — not buried
	// inside the retry library's error wrapper, which does not preserve
	// errors.Is — so the caller can reliably fall back to per-item grading.
	// Re-asking the same big prompt would not fix a bad shape anyway; the smaller
	// per-item prompts are the proven path.
	var content string
	if err := retry.Do(
		func() error {
			c, err := client.validateWordFormBatch(ctx, params)
			if err != nil {
				if !isRetryableError(err) {
					return retry.Unrecoverable(err)
				}
				return err
			}
			content = c
			return nil
		},
		retry.Context(ctx),
		retry.Attempts(client.maxRetryAttempts+1),
		retry.DelayType(func(n uint, err error, config *retry.Config) time.Duration {
			return retry.BackOffDelay(n, err, config)
		}),
	); err != nil {
		return nil, err
	}

	var decoded []inference.ValidateWordFormResponse
	if err := json.NewDecoder(strings.NewReader(extractJSON(content))).Decode(&decoded); err != nil {
		return nil, fmt.Errorf("parse batch response %q: %w", content, inference.ErrMalformedResponse)
	}
	if len(decoded) != len(params) {
		return nil, fmt.Errorf("batch response length %d != request %d: %w", len(decoded), len(params), inference.ErrMalformedResponse)
	}
	return decoded, nil
}

// validateWordFormBatchItem is one entry in the JSON array sent to the model.
// It mirrors ValidateWordFormRequest but carries an explicit index so the model
// is anchored to return results in the same order.
type validateWordFormBatchItem struct {
	Index          int      `json:"index"`
	Expected       string   `json:"expected"`
	AcceptedForms  []string `json:"accepted_forms,omitempty"`
	Meaning        string   `json:"meaning"`
	Context        string   `json:"context,omitempty"`
	ResponseTimeMs int64    `json:"response_time_ms,omitempty"`
	UserAnswer     string   `json:"user_answer"`
}

// validateWordFormBatch issues the single batched grading request and returns
// the raw model content. Parsing and the length check are done by the caller
// (ValidateWordFormBatch) so they are not retried.
func (client *Client) validateWordFormBatch(
	ctx context.Context,
	params []inference.ValidateWordFormRequest,
) (string, error) {
	systemPrompt := `You are a vocabulary quiz validator for a reverse quiz (meaning → word production).

You will receive a JSON ARRAY of items. Each item has an "index", the "expected"
word/expression, optional "accepted_forms", the "meaning" shown to the user, an
optional "context", an optional "response_time_ms", and the "user_answer". For
EACH item, classify the user's answer into one of three categories.

` + validateWordFormRules + `

OUTPUT FORMAT (JSON only): a JSON ARRAY with exactly one object per input item.
Each object MUST echo the SAME "index" as the input item it grades, so results
can be matched back even if the array order changes:
[
  {"index": <the item's index>, "classification": "same_word" | "synonym" | "wrong", "reason": "<one short sentence to the learner, see REASON>", "quality": <1-5>}
]

Return exactly one object per input item, each with the correct "index" (every
input "index" appears exactly once). Do NOT include any text outside the JSON array.`

	items := make([]validateWordFormBatchItem, len(params))
	for i, p := range params {
		items[i] = validateWordFormBatchItem{
			Index:          i,
			Expected:       p.Expected,
			AcceptedForms:  p.AcceptedForms,
			Meaning:        p.Meaning,
			Context:        p.Context,
			ResponseTimeMs: p.ResponseTimeMs,
			UserAnswer:     p.UserAnswer,
		}
	}
	userJSON, err := json.Marshal(items)
	if err != nil {
		return "", fmt.Errorf("marshal batch items: %w", err)
	}

	requestBody := ChatCompletionRequest{
		Model:       client.model,
		Temperature: 0.1,
		Messages: []Message{
			{Role: RoleSystem, Content: systemPrompt},
			{Role: RoleUser, Content: string(userJSON)},
		},
	}

	response, err := client.postChat(ctx, requestBody)
	if err != nil {
		return "", fmt.Errorf("httpClient.Post > %w", err)
	}
	if response.IsError() {
		return "", fmt.Errorf("response error %d: %s", response.StatusCode(), response.String())
	}

	responseBody := response.Result().(*ChatCompletionResponse)
	if responseBody == nil || len(responseBody.Choices) == 0 {
		return "", fmt.Errorf("empty response body or choices: %s", response.String())
	}

	content := responseBody.Choices[0].Message.Content
	if content == "" {
		return "", fmt.Errorf("empty response content: %s", response.String())
	}

	slog.Default().Debug("validateWordFormBatch response",
		"count", len(params),
		"response", content,
	)
	return content, nil
}

func (client *Client) GradeCorrection(
	ctx context.Context,
	params inference.GradeCorrectionRequest,
) (inference.GradeCorrectionResponse, error) {
	var result inference.GradeCorrectionResponse
	if err := retry.Do(
		func() error {
			response, err := client.gradeCorrection(ctx, params)
			if err != nil {
				if !isRetryableError(err) {
					return retry.Unrecoverable(err)
				}
				return err
			}
			result = response
			return nil
		},
		retry.Context(ctx),
		retry.Attempts(client.maxRetryAttempts+1),
		retry.DelayType(func(n uint, err error, config *retry.Config) time.Duration {
			return retry.BackOffDelay(n, err, config)
		}),
		retry.LastErrorOnly(true),
	); err != nil {
		return inference.GradeCorrectionResponse{}, err
	}
	return result, nil
}

func (client *Client) gradeCorrection(
	ctx context.Context,
	params inference.GradeCorrectionRequest,
) (inference.GradeCorrectionResponse, error) {
	systemPrompt := `You are a grammar quiz grader.

The user was shown a sentence containing a grammar mistake and asked to correct it.
Their answer may be just the corrected phrase or the whole rewritten sentence.

GRADING RULES:
- Mark "correct": true when the user's answer fixes the specific mistake, i.e. it no
  longer contains the error and applies the same correction as the reference (or an
  equally valid alternative). Ignore differences in casing, surrounding words, and
  trailing punctuation. Accept the corrected phrase alone or inside a full sentence.
- Mark "correct": false when the answer still contains the original mistake, introduces
  a new grammatical error, or does not address the mistake.
- Do NOT require an exact string match with the reference correction; accept any answer
  that is grammatically correct and resolves the same mistake.

QUALITY ASSESSMENT (1-5):
- If incorrect: quality = 1
- If correct, judge response time: fast = 5, normal = 4, slow = 3.

REASON:
- When incorrect, write ONE short sentence addressed to the learner ("you") that
  names exactly what in THEIR answer is still wrong and how to fix it — cite the
  specific words. Do NOT merely restate the reference correction. If their answer
  fixed part of the mistake, say what's still left. Focus on grammar; don't fault
  a proper-noun spelling unless that is the whole point.
  Example: "You still wrote 'goed'; the past tense of 'go' is 'went'."
- When correct, a brief confirmation.

OUTPUT FORMAT (JSON only):
{
  "correct": true | false,
  "reason": "<brief explanation>",
  "quality": <1-5>
}

Do NOT include any text outside the JSON.`

	noteInfo := ""
	if params.Note != "" {
		noteInfo = fmt.Sprintf("\nGrammar note: %s", params.Note)
	}
	responseTimeInfo := ""
	if params.ResponseTimeMs > 0 {
		responseTimeInfo = fmt.Sprintf("\nResponse time: %dms", params.ResponseTimeMs)
	}

	userMessage := fmt.Sprintf(`Sentence: %s
Incorrect part: %s
Reference correction: %s%s%s
User's answer: %s

Grade this correction.`, params.Sentence, params.Incorrect, params.Correct, noteInfo, responseTimeInfo, params.UserAnswer)

	requestBody := ChatCompletionRequest{
		Model:       client.model,
		Temperature: 0.1,
		Messages: []Message{
			{Role: RoleSystem, Content: systemPrompt},
			{Role: RoleUser, Content: userMessage},
		},
	}

	response, err := client.postChat(ctx, requestBody)
	if err != nil {
		return inference.GradeCorrectionResponse{}, fmt.Errorf("httpClient.Post > %w", err)
	}
	if response.IsError() {
		return inference.GradeCorrectionResponse{}, providerError(response.StatusCode(), response.String())
	}

	responseBody := response.Result().(*ChatCompletionResponse)
	if responseBody == nil || len(responseBody.Choices) == 0 {
		return inference.GradeCorrectionResponse{}, fmt.Errorf("empty response body or choices: %s", response.String())
	}

	content := responseBody.Choices[0].Message.Content
	if content == "" {
		return inference.GradeCorrectionResponse{}, fmt.Errorf("empty response content: %s", response.String())
	}

	slog.Default().Debug("gradeCorrection response",
		"request", requestBody,
		"response", content,
	)

	var decoded inference.GradeCorrectionResponse
	if err := json.NewDecoder(strings.NewReader(extractJSON(content))).Decode(&decoded); err != nil {
		return inference.GradeCorrectionResponse{}, fmt.Errorf("json.Unmarshal(%s) > %w", content, err)
	}

	return decoded, nil
}

// GradeSentences grades a batch of Word → Sentence answers with ONE model
// request. Like ValidateWordFormBatch, only the HTTP request is retried;
// parsing and the index check run after it, so a malformed batch is reported
// as inference.ErrMalformedResponse. The results come back in input order:
// each one is placed by the index the model echoed, and every input index must
// appear exactly once.
func (client *Client) GradeSentences(
	ctx context.Context,
	params []inference.GradeSentenceRequest,
) ([]inference.GradeSentenceResponse, error) {
	if len(params) == 0 {
		return nil, nil
	}
	var content string
	if err := retry.Do(
		func() error {
			c, err := client.gradeSentences(ctx, params)
			if err != nil {
				if !isRetryableError(err) {
					return retry.Unrecoverable(err)
				}
				return err
			}
			content = c
			return nil
		},
		retry.Context(ctx),
		retry.Attempts(client.maxRetryAttempts+1),
		retry.DelayType(func(n uint, err error, config *retry.Config) time.Duration {
			return retry.BackOffDelay(n, err, config)
		}),
		retry.LastErrorOnly(true),
	); err != nil {
		return nil, err
	}

	var decoded []inference.GradeSentenceResponse
	if err := json.NewDecoder(strings.NewReader(extractJSON(content))).Decode(&decoded); err != nil {
		return nil, fmt.Errorf("parse sentence grades %q: %w", content, inference.ErrMalformedResponse)
	}
	return orderSentenceGrades(decoded, len(params))
}

// orderSentenceGrades returns decoded in input order (by each result's Index),
// or ErrMalformedResponse when the indices don't cover 0..n-1 exactly once.
func orderSentenceGrades(decoded []inference.GradeSentenceResponse, n int) ([]inference.GradeSentenceResponse, error) {
	if len(decoded) != n {
		return nil, fmt.Errorf("sentence grades length %d != request %d: %w", len(decoded), n, inference.ErrMalformedResponse)
	}
	ordered := make([]inference.GradeSentenceResponse, n)
	seen := make([]bool, n)
	for _, d := range decoded {
		if d.Index < 0 || d.Index >= n || seen[d.Index] {
			return nil, fmt.Errorf("sentence grade index %d is out of range or repeated for %d items: %w", d.Index, n, inference.ErrMalformedResponse)
		}
		seen[d.Index] = true
		ordered[d.Index] = d
	}
	return ordered, nil
}

// gradeSentenceItem is one entry of the JSON array sent to the model.
type gradeSentenceItem struct {
	Index          int    `json:"index"`
	Word           string `json:"word"`
	Meaning        string `json:"meaning"`
	ResponseTimeMs int64  `json:"response_time_ms,omitempty"`
	Sentence       string `json:"sentence"`
}

// gradeSentencesSystemPrompt grades the Word → Sentence quiz. The model decides
// the usage verdict, after writing its analysis; grammar and wording slips are
// corrected and explained but never fail the answer.
const gradeSentencesSystemPrompt = `You grade a vocabulary quiz in which the learner writes their own English sentence using a word.

You will receive a JSON ARRAY of items. Each item has an "index", the "word"
(a word or an expression such as an idiom or a phrasal verb), the "meaning" the
learner studied in their notebook, an optional "response_time_ms", and the
learner's "sentence". The learner saw only the word, not its meaning. Grade
EACH item on its own.

The question you answer for every item: does this sentence show that the
learner knows what the expression means and when to use it? You decide.

GROUND TRUTH
- The "meaning" is the sense the learner must use. Treat it as correct and
  authoritative. Never substitute another sense of the word.

STEP 1 — "analysis" (write this FIRST, before the verdict). In two or three
short sentences, note:
- what situation the sentence describes, and whether the expression is used
  as part of that situation;
- which sense the expression has in the sentence, compared with "meaning";
- any difference between the sentence's wording and the expression, and
  whether that difference changes what the expression means or is only a
  wording slip (article, preposition, singular / plural, tense, a filled
  placeholder).

STEP 2 — "correct": your verdict, following from the analysis.
Correct (true) when the sentence uses the expression in the studied sense, in a
situation where it fits. These are all still CORRECT:
- inflected forms: tense, person, number ("broke the ice" for "break the ice");
- filled placeholders: "someone", "something", "one's", "oneself" replaced by
  real people or things, with the agreement that follows ("lost his temper"
  for "lose one's temper"; "their eyes were bigger than their stomachs" for
  "one's eyes are bigger than one's stomach" — plural because "their" is);
- wording slips inside the expression that keep it recognizable and keep its
  meaning: a missing, extra or wrong article ("keep eye on the kids", "broke
  the ice" written "broke an ice"), a wrong preposition or particle that
  doesn't turn it into a different expression ("I look forward for the trip",
  "we got rid from the old sofa");
- grammar or spelling mistakes anywhere else in the sentence.
Incorrect (false) only when:
- the sentence talks ABOUT the expression as words instead of using it: it
  quotes it, names it ("the word", "the phrase", "the idiom", "the
  expression"), or explains what it means ("I learned the word X today", "X is
  a useful idiom", "X means to ..."). A sentence that describes a situation
  with the expression in it is NEVER this, however short or simple it is;
- it uses a DIFFERENT sense than "meaning" (e.g. a homograph), or a situation
  where the studied sense doesn't fit;
- the wording is changed so much that it is no longer the expression, or it
  becomes a different expression ("gave in" written for "give up" = stop
  trying);
- it is empty, unfinished, or doesn't contain the expression at all.

WORKED EXAMPLES (word — sentence → verdict)
- "look forward to" (to be excited about something coming) — "I look forward
  for the trip next week" → correct; corrected_sentence "I look forward to the
  trip next week."; grammar_note explains "for" → "to".
- "one's eyes are bigger than one's stomach" (to take more food than one can
  eat) — "Their eyes were bigger than their stomachs at the buffet" → correct;
  nothing to correct. Never change it back to "one's".
- "break the ice" (to make people feel relaxed) — "Break the ice is a useful
  idiom" → incorrect: it talks about the idiom instead of using it.
- "break the ice" (to make people feel relaxed) — "The ship had to break the
  ice to reach the port" → incorrect: the literal sense, not the studied one.

REASON ("reason"): ONE short sentence to the learner ("you") about the usage
only, consistent with the analysis. When correct, briefly confirm how the
sentence uses the expression (wording slips are explained in "grammar_note",
not here). When incorrect, say what is wrong with the usage and how to use it
in its studied sense.

GRAMMAR CORRECTIONS — never affect "correct".
- "corrected_sentence": the learner's sentence with grammar, spelling,
  punctuation and wording slips (including inside the expression) fixed with
  the fewest changes. Keep the learner's wording, meaning and situation. Keep
  filled placeholders as the learner filled them ("their heads", "his
  temper"); NEVER write "one's", "someone", "something" or "oneself" back into
  the sentence. When nothing needs fixing, return the sentence exactly as
  written.
- "grammar_note": one or two short sentences to the learner explaining each
  correction (cite the words). Empty string when there are no corrections.

QUALITY (1-5): if incorrect, 1. If correct, judge the response time: fast = 5,
normal = 4, slow = 3.

OUTPUT FORMAT (JSON only): a JSON ARRAY with exactly one object per input item,
with the keys in this order ("analysis" before "correct"). Each object MUST
echo the SAME "index" as the input item it grades:
[
  {"index": <the item's index>, "analysis": "<step 1>", "correct": true | false, "reason": "<usage reason>", "corrected_sentence": "<sentence>", "grammar_note": "<note or empty>", "quality": <1-5>}
]

Return exactly one object per input item (every input "index" appears exactly
once). Do NOT include any text outside the JSON array.`

// gradeSentences issues the batched grading request and returns the raw model
// content; GradeSentences parses it.
func (client *Client) gradeSentences(
	ctx context.Context,
	params []inference.GradeSentenceRequest,
) (string, error) {
	items := make([]gradeSentenceItem, len(params))
	for i, p := range params {
		items[i] = gradeSentenceItem{
			Index:          i,
			Word:           p.Word,
			Meaning:        p.Meaning,
			ResponseTimeMs: p.ResponseTimeMs,
			Sentence:       p.Sentence,
		}
	}
	userJSON, err := json.Marshal(items)
	if err != nil {
		return "", fmt.Errorf("marshal sentence items: %w", err)
	}

	requestBody := ChatCompletionRequest{
		Model:       client.model,
		Temperature: 0.1,
		Messages: []Message{
			{Role: RoleSystem, Content: gradeSentencesSystemPrompt},
			{Role: RoleUser, Content: string(userJSON)},
		},
	}

	response, err := client.postChat(ctx, requestBody)
	if err != nil {
		return "", fmt.Errorf("httpClient.Post > %w", err)
	}
	if response.IsError() {
		return "", providerError(response.StatusCode(), response.String())
	}

	responseBody := response.Result().(*ChatCompletionResponse)
	if responseBody == nil || len(responseBody.Choices) == 0 {
		return "", fmt.Errorf("empty response body or choices: %s", response.String())
	}
	content := responseBody.Choices[0].Message.Content
	if content == "" {
		return "", fmt.Errorf("empty response content: %s", response.String())
	}

	slog.Default().Debug("gradeSentences response",
		"count", len(params),
		"response", content,
	)
	return content, nil
}
