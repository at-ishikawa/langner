# Langner

[![CI Status](https://github.com/at-ishikawa/langner/actions/workflows/pr.yml/badge.svg)](https://github.com/at-ishikawa/langner/actions/workflows/pr.yml)

A vocabulary learning app that helps you learn English words and phrases from stories you enjoy.

![Home](docs/static/screenshots/home.jpg)

## Why Langner?

Most vocabulary apps give you random word lists with no context. Langner takes a different approach:

1. **Learn words from stories you care about** - Create notebooks from books, TV shows, or articles you're actually reading. Words stick better when you learn them in context rather than from isolated flashcards.
2. **Don't waste time on words you already know** - A spaced repetition system tracks what you know and what you don't. Words you've mastered stop showing up, so you spend time only on what needs practice.
3. **Export PDFs to study anywhere** - Generate printable study materials from your notebooks so you can review on any device, even offline.

## Getting Started

### Prerequisites

- [Docker](https://docs.docker.com/get-docker/)
- [Go](https://golang.org/doc/install) (1.25+)
- [Node.js](https://nodejs.org/) and [pnpm](https://pnpm.io/installation)

### Setup

```bash
cp config.example.yml config.yml
make setup
```

This starts the database, installs dependencies, and runs migrations.

### Running

```bash
export OPENAI_API_KEY="your-api-key-here"
make dev
```

To grade quizzes with Google Gemini instead of OpenAI:

```bash
INFERENCE_MODE=gemini GEMINI_API_KEY="your-gemini-key-here" make dev
```

`INFERENCE_MODE` overrides `inference.mode` from `config.yml` and accepts
`openai` (default), `gemini`, or `mock`. `make dev` requires the API key for the
selected mode (`OPENAI_API_KEY` for openai, `GEMINI_API_KEY` for gemini, none for
mock).

- **Frontend**: http://localhost:3000
- **Backend**: http://localhost:8080

## Adding a Book

Langner uses books from [Standard Ebooks](https://standardebooks.org/). Add a book with the CLI:

```bash
langner ebook clone https://standardebooks.org/ebooks/mary-shelley/frankenstein
```

This clones the ebook so you can read it in the web UI. You can also list and remove books:

```bash
langner ebook list
langner ebook remove <id>
```

## Building Your Notebook

There are two ways to build vocabulary notebooks:

**From books** - As you read a book in the web UI, select any word to look it up. Save the definition and it's added to a notebook for that book automatically.

**From YAML files** - Create your own notebooks as YAML files for vocabulary from any source (TV shows, articles, podcasts, etc.). The server serves notebook content from its database, so publish a new or edited notebook with `langner notebooks push <dir> [--id <id>]` (see below): pushing an edited notebook updates it in place, keeping its id, its visibility and your learning history. When you seed a development or e2e database, `langner-admin migrate reset-db` and `migrate seed-e2e` load the directories configured in `config.yml`. See the `examples/` directory for the supported formats:

- `examples/stories/` - Story notebooks with conversations and scenes
- `examples/flashcards/` - Simple vocabulary card lists

**Push your own notebooks from the command line** - Author a notebook as YAML on your own machine and upload it to your account with the `langner` CLI. Your pushed notebooks are private to you and become quizzable immediately.

```sh
langner login                          # sign in to your server (once)
langner validate ./my-notebook/        # check the bundle before uploading
langner notebooks push ./my-notebook/  # upload it (prints a notebook id)
langner notebooks push ./my-notebook/ --id <notebook-id>  # upload your edits to it
langner notebooks list                 # see your notebooks
langner notebooks pull <notebook-id>   # download it again to edit
```

`push` says what it did: `Created` (a new notebook), `Updated` (with how it found the notebook — by `--id`, by the `id:` in `index.yml`, or by its name — and how many files, words, origins, scenes or grammar corrections were added, changed or removed, naming a few of them), or `Unchanged` (the server already has exactly this notebook, so nothing was written). For example:

```
Updated notebook my-roots (matched by --id)
  files:   3 changed
  origins: 12 changed (glorbare, vexare, …), 0 added, 0 removed
  new vocabulary notes: 0
```

`new vocabulary notes` counts words the server had not seen before, not the words you edited. When your edit removes words from a notebook, the summary also lists them under `links` (they no longer belong to the notebook; their learning history is kept). A re-push of an unchanged notebook still tidies these up, and then says `content not rewritten` instead of `nothing written`.

Push protects you from two easy mistakes, and tells you how to proceed on purpose:

- **Leaving out part of a notebook.** A notebook can have several families in one folder, e.g. `definitions/` (the words) and `etymology/` (their roots), both declaring the same `id:`. Pushing only one of them (say `./my-course/etymology`) would delete the other, so push refuses. Push the whole `./my-course` folder instead, or add `--replace-families` if you really want to drop the missing family (the summary then lists it under `families: … removed`).
- **Pushing the wrong folder into an id.** With `--id <id>`, if the folder's `index.yml` declares a different notebook of yours, push refuses (`Pass --id <that id>, or --force-id to overwrite anyway`). A folder whose `id:` isn't one of your notebooks is fine — that's the usual case when the server gave your notebook a new id at its first push — and the summary notes which check applied, and whether the notebook's name changes.

The CLI targets the deployed backend by default. To run against a local `make dev` server, set `LANGNER_SERVER=http://localhost:8080` (or pass `--server http://localhost:8080`); `langner login` remembers whichever server you sign in to.

A bundle is a directory with an `index.yml` and the files it references (see `examples/user-notebooks/idioms/`), or a notebook folder holding one such directory per family, e.g. `my-course/definitions/` and `my-course/etymology/` (see `examples/user-notebooks/invented-roots/`). The family directories may be symlinks. `langner validate` takes the same folders as `push`; for a multi-family folder it checks each family, that they declare the same id, and that every `origin_parts` entry in `definitions/` names an origin declared in `etymology/`:

```
✓ my-course (composite: definitions, etymology)
  ✓ definitions: 2 file(s) parse cleanly
  ✓ etymology:   2 file(s) parse cleanly
  ✓ ids match (my-course)
  ✓ origin_parts: 2 reference(s) resolve
```

**Share a notebook with everyone** - A notebook you push is private. To let every signed-in user read and quiz it, make it public; you stay its owner and can keep pushing updates (later pushes keep the visibility). Other users see its content, sources and license, but never your learning history.

```sh
langner notebooks set-visibility <notebook-id> public   # or: private
langner notebooks push --visibility public ./my-notebook/   # push and publish in one step
```

If the change can't be made you get a short message with an error code: `NBV-101` (you don't own the notebook), `NBV-102` (no notebook has that id), `NBV-103` (the visibility isn't `public` or `private`).

**Hand a notebook to someone else** - Give a notebook you own to another user by their username (shown in their **Settings**). They are asked to accept it, in **Settings → Notebook transfers** or with `langner notebooks accept-transfer`; you own it until they do, and can withdraw the request. Or hand it to the Langner admin, who takes it at once. The new owner can push updates, change its visibility or delete it; your learning history on it stays yours.

```sh
langner notebooks transfer <notebook-id> <username>   # they accept or decline
langner notebooks transfer <notebook-id> --admin      # the admin takes it at once
langner notebooks transfers                           # requests you received or sent
langner notebooks accept-transfer <notebook-id>       # or: decline-transfer
langner notebooks cancel-transfer <notebook-id>       # withdraw your request
```

If it can't be done you get a short message with an error code: `NBT-101` (you don't own the notebook), `NBT-102` (no notebook has that id), `NBT-104` (no user has that username), `NBT-105` (you already own it), `NBT-106` (no account is the admin yet), `NBT-107` (no pending request for that notebook), `NBT-108` (the request is out of date because the notebook's owner changed). An operator makes an account the admin with `langner-admin users set-admin <username>`.

### Sources and licenses

A notebook built from openly licensed material can say where each part came from, so readers see the attribution the licenses ask for. Declare the sources once in `index.yml` (in a notebook with several folders such as `flashcards/`, `definitions/` and `etymology/`, each folder's `index.yml` declares its own):

```yaml
id: open-idioms
kind: Flashcard
name: "Everyday idioms"
license: "CC BY-SA 4.0"                 # optional: the notebook's own license
license_url: "https://creativecommons.org/licenses/by-sa/4.0/"
sources:
  - id: dictionary                      # id and name are required
    name: Example Dictionary
    url: "https://dictionary.example.org/"
    link: "https://dictionary.example.org/wiki/{ref}"   # optional per-item link
    license: "CC BY-SA 4.0"
    license_url: "https://creativecommons.org/licenses/by-sa/4.0/"
  - id: sentences
    name: Example Sentences
    url: "https://sentences.example.org/"
    license: "CC BY 2.0 FR"
notebooks:
  - ./cards.yml
```

Then refer to a source as `"<source-id>"` or `"<source-id>:<ref>"`: an example takes `source:`, and a word (or an etymology origin) takes a `sources:` map from field to source.

```yaml
- expression: "keep the kettle warm"
  meaning: "to stay ready for something that may happen soon"
  sources:                                   # meaning, definition, origin, note,
    meaning: "dictionary:keep the kettle warm"  # pronunciation, synonyms, antonyms
  examples:                                  # (an origin: meaning, note)
    - text: "We kept the kettle warm all week."
      highlight: "kept the kettle warm"
      source: sentences
    - "Mira keeps the kettle warm for her brother."   # no source: your own writing
```

Anything without a source is your own writing and shows no attribution. The ref after the first `:` can contain spaces and more colons; it is URL-encoded into the source's `link` (`{ref}`), and a source without a `link` links its `url`. The notebook page shows a small "— Example Sentences · CC BY 2.0 FR" line under each sourced example, "Source: Example Dictionary" next to a sourced meaning or origin, and a footer listing every source and the notebook's license. Quiz screens stay uncluttered: after you answer, a feedback card with sourced content (a meaning, an origin, an example, a root) shows one small **Sources** button. Open it to see what on the card came from where, each linked to the source, plus a "Licenses: see the notebook" link to the notebook page, which holds the licenses. Nothing is shown while a question is still being asked, so a ref that is the word itself never gives a Meaning → Word answer away.

A notebook can have both a `flashcards/` and a `definitions/` folder: the words of both are on its page and in its quizzes. If the same expression is in both, the flashcard is the word and the definitions entry is ignored, so the word has one learning history.

`langner validate` and `langner notebooks push` check sources:

- Errors (the notebook isn't pushed): a ref to a source the folder's `index.yml` doesn't declare (the message names the file, the word and the ref), a `sources:` key outside the list above, and a source declared twice or without an `id` or `name`.
- Warnings: a declared source nothing refers to, a `<source-id>:<ref>` whose source has no `link` to turn the ref into a link, and a word that is in both `flashcards/` and `definitions/` (the definitions entry is ignored).

See `examples/flashcards/sourced-idioms/` and the three-folder notebook `open-words` (`examples/flashcards/open-words/`, `examples/definitions/open-words/`, `examples/etymology/open-words/`).

Saved words from all sources appear in the Learn section and are available for quizzes.

## Features

### Books

Read books directly in the app. Select any word or phrase in the text to look it up in the dictionary, then save definitions to your notebook for later study.

- Browse your book library
- Read chapters with an interactive reader
- Tap any word to see its definition, pronunciation, examples, synonyms, and antonyms
- Save words to your notebook with one click

![Book Reader](docs/static/screenshots/book-reader.jpg)

### Learn

Browse your vocabulary and etymology notebooks to review what you've been studying.

**Vocabulary** - View all saved words organized by the stories and scenes where you found them. Each word shows its definition, pronunciation, examples, learning status, and next review date.

**Journals** - Your own journal entries live on their own tab, separate from your vocabulary. Open a journal to read its story back as prose and review the grammar mistakes found in it. For any mistake you can tap **Exclude from quizzes** to stop it from appearing in future grammar quizzes and review, or **Resume** to bring it back.

**Etymology** - Explore word origins (roots, prefixes, suffixes). Browse by origin or by meaning to see how words are related. Each word has an **Exclude from quizzes** / **Resume** control, so you can drop a word you already know from its origin family review and add it back whenever you like. Roots you excluded from the **Roots** quiz are listed in the notebook's **Excluded from the Roots quiz** section (tap **Show**), where **Resume** puts a root back into the quiz.

![Learn](docs/static/screenshots/learn.jpg)

![Notebook Words](docs/static/screenshots/notebook-words.jpg)

### Quiz

**AI grading keys** - Answers are graded with your own OpenAI or Gemini API key, saved under **Settings**. Each provider shows the model grading uses — the one you chose, or the provider's default. To change the model, type a new one (or clear the box for the default) and tap **Save**; you don't need to enter the key again. Newer models that only accept their default "temperature" setting work too.

**Your account and privacy** - The **Privacy policy** (linked from the sign-in page, the home page and **Settings**) says what Langner stores, who else receives it (Google to sign you in, your AI provider to grade answers, and the hosting services) and how to delete it. To delete your account, open **Settings → Delete account**, then type your username to confirm. This deletes your learning history, your notebooks, the words you saved from books, your API keys and your settings, and signs you out everywhere, including the CLI. It can't be undone. Notebooks you published are deleted too, unless other learners have studied them: so that they don't lose them, hand those to a new owner first (`langner notebooks transfer <id> <username>` or `--admin`, see **Hand a notebook to someone else**); until then the account isn't deleted. **Settings → Notebook transfers** lists the notebooks others asked you to take over, with **Accept** and **Decline**, and your own requests, with **Cancel transfer**.

Test yourself with several quiz modes, all powered by spaced repetition:

**Vocabulary Quizzes**
- **Notebook words** - Quiz the words in your notebooks. Word → Meaning, Meaning → Word and Roots are ticked to start with; untick any you want to skip, and tick Word → Sentence when you want to practise using words:
  - **Word → Meaning** - See a word, type its meaning
  - **Meaning → Word** - See a meaning and context, type the word. Any form of the word counts, including the exact form the example sentence uses ("stepped on my toes" for "step on someone's toes"). A misspelled single word counts as wrong, while small typos in idioms and phrases are forgiven
  - **Word → Sentence** - See a word, recall what it means, and write your own sentence that uses it (see **Word → Sentence** below)
  - **Roots** - Sort words by their root and name it (see **Roots** below)

  Each quiz type asks the words that need it most first: the words you got wrong last time, then the other words due for review, the most overdue for their review interval first (a word reviewed daily that is a day late comes before a monthly one that is a day late), then words you have never studied. So if you only have time for part of a session, you still review your mistakes the next day. Words in the same group come in a random order.

  One session mixes the Word → Meaning questions, the Meaning → Word ones, the Word → Sentence ones and the Roots rounds in a random order, across the notebooks you picked, so you can't tell what kind of question comes next; each quiz type still keeps its own order, so the words you got wrong come early. A Roots round comes as a whole between the word questions, and the results show which kind each answer was. A word due in both directions is asked once, as Word → Meaning, so one direction never gives away the other's answer; it stays due as Meaning → Word for a later session. Likewise, Word → Sentence only asks the words the other ticked parts don't ask (its question shows the word, which would give away a Meaning → Word answer). You pick the notebooks (or chapters) once for every part: each notebook shows one total of what is due for the ticked parts, and the line above Start breaks it down (for example "6 items selected (4 words, 2 root families)"). The counts are exactly what the session asks and saves: the words, and the roots that are due. A Roots round mixes the due roots with each other, across all the notebooks you picked. Only a due root that would be alone also shows a root that isn't due, so there is something to sort against; it is labeled "Companion — not counted", its result isn't saved and its next review doesn't change. A due root with nothing at all to sort against (no other root and no look-alikes) can't be asked, so it isn't counted; a note under the **Roots** checkbox says how many. The summary at the end lists the word answers and the roots together.
- **Freeform** - Recall any word and its meaning from memory

Words with etymology origins are quizzed as part of these vocabulary quizzes, and each word's origin (its roots, prefixes, and suffixes with their meanings) is shown in the feedback, followed by the word's own `note` when it has one.

**Word → Sentence**
- Tick **Word → Sentence** under **Notebook words**. You see only the word (tap 🔊 to hear it), so you have to remember what it means, and write one sentence of your own that uses it in that sense. Its meaning appears in the feedback. A word comes here only once you have answered it correctly in Word → Meaning: learn the meaning first, then practise using it.
- Your sentence is checked with the API key from your **Settings**. It is correct when it uses the word in the meaning your notebook gives, in a sentence that makes sense; a different form of the word ("broke the ice" for "break the ice") or a filled-in idiom ("lost his temper" for "lose one's temper") is fine. Sentences that only talk about the word ("I learned the word … today"), repeat its definition, quote it, or use another meaning of it are marked incorrect.
- Grammar mistakes don't make it incorrect, including small slips in the expression's own wording (a missing or extra "the", a wrong preposition like "look forward for", singular instead of plural) as long as the expression is still recognizable and used in the right sense: the feedback shows your sentence next to a corrected one, with the changed words highlighted and a short explanation. A change that turns it into a different expression ("give in" for "give up") is incorrect.
- The feedback shows, in this order: whether you were right, the word and its meaning, your sentence with its corrections and why it counts (or not), then an example sentence from your notebook.
- Word → Sentence has its own review schedule, so a sentence you get wrong never resets the word's Word → Meaning progress. **Mark as correct** / **Mark as incorrect**, **Undo** and **Exclude from quizzes** work as in the other quizzes; a word you exclude here is still asked in the others (bring it back from the word's skip boxes on its notebook page).
- Writing sentences takes longer, so a session of only Word → Sentence shows feedback after every 5 answers by default instead of 10.

**Roots**
- Tick **Roots** under **Notebook words**. Sort a mix of words into groups that share a root, then type what each root means (for example "to shine"). Some words only look related — put those in "Not related". After you check a round, each root shows its spellings and meaning, every word that comes from it (with its meaning, its full breakdown into prefixes, roots and suffixes, and the word's own `note` from your notebook — for example a `Link:` sentence on how the word got its meaning from the root — including words that weren't in the round), and the words you put in the wrong group. Roots are scheduled on their own: a root you sort and name correctly comes back later, one you miss stays due, and this never changes the review schedule of the individual words. Each root has an **Exclude from quiz** / **Resume** control (to bring an excluded root back, open its etymology notebook under **Learn → Etymology**: the **Excluded from the Roots quiz** section near the top lists them, a page at a time, each with **Resume**), and a **Mark as correct** / **Mark as incorrect** button (with **Undo**) for when the grader got your typed meaning wrong. It changes only the meaning result — never whether you sorted the words right — so a root you sorted wrongly stays wrong ("Incorrect — sorting") even after its meaning is marked correct; the root's next review follows the new result. The quiz uses your etymology notebooks: a root needs at least two words whose `origin_parts` point to it. To add decoys, list words that only look like a root under the origin's optional `look_alikes` (`- { word: glorbin, note: "why it is unrelated" }`); see `examples/etymology/root-families-demo/`.
- **Hear a root:** tap 🔊 next to a Latin or Greek root (in the Roots feedback, word breakdowns, Relearn and the etymology pages) to hear it pronounced — restored classical pronunciation for Latin, reconstructed Ancient Greek for Greek. The first time anyone plays a root, it is generated with the API key from your **Settings** (if you have none yet, you are asked to add one); after that it is saved and plays for everyone, with no key needed.

**Relearn**
- Re-drill the words you recently missed across every quiz mode. Words that share an etymology origin are grouped into one card — showing the origin, its meaning, and just the words you missed under it — so you can study a whole word family together.
- Roots you recently got wrong in the Roots quiz come back too, as Roots rounds: sort the words into groups and name each root again. A round mixes only roots you got wrong, from any notebook or unit. The roots you miss again come back after the other Roots rounds, mixed with each other, until you get each one right. Only a root that would be alone gets another root to sort against — from the same unit or notebook if possible, otherwise from another notebook you've done the Roots quiz on (the feedback names that notebook); roots you just sorted or got right are used only when nothing else is available. That root is shown in the feedback but doesn't count. A root with no other root and no look-alikes to sort against anywhere can't be re-drilled; the start screen says how many. The start screen counts both, for example "3 words and 1 root family to relearn".
- Sentences you recently got wrong in Word → Sentence come back too: write a new sentence with the word, and see the same feedback as in the quiz.
- Pick which quiz types to relearn — **Word → Meaning**, **Meaning → Word**, **Word → Sentence**, **Grammar** and **Roots**, each with how much it holds; all are ticked by default and your last choice is remembered on this device.
- With more than one quiz type to relearn, their questions and Roots rounds come mixed in a random order, not one type after another.
- Choose how far back to look: type any number of hours (up to 720, i.e. 30 days) or tap 6 / 12 / 24 / 48 / 168. The default is the last 12 hours, and your last choice is remembered on this device.
- Roots in Relearn have the same **Mark as correct** / **Mark as incorrect** button. It only changes whether the root comes back later in this session; nothing is saved.
- Relearn is practice only: it never changes your review schedule, for words or for roots.

Choose how many answers to review at once on the start screen (default 10, or 5 for Word → Sentence alone). You can also narrow a quiz to specific chapters or episodes within a notebook by expanding the notebook on the start screen and ticking only the sections you want — useful when you want to drill the most recent episode you read. After every batch, a feedback screen shows each answer: first whether it was correct, then the right answer (the meaning in Word → Meaning, the word in Meaning → Word, the word and its meaning in Word → Sentence), then the other side of the card and what you typed, with examples and pronunciation — you can mark answers correct or incorrect, exclude words from future quizzes, or undo overrides, then continue to the next batch or jump to the final results. Freeform quizzes still show feedback after each answer.

At the end of a session, a results page shows your score and lets you review incorrect answers.

**Review schedule** - On the Settings page you can choose how long Langner waits before asking a word again: fixed steps you set yourself (for example 1, 7, 30, 90, 365 days), or an adaptive schedule that waits longer for words you find easy. Until you choose, you get the default schedule, and you can switch back to it at any time. A change applies to your next answers; words you have already studied keep their current review dates.

![Quiz](docs/static/screenshots/quiz.jpg)

![Quiz Setup](docs/static/screenshots/quiz-setup.jpg)

### Export PDF

From any notebook page, export a formatted PDF with all your words, definitions, examples, and pronunciations. Useful for offline review or printing.

## Configuration

Edit `config.yml` to set your directories for notebooks, dictionaries, templates, and outputs. See `config.example.yml` for all available options.

### Environment Variables

| Variable | Required For | Description |
|----------|-------------|-------------|
| `INFERENCE_MODE` | Quizzes (optional) | Overrides `inference.mode`; one of `openai` (default), `gemini`, `mock` |
| `OPENAI_API_KEY` | Quizzes (OpenAI) | OpenAI API key for quiz answer evaluation |
| `OPENAI_MODEL` | Quizzes (optional) | OpenAI model, defaults to `gpt-4o-mini` |
| `GEMINI_API_KEY` | Quizzes (Gemini) | Google Gemini API key, used when `inference.mode: gemini` |
| `GEMINI_MODEL` | Quizzes (optional) | Gemini model, defaults to the free-tier `gemini-3.5-flash-lite` |
| `RAPID_API_HOST` | Dictionary lookup | Set to `wordsapiv1.p.rapidapi.com` |
| `RAPID_API_KEY` | Dictionary lookup | Get at [RapidAPI](https://rapidapi.com/dpventures/api/wordsapi) |
| `GOOGLE_CLIENT_SECRET` | Sign in with Google | OAuth client secret from Google Cloud Console |
| `TOKEN_SIGNING_KEY` | **Always required** | Secret key (e.g. `openssl rand -hex 32`) that signs the langner access token for both the web app and the CLI. The server refuses to start without it. |
| `CREDENTIAL_ENCRYPTION_KEY` | Quizzes (per-user keys) | 32-byte AES-256 key (hex or base64, e.g. `openssl rand -hex 32`) that encrypts each user's LLM API key at rest. Must differ from `TOKEN_SIGNING_KEY`. If the server shares a database with another deployment the value must match it, or stored keys can't be decrypted. |

> Set these secrets as environment variables or as `token_signing_key` / `credential_encryption_key` in a (gitignored) `config.yml` — `make dev` does not generate them for you. The `INFERENCE_MODE=mock` offline grader needs no secrets.

### Sign in with Google

Authentication is **always on**: every request is authenticated with a langner
access token (`Authorization: Bearer …`), and the server requires a database
plus `TOKEN_SIGNING_KEY` to start. The web app signs in through Google and holds
its 24h access token in memory (no cookie); the CLI signs in with
`langner login` (browser device flow). There is no unauthenticated / single-user
mode.

To set it up:

1. Create an OAuth 2.0 Client ID (type "Web application") in the Google Cloud
   Console. Add `http://localhost:8080/auth/google/callback` as an authorized
   redirect URI (use your real backend URL in production).
2. In the `auth:` block of `config.yml`, set `google_client_id`, `redirect_url`,
   `frontend_url`, and the `allowed_emails` list — only those Google accounts may
   sign in. The first successful sign-in creates the account automatically.
3. Provide `GOOGLE_CLIENT_SECRET` and `TOKEN_SIGNING_KEY` via environment
   variables (never in `config.yml`).

No email or name is stored — only an opaque Google subject id and an
auto-generated username (data minimisation), so there is nothing to encrypt at
rest.

Quiz grading uses OpenAI by default. To use Google Gemini instead, set `inference.mode: gemini` in `config.yml` (or `INFERENCE_MODE=gemini` in the environment) and export `GEMINI_API_KEY` (see `config.example.yml`).

## Checking the answer grader

Every answer graded in Word → Meaning, Meaning → Word, Word → Sentence and the
Roots quiz is saved with its attempt: what you typed, what it was checked
against, the grader's verdict and reason (or, when the app decided without
the AI — an exact Meaning → Word answer, an empty answer, "Don't know" — which
rule decided it), the AI provider, model and prompt version, and whether you
used **Mark as correct** / **Mark as incorrect** on it. Relearn saves nothing,
so its answers are not saved either. An administrator can use this to see how
well the grader agrees with you:

- **`langner-admin eval grader --cases <file.yml>`** grades a list of labelled
  answers ("cases") with one or more prompt versions and reports, per version,
  how many verdicts were right, how many wrong answers it accepted and right
  answers it rejected, and which cases changed verdict between runs; then it
  lists every case the versions disagree on or get wrong, with each verdict
  and reason. Options: `--provider openai|gemini` (the key comes from
  `OPENAI_API_KEY` / `GEMINI_API_KEY`), `--model`, `--prompts v1,v2`,
  `--runs N`, `--json`. Cases are graded the same way the quizzes grade
  answers (in batches of up to 10), so the verdicts are the ones you would
  see. Batches, runs and versions are graded at the same time
  (`--concurrency`, default 8; lower it if the provider rate-limits you). A
  request may take up to `--timeout` (default 3m); one that fails or times
  out is listed as an error and the rest of the evaluation still finishes.
- **A case file** is a YAML list; each case has `quiz_type` (`standard`,
  `reverse`, `sentence` or `root_family`), `expression`, `meaning`, `answer`,
  `expected` (`true` or `false`), and optionally `contexts`, `accepted_forms`,
  `accept_synonym`, `language` and `note`. See `examples/grader-eval/` for
  examples you can run or copy.
- **`langner-admin eval export --out <file.yml>`** writes your saved answers
  as a case file, each expecting the answer's final verdict (your Mark as
  correct / incorrect when you used it). Add `--overridden-only` for just the
  answers you marked, or `--since YYYY-MM-DD`. Answers with nothing to grade
  ("Don't know", empty answers) and words with no meaning in the notebook are
  left out.
  **The export contains your own answers and notebook content: keep it
  private.** Write it outside the repository or into `grader-eval-private/`,
  which git ignores.
- **`langner-admin eval grader`** without `--cases` grades your saved answers
  straight from the database, picked and labelled exactly as the export would
  (`--since` and `--overridden-only` work the same way), without writing any
  file. Export them instead when you want a fixed set to compare again later,
  or to edit the cases.
- Both commands use the account you signed in to with `langner login` (the
  one `langner whoami` shows). Pass `--user <username or id>` to choose
  another learner. They read the database in your langner-admin config, so
  sign in to the server that uses that same database.
- `eval grader` grades with the AI provider and model saved in that learner's
  **Settings** (the primary provider), unless you pass `--provider` /
  `--model`; with nothing saved it uses the provider's default. It prints the
  model it uses. The API key still comes from `OPENAI_API_KEY` /
  `GEMINI_API_KEY`, for whichever provider that is.

## License

This project is licensed under the MIT License. See the LICENSE file for details.
