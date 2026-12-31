# Symbols, words and colour

31 December 2026

These choices add to sections 17 and 18 of the [build plan](../plan.md). None of them changes a decision in it. The plan has `✓`, `✗` and `~` as the only decoration, `ok`, `FAIL` and `note` "where the terminal cannot show them", and "no colour when the output is not a terminal or when `NO_COLOR` is set".

## Symbols or words

- **The locale decides.** womm takes the first of `LC_ALL`, `LC_CTYPE` and `LANG` that is set and not empty, as programs do. If it names UTF-8, there are symbols, and otherwise words.
- **Without any locale there are words.** By the rules of POSIX that is the locale `C`, which has only ASCII. Many containers have none although their terminal could show the symbols. Words are right there too, and wrong characters would not be.
- **`TERM=linux` means words,** because the font of the Linux console mostly lacks `✓` and `✗`, even in a UTF-8 locale. That is what we know of it, and it was not tried. No other `TERM` counts. `dumb` says that a terminal cannot move its cursor, and nothing about characters.
- **Whether output is a terminal does not count.** A file or the log of a CI service can hold the symbols, and is mostly read somewhere that shows them. Nor does `NO_COLOR`, because a symbol is not a colour.
- **The words have one width,** so what follows them lines up. `-`, for what was not started or not selected, stays as it is in both.
- **`--json` is the same as before** on standard output, and has none of these marks. The text that goes to standard error meanwhile follows the rule above.
- **Every command that prints such marks uses the same ones,** from `internal/cli/marks.go`.

## Colour

- **womm prints no colour at all,** so both conditions of the plan always hold. A test runs it on a real terminal, with settings that ask for colour, and finds none. Colours in the lines of a failed check that womm shows are left out as well.
- **`womm logs`** gives the exact bytes of a log when its output is not a terminal, colours included. They are the check's own, and that is what a full log is for.
- **Checks get `NO_COLOR`** or not as `womm.yml` says. womm neither sets nor removes it.
- **If womm ever gets colours,** `NO_COLOR` counts when it is set and not empty, whatever it holds. That is the convention of no-color.org, and an empty one does not count there.
- **The live lines** move the cursor, which is no colour. They have [their own rule](2026-12-31-live-lines.md) and do not look at `NO_COLOR`.
