# RFC 021: Dates of documents instead of rules for questions

Status: implemented, not released. The plan step of section 2.4 is measured with one
small local model (section 4).

## 1. Problem & Motivation

"My latest internet invoice" and "the meetings of last month" ask for documents by their
time. No passage says of itself that it is the latest, and the words "last month" are in
none, so a search for the words finds something else.

Up to v1.30.2 the search answered such questions with rules about the question:

- lists of Turkish and English words ("en son", "latest", "sonraki", month names) that
  switched to another ranking,
- a guess which results belong to one series of documents, by numbers and versions in
  file names and by dates found in the first lines of a text,
- dates like "yesterday" and "last month" computed from words of the question,
- exceptions in other parts of the search for the words of these rules (the test for a
  question in another language, the reranker, the notes of a response).

Every new kind of question needed a new rule, and each rule held for two languages and
for the forms of a question somebody had thought of. A question in German, or "the one
before the last", got no rule and no hint that it was not understood. The rules also
judged documents by signs that are not there in general: a folder of scans named by a
hash has no series.

The two things the rules mixed are separate, and each has a place where it can be done
in general:

- **When a document is from** is a property of the document. It belongs into the index.
- **What a question means** is language understanding. The caller has a language model:
  the agent that calls the search, or the model that answers in `ask`.

The search between them only filters and orders by a field.

## 2. Design

### 2.1 Every passage has a date

At indexing each passage gets `date` and `date_source` in its metadata. `date` is
`2026-12-15`, or `2026-12-15T10:00` when a time is known, on the clock of the machine
that builds the index.

| `date_source` | From |
|---|---|
| `document` | stated for the document: a date mark (2.2), or a `date` the item already carries |
| `name` | the path of the file, when it names a year and a month (`store.NameDate`) |
| `properties` | the properties of a PDF (created), an Office file (last saved), a photo (taken) or a recording (made); added after v1.30.3 |
| `file` | the time the file was last written |
| `added` | now, for a passage that is not from a file |

A `date` in another form is left as it is and counts as no date. The order of the sources
is the order of trust: what the document says, what the person who filed it wrote into
the name, what the file system knows.

`IndexMeta.Dated` says that a full build gave every passage a date. There is no
backfill: an index of an older version gets its dates by `gleann index rebuild`.

### 2.2 The date mark

A reader that knows the date of a document, or of one part of it, writes a line

```
<!-- date: 2026-12-15T10:00 -->
```

into its Markdown. The Markdown chunker takes the line out of the text and gives the date
to the chunks of that section and of the sections below it. The built-in readers write it
for mails (`.eml`, each message of an `.mbox`, `.msg`), for calendar events and for UBL
invoices; a plugin or a Markdown file of the user can write it too. The mark stays out of
the document graph and of the text an agent reads.

This is the only interface between "a reader knows a date" and the index, so a new
format needs no change in the search.

An event of several days adds `ends: 2026-08-15`, and one that repeats adds
`repeats: weekly on Monday until 2026-06-30 except 2026-04-06`. The passage keeps the
date of the first time; the condition for the dates of a search looks at all times
(`dateIn`) and the result gets the date of the one it found. In SQL the condition selects
every passage with one of the two keys, and the filter in Go decides.

### 2.3 Search by date

`SearchConfig` gets `DateFrom`, `DateTo` and `Order`.

- `DateFrom` and `DateTo` are a year, a month, a day or a minute; both ends are included.
  They are metadata filters on `date` and use the filter engine as it is (widening,
  pre-selection in SQL). For that `gt`, `gte`, `lt` and `lte` compare text when the two
  values are not both numbers.
- `Order` is `newest` or `oldest`. The candidates are the results of the search and the
  passages the lexical index finds for the query (at most 2,000). They are grouped into
  documents. The documents that hold the largest share of the words of the query, and
  more than half of them, come first by date with up to three passages each; the other
  results follow. When no document holds most of the words, the results are put in the
  order of their dates. An empty query lists the passages of the index by date.
- A search by date in an index without dates is an error that names the fix. An index
  that has dates for a part of its passages is searched, with one warning in the log.

The surfaces pass the three values on: `--from`, `--to`, `--newest`, `--oldest` in the
CLI, `date_from`, `date_to`, `order` in REST and in the MCP search tools.

"The documents that hold most of the words" is the one judgement left in the search. It
is not a rule about questions: it is the same test for any query, and it only decides
which documents the order by date applies to.

### 2.4 Who reads the question

The search reads no words about time.

- An **agent** sets the parameters. The schema of the MCP tool says so, with an example.
- **`ask`, the chats and the proxy** ask their language model once before the search:
  the question, up to two earlier questions and a calendar (today, this week, last
  month, ...) go in, and a `SearchPlan` comes out: the query without the words about
  time, `from`, `to`, `order`, and the file types for "mails" or "appointments". A
  question whose plan has no date and no order is searched as before. The step runs when
  `translate_questions` is on (the default) and the caller gave no dates of its own; a
  failed or unreadable plan means the question is searched as it is.

  The plan is a model's reading and can be wrong, so three things keep it honest:
  - When the search by plan finds nothing with the limits of the plan, or the index has
    no dates, the question is searched as typed (`SearchByPlan`), and a note in front of
    the passages tells the model that they are not limited to the time asked for. "What
    happened in 1923" still gets its passages, and "the meetings of last month" with none
    in that month is not answered with those of another one.
  - When the plan answered, the note says which time the passages are limited to and in
    which order they come. Without it the small model counted "last month" again, and
    differently, or did not take the first passage for the oldest document.
  - The language of the question is read from the question as asked, not from the
    query of the plan, which has too few words to tell a language by; the query is then
    translated as before, and the documents are ordered by the words of the translation.
- **`gleann search` on the command line** has the flags and nothing else. "en son" typed
  there is two words to search for.

The prompt of the plan carries ten examples in Turkish and English with the dates of the
day. They are what makes a small model notice words about time (section 4); they are not
a list the search matches against, and the model carries them over to other languages.

The answer prompt names today's date, and the header of each passage of a document shows
its date, so the model can say which of two documents is the later one.

### 2.5 What is removed

`latest.go`, `latest_dated.go`, `dated_results.go`, `relative_dates.go` and their tests;
the word lists for order and time; the series guess by file names (`store.ReadName` now
reads a date and nothing else); the exceptions for these words in the foreign-question
test and in the reranker; the notes about them in responses. In Go lines the change
removes about 2,000 of code and 1,100 of tests and adds about 1,300 of code and 1,000
of tests.

Kept, because they describe data and not questions: numbers, IBANs and phone numbers
written in several ways, Turkish letters, spelling correction against the words of the
index, rows of tables, dates spelled out in a text.

## 3. Compatibility

- No change of the store format. Old indexes are searched as before; a search by date in
  one answers with the command that rebuilds it.
- `gt`/`gte`/`lt`/`lte` with a value that is not a number compared it as 0 before and
  compare text now.
- A question with "latest" or "en son" gets no special ranking from the search any more.
  Callers without a language model and without parameters lose that (section 4).
- `ask`, the chats and the proxy send one more short request to the LLM per question
  (about 900 tokens in, 50 out; cached). `translate_questions: false` turns it off.

## 4. Measurements

A made-up archive of 65 files: 38 e-invoices named by a hash, 11 service forms and 10
insurance files in Markdown with the date in their text only, notes and a list. 19
questions, 16 of them about time ("en son internet faturası", "ağustos ayı internet
faturası", ...). Counted: the wanted document is the first result. Built-in embedding
model `multilingual-e5-small`, no reranker.

| Search | First |
|---|---|
| v1.30.2, the question as typed | 6 / 19 |
| Rules extended once more for this archive (not merged) | 18 / 19 |
| This design, the question as typed (no model, no parameters) | 3 / 19 |
| This design, query and parameters written by hand, all files written on one day | 12 / 19 |
| This design, the same, files written on the day of their document | 17 / 19 |

What the numbers say:

- Without somebody who reads the question, the new search is worse than v1.30.2 on such
  questions (3 against 6). That is the price of having no rules.
- With the right parameters it reaches the rules (17 against 18) without knowing the
  archive, when the dates of the documents are known. The row "by hand" is an upper
  bound for the plan step; how close a model comes to it is below.
- The 5 questions lost between the last two rows are the forms whose date is only in
  their text: their date is the time of the file. Reading a date out of running text is
  a guess which of several dates is meant, so it is left out; a reader that knows the
  date writes the mark.
- The 2 questions still lost are one case: a note written later that also holds the words
  "internet faturası" comes before the invoices. By the definition of 2.3 that is the
  newest document with these words.

Search quality in general is unchanged: the quality gate (400 Turkish, 400 English and
400 mixed questions, 39 file questions) gives the same MRR@10 for v1.30.2 and this
branch, with no question better or worse.

### The plan step

A 9B local model (thinking off, 0.5 s and about 50 tokens out per plan), made-up
questions in Turkish, English, German, French and Spanish, through gleann's proxy
(`bench/plan_accuracy.py` of the test project). Right: the plan limits the documents to
the days the question means and orders them the same way.

| Questions | Prompt without examples | Final prompt |
|---|---|---|
| 32 the prompt was tuned on | 20 | 30 |
| 36 held out (one example was added after their first run, at 33) | 27 | 34 |
| 16 written after that, run once | | 15 |

Of the 57 questions about time in the three sets the final prompt reads 56 right (the
miss: German "morgen" taken for today). Of the 27 others it leaves 23 alone: three get an
order for a "first" or "last" that belongs to the subject ("the last step of the guide"),
which moves the oldest or newest matching document up, and one gets the year of its
subject as a limit ("what happened in 1923"), which the fallback above catches.

With thinking on, the same model needs 11 s per plan and often does not finish; the plan
is asked without it.

End to end with that model on a made-up folder of 24 monthly bills (`gleann ask`, word
index only): the latest and the first bill, the bill of last month and of a named month,
a question without a time, a year without documents, and three of these in English were
all answered right. Before the notes above, "last month" was answered for the wrong
month and "the first bill" not at all, with the right passages in the context.

**Not measured:** other models, and the effect on answers at scale; the questions are
few and made up. Remaining limits of the step: it runs on every question (one more
request, 0.5 s here), and a model weaker than this one will read fewer questions right.

## 5. Known gaps

- A repeating calendar event is found at its times only when its rule is one that gleann
  reads: the last day of a month, or two days of a month, count as the first time only.
  Single additional times (`RDATE`) are not found, and of an event cancelled more than
  150 times only the last 150 are left out.
- `gleann_fetch` reads a passage by its ID and shows the first time of a repeating event,
  not the one a search found.
- Versions in names (`offer_v3.docx`) no longer order documents; the time of the file
  does.
- Encrypted PDFs without Poppler (`pdfinfo`) installed, and pictures and recordings in formats other than JPEG and MP4, get the
  time of the file. (All of them did up to v1.30.3. gleann reads their properties itself instead of having the document plugin send
  a mark: it works with every reader, and the date in a file name still comes first. In a
  folder of 49 papers from 1997 to 2004 that had been copied once, all file times were of
  2018.)
- A question over all documents of a time ("the highest bill of this year") gets the
  passages of that time up to the size of `top_k` long ones, and four times `top_k` at
  most. That is a year of bills, not a year of mails.
- The plan and the translation of a question in another language are two requests; one
  could do both.
- A query that names a date ("invoice 14.05.2026") is no longer ranked up by the removed
  rules; the date is searched as words, in its spelled-out forms as before.

## 6. Test plan

- `modules/chunking`: the mark is read, removed from the text and inherited by
  subsections.
- `pkg/gleann`: date bounds and comparison, the order of documents with and without a
  lexical index, an index without dates, several indexes, the plan parser, the calendar
  and the examples of the prompt, a chat that searches by its plan, the fallback to the
  typed question and the notes, a planned question in another language, the marks of
  every reader, no mark in the document graph.
- `internal/indexing`: dates of passages after a build and after a sync.
- `internal/mcp`, `internal/server`, `cmd/gleann`: the parameters, their errors, and an
  index without dates.
- End to end (private suite): the archive cases with flags instead of question words.
