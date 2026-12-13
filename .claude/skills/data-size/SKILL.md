---
name: data-size
description: Design for the data size of a long-time learner. Use whenever you add or change a list in the langner UI (rendering an array of words, roots, notebooks, results, exclusions, history) or an API/RPC/proto message/repository query that returns a repeated field or many rows — decide whether the list belongs on that screen at all, show a count when a count is enough, and back any list that can grow with a paginated API (page size cap, offset or cursor, total) and a paged UI.
---

# Be aware of data size

Notebooks only grow. A learner who has used the app for a year has thousands
of words, hundreds of roots, and hundreds of excluded items. A list that looks
fine with the example notebooks can render thousands of rows and send
megabytes over the API for a real learner — on a phone.

## Before adding a list, ask

1. **How big does it get for a long-time learner?** Estimate rows after a year
   of daily use. Anything keyed by word, root, attempt, day or exclusion is
   unbounded. Notebooks, quiz modes and settings are small.
2. **Does this list belong on this screen?** A screen should show what its job
   needs. A start screen's job is to start a session: it needs counts (due,
   selected), not the full list of anything. Management lists (excluded words,
   excluded roots, history) belong on the screen that manages those items —
   the notebook page — not on every screen that touches them.
3. **Is a count enough?** "12 roots excluded" or "34 due" often does the job.
   Counts are cheap to compute on the server and cost nothing to send.
4. **Is the same kind of item handled elsewhere?** Put it where its siblings
   are: if excluded words are resumed on the notebook page, excluded roots are
   resumed on the etymology notebook page — not on a start screen.

## When a list is needed

**API** (proto + handler + service):

- Request: the scope (e.g. `notebook_id`), `page_size` (validated with
  `buf.validate`, `0` = server default, capped — e.g. default 20, max 100),
  and `offset` (or an opaque cursor when rows can move between pages).
- Response: the page of items and `total_count` when it is cheap (it usually
  is: you already know how many matched).
- Order deterministically (a stable tie-breaker), or pages overlap and skip.
- Check ownership: the caller may only list what they can see (resolve the
  scope through the user's visible notebooks; a scope they can't see is a
  coded NotFound error, not an empty page).
- Fail loudly: every failure has a plain message plus an error code from
  `backend/internal/apperr/codes.go` (see the existing RFQ/QZ codes), details
  in the server log only. An empty page is a valid answer only when there
  really is nothing.
- Return only the fields the screen shows.
- Never add an unbounded `repeated` field to a response that is fetched on a
  frequently opened screen. If a response already carries one, move it to its
  own paged RPC (and `reserved` the old field number and name).

**UI**:

- Fetch the first page; show `total_count` in the heading.
- "Show more" (append the next page) or Previous / Next. Disable while
  loading; show the coded error message (`messageForActionError`) on failure.
- After a row-changing action (Resume, Delete), drop the row locally and
  adjust the total; don't refetch everything.
- Render nothing (or one line) when the total is 0.

**Server side**: query the page from the database (`LIMIT/OFFSET`, `COUNT`)
when rows are independent of in-memory content. When the rows must be
filtered against notebook content the server already has in memory (e.g. only
roots that still exist in the notebook), filter first, then slice the page, so
`total_count` and every listed row are real and actionable.

## Tests

- Service/handler: first page, a middle/last page, `page_size` above the cap
  is rejected or clamped, `total_count`, order is stable across pages,
  another user's rows never appear, a scope the user can't see is a coded
  NotFound.
- Postgres integration test through the real config
  (`config.example.yml`) per
  [verify-data-features-with-example-notebooks](../../rules/verify-data-features-with-example-notebooks.md).
- vitest: the UI asks for the next page with the right offset, shows the
  total, and removes a row after its action.

## Review checklist

- [ ] Every new `repeated` field in a response is bounded or paged.
- [ ] Every new list on screen is bounded or paged, and belongs on that screen.
- [ ] Counts replace lists where a count is enough.
- [ ] Page size cap, deterministic order, total, ownership, coded errors.
- [ ] Generic example data only (invented roots, common idioms).
