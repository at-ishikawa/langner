package notebook

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/at-ishikawa/langner/internal/dictionary/rapidapi"
	"gopkg.in/yaml.v3"
)

type Source string

const (
	SourceTVShow Source = "TV Show"
)

type Notebook struct {
	Series     string `yaml:"series,omitempty"`
	YouTubeURL string `yaml:"youtube_url,omitempty"`

	Source  Source    `yaml:"source,omitempty"`
	Season  int       `yaml:"season,omitempty"`
	Episode int       `yaml:"episode,omitempty"`
	Notes   []Note    `yaml:"notes,omitempty"`
	Date    time.Time `yaml:"date,omitempty"`
}

type LearnedStatus string

const (
	LearnedStatusLearning        LearnedStatus = ""
	LearnedStatusMisunderstood   LearnedStatus = "misunderstood"
	LearnedStatusUnderstood      LearnedStatus = "understood"
	LearnedStatusCanBeUsed       LearnedStatus = "usable"
	learnedStatusIntuitivelyUsed LearnedStatus = "intuitive"
)

type ExpressionLevel string

const (
	ExpressionLevelNew      ExpressionLevel = ""
	ExpressionLevelUnusable ExpressionLevel = "unusable"
)

type Note struct {
	notebookDate time.Time `yaml:"-"`

	// ID is the stable, globally-unique identity of this source vocabulary
	// entry (a readable slug, e.g. "bank-river"). It is the canonical key
	// for the word's learning-log identity; empty on legacy pre-migration
	// entries, which resolve by expression instead.
	ID         string `yaml:"id,omitempty"`
	Expression string `yaml:"expression,omitempty"`
	Definition string `yaml:"definition,omitempty"`

	// Either of them is required.
	Level    ExpressionLevel `yaml:"level,omitempty"`
	Meaning  string          `yaml:"meaning,omitempty"`
	Examples Examples        `yaml:"examples,omitempty"`
	Images   []string        `yaml:"images,omitempty"`

	Origin        string   `yaml:"origin,omitempty"`
	Synonyms      []string `yaml:"synonyms,omitempty"`
	Antonyms      []string `yaml:"antonyms,omitempty"`
	PartOfSpeech  string   `yaml:"part_of_speech,omitempty"`
	Pronunciation string   `yaml:"pronunciation,omitempty"`
	Memo          string   `yaml:"memo,omitempty"`
	Note          string   `yaml:"note,omitempty"`

	// Deprecated: Use References
	Reference string `yaml:"reference,omitempty"`

	OriginParts []OriginPartRef `yaml:"origin_parts,omitempty"`
	Statements  []Phrase        `yaml:"statements,omitempty"`

	YouTubeTimeSeconds int         `yaml:"youtube_time_seconds,omitempty"`
	References         []Reference `yaml:"references,omitempty"`
	Links              []string    `yaml:"links,omitempty"` // what's this?

	// Sources names where a field's text came from: field name (meaning,
	// origin, …; see NoteSourceFields) → "<source-id>" or "<source-id>:<ref>",
	// a source declared in the family's index.yml (see Reader.Sources). A field
	// without an entry is the author's own writing. Display only.
	Sources map[string]string `yaml:"sources,omitempty"`

	// the index of a dictionary result + 1
	DictionaryNumber int `yaml:"dictionary_number,omitempty"`

	// Deprecated: This was moved to LearningHistory
	LearnedLogs []LearningRecord `yaml:"learned_logs,omitempty"`
	// ReverseLogs is hydrated by FilterStoryNotebooks from the learning
	// history's ReverseLogs track. Not serialised to YAML.
	ReverseLogs []LearningRecord `yaml:"-"`
	NotUsed     bool             `yaml:"not_used,omitempty"`

	// only for template rendering
	YoutubeURL string `yaml:",omitempty"`
}

// Example is a single usage sentence for a note. In YAML it accepts EITHER a
// plain scalar string (the sentence, unchanged legacy form) OR a mapping
// {text, highlight, source}. Highlight names the exact surface word/phrase to
// bold in standard quizzes and mask in reverse quizzes — required for
// irregular inflections the lemma can't derive (e.g. lemma "go", highlight
// "went"). Source names where the sentence came from ("<source-id>" or
// "<source-id>:<ref>"); empty means the author wrote it.
type Example struct {
	Text      string `yaml:"text,omitempty"`
	Highlight string `yaml:"highlight,omitempty"`
	Source    string `yaml:"source,omitempty"`
}

// UnmarshalYAML accepts a scalar string or a {text, highlight} mapping so
// existing plain-string examples keep parsing with no migration.
func (e *Example) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		return node.Decode(&e.Text)
	}
	// rawExample avoids infinite recursion into this UnmarshalYAML.
	type rawExample Example
	var raw rawExample
	if err := node.Decode(&raw); err != nil {
		return err
	}
	*e = Example(raw)
	return nil
}

// MarshalYAML round-trips an example with neither a highlight nor a source
// back to a plain scalar so unchanged files stay byte-stable; the others
// serialize as a {text, highlight, source} mapping.
func (e Example) MarshalYAML() (interface{}, error) {
	if e.Highlight == "" && e.Source == "" {
		return e.Text, nil
	}
	type rawExample Example
	return rawExample(e), nil
}

// Examples is a list of usage sentences supporting the mixed scalar/mapping
// YAML form via Example's (Un)MarshalYAML.
type Examples []Example

// Texts returns the plain sentence of each example, for surfaces that only
// need the text (PDF/markdown export, the notebook API, analytics).
func (exs Examples) Texts() []string {
	if len(exs) == 0 {
		return nil
	}
	out := make([]string, len(exs))
	for i, ex := range exs {
		out[i] = ex.Text
	}
	return out
}

// ExamplesFromStrings builds an Examples list from plain sentence strings with
// no highlight, used when importing examples from a dictionary or record.
func ExamplesFromStrings(texts []string) Examples {
	if len(texts) == 0 {
		return nil
	}
	out := make(Examples, len(texts))
	for i, t := range texts {
		out[i] = Example{Text: t}
	}
	return out
}

// Date represents a timestamp for YAML serialization
// Stored as RFC3339 format to preserve timezone information
type Date struct {
	time.Time
}

func (d Date) MarshalYAML() (interface{}, error) {
	return d.Format(time.RFC3339), nil
}

// UnmarshalYAML implements the yaml.Unmarshaler interface
func (d *Date) UnmarshalYAML(value *yaml.Node) error {
	// First try the new YYYY-MM-DD format
	t, err := time.Parse("2006-01-02", value.Value)
	if err == nil {
		d.Time = t
		return nil
	}

	// If that fails, try the old RFC3339 timestamp format
	t, err = time.Parse(time.RFC3339, value.Value)
	if err == nil {
		d.Time = t
		return nil
	}

	// If that fails, try RFC3339Nano format (with nanoseconds)
	t, err = time.Parse(time.RFC3339Nano, value.Value)
	if err == nil {
		d.Time = t
		return nil
	}

	// If all formats fail, return the original error
	return fmt.Errorf("unable to parse date '%s': expected YYYY-MM-DD, RFC3339, or RFC3339Nano format", value.Value)
}

// NewDate creates a new Date from the current time or a provided time
func NewDate(t ...time.Time) Date {
	if len(t) > 0 {
		return Date{Time: t[0]}
	}
	return Date{Time: time.Now()}
}

func (note Note) getLearnScore() int {
	score := 0
	for _, learnedLog := range note.LearnedLogs {
		switch learnedLog.Status {
		case LearnedStatusLearning:
		case LearnedStatusMisunderstood:
			// Misunderstood has negative impact on score
			score -= 5
		case LearnedStatusUnderstood:
			score += 10
		case LearnedStatusCanBeUsed:
			score += 1_000
		case learnedStatusIntuitivelyUsed:
			score += 100_000
		}
	}

	current := time.Now()
	days := current.Sub(note.lastLearnedAt()).Hours() / 24
	notebookDays := current.Sub(note.notebookDate).Hours() / 24

	// prioritize
	// 1. a word which is old words
	// 1. a word which is learned very before
	return score - int(days) - int(notebookDays)
}

func (note Note) lastLearnedAt() time.Time {
	if len(note.LearnedLogs) == 0 {
		return time.Time{}
	}
	return note.LearnedLogs[0].LearnedAt.Time
}

func (note *Note) SetDetails(dictionaryMap map[string]rapidapi.Response, youTubeURL string) error {
	def := note.Definition
	if def == "" {
		def = note.Expression
	}

	word, ok := dictionaryMap[def]
	if ok && note.DictionaryNumber > 0 {
		if note.DictionaryNumber > len(word.Results) {
			return fmt.Errorf("dictionary number %d is out of range for word: %+v", note.DictionaryNumber, note)
		}

		// copy definition from a dictionary
		definition := word.Results[note.DictionaryNumber-1]

		note.PartOfSpeech = definition.PartOfSpeech
		note.Pronunciation = word.Pronunciation.All
		note.Meaning = definition.Definition
		note.Synonyms = definition.Synonyms
		if len(note.Examples) == 0 {
			note.Examples = ExamplesFromStrings(definition.Examples)
		}
		if note.YouTubeTimeSeconds > 0 {
			note.YoutubeURL = fmt.Sprintf("%s?t=%d", youTubeURL, note.YouTubeTimeSeconds)
		}
	} else if len(note.Statements) == 0 {
		if note.Level == ExpressionLevelNew && note.Meaning == "" && len(note.Images) == 0 && len(note.Synonyms) == 0 {
			return fmt.Errorf("there is no meaning, images, nor statements for word: %+v", note)
		}
	}
	return nil
}

type Reference struct {
	URL         string `yaml:"url,omitempty"`
	Description string `yaml:"description,omitempty"`
}

// OriginPartRef references an etymology origin by origin name and language.
// Sense optionally disambiguates among same-session multi-sense origins
// (e.g. pinning osteopath's `pathos` reference to the "disease" sense rather
// than the "feeling" sense). FromForm optionally pins this reference to a
// specific inflectional form declared on the referenced origin (e.g., the
// supine `missum` of `mittere`). The validator emits a warning if either
// field doesn't resolve on the referenced origin in the same session.
type OriginPartRef struct {
	Origin   string `yaml:"origin"`
	Language string `yaml:"language,omitempty"`
	Sense    string `yaml:"sense,omitempty"`
	FromForm string `yaml:"from_form,omitempty"`
}

type Phrase struct {
	Actor   string `yaml:"actor,omitempty"`
	Remarks string `yaml:"remarks"`
}

func (note *Note) needsToLearn() bool {
	if len(note.LearnedLogs) == 0 {
		return true
	}
	sort.Slice(note.LearnedLogs, func(i, j int) bool {
		return note.LearnedLogs[i].LearnedAt.After(note.LearnedLogs[j].LearnedAt.Time)
	})
	lastLearnedResult := note.LearnedLogs[0]

	// Always include misunderstood expressions for review
	if lastLearnedResult.Status == LearnedStatusMisunderstood {
		return true
	}

	// Use stored interval if available, otherwise use legacy calculation
	threshold := lastLearnedResult.IntervalDays
	if threshold == 0 {
		threshold = note.getNextLearningThresholdDays()
	}
	now := time.Now()
	return now.After(lastLearnedResult.LearnedAt.Add(time.Duration(threshold) * time.Hour * 24))
}

// needsToLearnInNotebook returns true if the note should be shown in notebook
// output / PDF. A word is "known" once EITHER direction has a recent correct
// answer within its SR interval — once you can produce it in standard OR
// reverse, the PDF doesn't need to keep listing it until the interval
// elapses. Previously only LearnedLogs counted as evidence of knowledge,
// so words learned exclusively in reverse mode reappeared every export.
func (note *Note) needsToLearnInNotebook() bool {
	fallback := note.getNextLearningThresholdDays()
	if hasRecentCorrectLog(note.LearnedLogs, fallback) {
		return false
	}
	if hasRecentCorrectLog(note.ReverseLogs, fallback) {
		return false
	}
	return true
}

// hasRecentCorrectLog reports whether the most recent log in `logs` is a
// non-misunderstood answer that is still within its SR interval. Used by
// the PDF/markdown export filter to decide whether a word has been
// "recently learned" in a given direction.
func hasRecentCorrectLog(logs []LearningRecord, fallbackThreshold int) bool {
	if len(logs) == 0 {
		return false
	}
	sort.Slice(logs, func(i, j int) bool {
		return logs[i].LearnedAt.After(logs[j].LearnedAt.Time)
	})
	latest := logs[0]
	if latest.Status == LearnedStatusMisunderstood {
		return false
	}
	threshold := latest.IntervalDays
	if threshold == 0 {
		threshold = fallbackThreshold
	}
	return time.Now().Before(latest.LearnedAt.Add(time.Duration(threshold) * time.Hour * 24))
}

func (note Note) hasAnyCorrectAnswer() bool {
	if len(note.LearnedLogs) == 0 {
		return false
	}

	for _, log := range note.LearnedLogs {
		if log.Status == LearnedStatusUnderstood ||
			log.Status == LearnedStatusCanBeUsed ||
			log.Status == learnedStatusIntuitivelyUsed {
			return true
		}
	}

	return false
}

// GetThresholdDaysFromCount returns the number of days until next review
// based on the number of correct answers. This implements the spaced repetition
// algorithm used across all quiz types.
func GetThresholdDaysFromCount(count int) int {
	thresholds := map[int]int{
		1:  3,
		2:  7,
		3:  14,
		4:  30,
		5:  60,
		6:  90,
		7:  180,
		8:  270,
		9:  365,
		10: 540,
		11: 730,
		12: 1095,
	}
	threshold, exists := thresholds[count]
	if exists {
		return threshold
	}
	if count > 12 {
		return math.MaxInt
	}
	return 0
}

func (note Note) getNextLearningThresholdDays() int {
	return GetThresholdDaysFromCount(correctStreakCount(note.LearnedLogs))
}

// correctStreakCount counts log entries whose Status is not Learning or
// Misunderstood — i.e., the rough "this counts as a correct answer"
// signal used by SR threshold lookups when a per-log IntervalDays is
// missing. Extracted so the same loop isn't duplicated in
// Note.getNextLearningThresholdDays, etymology_writer's
// expressionRecentlyLearned, and the legacy paths in learning_history.go.
func correctStreakCount(logs []LearningRecord) int {
	count := 0
	for _, log := range logs {
		if log.Status == LearnedStatusLearning || log.Status == LearnedStatusMisunderstood {
			continue
		}
		count++
	}
	return count
}

type Template struct {
	Notebooks []Notebook
}
