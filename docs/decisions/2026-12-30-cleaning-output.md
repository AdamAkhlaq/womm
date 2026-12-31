# Cleaning output

30 December 2026

These choices add to section 9 of the [build plan](../plan.md), "Before any output is posted". None of them changes a decision in the plan. They describe `internal/clean`, which makes output fit for a pull request comment. It takes values and returns values: it reads no file and knows nothing of GitHub's API.

**The package comes in four parts, and nothing may call it before the fourth is merged.** The first says which values are secrets, and which `copy` files cannot be cleaned. The second finds and removes the secrets. The third, this one, finds them in encoded forms and where output is cut. The fourth rewrites paths, and cuts and fences the output.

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
- **From a file that is not cleanable** each line is still looked for, and what follows the first `:` or `=` on it, under the name of the file. That is for `comment.excerpts: always` and promises nothing. It is not done for a file over 1 MiB.
- **Of two names for one value** the first in the alphabet is shown. The name of a file that is not cleanable is shown only if there is no other. Without that, the name would change from run to run.

## How a secret is found

The [note on reading logs](2026-12-28-reading-run-logs.md) names three ways to deal with escape sequences that split a value or take its first characters. This is a fourth, which needs no change to `internal/runlog`: the search reads the raw text, and wherever a character can be skipped or stand for another one, it tries both. So a secret is found with colours inside it, after a sequence that was broken off, and with both at once.

- **Skipped are** escape sequences as a whole or up to any character in them, control characters and those that only change how others are shown, backslashes, and a character with a backspace after it. Of several such characters in a row only the first is skipped, and a blank after it that erases it. Otherwise the search would skip whole spinners, take very long, and find secrets that are not there.
- **A line break is skipped too,** because long lines are wrapped. With it go the blanks before it and the indent of the next line, also if there are escape sequences among them, and everything on that line up to any carriage return, since that is written over. A line break before an empty line is not skipped, and a line of blanks and escape sequences counts as empty, unless the secret has a blank there.
- **A blank in a secret** may be gone where something is skipped: a line is wrapped at a blank, and a sequence can move the cursor over one.
- **Codes are decoded** as they are met, so any mix of them is found: JSON and the escapes of Go, JavaScript, Ruby, Rust, Python and C, `\u{5d}` among them, also JSON inside JSON; percent codes and `+` in addresses; HTML entities; quotes that are written twice or in the way of a shell.
- **Base64** is looked for at each of the three places at which a value can stand in it, as in an `Authorization: Basic` header, and in the alphabet for addresses too. The whole base64 text around it is replaced, up to the next character that is not base64. That goes on through `/`, `-`, `_` and `=`, so `sha512-<base64>` becomes `[KEY]` as a whole.
- **What is said of colours, wrapped lines, lines written over and backspaces holds for every one of these forms,** as long as they stand between two characters of the secret, or anywhere in base64. A code such as `%2F`, `\u003c` or `&amp;` must be in one piece itself. A colour inside a code is found too, because the first search takes it out, but a code that is wrapped in its middle or has a backspace in it is not.
- **Half a secret** is removed where the output starts or ends, and before and after `...` or `…`, by which test runners shorten long values. That holds for every form, and also if the cut is inside a code, between two codes or bytes of one character, or inside the quotes of a shell. What is printed of that one character stays, and it does not count towards the half. Half means at least 8 characters or half of the secret, whichever is less. In base64 the characters of the base64 text are counted. Blanks, line breaks and escape sequences before the rest of a secret at the start of the output do not matter, because an excerpt starts at the start of a line, which can be in the middle of a wrapped secret. Nor do blanks and line breaks after the first half at the end.
- **Dots have to touch the secret,** apart from escape sequences after them. In `starting...` and a word on the next line, or `Connecting to postgres ...`, the word is seldom the rest of a secret, and it would be replaced each time.
- **So ordinary words are replaced at a cut** if they are half of a value or the first 8 characters of it. `Downloading https://...` becomes `Downloading [KEY]...` if any value starts with `https://`, and `Attaching to postgres` at the end of the output becomes `Attaching to [KEY]`. At the start of the output that can happen to the first word, also if it is indented. In 8,300 excerpts from logs of npm, Docker, pytest and Go tests, each from another line on, looking behind the indent replaced nothing more. The search starts at the end of such an indent, or in its last sequence if that is broken off. If it tried every place in it, a coloured box at the start would reach the limit below.
- **All secrets are found first, and then replaced.** Where two overlap, both are replaced by the name of the longer one. To replace one after the other would leave the end of the second.
- **The search is repeated** on what is left. The first search looks past nearly everything that is taken out. The second finds a code that had a colour in it, and part four needs it once paths are rewritten.
- **The search has a limit,** because a text can be made so that every place in it can be read in very many ways. Each of the two searches may take 100,000 steps and 100 more for each character. A step is a comparison of two characters or the reading of one, and a place where something can be skipped or decoded counts as ten more and one for each way to read it. A secret can have many blanks, each of which may be gone at every one of these places. So these pairs are not stored, but made one at a time, and each is a step.
- **Ordinary logs stay below the limit.** With about 100 secrets and a private key, whole logs of npm, Docker, pytest, Go tests and webpack with 1,048,576 characters took between 11 and 23 steps for each character, and one with a colour for every letter between 33 and 43. It depends on the secrets. Indented YAML took at most 15. The spinners of pip and conda took between 9 and 15. With one secret nearly all of them took 1 or 2.
- **Values that begin alike can reach it.** Every address in a log is compared with all values that begin with `https://`. In a log of npm, 100 of them take half of the limit and 300 all of it. If each line is only an address in colour, 100 are enough.
- **So can a log with little but the one letter that a secret repeats,** such as a secret of 40 times `p` and lines of a single `p`.
- **A spinner that blinks one character** (`-`, a backspace, a blank and a backspace, again and again) is taken for a secret that is a run of this character, such as `----------`, and is replaced by its name. With 100 other secrets, 4,000 such frames reach the limit. This hides too much rather than too little, so it stays.
- **A text may have 1,048,576 characters at most,** which is about what the excerpt of a log can give. At that size the slowest text that was tried took 16 seconds for one search on a machine with other work: only `%`, with a secret of 96 times `%` and a `q`. A text that stays just below the limit in both searches takes twice as long. The process held 760 MB of memory at most, with seven secrets that repeat one letter 8 to 14 times and a text of only that letter. For a text of characters that are not shown it was 600 MB. A secret with 90 blanks and a sequence as long as the whole text took 110 MB and 4 seconds.
- **When either limit is reached, `Clean` returns `ErrTooHard` and no text.** The caller then leaves the output out, and the comment says so and why. The log on the machine still has it.
- **That holds under `comment.excerpts: always` too.** With `always`, the user chose to post output although a `copy` file could not be read as `KEY=value` lines. Output on which the search gave up is not even cleaned of the secrets that womm does know, and to post that is not what the user chose.

## What is left of the text

It is valid UTF-8 without escape sequences, control characters or characters that change the direction of text. Only the tab and the line break stay. What follows a carriage return replaces the line, so of a progress bar the last state is left. These are the rules of `womm logs`, except that nothing is counted. The names of secrets, of which one can be the name of a file, are cleaned in the same way and stay on one line.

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
- **Other marks for text that is left out:** `[...]`, `<...>`, `"...`, `..`, `&hellip;` and `%E2%80%A6`.
- **Other ways to quote or to wrap:** the backquotes of PowerShell and the `^` of `cmd`, a string that Python's `pprint` splits over several lines, `cat -A`, quoted-printable, and `sed -n l` where it wraps inside a character.
- **Other forms of a value:** hexadecimal, compressed, hashed or encrypted, in other letter case, reversed, encoded twice other than by JSON, a character beyond U+FFFF as two `\u` codes, or accents written in another way.
- **Less than half a secret** at a place where the output is cut.
