# Retrieval experiments (code search)

What was tried to improve gleann's code retrieval, what helped, and what was
left out. Use it before re-running an idea that was already measured.

## Setup

- **Corpus:** `git archive HEAD` of gleann without `bench/` (1040 files,
  22 891 passages, including vendored C headers). Indexed as `bench-nomic`
  with nomic-embed-text (768-d), HNSW, hybrid BM25 + RRF.
- **Task sets:**

  | Set | Tasks | Kind |
  |---|---|---|
  | `bench/tasks/gleann_nl.json` | 121 | natural-language questions |
  | `bench/tasks/gleann.json` | 19 | symbol lookups |
  | `gen_doc` | 150 | queries paraphrased from Go doc comments |
  | `gen_sym` | 100 | symbol-name queries |

  `gen_doc` and `gen_sym` were generated after the decisions on the first two
  sets were taken, so they are held out.
- **Metrics:** file-level R@1, R@10 and MRR. Results are compared task by task
  with a 95% bootstrap CI and a sign test.
- **Noise:** the default hybrid search varies by MRR 0.48–0.50 from run to run.
- **Harness:** `gleann bench` with `GLEANN_BENCH_PERTASK=<file>` writes
  per-task rows. `GLEANN_BENCH_RERANK=1` (with `_MODEL`, `_PROVIDER`, `_URL`,
  `_POOL`, `_CHARS`) adds reranker strategies, and
  `GLEANN_BENCH_EXPAND_MODEL=<ollama model>` adds HyDE strategies. The
  offline studies (Python baselines, candidate dumps) are not part of the
  repository.

## Shipped

| Feature | Result | Cost |
|---|---|---|
| Less vector weight for identifiers (0.45) and rare words (0.4), a place for the best lexical hit | a word that one passage holds: R@10 0.13 → **0.99**; with other words around it 0.31–0.46 → 1.00, MRR 0.25–0.39 → 0.75–0.85; symbols MRR 0.93 → 0.97; NL questions R@10 0.65 → 0.69, MRR 0.434 → 0.438 | none |
| The name of the month for dates in digits, in the word index | receipts by month: MRR 0.70 → **0.93** (Turkish), 0.80 → **0.98** (English) | none; no new vectors |
| The part of a table with the most words of the query in one row comes first | rows of lists: MRR 0.42–0.81 → **0.93–1.00**; of 5,000 customers 0.11 → **1.00** | about 5 ms with tables among the results, 50 ms with a table of 500 parts |
| One form of phone numbers, IBANs, amounts and plates in the word index | written in another way than in the document: MRR 0.03–0.53 → **1.00** | none; no new vectors |
| (removed after v1.30.2, see RFC 021) "Latest" and "oldest" put the documents of a series in the order of the dates in their names | the latest of a series: MRR 0.04 → **1.00**, with a reranker **0.98** | a second, filtered search for such questions |
| (removed after v1.30.2, see RFC 021) The last and the next message or event, by the dates in mail and calendars | right one first: 6% → **100%** of 422 questions | up to 2,000 entries compared: 0.1 s with 4,000 long messages of one person |
| A query word the index does not hold becomes the one it is one typing error away from | queries with one typing error: headings MRR 0.61 → **0.85**, bills by month 0.78 → **0.99**, SQuAD 0.83 → 0.85; without errors 0.87, 1.00 and 0.87 | below 10 ms, only for such words |
| The name of the file before each passage of a document | bills and papers in a made-up archive: MRR 0.13–0.15 → **0.84–1.00**; project documents by project name 0.73–0.90 → 0.77–0.96; questions about the text unchanged | an old index: once 0.9 s for 18,000 passages; the vectors need a rebuild |
| Less vector weight (0.2) and score fusion when a few passages hold all words of a short query | two or three keywords of a passage: MRR 0.14–0.54 → **0.58–0.97**, R@5 up to 1.00; short queries as people type them +0.01–0.03; questions unchanged | below 0.5 ms |
| More vector weight and score fusion when the index does not know the language of the query | Turkish → English documents MRR 0.479 → **0.624**, English → Turkish 0.558 → **0.766**; same language unchanged | none |
| `--expand` (HyDE, qwen3.5:9b) | NL questions MRR 0.485 → **0.629** (+0.144, p<0.001), R@1 0.34 → 0.49, R@10 0.71 → 0.81; symbol lookups +0.10 (n.s.); doc-comment paraphrases −0.05 (p=0.02) | one LLM call (~1.5–3 s on GPU) |
| `--expand` + `--rerank` | NL +0.123 (p<0.001); no set loses; overall MRR +0.048 | LLM call + ~0.4 s |
| Reranker pool 20, 500 chars, identifier gate (MiniLM-L6, in-process) | MRR +0.03–0.04, R@1 +0.06–0.07 over 391 tasks; NL questions +0.07–0.08; no significant loss on any set | ~0.4 s on CPU |
| `--explain` (occlusion, 8 segments) | sufficiency 1.10 vs 0.89 for "first lines"; preferred 73/37 over term overlap | ~70 ms per result |
| MCP `focus` | uses the explain segments, ~4× fewer tokens per result | ~70 ms per result |
| `ask --cite` (post-hoc attribution, τ=0.6) | coverage 0.73, gold-file precision 0.28 (all retrieved: 0.21), judged support 0.72; better than inline `[n]` citations | ~100 ms |

### Rare words

By rank fusion at the default weight (0.7) a passage that only the lexical search
finds could not reach the results: its first place counts 0.3/61, the fiftieth
place of the vector search 0.7/110. So a word that occurs once in the index was
not found, and the reranker never saw the passage. Measured on 17,952 passages of
this repository without its tests (multilingual-e5-small, DiskANN) with 100 words
that occur in one passage, alone, with one other word of the passage, and in a
question. The vector weight now depends on the query, and the best lexical hit
always gets one of the places that are returned or reranked. With the reranker
the two-word queries went from MRR 0.30 to 0.85 (35 tasks). Lowering the weight
for all queries to 0.5 does the same for rare words, but gave less than 0.7 on
questions with nomic-embed-text (docs/benchmarks.md).

### File names

The text of a bill rarely says that it is one; its file is called
`Bills/2023-05 electricity.txt`. Only the passages of source code and of files read
by the built-in Office and CSV readers began with a name; for text and Markdown the
search did not know it, and for no document the folder. The name is now put before
every passage of a document for the word search, the vectors and the reranker: the
path in the index, without the ending, with the name of the month when
it has a year and month in digits. The stored text stays as it is. Vectors get
only names with words (not `f_001`), and source code stays without: its chunks
name their file already.

Setup: multilingual-e5-small, MRR / R@5 by file, for SQuAD by the passage with the
answer. The archive is made up: 139 short texts named as people name files (bills
of 24 months, papers of 12 employees), and only a few of them say what they are.
The project documents are 260 READMEs and guides of Go modules. "Word search only"
is an index built before, whose lexical rows were written again.

| collection | query | before | word search only | with vectors | reranked before | reranked now |
|---|---|---|---|---|---|---|
| archive | kind of bill and month (72) | 0.148 / 0.25 | 0.650 / 0.97 | **1.000 / 1.00** | 0.129 | 0.958 |
| archive | person and kind of paper (60) | 0.146 / 0.28 | 0.958 / 1.00 | **1.000 / 1.00** | 0.135 | 1.000 |
| archive | question in a sentence (84) | 0.134 / 0.25 | 0.232 / 0.31 | **0.837 / 1.00** | 0.093 | 0.847 |
| project documents | project and its own heading (200) | 0.897 / 0.96 | 0.934 / 0.99 | **0.959 / 0.99** | 0.947 | 0.988 |
| project documents | project and a common heading (250) | 0.728 / 0.87 | 0.766 / 0.91 | **0.773 / 0.92** | 0.798 | 0.880 |
| project documents | heading only (200) | 0.878 / 0.95 | 0.867 / 0.95 | 0.862 / 0.95 | 0.853 | 0.829 |
| SQuAD, a file per article | questions (500) | 0.872 / 0.95 | 0.871 / 0.95 | 0.874 / 0.95 | 0.893 | |

The reranked columns are from 50 queries before and 40 of them now. A reranker that
does not see the name undoes the gain: with names in the index but not for the
reranker, the questions stayed at 0.134. Collections whose names say nothing
(`s0042.txt`) keep their results within 0.02.

### Dates in digits

Receipts and transfers write `14.05.2023`, people look for "May 2023". The word
index now also holds the name of the month, in English and Turkish, of every date
that a document writes in digits; the day comes first when it can. 240 made-up
receipts, transfers and reports with a date, a shop and a file name that says
nothing, MRR / R@5 without a reranker:

| query | document | before | now |
|---|---|---|---|
| month in Turkish (120) | `14.05.2023`, `14/05/2023` | 0.704 / 0.94 | **0.931 / 0.99** |
| month in English (60) | `2023-05-14` | 0.804 / 0.97 | **0.981 / 1.00** |
| `14.05.2023` (60) | month in Turkish | 0.840 / 0.97 | 0.838 / 0.97 |

The archive, the project documents and SQuAD are not worse for it (within 0.01;
questions about the archive 0.837 → 0.853).

The reranker (mMARCO) undid this: it does not take `05` for May. The dates of a
passage that lie in a month the query names are now written out for it,
`14.05.2023 (14 mayıs 2023)`, and a date in digits in the query gets the name of its
month before the search. MRR without / with the reranker:

| query | document | before | now |
|---|---|---|---|
| month in Turkish (120; reranked 80) | `14.05.2023` | 0.931 / 0.651 | 0.931 / **0.988** |
| month in English (60) | `2023-05-14` | 0.981 / 0.983 | 0.981 / 0.983 |
| `14.05.2023` (60) | month in Turkish | 0.838 / 0.874 | **0.970 / 0.992** |
| `14.05.2023` (80) | `14.05.2023` | 0.938 / 0.938 | 0.942 / **0.969** |

### Dates in the words of today

> **Replaced in part.** Turning "geçen ay" or "last Tuesday" of a query into a date
> was removed after v1.30.2, together with the date in the answer prompt described at
> the end; the model of `ask` now gets a calendar and sets the dates of the search
> ([RFC 021](plans/021-document-dates.md)). The one-word form of a day and a month in
> the word index is kept. The table shows the removed rules.

"Geçen ayki fatura", "yarınki randevularım", "last Tuesday": no passage holds these
words. The date they mean takes their place in the query: a year, "Kasım 2026", "29
Aralık 2026", and for a week those of its days that the index holds. When no document
of the index holds the date, in either language, the query stays as it is, so that "how
is today formatted" still finds source code. "3 ay önce" after a word such as
"bitiminden" (three months before the end) means no date of ours and stays too.

Setup: bills of six kinds over 26 months, yearly documents, a calendar of 200 events
and 60 articles, made up around the day of the test; multilingual-e5-small. MRR
without / with a reranker, the vector weight of a keyword search being 0.2 after:

| question | before | now |
|---|---|---|
| month, Turkish (42) | 0.290 / 0.328 | **0.880 / 1.000** |
| year, Turkish (16) | 0.407 / 0.274 | **1.000 / 1.000** |
| day, Turkish (23) | 0.021 / 0.041 | **1.000 / 1.000** |
| week, both (10) | 0.131 / 0.324 | **1.000 / 0.925** |
| month, English about Turkish bills (30) | 0.234 / 0.435 | **0.631 / 0.750** |
| day, English (17) | 0.133 / 0.084 | **1.000 / 1.000** |

For the days this needs one more step. The passages of a calendar are nearly the
same, and all of December has "Aralık", "2026" and many a "29". So the word index
holds each day and month of a passage as one word as well, `2026_12_29` for
`29.12.2026`, `2026-12-29`, "29 Aralık 2026" and "December 29, 2026", and a day in a
query is looked for as that word. A month in a query is looked for as its words and as
that one word. Without it: day 0.653, week 0.750, day in English 0.776. Other sets,
without a reranker: dates in digits by the name of the month 0.948 → 1.000, a day in
other digits 0.970 → 1.000, rows of a spending list by day 0.957 → 1.000, mail by
sender and month 0.579 → 0.602. The cut of frequent words leaves numbers and dates
in. Questions, keywords and code stay as they were.

The prompt for an answer names the date as well: "(geçen ay: Kasım 2026)". Its effect
on answers is not measured.

### Electronic invoices

An e-Fatura is an XML file of some 50 KB on one line. It was skipped as a minified
file. The built-in reader writes the fields a person reads and leaves the signature
and the embedded style sheet out. 80 made-up invoices of 10 suppliers among 60
articles, MRR without / with a reranker:

| query | before | now |
|---|---|---|
| supplier and month (80) | 0 | **1.000 / 1.000** |
| item (30) | 0 | **1.000 / 0.978** |
| invoice number (80) | 0 | **1.000 / 1.000** |
| "how much was the invoice of X in March 2023?" (80) | 0 | **0.860 / 1.000** |

The dates are written with the name of the month too, `2023-03-09 (9 Mart 2023)`.
With digits only the last row was 0.744 / 0.464 (see "Dates in digits").

### Mailboxes, calendars and contacts

These files were cut like plain text, in the encoding they are stored in: base64,
quoted-printable, `20260914T113000Z`. The built-in reader writes a section for each
message, event and person. A made-up mailbox of 400 messages, 300 contacts of an old
phone (vCard 2.1), 300 events and 60 articles; the right message, person or event
counts. MRR without / with a reranker (reranked: 60 queries of each kind):

| query | before | now |
|---|---|---|
| "phone number of X" (300) | 0 | **0.838 / 0.992** |
| kind of event and month (300) | 0.311 | **0.937 / 1.000** |
| sender and month (250) | 0 | **0.579 / 0.992** |
| "what did X write about ...?" (180) | 0 | **1.000 / 1.000** |

The date of a message is written in digits, `2026-09-14 10:00`. As it stands in the
header (`Mon, 14 Sep 2026`) "Eylül 2026" does not find it: 0.383 in the third row.

### Rows of tables

A table is cut into passages of some twenty rows. In a staff list all of them hold
an Ayşe and a Kaya, and their vectors are nearly the same. For the tables among the
results the weight (by rarity) of the query words that one row holds is added up;
the names of the columns, the text above the table and the name of the file count
for every row. The tables then trade places among themselves, the best row first;
passages of text keep theirs. When two or more parts of one table are among the
results, up to 500 other parts with words of the query are looked at too. The same
is done after reranking. Made-up lists among 20 articles; a hit must hold the row
itself; MRR, with a reranker in the second pair:

| rows of | before | now | before, reranked | now, reranked |
|---|---|---|---|---|
| a spending list, by date and shop (117) | 0.811 | **0.962** | 0.831 | **0.966** |
| a stock list, by part (108) | 0.422 | **1.000** | 0.594 | **1.000** |
| a staff list, by name (80) | 0.530 | **1.000** | 0.860 | **1.000** |
| a table in a Word file, by machine (80) | 0.666 | **0.933** | 0.975 | **1.000** |
| a list of 5,000 customers, by name and city (166) | 0.113 | **1.000** | 0.252 | **1.000** |

"Before" is with the document plugin, which returned CSV files as plain text; with
the built-in reader the first three were 0.731, 0.504 and 0.548. Other documents,
those with tables in Markdown files among them, give the same results as before.

Tried and left out: pairs of neighbouring query words as further terms of the word
search. Names in the staff list 0.548 → 0.635, but spending by date 0.731 → 0.594
and receipts by month 0.931 → 0.857.

### Numbers in other forms

People paste `05317375445` or an IBAN without spaces; the document prints them in
groups. The words of the two have nothing in common. The word index now also holds
one form of each: the last nine digits of a phone number, an IBAN without spaces
(its check digits must be right), the whole part of an amount without separators, a
Turkish plate without spaces. A number of the query that the index holds in this
form is searched as that alone. 160 made-up receipts in Turkish and English that
differ in little but such numbers, 40–80 queries each, MRR without a reranker:

| query | before | now |
|---|---|---|
| IBAN without spaces | 0.025 | **1.000** |
| phone without spaces | 0.060 | **1.000** |
| phone with +90 | 0.338 | **1.000** |
| phone as written | 0.655 | **1.000** |
| amount without separators, "29893 TL" | 0.030 | **1.000** |
| amount as written, Turkish / English | 0.865 / 0.469 | **1.000 / 1.000** |
| plate without spaces | 0.533 | **1.000** |
| "the card that ends in 3490" (the number as written) | 0.145 | **0.747**, reranked 0.899 |
| invoice and identity numbers as written | 1.000 | 1.000 |

The last but one is another rule: most words of such a question may be unknown to the
index, which then took it for one in another language and trusted the vectors. A
number of four digits or more (no year) that few passages hold now decides by its
score. SQuAD, the archive, project documents and series of documents give the same
results as before.

### The first line as a title

With the document plugin a document without headings had its first line, cut at 100
bytes, before each passage ("# The 1973 oil crisis began in October 1973 when the
members of the"). It is now left out when it is the beginning of a sentence: longer
than the heading or than ten words, with a full stop or comma at its end, or going
on in lower case in the next line, as in the text of a PDF. MRR, 500 questions each
about the articles of SQuAD and of its Turkish version:

| documents | before | now |
|---|---|---|
| English, text files read by the plugin | 0.847 | **0.878** (0.879 without the plugin) |
| Turkish, text files | 0.928 | **0.944** |
| English, PDF and Word | 0.774 | **0.849** |
| Turkish, PDF and Word | 0.887 | **0.901** |

A part of the gain with PDF files comes from another fix: a third of them were read
by the built-in reader because the plugin was busy.

### The latest of a series

> **Replaced.** The rules of this section were removed after v1.30.2: they read
> words of the question ("latest", "en son", "sonraki") and held for the questions and
> the two languages they were written for. Documents now carry a date in the index and
> a search filters and orders by it; the caller's language model says what the question
> means. See [RFC 021](plans/021-document-dates.md), which also has the numbers of the
> change. The measurements below are those of the removed rules.

No passage says that it is the newest, so "the latest water bill" found any of
them. The names do say it. When a question asks for the latest (or oldest)
document, the series that most of the first results belong to is looked up: the
documents whose names are the same without date, version and numbers. The places of
the series in the results go to its newest documents. The reranker gets the
question without "latest", which it matched with any passage that had a date in it.

Twelve made-up series of 12–28 months in four ways of naming, among articles (60
questions), and a harder set (21 questions: versions `v1`–`v12`, four flats with
the same bills, car services with numbers in the name, yearly documents, long
minutes, "the last of 2023", the oldest); MRR:

| questions | before | now | now, reranked |
|---|---|---|---|
| latest of a series (60) | 0.037 | **1.000** | 0.975 |
| harder set (21) | 0.269 | **0.976** | **1.000** |
| other questions with "last", or for a given month (5) | 0.900 | 0.900 | 0.900 |

The names were made up together with the rules, so real archives will do worse: a
document without a date in its name takes no part, nor does one whose name differs
in another word. Other questions take the same path as before.

### Messages, events and contacts as rows

Messages of a mailbox, events and contacts all have the same fields, like the rows
of a table, and are now compared in the same way: by how much of the query one of
them holds. This is done only when one holds at least 0.6 of it, so that a question in
other words is left to the vectors. The label of a phone number is in English, so
"Barış Aslan telefon numarası" stays below that; a contact whose whole name the
query holds goes before the other contacts.

| Questions (400 messages, 300 contacts), no reranker, MRR | before | after |
|---|---|---|
| mail by sender and month (250) | 0.602 | **1.000** |
| phone number of a person, three wordings (600) | 0.85 | **1.000** |
| what a person wrote, in other words, Turkish / English | 0.960 / 0.907 | 0.960 / 0.907 |
| the same without the person | 0.815 / 0.823 | 0.815 / 0.823 |

Two variants did harm. Contacts by their name before everything else pushed the
mails of that person down (0.960 → 0.490), and a whole name as a reason to compare
the messages too cost 0.960 → 0.885.

### The last message, the next appointment

> **Replaced.** The rules of this section were removed after v1.30.2: they read
> words of the question ("latest", "en son", "sonraki") and held for the questions and
> the two languages they were written for. Documents now carry a date in the index and
> a search filters and orders by it; the caller's language model says what the question
> means. See [RFC 021](plans/021-document-dates.md), which also has the numbers of the
> change. The measurements below are those of the removed rules.

"The last mail from Ali" and "my next dentist appointment" fit all messages of
Ali and all visits to the dentist equally well: the search returned any of them.
The readers of mail and calendars write the date in a line of its own, so it can
decide. When a question asks for the last, the oldest or the next one and the
results are messages or events (or the question names a mail):

1. The words that say nothing about which one (`mail`, `when`, `yazdı`) are taken
   out. Up to 2,000 passages with the other words are compared by how much of
   them the title and the fields hold, then without `To` and `Cc`, then with
   the text. The best ones are kept.
2. When no entry holds the words ("dentist" in a Turkish calendar), the title that
   most of the results have is used instead of them.
3. Those left are put in the order of their dates, up to now or from now on. A
   repeated event counts with its last or next time, a cancelled one not at all.

Measured on a made-up archive (400 messages of 25 people, 200 events of 10 kinds
among 139 bills and a set of articles), with today set to the day of the run; the
right message or event in first place, the same with and without a reranker:

| Questions | before | after |
|---|---|---|
| last, oldest and last mail about something, by person (141) | 0.11 | **1.00** |
| last and next event of a kind (50) | 0.02 | **1.00** |
| other wordings, some English (231) | 0.03 | **1.00** |

The list of words in step 1 was completed after a first run of the other wordings
(0.66 to 1.00 per group), so the last line says that they are covered now, not how
well unseen ones are. Questions without "last" or "next" give the same results as
before.

Two later additions. When a passage of another kind holds more of the words than
any event, the question is about that one ("minutes of the last meeting"). And
words that the index does not know count too: a mail of Mehmet Kaya is not the
last mail of Ali Kaya in an index without an Ali.

### The date of one bill of many

> **Replaced.** Both rules of this section were removed after v1.30.2, see
> [RFC 021](plans/021-document-dates.md). An invoice now carries its date as a field.

Two questions still failed when the date is in the text and not in the name of the
file, as in most downloaded bills.

*"elektrik faturası geçen ay ne kadar geldi"* is searched with "Kasım 2026", but
the other words of the question weigh more. A result with a day or month that the
query names now gets 0.3 of the distance between the first and the last score.
The gain is the same from 0.2 to 0.8, and nothing else in the sets changed.

*"en son elektrik faturası"* had nothing to go by. Documents of one form (at least
0.6 of all their different words are in both) are now a series. Only those that hold
what the question says about them take part: "Zeynep's last payslip" is not the
December one of somebody else. Dates are compared with the same words before them;
"Fatura tarihi" counts before "Sözleşme tarihi", and a date of birth never. When
several dates could be meant and they do not agree on the first document, the
results stay as they are.

| Questions, 139 bills and receipts among other files | before | after |
|---|---|---|
| a bill of a month, Turkish (42) | 0.880 | **1.000** |
| a bill of a month, English questions about Turkish bills (30) | 0.631 | 0.642 |
| the last and the oldest bill of a kind (30) | 0.064 | **1.000** |
| questions about 48 articles (298) | 0.926 | 0.926 |

English questions about Turkish bills stay weak without a translation, because the
calendar holds the same dates. `ask` translates them.

### Dates in the answer

Whether the right passage also gives the right answer was tried with a local 9B
model and `gleann ask`. An answer counts as right when the first amount or date it
states is the one in the source; one that says "there is no such bill" and then
lists it does not. "Before" is the search with the entries above, but nothing about
dates in the prompt.

| Questions | before | after |
|---|---|---|
| a bill of last month, two months ago, this month (18) | 0 | **17** |
| the same in English (12) | 2 | **10** |
| the last bill of a kind (6) | 0 | **6** |
| the next appointment of a kind (20) | 5 | **16** |
| the last appointment of a kind (10) | 9 | 10 |
| what someone wrote last, and when (40) | 39 | 40 |
| a phone number (12) | 10 | 11 |
| something that no document says (14) | 13 | 13 |

The prompt says which date the words mean **and which passages hold it**, and for the
last or next one that the first passage is it. The comparison has to be done for the
model: with "last month: November 2026" alone it answered 10 to 12 of the 18, and often
wrote that there was no bill of November and listed one of 24.11.2026 below. The first
and last day of the month in digits made it worse (3 and 5 of 18), as the model took
them for the period of the bill. The model does not answer the same way twice: a set
differed by up to four answers from run to run, so smaller differences mean nothing.

### Worn word statistics

FTS5 does not take deleted rows of a contentless table out of its counters, so
every file saved again made the index look larger. After 1,000 saves in an index of
100 passages, a word that is in all of them scored 2.3 instead of 0, next to 6.6 for
a word that is in one. The rows are now written again from the stored text, without
embedding, when a quarter more was counted than is there.

### Typing errors

A word with a wrong letter finds nothing in the word search and pulls the vector
away. The index knows its own words: one of five letters or more that it does not
hold is replaced by the word it becomes with one letter more, less or different, or
with two swapped, starting with the same letter; of several, the one in most
passages. That holds for the word search, the vector and the reranker, and the
answer says so. Queries with more unknown words than one in three stay as they are
unless all of them have such a neighbour: they are in another language. So do
identifiers and words with digits.

Setup: as for the file names above. One word of each query got one error at random
(a letter missing, doubled, replaced by its neighbour on the keyboard or swapped).

| query | without error | with error before | with error now |
|---|---|---|---|
| SQuAD questions (200) | 0.865 → 0.873 | 0.828 | 0.852 |
| heading (200) | 0.865 | 0.614 | **0.851** |
| project and its own heading (200) | 0.959 | 0.909 | 0.954 |
| project and a common heading (200) | 0.787 | 0.699 | 0.784 |
| kind of bill and month (72) | 1.000 | 0.777 | **0.993** |
| person and kind of paper (60) | 1.000 | 0.971 | 1.000 |
| question about the archive (84) | 0.837 | 0.821 | 0.821 |

The SQuAD questions without an added error gain because some have one of their own.
3,524 other queries in five indexes, among them Turkish ones about code, stay within
0.01. In an index of 80,000 words the look-up takes 3 to 7 ms.

### Turkish typed without Turkish letters

Many people type `saglik sigortasi` for `sağlık sigortası`. The word index holds every
Turkish word without its letters too, so the words are found, but to the embedding
model and the reranker they are other words. In an index with the Turkish word rules a
query without any Turkish letter now gets them back before the search: every word is
written the way most passages write it; one that the index does not hold is written
like the longest known beginning of it, with the ending that vowel harmony asks for
(`kacirdi` after "kaçırmak": "kaçırdı"). Of the 4,144 words of 500 questions 58 % are
right as typed without the letters and 97 % after this. It costs less than a
millisecond. MRR with the letters (all questions of a set) and without them (those
that have any):

| questions | with | without, before | without, now |
|---|---|---|---|
| about Turkish articles (487) | 0.944 | 0.891 | **0.940** |
| kind of document and month (72) | 1.000 | 0.965 | **1.000** |
| person and kind of document (57) | 1.000 | 0.889 | **1.000** |
| about documents of the archive (84) | 0.853 | 0.865 | 0.853 |
| articles, reranked (80) | 0.939 | 0.910 | **0.945** |
| person and kind, reranked (57) | 1.000 | 0.913 | **1.000** |
| about documents, reranked (80) | 0.883 | 0.806 | **0.883** |

A query with a common English word is left alone. Of 1,150 English questions and
headings asked of a Turkish index, 12 had a word changed ("Module" to "Modüle").

### A few keywords

Someone who types two or three words of a passage looks for the passage that
holds them all. Rank fusion put passages first that were second in both lists,
and a passage the vector search did not find could not get past them. When a query
of two or more words (stop words not counted) has passages with all of its words,
but no more than a quarter of the index and no more than 1,000, the vector weight
is now at most 0.2 (0.4 at first, as in the table) and the fusion is by score (`convex`). A question in whole
sentences hardly ever has all its words in one passage: the same results came back
for all our sets of questions.

Setup: multilingual-e5-small, no reranker, MRR / R@5 by file. "Rare" words occur in
2–25 passages, "medium" ones in 10–300; they are drawn at random from one passage,
200 queries for each row and index. The short queries are what a language model
wrote when asked for the keywords or the phrase someone would type to find a
passage. English is SQuAD (2,106 passages), Turkish XQuAD and Wikipedia (1,383),
code this repository without its tests (16,958).

| query | English | Turkish | code |
|---|---|---|---|
| two rare words | 0.463 / 0.63 → **0.782 / 0.98** | 0.325 → **0.926** | 0.488 → **0.850** |
| three medium words | 0.383 / 0.52 → **0.825 / 0.98** | 0.233 → **0.876** | 0.540 → **0.821** |
| two medium words | 0.150 → **0.459** | 0.141 → **0.558** | 0.428 → **0.653** |
| keywords by a language model | 0.942 → 0.957 | 0.964 → 0.983 | 0.844 → 0.856 |
| phrase by a language model | 0.960 → 0.977 | 0.967 → 0.990 | 0.788 → 0.821 |

A reranker judges what a passage is about and undid part of this. For such a query
its order is therefore blended with that of the search, which counts twice (on
code both count the same, as for every query). With mMARCO, 40 queries per row:
rare words 0.643 → 0.803, 0.486 → 0.847 and 0.599 → 0.883; the queries by the
language model stay within one query of what they were. A search over several
indexes merges by score as well: over all three at once, two rare words went from
0.387 to 0.717 in English, 0.443 to 0.968 in Turkish and 0.703 to 0.912 in code.

With 0.4 the passage that holds all words could still stay behind one that lacks
the month: "Kasım 2026 elektrik faturası" gave the bill of July, whose vector is
nearer. MRR by the weight, without a reranker, for the sets above and for searches
by date:

| query | 0.4 | 0.3 | **0.2** | 0.1 |
|---|---|---|---|---|
| two rare words, English / Turkish / code | 0.814 / 0.933 / 0.863 | 0.868 / 0.959 / 0.894 | **0.936 / 0.970 / 0.925** | 0.951 / 0.983 / 0.943 |
| two medium words | 0.507 / 0.555 / 0.686 | 0.561 / 0.568 / 0.721 | **0.601 / 0.579 / 0.762** | 0.632 / 0.595 / 0.792 |
| keywords by a language model | 0.957 / 0.981 / 0.855 | 0.957 / 0.977 / 0.857 | 0.955 / 0.977 / 0.859 | 0.955 / 0.978 / 0.871 |
| phrase by a language model | 0.977 / 0.990 / 0.822 | 0.977 / 0.990 / 0.813 | 0.977 / 0.995 / 0.816 | 0.972 / 0.995 / 0.814 |
| kind of bill and month (42) | 0.696 | 0.814 | **0.880** | 0.880 |
| event and month in a calendar (300) | 0.937 | 0.976 | **1.000** | 1.000 |
| date in digits (80) | 0.942 | 0.956 | **0.969** | 0.981 |
| row of a spending list | 0.962 | 0.962 | 0.957 | 0.953 |

Questions in whole sentences stay as they were. With a reranker (30 to 40 queries of
each kind) the keywords gain 0.01 to 0.12, but for three medium words in Turkish,
which lose 0.02, and the phrases on code lose one query.

### Questions in another language

A Turkish question has few words in common with English text, and those are names
("Panthers") or got there by chance. By rank fusion the passages of the latter
pushed down what the vector search had found, and as rare words they even got
more weight. When fewer than two thirds of the words of a query (three or more,
stop words not counted) occur in the index, the vector weight is now at least
0.85 and the fusion is by score (`convex`), so that names still help. An expanded
query (`--expand`) and identifiers are left alone.

Setup: multilingual-e5-small, no reranker, MRR by file. XQuAD has the same 1,190
questions in both languages; the English index holds the 2,067 paragraphs of the
SQuAD development set, the Turkish one the 240 of XQuAD and 278 articles of the
Turkish Wikipedia. The rule was chosen on a quarter of the questions, the table
shows the others. The code questions are 116 about this repository, translated
into Turkish by hand; all of them are shown, and they were seen while choosing.

| question → text | before | now | same question in the language of the text |
|---|---|---|---|
| Turkish → English documents | 0.479 | **0.624** [+0.123, +0.167] | 0.887 |
| English → Turkish documents | 0.558 | **0.766** [+0.181, +0.232] | 0.939 |
| Turkish → source code | 0.080 | **0.119** | 0.544 |

- **Same language:** no change on the held-out questions (XQuAD and 580 on the
  Wikipedia articles), and none on six small indexes of ten paragraphs, where the
  vocabulary is small.
- **With the mMARCO reranker:** Turkish → English 0.727 → 0.762 (298 questions),
  Turkish → code 0.123 → 0.158.
- **Notice:** the rule also makes the CLI, REST and MCP search say that the text
  is probably in another language. It appeared for 97% of the Turkish questions on
  English text and code, for 75% of the English ones on Turkish text, and wrongly
  for 8 of 3,269 questions in the language of the text.
- **Limits:** an index that holds both languages knows the words of both, so the
  rule does not apply there (see "Both languages in one index" below). On code the
  way to good results is an English query; an agent can translate it, and the
  description of `gleann_search` asks for that.

**Translation.** With `--expand`, and always in `ask`, the chats and the OpenAI
proxy, such a query is translated by the language model
(bonsai-2-9b here, about 0.5 s) and the translation is searched. Compared on the
116 code questions without a reranker:

| searched text | MRR |
|---|---|
| Turkish question | 0.119 |
| + code sketch from the Turkish question (`--expand` before) | 0.308 |
| question and translation (other prompt) | 0.365 |
| **translation** | **0.436** |
| translation + code sketch from the translation (other prompt) | 0.421 |
| English original | 0.544 |

End to end, MRR without and with the mMARCO reranker (a quarter of the XQuAD
questions, those the rule above was chosen on):

| question → text | not translated | translated |
|---|---|---|
| Turkish → source code | 0.119 / 0.158 | **0.433** [+0.232, +0.395] / **0.458** [+0.218, +0.381] |
| Turkish → English documents | 0.630 / 0.762 | **0.741** [+0.064, +0.157] / **0.833** [+0.041, +0.104] |
| English → Turkish documents | 0.751 / 0.849 | 0.779 [−0.005, +0.063] / 0.835 [−0.038, +0.012] |

**Both languages in one index.** Turkish documents next to source code are the
usual case, and there a question found only the text in its own language. Such an
index is now searched for the question and for its translation. The two lists are
merged like those of two indexes, by the raw vector distances and BM25 scores, and
one pool of the usual size is reranked, every passage with the query that found it.
Indexes: `documents` holds one half of the XQuAD paragraphs in Turkish and the
other half in English, among 2,900 passages of other articles; `code` holds the
code of this repository (92% of 18,341 passages) and the Turkish documents above.
End to end with translations by bonsai-2-9b, MRR without / with the mMARCO reranker:

| index | question → text | question only | question and translation |
|---|---|---|---|
| documents | Turkish → English (140) | 0.180 / 0.314 | **0.701** / **0.767** |
| documents | English → Turkish (158) | 0.141 / 0.439 | **0.708** / **0.787** |
| documents | Turkish → Turkish (158) | 0.936 / 0.919 | 0.899 / 0.937 |
| documents | English → English (140) | 0.895 / 0.920 | 0.871 / 0.912 |
| code | Turkish → code (116) | 0.062 / 0.092 | **0.437** / **0.454** |
| code | English → code (116) | 0.561 / 0.576 | 0.553 / 0.568 |
| code | Turkish → Turkish (298) | 0.936 / 0.937 | 0.931 / 0.952 |

- **Same language:** without a reranker some places at the top are lost (−0.005 to
  −0.037), the share of answers among the first five files stays within 0.025. With
  the reranker there is no loss to be seen.
- **Tried and dropped:** ranks instead of raw values, taking turns, choosing one of
  the two lists (all worse for one of the two directions), a lower weight for the
  translation (what same-language questions win, the others lose several times over),
  and reranking 20 passages of each list (twice the time, no better).
- **Which index:** nine common Turkish and eleven common English words tell. A Turkish
  index held the English ones in 0.2% of its passages, an English one the Turkish
  ones in 0.1%; with text in the language it is 77% to 99%, and 19% for source code.
  3% is the limit.
- **Turkish word rules** on such an index cost English questions nothing and help
  Turkish ones (word search alone, `code` index: 0.857 → 0.918).

### Turkish word forms

Turkish puts its grammar into endings ("okul", "okulda", "okullarımızdan"),
and scans or hurried typing lose its letters ("tarafindan"). For a Turkish
query, keyword search therefore also asks for each word without its Turkish
letters and for the words that share its first five letters. Words that are
identifiers are not widened. Only the query changes; indexes need no rebuild.

Measured with multilingual-e5-small, one passage per file, top 10
(**before** → **after**):

| Set | Keyword MRR | Hybrid MRR | Hybrid R@10 |
|---|---|---|---|
| XQuAD-tr, 1190 questions, 240 passages | 0.877 → 0.937 | 0.930 → 0.954 | 0.982 → 0.995 |
| the same, text with scan errors | 0.858 → 0.937 | 0.918 → 0.951 | 0.974 → 0.994 |
| TurHistQuad, 1024 questions, 1213 passages | 0.647 → 0.701 | 0.733 → 0.756 | 0.960 → 0.970 |

- **Letters to keep:** 4 and 5 are equal within noise, 6 and 7 are worse
  (XQuAD-tr keyword MRR 0.929 and 0.924).
- **One query with all forms** ranks worse than before (0.836 on clean text),
  because prose holds a word with and without its Turkish letters and counts
  twice. Code and prose forms are separate queries, and a passage keeps the
  better score.
- **The same for English and code** was measured and left out: on SciFact the
  hybrid MRR stays at 0.689, and on code two rare words fall from 0.747 to
  0.696.

### HyDE details

- **Prompt:** the prompt asks for a short code snippet (signatures,
  identifiers, comments, at most 15 lines) in the index's dominant language.
  The query and the snippet are concatenated for both embedding and BM25.
- **Variants measured offline** (141 tasks, MRR; base 0.486):

  | Variant | MRR |
  |---|---|
  | Snippet, Go hint, qwen3.5:9b, 200 tokens | **0.671** |
  | Snippet, 100 tokens | 0.661 |
  | Snippet, llama3.2:3b | 0.608 |
  | Snippet, no language hint | 0.577 |
  | Identifier list instead of a snippet | 0.532 |
  | RRF of query and expanded rankings instead of concatenation | 0.621 |
  | doc→code bridging (identifiers from the top doc chunks) | 0.339 (rejected) |

- **Two details carry most of the gain end to end:**
  - **Symbol-name boost.** The "query contains symbol name" boost must also
    see the snippet. Without it the gain disappeared (NL −0.01).
  - **Language detection.** The dominant language must ignore vendored paths.
    A prefix sample of this index returned "C" (vendored headers) instead of
    "Go".
- **Identifier queries** are never expanded.
- **The model matters.** End to end, llama3.2:3b gained only MRR +0.03 on
  questions and lost 0.06 on doc-comment paraphrases; with the reranker it
  was no better than the reranker alone. qwen3.5:9b gives the gain above.
  The offline file-level numbers (top-10 distinct files) overstate the
  end-to-end gain (top-10 chunks): +0.185 vs +0.144.

### Reranker strategy grid

Results are MiniLM-L6 in-process (bitllm.c), pool 20, 500 chars, over the
four sets.

| Strategy | ΔMRR | ΔR@1 |
|---|---|---|
| **replace + identifier gate** | **+0.039** | **+0.074** |
| replace, no gate | +0.033 (gen_sym −0.030) | |
| blend 0.7 · reranker + 0.3 · first stage | +0.029 | |
| blend 0.5 | +0.024 | |
| RRF of reranker and first-stage order | +0.009 | |

The identifier gate is now on by default (`SearchConfig.RerankSkipIdentifiers`). The
blend and RRF modes were not kept at the time, because neither beat plain
replacement with this model; see the next section for source code.

Model comparison (replace + gate, same settings):

| Model | NL ΔMRR | Overall ΔMRR | Latency p50 (CPU, incl. search) |
|---|---|---|---|
| ms-marco MiniLM-L6, pooler patched, catalog `ms-marco-minilm-l6` | +0.069 | +0.029 | ~0.41 s |
| ms-marco MiniLM-L6, pooler patched, another Q8_0 base | +0.082 | +0.039 | ~0.41–0.65 s |
| mMiniLMv2-L12 mMARCO (current default, multilingual) | +0.011 | +0.015 | ~0.77 s |

Without the gate, the catalog MiniLM-L6 loses on gen_sym (MRR −0.051,
p=0.02).

`gleann models download ms-marco-minilm-l6` adds the pooler at download.
gleann range-requests the two tensors from the original safetensors and
appends them (`internal/modelcatalog/pooler.go`). The result is byte-identical
to the offline Python patch that was checked for score parity with
PyTorch.

**Community GGUF caveat.** Community ms-marco MiniLM GGUFs lack the BERT
pooler (`cls.weight`/`cls.bias`), and their scores are nearly constant. The
default mmarco-mMiniLMv2 GGUF has the pooler.

**Ollama has no rerank API.** The former Ollama "reranker" compared
embeddings: MRR −0.017, and it crashed for bge-reranker-v2-m3. It now returns
an error that points to `eif` or llama-server `--reranking`.

### Reranker on source code without comments

The sets above ask about gleann's own code, which is full of comments. Here the
questions are first sentences of doc comments, and the comments were removed
from the code before indexing: 1,500 questions, 500 each on gleann, the Go
standard library and the Python standard library (2.6 MB of source each). A hit
is a passage of the right function. Hybrid search with multilingual-e5-small,
pool 20, 500 characters. The settings were chosen on the first 750 questions;
the other 750 confirm them.

| Order of the 20 candidates | ΔMRR, first 750 | ΔMRR, other 750 |
|---|---|---|
| MiniLM-L6 replaces the first stage (default for code up to v1.29.6) | −0.062 | −0.051 |
| MiniLM-L6 and first stage, equal weights | −0.005 | −0.006 |
| mMiniLMv2 mMARCO replaces the first stage | +0.020 | +0.030 |
| **mMiniLMv2 mMARCO and first stage, equal weights (shipped)** | **+0.037** | **+0.038** |

Equal weights means reciprocal rank fusion with k = 10. The 95% interval of the
last row is [+0.024, +0.052] on the other 750 questions. Measured through
`gleann serve`, MRR rises from 0.356 to 0.396 and R@1 from 0.23 to 0.28. On the
116 questions of `gleann_nl.json` whose files are still there, MRR is 0.530
without a reranker, 0.566 with the old default and 0.574 with the new one.

Three other things did not help: 2000 characters instead of 500, passages
without line numbers and path, and one result per function (+0.006).

### Reranker character cut (documents)

The 500-character cut above was chosen on source code with MiniLM-L6. On
natural-language passages it is too short. Setup:
- **Sets:** XQuAD-tr, XQuAD-en, TurHistQuad (MTEB retrieval), first 300
  questions of each; **first stage:** multilingual-e5-small, hybrid;
  **reranker:** mMiniLMv2 mMARCO Q8_0 in process, pool 20; `gleann serve`
  with the cut set per request (`reranker_config.max_doc_chars`).
- **Machine:** shared, load average 6 to 36 while timing, `OMP_NUM_THREADS=6`.
  Treat the latencies as relative (2000 characters took about 1.9 times as long
  as 500 on TurHistQuad); quality is exact.

| characters | XQuAD-tr nDCG@10 | XQuAD-en | TurHistQuad | p50, TurHistQuad |
|---|---|---|---|---|
| no reranker | 0.957 | 0.980 | 0.523 | 39 ms |
| 500 | 0.935 | 0.952 | 0.483 | 698 ms |
| 1000 | 0.973 | 0.979 | 0.550 | 967 ms |
| 1500 | 0.976 | 0.982 | 0.565 | 1198 ms |
| 2000 | 0.975 | 0.982 | 0.572 | 1322 ms |
| no cut | 0.975 | 0.982 | 0.571 | 1349 ms |

With 500 characters the reranker was worse than no reranker on all three
sets. 2000 characters is within 0.001 of no cut on every set (1500 loses 0.006
on TurHistQuad), and about the 512 tokens the model reads, so it is the
default; `rerank_max_chars: 500` keeps the old speed. Source code keeps 500,
the value measured above.

### CPU cost of reranking

Setup:
- **Tasks:** 121 natural-language questions.
- **Reranker settings:** pool 20, 500 characters.
- **Hardware:** i9-13900H, with the process pinned to the given number of
  physical cores (`taskset` + `OMP_NUM_THREADS`).
- **Latency:** end-to-end search per query, measured by `gleann bench`.

| Configuration | MRR | R@1 | p50 | p95 | Peak RSS |
|---|---|---|---|---|---|
| Hybrid, no reranker | 0.49 | 0.35 | 62 ms | 89 ms | 0.44–0.46 GB |
| MiniLM-L6, 1 core (1 thread) | 0.57 | 0.46 | 2.23 s | 2.59 s | 0.50 GB |
| MiniLM-L6, 1 core (2 hyperthreads) | 0.57 | 0.46 | 2.07 s | 2.39 s | 0.51 GB |
| MiniLM-L6, 2 cores (4 threads) | 0.57 | 0.46 | 1.10 s | 1.26 s | 0.58 GB |
| MiniLM-L6, all cores (20 threads) | 0.57 | 0.46 | ~0.4 s | | |
| mMiniLMv2 mMARCO, 1 core (2 hyperthreads) | 0.50 | 0.34 | 4.38 s | 5.07 s | 0.71 GB |
| mMiniLMv2 mMARCO, 2 cores (4 threads) | 0.50 | 0.34 | 2.28 s | 2.60 s | 0.98 GB |

How cost behaves:
- **Cores:** cost falls roughly linearly with physical cores and is about
  linear in the pool size.
- **Memory:** each worker thread loads its own copy of the model, so RSS
  grows with the thread count (MiniLM-L6: 25 MB per copy; mMARCO: 130 MB).

Reranking stays off by default, and is worth it for agents and `ask`. On
a 2-core machine it raises search time from ~60 ms to ~1.1 s per query.

## Measured and not shipped

| Idea | Result | Why not |
|---|---|---|
| Shorter document passages (120 words, 20 overlapping, instead of about 440 tokens) with multilingual-e5-small | a fact in the first 2,000 characters of the results: SQuAD 0.85 → 0.92, XQuAD-tr 0.93 → 0.97; MRR within 0.01. Evidence spread over a paper (227 questions, 80 papers of QASPER): the same in equal text, but in the first ten results 0.40 → 0.33, with the title in the question 0.63 → 0.43 | ten results hold half the text; good for single facts, bad for the rest. `--chunk-size 120 --chunk-overlap 20` sets it for one index |
| Folder names in the word search of source code | 1,032 queries in two indexes: within 0.01 | no gain; the passages name their file already |
| Convex / BB25 score fusion | within noise of RRF at every pool size and α | no gain |
| Semantic-graph neighbour expansion | R@10 −5..−8 points | hurts |
| Topic clusters (kNN graph + multi-level Louvain) | NMI 0.68 vs 0.64 for k-means with the same k; 2–6× faster | useful for browsing, not for retrieval; deferred |
| os-v3 inference-free sparse (instead of BM25) | lexical leg MRR +0.116 vs BM25; hybrid only +0.013 | 65 min CPU indexing for a small hybrid gain |
| ColBERT MaxSim rerank (GTE-ModernColBERT) | MRR +0.06 | 49 min CPU indexing, 857 MB store; the cross-encoder gives the same gain without an index |
| MUVERA FDE | recall of exact top-10 ≤ 0.26 | approximation too weak at feasible sizes |
| LLM listwise rerank (qwen3.5:9b, 20 files) | MRR +0.10 | 2.6 s per query, no better than HyDE + cross-encoder |
| gte-modernbert cross-encoder ⊕ RRF | MRR +0.095 | 11.8 s per query on CPU |
| LLM entity/relation KG for retrieval | MRR +0.017 (n.s.) | 16–38 h to extract a full index |
| Telling from the best reranker score (mMARCO MiniLM-L12, raw) that no passage answers the question | the same question with and without its passage among the results. XQuAD, 298 questions in two languages: AUC 0.96, one score for both languages refuses 5% of the answerable questions and catches 79% of the others. A made-up personal archive (mail, contacts, calendar, bills), 127 questions: AUC 0.72, the same score catches 17% | the passage left behind is somebody else's phone number or the bill of another month, which the reranker finds nearly as good; each kind of question would need a limit of its own |
| Asking the chat model first whether the passages answer the question (a 9B model, probability of its "yes") | 215 questions, each with and without its passage: AUC 0.95, on the made-up personal archive too, where the reranker score had failed. At 0.5 it refuses 12% of the answerable questions and catches 89% of the others | the answer itself already says "not in the documents" in 82% of the cases without the passage. The check would stop about half of the other 37 and silence 7 to 17 good answers, for one more request per question |
