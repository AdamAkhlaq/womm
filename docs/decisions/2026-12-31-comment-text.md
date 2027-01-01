# The text of the pull request comment

31 December 2026

These choices add to section 9 of the [build plan](../plan.md), "The pull request comment". None of them changes a decision in the plan. They describe `internal/comment`, which takes values and returns text: it reads nothing and calls nobody. `internal/report` [calls it](2027-01-01-filling-in-the-comment.md). `internal/github` finds the comment and writes its first line, the hidden marker.

## Text from outside

Names of checks, the base branch, the account, the version, reasons and warnings come from the project or from GitHub. Each of them gets into the comment through one function only, which returns a code span.

- **Why a code span:** what is in one is shown as it is, by [section 6.3](https://github.github.com/gfm/#code-spans) of GitHub's specification. Only an HTML tag or an automatic link that begins before it could take its first backtick, and the comment has neither. So no link, image, HTML comment or element works in it. Escapes such as `&#64;` are turned into the character again before GitHub looks for mentions, so they do not protect there.
- **This was tried** with `cmark-gfm`, the parser that GitHub publishes, on 20,031 hostile and random texts in every field at once. Outside the spans each result was the same as with a harmless word. The parser is no dependency of womm.
- **A backtick becomes `'`,** so nothing can end the span. So do U+1FEF and U+FF40, of which a program that normalises text makes a backtick. `cmark-gfm` does not, and nothing shows that GitHub does, but git accepts both in the name of a branch. So the span always has one backtick on each side, and the limit on long runs in the note on cleaning output does not matter here.
- **`|` becomes `¦`,** and so does U+FF5C, because a table is split into cells before spans count. `\|` would be the usual way, but then a backslash before it matters too.
- **Line breaks, tabs and other blanks become one blank,** and control characters and those that change the direction of text go. An empty text is shown as `(none)`.
- **A text is cut** after 100 bytes, and a reason or a warning after 300, with `…` at the end.
- **Commits** have to be 40 hexadecimal digits. Numbers, times and all sentences are the package's own.
- **What stays possible:** a name can say something false, such as `all checks passed`, but only inside its span and its cell. Accents piled on one letter can cover the line above. A text such as `#ff0000` may get a small sample of its colour.
- **`@name` and `#123` should notify nobody** and not be linked, because GitHub's published [filter for mentions](https://github.com/gjtorikian/html-pipeline/blob/v2.14.3/lib/html/pipeline/%40mention_filter.rb) leaves out what is in a `<code>` element. As for the fence in the [note on cleaning output](2026-12-30-cleaning-output.md), **this could not be proved from here, and is owed:** the first real comment has to be looked at on GitHub, with both in a code span and in a fence.
- **Secrets** are removed from reasons and warnings before anything else. If one of them cannot be searched, it is left out, and the comment says so. Names of checks and of the base branch are not cleaned: they are in the repository or on GitHub already, and with `MODE=integration` a check of that name would become `[MODE]`.

## What the comment never says

A report that contradicts itself is an error and gives no comment. So a mistake in the caller cannot turn into a comment that says "passed". The run has passed only if there is a blocking check, and each blocking check, setup, `before` command and `versions` command has passed. That has to agree with what the caller says. The mark has to fit too: a merge result is never marked, a run that passed is not marked as failed, and the other way round. Setup can only be given as not needed if every check was reused.

## What it shows

- **Rows** for each check and for setup. `before`, `after` and `versions` commands have one only if they did not pass. One of `after` says that it is only a warning.
- **A reused result** has the time it took when it really ran, and when that was. If that time is not known, there is a `-`. Times are in UTC and say so.
- **If the commit could not be marked, or nobody knows whether it was,** the comment says so, and that GitHub may still show an earlier result.
- **Warnings come before the table,** where they are seen. Right before the list with the commit they would become one list with it.
- **Plain words,** without the "LGTM" of the terminal, since a reader may not know womm.
- **"From a developer's machine"** is what the plan says. For the fallback in GitHub Actions it is not true. Milestone 6 decides that.

## Output

- **Which output is shown:** the last 40 lines of each check that failed or timed out, and the last 200 of each advisory check that ran, whatever came of it. The plan gives the 200 lines without saying which. The last ones fit what it says of failures, and a tool that reviews usually ends with its result.
- **A failed setup, `before`, `versions` or `after` command shows its last 40 lines too.** The plan speaks only of "any failed check's output". But a run that failed in setup started no check, and its comment would not say why it failed.
- **Clean, then cut, then fence.** A secret at the place of the cut would otherwise be left in part. The block is closed after the cut, never indented and never in a list.
- **No output is shown** with `comment.excerpts: never`, and with `auto` if a `copy` file could not be read as `KEY=value` lines. The comment names up to 10 of these files. `always` shows it all the same.
- **An output that cannot be searched for secrets is left out in every mode,** also with `always`, as the note on cleaning output decided.
- **Everything that is missing is said:** lines left out in the block itself, and in a sentence if womm did not keep the output, if its log could not be read, if the run has more output than womm reads for one comment, if only its end was read, if its last line was too long to be read at all, if the comment had no more room, or if one of the reasons above holds.

## Its length

The plan allows 60,000 characters, and 100 of them are left for the marker line. The package counts bytes, which are never fewer than characters. There are at most 100 rows and 20 warnings, and then "and N more". If there are more rows, those that did not pass come first, so they are the last to be left out. The counts in the first line are about all of them, and "failed" there counts the checks that ran and failed and those that could not be started, and not those that womm did not come to start. That takes less than three quarters of the allowed length, and the rest is for output.

The room for output goes first to the blocking checks that failed, then to setup, `before`, `versions` and `after` commands that failed, and then to advisory checks. Each of these three groups gets only what the one before it left, so a long review can never push out why a check failed. Within a group all get the same, and what one does not need goes to the others. An output that does not fit loses more of its first lines. If not even 100 characters of it fit, it is left out, and a sentence counts these. Once fewer than 100 bytes are left, no further output is cleaned, and even a short one is left out. So too much output leads to less output and never to no comment.

## For the pull request that calls it

- `Output` is the raw end of the log, from the start of a line on and with at most 1,048,576 characters. It must not be cleaned before: what is cleaned twice can lose more, and what was cut before it was cleaned can show half a secret. `Text` saves the cleaned text nowhere, and only the end that may be shown stays in memory.
- If the last line of the log is longer than that, there is no `Output` that starts with a line. Then `Output` is empty and `Earlier` is set, and the comment says that the last line is too long to be read. It is no error, because an error would mean no comment at all.
- Each output is cleaned as a whole, which takes up to about a second for an ordinary log of that length. So a run with many failed checks and long logs takes that much longer to post. What bounds it is that at most 100 rows are shown, that each output has its limit of steps, as the note on cleaning output says, and that everything in one comment together may take 1,000 million steps. Without the last, 100 logs that are made to be slow could take over an hour. With it, four kinds of them took between 18 and 81 seconds.
- 1,000 million steps are enough for about 27 to 90 ordinary logs of full length with 100 secrets, and for many more with fewer secrets. The checks that failed are cleaned first. What comes after the limit is left out, and the comment says that it cannot be searched for secrets.
- A reused check is given as passed and reused. A reused advisory check can be given as failed too. Its log can be gone by then. Since 1 January 2027 its record has the [cleaned end of its output](2027-01-01-output-of-advisory-checks.md).
- A check that was not selected is no row.
- If `Text` returns an error, the caller has to show it: an older comment may still say that the run passed.
