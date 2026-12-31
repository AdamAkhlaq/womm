# Cleaning output

30 December 2026

These choices add to section 9 of the [build plan](../plan.md), "Before any output is posted". None of them changes a decision in the plan. They describe `internal/clean`, which makes output fit for a pull request comment. It takes values and returns values: it reads no file and knows nothing of GitHub's API.

**The package comes in four parts, and nothing may call it before the fourth is merged.** The first says which values are secrets, and which `copy` files cannot be cleaned. The second, this one, finds and removes the secrets. The third finds them in encoded forms and where output is cut. The fourth rewrites paths, and cuts and fences the output.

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

The [note on reading logs](2026-12-28-reading-run-logs.md) names three ways to deal with escape sequences that split a value or take its first characters. This is a fourth, which needs no change to `internal/runlog`: the search reads the raw text, and wherever a character can be skipped, it tries both to skip it and not to. So a secret is found with colours inside it, after a sequence that was broken off, and with both at once.

- **Skipped are** escape sequences as a whole or up to any character in them, control characters and those that only change how others are shown, and a character with a backspace after it. Of several such characters in a row only the first is skipped, and a blank after it that erases it. Otherwise the search would skip whole spinners, take very long, and find secrets that are not there.
- **A line break is skipped too,** because long lines are wrapped. With it go the blanks before it and the indent of the next line, also if there are escape sequences among them, and everything on that line up to any carriage return, since that is written over. A line break before an empty line is not skipped, and a line of blanks and escape sequences counts as empty, unless the secret has a blank there.
- **A blank in a secret** may be gone where something is skipped: a line is wrapped at a blank, and a sequence can move the cursor over one.
- **All secrets are found first, and then replaced.** Where two overlap, both are replaced by the name of the longer one. To replace one after the other would leave the end of the second.
- **The search is repeated** on what is left. The first search looks past everything that is taken out, so the second should find nothing. It is there in case the first has a gap, and part four needs it once paths are rewritten.
- **The search has a limit,** because a text can be made so that every place in it can be read in very many ways. Each of the two searches may take 100,000 steps and 50 more for each character. A step is a comparison of two characters or the reading of one, and a place where something can be skipped counts as ten more. Logs of npm, Docker, pytest, Go tests and webpack took between 4 and 14 steps for each character with about 100 secrets.
- **300 values that begin alike reach it.** Every address in a log of npm is compared with all values that begin with `https://`. With 100 of them that takes half of the limit, and with 300 all of it.
- **A text may have 1,048,576 characters at most,** which is about what the excerpt of a log can give. At that size the slowest text that was tried took 3 seconds, and up to 5 on a busy machine. The process held 270 MB of memory at most.
- **When either limit is reached, `Clean` returns `ErrTooHard` and no text.** The caller then leaves the output out, and the comment says so and why. The log on the machine still has it.
- **That holds under `comment.excerpts: always` too.** With `always`, the user chose to post output although a `copy` file could not be read as `KEY=value` lines. Output on which the search gave up is not even cleaned of the secrets that womm does know, and to post that is not what the user chose.

## What is left of the text

It is valid UTF-8 without escape sequences, control characters or characters that change the direction of text. Only the tab and the line break stay. What follows a carriage return replaces the line, so of a progress bar the last state is left. These are the rules of `womm logs`, except that nothing is counted. The names of secrets, of which one can be the name of a file, are cleaned in the same way and stay on one line.

## What is not a secret here

- **A secret that is in no `copy` file and no inherited variable.** A token that a test makes up, a bearer token in a recorded response or a key in an address stays as it is. The package does not guess at what looks like a secret. A guess would find some and give the impression that it finds all.
- **Values of fewer than 8 characters,** as the plan has it.
- **Quotes, comments and blanks that a loader keeps.** Docker, systemd, Java and django-environ can take the quotes, or a comment or blanks at the end of the line, as part of the value. `KEY="1234567"` then has nine characters there, but the secret in it has seven, so it is left alone.
- **A blank that is not ASCII** counts as a character. Of `abcdefg` with a no-break space after it, womm looks for all eight, and a loader that removes the space gives seven, which are left alone.
- **`~` at the start of a value or after a `:`,** which bash replaces by the home folder. The value is looked for as written only, since it is a path.
- **What Java makes of a quoted value of several lines.** It takes each line for a name and a value, and a blank can stand between them. What follows a `:` is looked for, what follows a blank only together with the line.
- **A secret with visible text in it,** such as the number of a line, the frame of a table, or an empty line. A `\` at the end of a line that a shell joins with the next, a tab, and a no-break space inside the secret or as an indent are visible text too.
- **A secret that only looks whole on a screen.** Examples are a visible character that is written over after the cursor was moved back, or several characters and then as many backspaces, or two that were corrected one after the other. One character with a backspace after it is found.
- **A secret with something else in it that is not shown on its own:** accents that are added to a letter, or bytes that are not valid UTF-8.
