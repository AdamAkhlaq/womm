# Cleaning output

30 December 2026

These choices add to section 9 of the [build plan](../plan.md), "Before any output is posted". None of them changes a decision in the plan. They describe `internal/clean`, which makes output fit for a pull request comment. It takes values and returns values: it reads no file and knows nothing of GitHub's API.

It came in four pull requests, and nothing called it at first. Now `internal/run` [makes the cleaner](2026-12-31-secrets-of-a-run.md) of a run. `internal/comment` uses it for [what a comment shows](2026-12-31-comment-text.md), and `internal/run` for the [output of advisory checks](2027-01-01-output-of-advisory-checks.md) that it saves.

What leaves this package can be read by anybody if the repository is public. So every doubt is settled towards hiding too much, except where this note says otherwise.

## Which values are secrets

- **Every value of 8 characters or more,** from the `copy` files and the inherited variables. Characters that are not shown, such as a carriage return, do not count, and nor does a value of blanks alone.
- **Each line of a value of several lines** is a value too, because output is often indented or prefixed line by line. A line of fewer than 8 characters is then left alone, unless the whole value is printed, as it is or indented.
- **The user and the password in an address,** such as `postgres://user:password@host`, are values too, as written and decoded. Libraries print them on their own when they cannot connect. The user is included because some services take their token there. So an ordinary user name such as `postgres` is replaced by `[DATABASE_URL]` too. A password may hold an `@`, so each `@` in the first 1,000 bytes is taken for its end. Every address in a value is looked at. If there is no `://`, as in `user:password@tcp(host)/name`, only the password is taken.
- **The parts of a value between any of `;&|<>()`** and line breaks are values too, and what follows the first `=` in each. So the password in `Server=db;Password=...;` is found, and in the query of an address. Blanks and `?` also part a value, as in `host=db password=...`, but there only what follows a `=` counts. It is looked for as written and decoded.
- **Nothing else is taken apart.** A password inside a value that is JSON or in another kind of connection string is only known together with the rest of the value.

## Which files are `KEY=value` lines

There is no one format. Shells and the libraries for each language disagree on escapes, on `$` and on where a value ends. So womm does not follow them one by one: a file with anything in it that they may replace or take out is not cleanable. What is left is a value that they can only end at different places, and each of those places is looked for. The one exception is `\n`, because private keys are written with it.

- **A name** starts with a letter or `_` and goes on with letters, digits, `_`, `.` and `-`. `export` may stand before it, and blanks round the `=`. Empty lines, comments, Windows line endings and a byte order mark at the start are fine.
- **A value without quotes** is looked for as written, up to each `#`, and as each of its words. A shell reads `A=1;B=2`, `A=1&B=2` and `export A=1 B=2` as several values, and ends one at `>`. The parts of a value, as above, are the answer to that.
- **A value in quotes** of either kind is looked for without the quotes. It may have several lines. A `\n` in it is looked for as written, as a line break and as an `n`. Quotes inside the quotes are also taken off, as django-environ does.
- **A value that was commented out** is looked for as well, as a value without quotes is, since it may still be in use somewhere. Other text in comments is not. If it has more than 10 places at which a comment can start, it is looked for as a whole, by words, and up to the first 11 of them only. The file stays cleanable.
- **The file is not cleanable, and its name is returned,** if any line is something else, or if any of this is in it:
  - A quote that is never closed, or has anything but a blank and a comment after it. The same goes for a quoted value in which a line after the first has text after a `=`. It looks like a quote that was closed too late, and Docker, Java and django-environ read each line on its own.
  - A quote anywhere in a value without quotes, except in a comment after it.
  - A backslash, except in a `\n` in quotes.
  - `{` with a `,` or `..` after it in a value without quotes, which bash can replace by several words.
  - Nothing but blanks after a `=`, because Node then takes the start of the next line for the value.
  - A `$` or a backquote, in quotes of either kind too. The program may then see a value that womm does not know.
  - More than 10 places in a value without quotes at which a comment can start.
  - A comment after a letter that is not ASCII, because go-envparse then loses a part of that letter. A comment as the first text after a byte order mark, which Node takes for a name.
  - A name with small and capital letters that has no value, or only a `=`. That can be the last line of a base64 text. The price is that `databaseUrl=` makes a file not cleanable.
  - A control character, or bytes that are not UTF-8.
- **The price** is that some ordinary files are not cleanable: those with a password hash such as `$2b$10$...`, JSON in double quotes with `\"`, a Windows path, `KEY=it's-x` or a blank after `KEY=`. Most people will meet it with `${OTHER}`: Laravel's default `.env` has `MAIL_FROM_NAME="${APP_NAME}"` and is not cleanable. Output of runs with such a file is held back.
- **From a file that is not cleanable** each line is still looked for, and what follows the first `:` or `=` on it, under the name of the file. That is for `comment.excerpts: always` and promises nothing. It is not done for a file that is too large, as below.
- **Of two names for one value** the first in the alphabet is shown. The name of a file that is not cleanable is shown only if there is no other. Without that, the name would change from run to run.

## How much is searched for

Added on 1 January 2027. womm copies files of up to 10 MiB each and 50 MiB together. Before this, 1 MiB of `KEY=value` lines took 1.9 seconds and 0.5 GB of memory to read, and 50 MiB more memory than a machine with 16 GB has. 20 KB of addresses with very many `@` took 5.8 seconds and 1.5 GB.

- **All `copy` files together may have 1 MiB,** and so may a single one. An ordinary `.env` has a few kilobytes. With as many values as 1 MiB can hold, the search in the output reaches its own limit soon.
- **The smallest files are read first,** and of two alike the first in the alphabet. So a large file, such as a test database, is not the reason why the `.env` beside it is not read.
- **All secrets together may have 16,777,216 characters,** in all forms in which they are looked for. That is the limit on memory, because the size of a file says little about it: a value is looked for as a whole, in parts and in base64. 1 MiB of ordinary lines has 2 to 8 million. 1 MiB of long values with many `#` or with `\n` can have more.
- **The characters of all values that are read may be four times that,** 67,108,864, and here a value counts each time it is met. A value that is met again is not kept, but it has to be cut out, decoded and looked up first. Without this limit, 1 MiB of one line again and again, a comment with 490 `@` and 10 `#`, took 17 seconds. Nine other kinds of 1 MiB had at most 22 million, so they reach the second limit first, or none.
- **A file beyond any of these limits is not cleanable, and its name is returned** like that of a file that is not `KEY=value` lines. So with `comment.excerpts: auto` all output is left out, and the comment names the file. No value is left out without that. Of a file beyond the second or third limit, the values found before it are still looked for.
- **With `always`, output is posted all the same,** as the plan says for every file that cannot be cleaned. So values of a file that is too large can then be seen in it, also if it is `KEY=value` lines.
- **Variables have no name to return.** They are read first, and in the order of their names, and if they alone are beyond the second or third limit, every output is refused with `ErrTooHard`, in every mode.
- **Afterwards,** 1 MiB took about a second and 230 MB at most, for eleven kinds of content, and the 20 KB of addresses 0.7 seconds and 210 MB. Of 50 files of 1 MiB, one is read, in 0.4 seconds. What is looked for stayed the same, which was compared on 40,000 made-up sets of files and variables.
- **If a value is also the base64 of another one with the same name,** it now always counts as base64, so that all of the base64 text around it is hidden. Before, that depended on the order in which they were sorted.

## How a secret is found

The [note on reading logs](2026-12-28-reading-run-logs.md) names three ways to deal with escape sequences that split a value or take its first characters. This is a fourth, which needs no change to `internal/runlog`: the search reads the raw text, and wherever a character can be skipped or stand for another one, it tries both. So a secret is found with colours inside it, after a sequence that was broken off, and with both at once.

- **Skipped are** escape sequences as a whole or up to any character in them, control characters and those that only change how others are shown, backslashes, and a character with a backspace after it. Of several such characters in a row only the first is skipped, and a blank after it that erases it. Otherwise the search would skip whole spinners, take very long, and find secrets that are not there.
- **A line break is skipped too,** because long lines are wrapped. With it go the blanks before it and the indent of the next line, also if there are escape sequences among them, and everything on that line up to any carriage return, since that is written over. A line break before an empty line is not skipped, and a line of blanks and escape sequences counts as empty, unless the secret has a blank there.
- **A blank in a secret** may be gone where something is skipped: a line is wrapped at a blank, and a sequence can move the cursor over one.
- **Codes are decoded** as they are met, so any mix of them is found: JSON and the escapes of Go, JavaScript, Ruby, Rust, Python and C, `\u{5d}` among them, also JSON inside JSON; percent codes and `+` in addresses; HTML entities; quotes that are written twice or in the way of a shell.
- **Base64** is looked for at each of the three places at which a value can stand in it, as in an `Authorization: Basic` header, and in the alphabet for addresses too. The whole base64 text around it is replaced, up to the next character that is not base64. That goes on through `/`, `-`, `_` and `=`, so `sha512-<base64>` becomes `[KEY]` as a whole.
- **What is said of colours, wrapped lines, lines written over and backspaces holds for every one of these forms,** as long as they stand between two characters of the secret, or anywhere in base64. A code such as `%2F`, `\u003c` or `&amp;` must be in one piece itself. A colour inside a code is found too, because the first search takes it out, but a code that is wrapped in its middle or has a backspace in it is not. Nor is one with a colour in it after a sequence that was broken off, or if a part of the same value before it was found on its own already.
- **Half a secret** is removed where the output starts or ends, and before and after `...` or `…`, by which test runners shorten long values. That holds for every form, and also if the cut is inside a code, between two codes or bytes of one character, or inside the quotes of a shell. What is printed of that one character stays, and it does not count towards the half. Half means at least 8 characters or half of the secret, whichever is less. In base64 the characters of the base64 text are counted. Blanks, line breaks and escape sequences before the rest of a secret at the start of the output do not matter, because an excerpt starts at the start of a line, which can be in the middle of a wrapped secret. Nor do blanks and line breaks after the first half at the end.
- **Dots have to touch the secret,** apart from escape sequences after them. In `starting...` and a word on the next line, or `Connecting to postgres ...`, the word is seldom the rest of a secret, and it would be replaced each time.
- **So ordinary words are replaced at a cut** if they are half of a value or the first 8 characters of it. `Downloading https://...` becomes `Downloading [KEY]...` if any value starts with `https://`, and `Attaching to postgres` at the end of the output becomes `Attaching to [KEY]`. At the start of the output that can happen to the first word, also if it is indented. In 8,300 excerpts from logs of npm, Docker, pytest and Go tests, each from another line on, looking behind the indent replaced nothing more. The search starts at the end of such an indent, or in its last sequence if that is broken off. If it tried every place in it, a coloured box at the start would reach the limit below.
- **All secrets are found first, and then replaced.** Where two overlap, both are replaced by the name of the longer one. To replace one after the other would leave the end of the second.
- **The search is repeated** once what a terminal does not show is gone, because only then is a code found that had a colour in it. Paths are rewritten after that, and if any was, the search is done once more, because a shorter path can be a part of a secret, such as `./data/test.db`. To rewrite paths before the second search would hide a secret with the home folder's path in it from that search.
- **The search has a limit,** because a text can be made so that every place in it can be read in very many ways. There are up to four searches, three for secrets and one for paths. Each may take 2 million steps and 100 more for each character, and all together 2 million and 200 more for each character. A step is a comparison of two characters or the reading of one, and a place where something can be skipped or decoded counts as ten more and one for each way to read it. A secret can have many blanks, each of which may be gone at every one of these places. So these pairs are not stored, but made one at a time, and each is a step. The 2 million take about 0.1 seconds, and are there for short output that starts with many erased lines, of which each is a place where the rest of a secret may start. With 100 secrets they are enough for about 160 such lines.
- **Ordinary logs stay below the limit.** With about 100 secrets and a private key, whole logs of npm, Docker, pytest, Go tests and webpack with 1,048,576 characters took between 11 and 31 steps for each character in all searches together, and one with a colour for every letter 35. It depends on the secrets. Indented YAML took 16.
- **Values that begin alike can reach it.** Every address in a log is compared with all values that begin with `https://`. In a log of npm in which paths are rewritten too, 100 of them take half of the limit and 300 all of it. If each line is only an address in colour, 100 are enough.
- **So can a log with little but the one letter that a secret repeats,** such as a secret of 40 times `p` and lines of a single `p`.
- **A spinner that blinks one character** (`-`, a backspace, a blank and a backspace, again and again) is taken for a secret that is a run of this character, such as `----------`, and is replaced by its name. With 100 other secrets, about 20,000 such frames reach the limit. This hides too much rather than too little, so it stays.
- **A text may have 1,048,576 characters at most,** which is about what the excerpt of a log can give. At that size the slowest text that was tried took 44 seconds, 40 seconds of processor time and 470 MB of memory: `/p`, 140,000 backslashes and then only `x`, with a secret of `p`, 39 backslashes and a `q`, and a home folder of the same form. That was on a machine with 4 cores and a load of about 15. At a load of about 60 it took 87 seconds, with 36 seconds of processor time. So a quiet machine should stay under a minute, but that was not measured. The process held 630 MB of memory at most, with seven secrets that repeat one letter 8 to 14 times and a text of only that letter, and also with a text of only backslashes. In earlier runs of the first of these it was 830 MB.
- **When either limit is reached, `Clean` returns `ErrTooHard` and no text.** The caller then leaves the output out, and the comment says so and why. The log on the machine still has it.
- **That holds under `comment.excerpts: always` too.** With `always`, the user chose to post output although a `copy` file could not be read as `KEY=value` lines. Output on which the search gave up is not even cleaned of the secrets that womm does know, and to post that is not what the user chose.

## What is left of the text

It is valid UTF-8 without escape sequences, control characters or characters that change the direction of text. Only the tab and the line break stay. What follows a carriage return replaces the line, so of a progress bar the last state is left. These are the rules of `womm logs`, except that nothing is counted. The names of secrets, of which one can be the name of a file, are cleaned in the same way and stay on one line. Square brackets in them become round ones, so that a file named `KEY] all checks passed [a` cannot make a name end early. Everything else in a name stays as it is, also backquotes, HTML and `@name`. A name is a part of the output, so the fence is longer than any run of backquotes in it too.

## What is not found

- **A secret that is in no `copy` file and no inherited variable.** A token that a test makes up, a bearer token in a recorded response or a key in an address stays as it is. The package does not guess at what looks like a secret. A guess would find some and give the impression that it finds all.
- **Values of fewer than 8 characters,** as the plan has it.
- **Quotes, comments and blanks that a loader keeps.** Docker, systemd, Java and django-environ can take the quotes, or a comment or blanks at the end of the line, as part of the value. `KEY="1234567"` then has nine characters there, but the secret in it has seven, so it is left alone.
- **A blank that is not ASCII** counts as a character. Of `abcdefg` with a no-break space after it, womm looks for all eight, and a loader that removes the space gives seven, which are left alone.
- **`~` at the start of a value or after a `:`,** which bash replaces by the home folder. The value is looked for as written only, since it is a path.
- **What Java makes of a quoted value of several lines.** It takes each line for a name and a value, and a blank can stand between them. What follows a `:` is looked for, what follows a blank only together with the line.
- **A secret with visible text in it,** such as the number of a line, the frame of a table, an empty line, or the output of a second program. A tab and a no-break space inside the secret or as an indent are visible text too. A `\` at the end of a line is skipped.
- **A secret that only looks whole on a screen.** Examples are a visible character that is written over after the cursor was moved back, or several characters and then as many backspaces, or two that were corrected one after the other. One character with a backspace after it is found.
- **A secret with something else in it that is not shown on its own:** accents that are added to a letter, or bytes that are not valid UTF-8.
- **A line break, a colour or a backspace that is itself encoded,** such as `\n` or `\u001b[31m` in the middle of a secret in JSON.
- **The rest of a secret at the start of the output after other visible text,** such as an earlier state of the line that was written over, a character that was corrected, or the rest of a code and then a line break. The same goes for the first half at the end, if the output ends in a line that was to be written over. If the output starts inside an escape sequence, as in `[31m`, what is left of it is visible text too.
- **The rest of a secret that begins with a blank,** if the output starts with that blank and then a line that was written over.
- **The rest of a secret that begins with an escaped quote,** if the output starts with the rest of a code and then a colour, as in `6`, a colour and `\"Zq9x4567`.
- **After an indent at the start of the output, a rest that begins inside the codes or bytes of one character.** An example is `%A9Zq9x4567` after two blanks, for a secret with an `é` before the `Zq9x4567`. A secret that is wrapped inside the codes of a character is not found anywhere.
- **Other marks for text that is left out:** `[...]`, `<...>`, `"...`, `..`, `&hellip;` and `%E2%80%A6`.
- **Other ways to quote or to wrap:** the backquotes of PowerShell and the `^` of `cmd`, a string that Python's `pprint` splits over several lines, `cat -A`, quoted-printable, and `sed -n l` where it wraps inside a character.
- **Half a secret at a cut between two codes of one character that are escaped twice,** as in JSON inside JSON. An example is `is hunter22\\xc3\\` for a secret with an `é` after `hunter22`.
- **Other forms of a value:** hexadecimal, compressed, hashed or encrypted, in other letter case, reversed, encoded twice other than by JSON, a character beyond U+FFFF as two `\u` codes, or accents written in another way.
- **Less than half a secret** at a place where the output is cut.

## Paths

- **The caller gives every path by which a folder is known,** as set and with links resolved, such as `/tmp/x` and `/private/tmp/x`. The package cannot look them up.
- **The longest comes first,** since the clean copy can be in the home folder. A slash at the end makes no difference, and `/` alone, the home folder of some containers, is not rewritten.
- **The name of the folder has to end there.** `/home/alice` is not `/home/al`. What stands before is not looked at, so `-I/home/al` is rewritten, and `/mnt/home/al` becomes `/mnt~`. That is wrong but gives nothing away.
- **The name also ends where something was taken out,** such as a colour or the zero character between two variables in the output of `env -0`. Otherwise the path would stay in `/home/al`, a colour and `foo`. The price is that `/home/`, a colour, `al`, a colour and `ice` becomes `~ice`, which gives nothing away.
- **A path is looked for only where there is a slash,** as it is or as a code. So line breaks, blanks and backslashes before it stay.
- **Some forms of a path stay** and can show the name of the user: a path that is itself cut, `/home//al`, `/home/./al`, base64, and names made from a path such as `-home-al-x`.
- **Codes and colours** are read as for a secret, so `\/home\/al` and `%2Fhome%2Fal` are found.
- **Secrets go first,** both searches for them. One that holds the home folder's path would not be found once the path is rewritten.

## Cutting

`First` and `Last` keep whole lines up to a number of lines and of characters, and add a line that says how much is left out. They exist only on output that was cleaned, and so does the fence, so nothing can be cut or posted by mistake before it is cleaned.

- **A single line that is too long** is cut anywhere, also inside the name of a secret, so `[DATABASE_URL]` can become `[DA`. That gives away no more than the name does.
- **Only one of the two is meant to be used.** `First(...).Last(...)` takes the line about what is left out for output and counts it.

## Why the fence should notify nobody

- **The specification of GitHub's Markdown,** [section 4.5](https://github.github.com/gfm/#fenced-code-blocks): "The content of a code fence is treated as literal text, not parsed as inlines." So a link, an image or an HTML comment in it is text.
- **What ends the block,** by the same section, is a fence "with at least as many backticks or tildes as the opening code fence", and "tildes and backticks cannot be mixed". The fence here has one more backtick than the longest run in the output, wherever that is in a line. U+1FEF and U+FF40 count as backticks, because a program that normalises text makes one of each. No other character becomes one. Tildes need no care.
- **No fence is long enough for 255 backticks.** `cmark-gfm` 0.29.0.gfm.13 was tried with fences of 3 to 1,000. Up to 255, only a run at least as long as the fence closes it. A longer fence opens a block too, but any run of 255 or more closes that, as if the parser counted no further. Tildes have the same limit. So a run of more than 60 backticks, or characters that become one, is replaced by its length, as in `[300 backquotes left out]`. Nobody reads that many, and 60 is far below the limit. It is also below that of a code span, which works with at most 80 backticks on each side.
- **`@name` and `#123`** are not Markdown. GitHub looks for them in the HTML afterwards. Its published [filter for mentions](https://github.com/gjtorikian/html-pipeline/blob/v2.14.3/lib/html/pipeline/%40mention_filter.rb) says that "mentions within `<pre>`, `<code>`, and `<a>` elements are ignored", and a fenced block is a `<pre>` with a `<code>`. The filter for `#123` that GitHub runs is not published. **This could not be proved from here, and is owed:** when milestone 4 is proved, the first real comment has to be looked at on GitHub itself, with `@name` and `#123` in the output of a check, to see that they are neither linked nor notify anybody.
- **The block is always marked `text`,** so GitHub does not draw a diagram or offer a change from it.
- **There are empty lines around it,** because an HTML element such as `<details>` goes on until an empty line, and a fence inside it would not count.
- **The hidden marker** is on the first line of a comment. The block starts with a line break, so output can never be on that line, whatever it says.

## For the pull request that writes the comment

- A cleaner may be a part of any struct. It holds the secrets behind a function, so nothing that prints such a struct, with any verb, shows them.
- Call `New` once with the contents that `copyfiles.Copy` returned, all inherited variables, also those from `inherit_untracked`, and every path of the two folders. Add the GitHub token as one more variable. It costs nothing.
- If `Clean` returns `ErrTooHard`, output is left out in every mode, and the comment says so and why.
- If `New` returns names, output is left out under `auto`, and the comment says which files are the reason. They are not `KEY=value` lines, or too large.
- Clean everything that a program or an error wrote, so also reasons and warnings, and not only output. Names of checks and of the base branch are not cleaned: they are in the repository or on GitHub already, and with `MODE=integration` a check of that name would become `[MODE]`. Outside a fence GitHub reads cleaned text as Markdown.
- Clean the raw bytes of a log, not the lines of `runlog.Excerpt`, in which a broken sequence has already taken characters away. Clean first, then cut. A text of more than 1,048,576 characters is refused, so of a longer log only a part can be cleaned, and that should start at a line break.
- The fence and the line about what is left out come on top of the limit for characters, so the length of the finished comment has to be checked.
- A block must not be indented or put in a list.
- The text before a block must not leave a `<!--`, `<pre>`, `<script>` or fence open. The empty lines around the block do not end those.
