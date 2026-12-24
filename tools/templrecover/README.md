# templrecover

Recovery tools for templ view source. Used once, on 30 Sep 2026, to restore three view files that
a scripted line-range rewrite had truncated (`web/views/payroll.templ`, `wa_panel.templ`,
`customer_import.templ`). `templ generate` refused all three, so the project could only build from
the previous generated Go, and those pages could not be edited.

## Why this works

A templ-generated `*_templ.go` is a faithful record of the source: literal text is written verbatim
through `templruntime.WriteString`, expressions through `templ.JoinStringErrs` /
`templ.ResolveAttributeValue` / `templ.JoinURLErrs`, components through `.Render`, and control flow
appears as plain Go `if`/`for`. So source can be rebuilt from it.

## Usage

```sh
# rebuild .templ sources from the generated Go files
OUT=/tmp/recovered python3 tools/templrecover/recover.py web/views/payroll_templ.go
~/go/bin/templ fmt /tmp/recovered/*.templ

# prove the rebuild is faithful before installing it: diff the markup stream
# (literals, interpolations, component renders, control-flow conditions) that the
# old and new sources generate
python3 tools/templrecover/compare.py old_payroll_templ.go web/views/payroll_templ.go
```

`compare.py` prints `IDENTICAL (n stream items)` when the two files render the same markup, or a
diff of the first differences. Treat a rebuild as verified only when every file reports identical.

## Two things to know if you extend the converter

- templ requires a line break after an `@component` call; on the same line the parser swallows the
  following word into the expression and generates invalid Go.
- Inside a text node a newline renders as exactly one space, and the node's own whitespace is
  preserved; between an element and text it is trimmed; between two elements it collapses to one
  space. A line break placed at a control-flow boundary therefore has to drop one trailing space
  from the preceding text, or the page gains a space on every render.

## The rule that came out of this

Never rewrite a `.templ` with a script that replaces a line range — it produced damage that was
invisible on reading and could not be undone line by line. Rewrite whole files, format, and check
`wc -l` after every write.
